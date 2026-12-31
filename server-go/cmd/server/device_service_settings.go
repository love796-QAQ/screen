package main

import "net/http"
import (
	"strings"
)

// deviceServiceSettings atomically changes endpoint availability, address data,
// and (when supplied) the encrypted SSH setting. Responses never disclose a
// credential.
func (a *app) deviceServiceSettings(w http.ResponseWriter, r *http.Request, id string) {
	if !a.auth(w, r) {
		return
	}
	if r.Method != http.MethodPut {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	p := principal(r)
	allowed, err := a.tenantDeviceAllowed(r.Context(), p.UserID, id, "device.settings.manage")
	if err != nil {
		http.Error(w, "tenant authorization unavailable", http.StatusServiceUnavailable)
		return
	}
	if !allowed {
		http.NotFound(w, r)
		return
	}
	var req struct {
		Web *struct {
			Enabled  *bool   `json:"enabled"`
			Protocol *string `json:"protocol"`
			Port     *int    `json:"port"`
		} `json:"web"`
		SSH *struct {
			Enabled    *bool  `json:"enabled"`
			Port       *int   `json:"port"`
			IdentityID string `json:"identityId"`
			Username   string `json:"username"`
			AuthType   string `json:"authType"`
			Password   string `json:"password"`
			PrivateKey string `json:"privateKey"`
		} `json:"ssh"`
	}
	// Read and validate the body before taking sessionMu so a slow upload
	// cannot block every session start and cancel in the process.
	if !decodeManagementJSON(w, r, &req) {
		return
	}
	if req.Web == nil && req.SSH == nil {
		http.Error(w, "at least one service is required", http.StatusBadRequest)
		return
	}
	if req.Web != nil && req.Web.Protocol != nil && *req.Web.Protocol != "http" && *req.Web.Protocol != "https" {
		http.Error(w, "invalid Web protocol", 400)
		return
	}
	for _, port := range []*int{func() *int {
		if req.Web == nil {
			return nil
		}
		return req.Web.Port
	}(), func() *int {
		if req.SSH == nil {
			return nil
		}
		return req.SSH.Port
	}()} {
		if port != nil && (*port < 1 || *port > 65535) {
			http.Error(w, "port must be between 1 and 65535", 400)
			return
		}
	}
	// Session creation and in-process stream cancellation share sessionUses.
	// Hold the same mutex used by the session handlers across the persisted
	// transition so a just-created SSH stream cannot escape a disable request.
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "service settings unavailable", 503)
		return
	}
	defer tx.Rollback()
	var webEnabled, sshEnabled bool
	var webProtocol string
	var webPort, sshPort int
	if err = tx.QueryRowContext(r.Context(), `SELECT web_enabled,ssh_enabled,COALESCE(web_protocol,''),COALESCE(web_port,0),COALESCE(ssh_port,0) FROM devices WHERE id=$1::uuid AND is_fixed FOR UPDATE`, id).Scan(&webEnabled, &sshEnabled, &webProtocol, &webPort, &sshPort); err != nil {
		http.Error(w, "device unavailable or access denied", 404)
		return
	}
	if req.Web != nil {
		if req.Web.Enabled != nil {
			webEnabled = *req.Web.Enabled
		}
		if req.Web.Protocol != nil {
			webProtocol = *req.Web.Protocol
		}
		if req.Web.Port != nil {
			webPort = *req.Web.Port
		}
		if webEnabled && (webPort == 0 || (webProtocol != "http" && webProtocol != "https")) {
			http.Error(w, "enabled Web requires protocol and port", 400)
			return
		}
	}
	if req.SSH != nil {
		if req.SSH.Enabled != nil {
			sshEnabled = *req.SSH.Enabled
		}
		if req.SSH.Port != nil {
			sshPort = *req.SSH.Port
		}
		if sshEnabled && sshPort == 0 {
			http.Error(w, "enabled SSH requires port", 400)
			return
		}
		// Credentials and the enable switch use this same transaction.  A
		// rejected identity/direct credential therefore cannot leave a newly
		// enabled endpoint (or a changed Web setting) behind.
		if strings.TrimSpace(req.SSH.IdentityID) != "" {
			if strings.TrimSpace(req.SSH.Username) != "" || req.SSH.Password != "" || strings.TrimSpace(req.SSH.PrivateKey) != "" {
				http.Error(w, "choose a saved identity or direct credentials, not both", 400)
				return
			}
			var sameOrganization bool
			err = tx.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM ssh_identities i JOIN devices d ON d.id=$2::uuid JOIN gateways g ON g.id=d.gateway_id JOIN canteens c ON c.id=g.canteen_id WHERE i.id=$1::uuid AND i.school_id=c.school_id AND i.trash_batch IS NULL)`, req.SSH.IdentityID, id).Scan(&sameOrganization)
			if err != nil || !sameOrganization {
				http.Error(w, "SSH identity belongs to a different organization", 400)
				return
			}
			_, err = tx.ExecContext(r.Context(), `INSERT INTO ssh_connection_settings(device_id,port,identity_id,direct_username,direct_auth_type,direct_secret_ciphertext,updated_by,updated_at) VALUES($1::uuid,$2,$3::uuid,NULL,NULL,NULL,NULLIF($4,'')::uuid,now()) ON CONFLICT (device_id) DO UPDATE SET port=EXCLUDED.port,identity_id=EXCLUDED.identity_id,direct_username=NULL,direct_auth_type=NULL,direct_secret_ciphertext=NULL,updated_by=EXCLUDED.updated_by,updated_at=now()`, id, sshPort, req.SSH.IdentityID, p.UserID)
			if err != nil {
				http.Error(w, "SSH settings unavailable", 503)
				return
			}
		} else if strings.TrimSpace(req.SSH.Username) != "" || req.SSH.Password != "" || strings.TrimSpace(req.SSH.PrivateKey) != "" || req.SSH.AuthType != "" {
			if a.sshCipher == nil {
				http.Error(w, "credential encryption unavailable", 503)
				return
			}
			username := strings.TrimSpace(req.SSH.Username)
			if req.SSH.AuthType != "" && req.SSH.AuthType != "password" && req.SSH.AuthType != "private_key" {
				http.Error(w, "invalid SSH authentication type", 400)
				return
			}
			authType, secret, valid, supplied := requestedSSHCredential(username, req.SSH.Password, req.SSH.PrivateKey)
			if req.SSH.AuthType != "" && supplied {
				authType = req.SSH.AuthType
				secret = map[string]string{"password": req.SSH.Password, "private_key": req.SSH.PrivateKey}[authType]
				valid = validSSHCredential(username, authType, secret)
			}
			var sealed []byte
			if supplied {
				if !valid {
					http.Error(w, "a username and valid password or private key are required", 400)
					return
				}
				sealed, err = a.sshCipher.seal(secret)
				if err != nil {
					http.Error(w, "credential encryption unavailable", 503)
					return
				}
			} else {
				var savedUsername, savedType string
				if err = tx.QueryRowContext(r.Context(), `SELECT direct_username,direct_auth_type,direct_secret_ciphertext FROM ssh_connection_settings WHERE device_id=$1::uuid AND identity_id IS NULL`, id).Scan(&savedUsername, &savedType, &sealed); err != nil {
					http.Error(w, "a username and valid password or private key are required", 400)
					return
				}
				if username == "" {
					username = savedUsername
				}
				authType = savedType
			}
			_, err = tx.ExecContext(r.Context(), `INSERT INTO ssh_connection_settings(device_id,port,identity_id,direct_username,direct_auth_type,direct_secret_ciphertext,updated_by,updated_at) VALUES($1::uuid,$2,NULL,$3,$4,$5,NULLIF($6,'')::uuid,now()) ON CONFLICT (device_id) DO UPDATE SET port=EXCLUDED.port,identity_id=NULL,direct_username=EXCLUDED.direct_username,direct_auth_type=EXCLUDED.direct_auth_type,direct_secret_ciphertext=EXCLUDED.direct_secret_ciphertext,updated_by=EXCLUDED.updated_by,updated_at=now()`, id, sshPort, username, authType, sealed, p.UserID)
			if err != nil {
				http.Error(w, "SSH settings unavailable", 503)
				return
			}
		} else if sshEnabled {
			var configured bool
			if err = tx.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM ssh_connection_settings WHERE device_id=$1::uuid)`, id).Scan(&configured); err != nil || !configured {
				http.Error(w, "enabled SSH requires saved credentials", 400)
				return
			}
		}
	}
	if _, err = tx.ExecContext(r.Context(), `UPDATE devices SET web_enabled=$2,ssh_enabled=$3,web_protocol=NULLIF($4,''),web_port=NULLIF($5,0),ssh_port=NULLIF($6,0),web_settings_manual=CASE WHEN $7 THEN true ELSE web_settings_manual END,ssh_settings_manual=CASE WHEN $8 THEN true ELSE ssh_settings_manual END WHERE id=$1::uuid`, id, webEnabled, sshEnabled, webProtocol, webPort, sshPort, req.Web != nil, req.SSH != nil); err != nil {
		http.Error(w, "service settings unavailable", 503)
		return
	}
	// Disabling a managed service is immediate: close created/active sessions
	// inside the same transaction, then cancel in-process streams after commit.
	rows, err := tx.QueryContext(r.Context(), `UPDATE remote_sessions SET status='closed',last_active_at=now(),ended_at=now() WHERE device_id=$1::uuid AND status IN ('created','active') AND ((session_type='web' AND NOT $2) OR (session_type='ssh' AND NOT $3)) RETURNING id::text`, id, webEnabled, sshEnabled)
	if err != nil {
		http.Error(w, "service settings unavailable", 503)
		return
	}
	var closed []string
	for rows.Next() {
		var sessionID string
		if rows.Scan(&sessionID) == nil {
			closed = append(closed, sessionID)
		}
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		http.Error(w, "service settings unavailable", 503)
		return
	}
	rows.Close()
	if _, err = tx.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,target_host,target_port,action,outcome,result,started_at,ended_at) SELECT NULLIF($2,'')::uuid,c.school_id,g.canteen_id,g.id,d.current_ip,COALESCE(d.web_port,d.ssh_port,0),'device_service_settings_save','success',$3,now(),now() FROM devices d JOIN gateways g ON g.id=d.gateway_id JOIN canteens c ON c.id=g.canteen_id WHERE d.id=$1::uuid`, id, p.UserID, "device:"+id); err != nil {
		http.Error(w, "service settings unavailable", 503)
		return
	}
	if err = tx.Commit(); err != nil {
		http.Error(w, "service settings unavailable", 503)
		return
	}
	for _, sessionID := range closed {
		a.cancelSessionLocked(sessionID)
	}
	jsonOut(w, map[string]any{"web": map[string]any{"enabled": webEnabled, "protocol": webProtocol, "port": webPort}, "ssh": map[string]any{"enabled": sshEnabled, "port": sshPort}})
}
