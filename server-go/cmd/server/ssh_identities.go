package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// sshCredentialCipher encrypts saved SSH passwords and private keys before
// they reach PostgreSQL. The browser only ever receives non-sensitive identity
// metadata; the secret is resolved just-in-time by the terminal/SFTP backend.
type sshCredentialCipher struct{ key [32]byte }

func newSSHCredentialCipher() (*sshCredentialCipher, error) {
	value := strings.TrimSpace(os.Getenv("SSH_SECRET_KEY"))
	if value == "" {
		return nil, errors.New("SSH credential encryption requires SSH_SECRET_KEY")
	}
	key, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || len(key) != 32 {
		return nil, errors.New("SSH_SECRET_KEY must be a base64url encoded 32-byte value")
	}
	c := &sshCredentialCipher{}
	copy(c.key[:], key)
	return c, nil
}

func (c *sshCredentialCipher) seal(plain string) ([]byte, error) {
	block, err := aes.NewCipher(c.key[:])
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err = io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, []byte(plain), nil), nil
}

func (c *sshCredentialCipher) open(payload []byte) (string, error) {
	block, err := aes.NewCipher(c.key[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(payload) < gcm.NonceSize()+gcm.Overhead() {
		return "", errors.New("saved SSH secret is invalid")
	}
	plain, err := gcm.Open(nil, payload[:gcm.NonceSize()], payload[gcm.NonceSize():], nil)
	if err != nil {
		return "", errors.New("saved SSH secret cannot be decrypted")
	}
	return string(plain), nil
}

type sshIdentityView struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Username  string    `json:"username"`
	AuthType  string    `json:"authType"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type sshIdentityRequest struct {
	OrganizationID string `json:"organizationId"`
	Name           string `json:"name"`
	Username       string `json:"username"`
	// AuthType is optional for compatibility with the previous API.  The
	// current management UI sends it so the selected credential is explicit.
	AuthType   string `json:"authType"`
	Password   string `json:"password"`
	PrivateKey string `json:"privateKey"`
}

type sshConnectionSetting struct {
	Port     int              `json:"port"`
	Mode     string           `json:"mode"`
	Identity *sshIdentityView `json:"identity,omitempty"`
	Username string           `json:"username,omitempty"`
	AuthType string           `json:"authType,omitempty"`
}

type sshConnectionSettingRequest struct {
	Port       int    `json:"port"`
	IdentityID string `json:"identityId"`
	Username   string `json:"username"`
	AuthType   string `json:"authType"`
	Password   string `json:"password"`
	PrivateKey string `json:"privateKey"`
}

// chooseSSHCredential makes private keys an explicit save-time priority.  It
// never supplies a password fallback after a key was selected or rejected.
func chooseSSHCredential(username, password, privateKey string) (string, string, bool) {
	if strings.TrimSpace(privateKey) != "" {
		return "private_key", privateKey, validSSHCredential(username, "private_key", privateKey)
	}
	if password != "" {
		return "password", password, validSSHCredential(username, "password", password)
	}
	return "", "", false
}

// requestedSSHCredential reports whether a new credential was supplied.
// An invalid supplied key is deliberately never downgraded to its password.
func requestedSSHCredential(username, password, privateKey string) (string, string, bool, bool) {
	if strings.TrimSpace(privateKey) != "" || password != "" {
		typeName, value, ok := chooseSSHCredential(username, password, privateKey)
		return typeName, value, ok, true
	}
	return "", "", false, false
}

// requestedSSHCredentialForType applies an explicit UI selection when one is
// present. Older API callers omit authType and retain the historical private
// key priority. A selected type must not silently consume the other field.
func requestedSSHCredentialForType(username, authType, password, privateKey string) (string, string, bool, bool) {
	authType = strings.TrimSpace(authType)
	if authType == "" {
		return requestedSSHCredential(username, password, privateKey)
	}
	if authType != "password" && authType != "private_key" {
		return "", "", false, true
	}
	if authType == "password" {
		if strings.TrimSpace(privateKey) != "" {
			return authType, "", false, true
		}
		if password == "" {
			return authType, "", false, false
		}
		return authType, password, validSSHCredential(username, authType, password), true
	}
	if password != "" {
		return authType, "", false, true
	}
	if strings.TrimSpace(privateKey) == "" {
		return authType, "", false, false
	}
	return authType, privateKey, validSSHCredential(username, authType, privateKey), true
}

func validSSHCredential(username, authType, secret string) bool {
	username, authType = strings.TrimSpace(username), strings.TrimSpace(authType)
	if username == "" || len(username) > 256 || secret == "" || len(secret) > 65536 {
		return false
	}
	if authType == "password" {
		return len(secret) <= 4096
	}
	if authType != "private_key" {
		return false
	}
	_, err := ssh.ParsePrivateKey([]byte(secret))
	return err == nil
}

func validSSHIdentityRequest(v sshIdentityRequest) bool {
	v.Name, v.Username = strings.TrimSpace(v.Name), strings.TrimSpace(v.Username)
	if v.Name == "" || len(v.Name) > 120 {
		return false
	}
	_, _, valid, supplied := requestedSSHCredentialForType(v.Username, v.AuthType, v.Password, v.PrivateKey)
	return supplied && valid
}

func scanSSHIdentity(row interface{ Scan(...any) error }) (sshIdentityView, error) {
	var value sshIdentityView
	err := row.Scan(&value.ID, &value.Name, &value.Username, &value.AuthType, &value.CreatedAt, &value.UpdatedAt)
	return value, err
}

func (a *app) sshIdentities(w http.ResponseWriter, r *http.Request) {
	if !a.auth(w, r) {
		return
	}
	if a.db == nil || a.sshCipher == nil {
		http.Error(w, "SSH identity service unavailable", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		organizationID := strings.TrimSpace(r.URL.Query().Get("organizationId"))
		if organizationID == "" {
			http.Error(w, "organizationId is required", http.StatusBadRequest)
			return
		}
		allowed, err := a.tenantOperationAllowed(r.Context(), principal(r).UserID, organizationID, "", "ssh.identity.read")
		if err == nil && !allowed {
			allowed, err = a.tenantOperationAllowed(r.Context(), principal(r).UserID, organizationID, "", "ssh.identity.manage")
		}
		if err != nil {
			http.Error(w, "tenant authorization unavailable", 503)
			return
		}
		if !allowed {
			http.Error(w, "identity access denied", 403)
			return
		}
		rows, err := a.db.QueryContext(r.Context(), `SELECT id::text,name,username,auth_type,created_at,updated_at FROM ssh_identities WHERE school_id=$1::uuid ORDER BY name`, organizationID)
		if err != nil {
			http.Error(w, "SSH identities unavailable", http.StatusServiceUnavailable)
			return
		}
		defer rows.Close()
		out := []sshIdentityView{}
		for rows.Next() {
			item, err := scanSSHIdentity(rows)
			if err != nil {
				http.Error(w, "SSH identities unavailable", http.StatusInternalServerError)
				return
			}
			out = append(out, item)
		}
		jsonOut(w, out)
	case http.MethodPost:
		var req sshIdentityRequest
		if !decodeManagementJSON(w, r, &req) {
			return
		}
		if !validSSHIdentityRequest(req) {
			http.Error(w, "identity name, username and a valid password or unencrypted private key are required", http.StatusBadRequest)
			return
		}
		req.Name, req.Username = strings.TrimSpace(req.Name), strings.TrimSpace(req.Username)
		req.OrganizationID = strings.TrimSpace(req.OrganizationID)
		allowed, authErr := a.tenantOperationAllowed(r.Context(), principal(r).UserID, req.OrganizationID, "", "ssh.identity.manage")
		if authErr != nil {
			http.Error(w, "tenant authorization unavailable", 503)
			return
		}
		if req.OrganizationID == "" || !allowed {
			http.Error(w, "identity access denied", 403)
			return
		}
		authType, secret, _, _ := requestedSSHCredentialForType(req.Username, req.AuthType, req.Password, req.PrivateKey)
		sealed, err := a.sshCipher.seal(secret)
		req.Password, req.PrivateKey = "", ""
		if err != nil {
			http.Error(w, "SSH identity could not be protected", http.StatusInternalServerError)
			return
		}
		item, err := scanSSHIdentity(a.db.QueryRowContext(r.Context(), `INSERT INTO ssh_identities(school_id,name,username,auth_type,secret_ciphertext,created_by) VALUES($1::uuid,$2,$3,$4,$5,NULLIF($6,'')::uuid) RETURNING id::text,name,username,auth_type,created_at,updated_at`, req.OrganizationID, req.Name, req.Username, authType, sealed, principal(r).UserID))
		if err != nil {
			http.Error(w, "identity name already exists or could not be saved", http.StatusConflict)
			return
		}
		_, _ = a.db.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,action,outcome,result,started_at,ended_at) VALUES(NULLIF($1,'')::uuid,'ssh_identity_create','success',$2,now(),now())`, principal(r).UserID, "ssh_identity:"+item.Name)
		jsonOut(w, item)
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (a *app) sshIdentityDetail(w http.ResponseWriter, r *http.Request, id string) {
	if !a.auth(w, r) {
		return
	}
	if a.db == nil || a.sshCipher == nil {
		http.Error(w, "SSH identity service unavailable", http.StatusServiceUnavailable)
		return
	}
	var organizationID string
	if err := a.db.QueryRowContext(r.Context(), `SELECT school_id::text FROM ssh_identities WHERE id=$1::uuid`, id).Scan(&organizationID); err != nil {
		http.NotFound(w, r)
		return
	}
	allowed, authErr := a.tenantOperationAllowed(r.Context(), principal(r).UserID, organizationID, "", "ssh.identity.manage")
	if authErr != nil {
		http.Error(w, "tenant authorization unavailable", 503)
		return
	}
	if !allowed {
		http.Error(w, "identity access denied", 403)
		return
	}
	switch r.Method {
	case http.MethodPut:
		var req sshIdentityRequest
		if !decodeManagementJSON(w, r, &req) {
			return
		}
		req.Name, req.Username = strings.TrimSpace(req.Name), strings.TrimSpace(req.Username)
		if req.Name == "" || len(req.Name) > 120 || req.Username == "" || len(req.Username) > 256 {
			http.Error(w, "identity name and username are required", http.StatusBadRequest)
			return
		}
		var existingType string
		if err := a.db.QueryRowContext(r.Context(), `SELECT auth_type FROM ssh_identities WHERE id=$1::uuid`, id).Scan(&existingType); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				http.NotFound(w, r)
			} else {
				http.Error(w, "SSH identity unavailable", http.StatusServiceUnavailable)
			}
			return
		}
		authType, secret, valid, supplied := requestedSSHCredentialForType(req.Username, req.AuthType, req.Password, req.PrivateKey)
		var sealed []byte
		if supplied {
			if !valid {
				http.Error(w, "a valid password or unencrypted private key is required", http.StatusBadRequest)
				return
			}
			var err error
			sealed, err = a.sshCipher.seal(secret)
			req.Password, req.PrivateKey = "", ""
			if err != nil {
				http.Error(w, "SSH identity could not be protected", http.StatusInternalServerError)
				return
			}
		} else {
			if req.AuthType != "" && req.AuthType != existingType {
				http.Error(w, "switching SSH authentication type requires a new credential", http.StatusBadRequest)
				return
			}
			authType = existingType
		}
		var item sshIdentityView
		var err error
		if sealed != nil {
			item, err = scanSSHIdentity(a.db.QueryRowContext(r.Context(), `UPDATE ssh_identities SET name=$2,username=$3,auth_type=$4,secret_ciphertext=$5,updated_at=now() WHERE id=$1::uuid RETURNING id::text,name,username,auth_type,created_at,updated_at`, id, req.Name, req.Username, authType, sealed))
		} else {
			item, err = scanSSHIdentity(a.db.QueryRowContext(r.Context(), `UPDATE ssh_identities SET name=$2,username=$3,updated_at=now() WHERE id=$1::uuid RETURNING id::text,name,username,auth_type,created_at,updated_at`, id, req.Name, req.Username))
		}
		if err != nil {
			http.Error(w, "identity name already exists or could not be updated", http.StatusConflict)
			return
		}
		_, _ = a.db.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,action,outcome,result,started_at,ended_at) VALUES(NULLIF($1,'')::uuid,'ssh_identity_update','success',$2,now(),now())`, principal(r).UserID, "ssh_identity:"+item.Name)
		jsonOut(w, item)
	case http.MethodDelete:
		result, err := a.db.ExecContext(r.Context(), `DELETE FROM ssh_identities WHERE id=$1::uuid`, id)
		if err != nil {
			http.Error(w, "identity is used by a device or cannot be deleted", http.StatusConflict)
			return
		}
		if n, _ := result.RowsAffected(); n != 1 {
			http.NotFound(w, r)
			return
		}
		_, _ = a.db.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,action,outcome,result,started_at,ended_at) VALUES(NULLIF($1,'')::uuid,'ssh_identity_delete','success',$2,now(),now())`, principal(r).UserID, "ssh_identity:"+id)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Allow", "PUT, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (a *app) fetchSSHSetting(ctx context.Context, targetColumn, targetID string) (sshConnectionSetting, error) {
	if targetColumn != "device_id" && targetColumn != "gateway_id" {
		return sshConnectionSetting{}, errors.New("invalid SSH settings target")
	}
	q := `SELECT s.port,i.id::text,i.name,i.username,i.auth_type,i.created_at,i.updated_at,COALESCE(s.direct_username,''),COALESCE(s.direct_auth_type,'') FROM ssh_connection_settings s LEFT JOIN ssh_identities i ON i.id=s.identity_id WHERE s.` + targetColumn + `=$1::uuid`
	var setting sshConnectionSetting
	var identity sshIdentityView
	var identityID, name, username, authType sql.NullString
	var createdAt, updatedAt sql.NullTime
	var directUsername, directAuthType string
	if err := a.db.QueryRowContext(ctx, q, targetID).Scan(&setting.Port, &identityID, &name, &username, &authType, &createdAt, &updatedAt, &directUsername, &directAuthType); err != nil {
		return sshConnectionSetting{}, err
	}
	if identityID.Valid {
		identity = sshIdentityView{ID: identityID.String, Name: name.String, Username: username.String, AuthType: authType.String, CreatedAt: createdAt.Time, UpdatedAt: updatedAt.Time}
		setting.Mode, setting.Identity = "identity", &identity
	} else {
		setting.Mode, setting.Username, setting.AuthType = "direct", directUsername, directAuthType
	}
	return setting, nil
}

func (a *app) saveSSHSetting(ctx context.Context, targetColumn, targetID string, req sshConnectionSettingRequest, p loginSession) (sshConnectionSetting, error) {
	if (targetColumn != "device_id" && targetColumn != "gateway_id") || req.Port < 1 || req.Port > 65535 {
		return sshConnectionSetting{}, errors.New("invalid SSH settings")
	}
	// Gateway-self SSH sessions are published only on the fixed port 22 in the
	// Headscale browser policy; accepting another port here would create a
	// setting that can never be reached and a host-trust pin that cannot match.
	if targetColumn == "gateway_id" && req.Port != 22 {
		return sshConnectionSetting{}, errors.New("gateway SSH settings require port 22")
	}
	var target string
	if targetColumn == "device_id" {
		target = `device_id`
	} else {
		target = `gateway_id`
	}
	if strings.TrimSpace(req.IdentityID) != "" {
		if strings.TrimSpace(req.Username) != "" || req.Password != "" || strings.TrimSpace(req.PrivateKey) != "" {
			return sshConnectionSetting{}, errors.New("choose a saved identity or enter direct credentials, not both")
		}
		var sameOrganization bool
		ownerQuery := `SELECT EXISTS(SELECT 1 FROM ssh_identities i JOIN devices d ON d.id=$2::uuid JOIN gateways g ON g.id=d.gateway_id JOIN canteens c ON c.id=g.canteen_id WHERE i.id=$1::uuid AND i.school_id=c.school_id AND i.trash_batch IS NULL)`
		if target == "gateway_id" {
			ownerQuery = `SELECT EXISTS(SELECT 1 FROM ssh_identities i JOIN gateways g ON g.id=$2::uuid JOIN canteens c ON c.id=g.canteen_id WHERE i.id=$1::uuid AND i.school_id=c.school_id AND i.trash_batch IS NULL)`
		}
		if err := a.db.QueryRowContext(ctx, ownerQuery, req.IdentityID, targetID).Scan(&sameOrganization); err != nil || !sameOrganization {
			return sshConnectionSetting{}, errors.New("SSH identity belongs to a different organization")
		}
		q := `INSERT INTO ssh_connection_settings(` + target + `,port,identity_id,direct_username,direct_auth_type,direct_secret_ciphertext,updated_by,updated_at) VALUES($1::uuid,$2,$3::uuid,NULL,NULL,NULL,NULLIF($4,'')::uuid,now()) ON CONFLICT (` + target + `) DO UPDATE SET port=EXCLUDED.port,identity_id=EXCLUDED.identity_id,direct_username=NULL,direct_auth_type=NULL,direct_secret_ciphertext=NULL,updated_by=EXCLUDED.updated_by,updated_at=now()`
		if _, err := a.db.ExecContext(ctx, q, targetID, req.Port, req.IdentityID, p.UserID); err != nil {
			return sshConnectionSetting{}, err
		}
	} else {
		if a.sshCipher == nil {
			return sshConnectionSetting{}, errors.New("a username and valid password or unencrypted private key are required")
		}
		username := strings.TrimSpace(req.Username)
		if req.AuthType != "" && req.AuthType != "password" && req.AuthType != "private_key" {
			return sshConnectionSetting{}, errors.New("invalid SSH authentication type")
		}
		if req.AuthType == "password" && strings.TrimSpace(req.PrivateKey) != "" || req.AuthType == "private_key" && req.Password != "" {
			return sshConnectionSetting{}, errors.New("selected SSH authentication type does not match credential")
		}
		authType, secret, valid, supplied := requestedSSHCredential(username, req.Password, req.PrivateKey)
		if req.AuthType != "" && supplied {
			authType = req.AuthType
			secret = map[string]string{"password": req.Password, "private_key": req.PrivateKey}[authType]
			valid = validSSHCredential(username, authType, secret)
		}
		var sealed []byte
		if supplied {
			if !valid {
				return sshConnectionSetting{}, errors.New("a username and valid password or unencrypted private key are required")
			}
			var err error
			sealed, err = a.sshCipher.seal(secret)
			req.Password, req.PrivateKey = "", ""
			if err != nil {
				return sshConnectionSetting{}, err
			}
		} else {
			// Editing a direct setting without new credential fields keeps the
			// one existing encrypted credential. It must not turn an identity
			// setting into an empty direct setting.
			var savedUsername, savedType string
			if err := a.db.QueryRowContext(ctx, `SELECT direct_username,direct_auth_type,direct_secret_ciphertext FROM ssh_connection_settings WHERE `+target+`=$1::uuid AND identity_id IS NULL`, targetID).Scan(&savedUsername, &savedType, &sealed); err != nil {
				return sshConnectionSetting{}, errors.New("a username and valid password or unencrypted private key are required")
			}
			if username == "" {
				username = savedUsername
			}
			authType = savedType
			if req.AuthType != "" && req.AuthType != savedType {
				return sshConnectionSetting{}, errors.New("switching SSH authentication type requires a new credential")
			}
		}
		q := `INSERT INTO ssh_connection_settings(` + target + `,port,identity_id,direct_username,direct_auth_type,direct_secret_ciphertext,updated_by,updated_at) VALUES($1::uuid,$2,NULL,$3,$4,$5,NULLIF($6,'')::uuid,now()) ON CONFLICT (` + target + `) DO UPDATE SET port=EXCLUDED.port,identity_id=NULL,direct_username=EXCLUDED.direct_username,direct_auth_type=EXCLUDED.direct_auth_type,direct_secret_ciphertext=EXCLUDED.direct_secret_ciphertext,updated_by=EXCLUDED.updated_by,updated_at=now()`
		if _, err := a.db.ExecContext(ctx, q, targetID, req.Port, username, authType, sealed, p.UserID); err != nil {
			return sshConnectionSetting{}, err
		}
	}
	if _, err := a.fetchSSHSetting(ctx, targetColumn, targetID); err != nil {
		return sshConnectionSetting{}, err
	}
	if targetColumn == "device_id" {
		if _, err := a.db.ExecContext(ctx, `UPDATE devices SET ssh_port=(SELECT port FROM ssh_connection_settings WHERE device_id=devices.id),ssh_enabled=true,ssh_settings_manual=true WHERE id=$1::uuid`, targetID); err != nil {
			return sshConnectionSetting{}, err
		}
	}
	return a.fetchSSHSetting(ctx, targetColumn, targetID)
}

// sshSettingSaveMessage is deliberately specific enough to correct the form
// while never returning a credential, database error, or tenant identifier.
func sshSettingSaveMessage(err error) string {
	switch {
	case err == nil:
		return ""
	case strings.Contains(err.Error(), "switching SSH authentication type"):
		return "切换 SSH 认证方式时必须重新填写对应的凭据"
	case strings.Contains(err.Error(), "different organization"):
		return "所选 SSH 身份不属于当前组织"
	case strings.Contains(err.Error(), "choose a saved identity"):
		return "请选择已保存身份，或单独填写设备凭据，不能同时使用两者"
	case strings.Contains(err.Error(), "authentication type"):
		return "SSH 认证方式无效"
	default:
		return "SSH 设置保存失败：请填写用户名和有效的密码或未加密私钥"
	}
}

func (a *app) deviceSSHSettings(w http.ResponseWriter, r *http.Request, deviceID string) {
	if !a.auth(w, r) || a.db == nil {
		if a.db == nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		}
		return
	}
	p := principal(r)
	allowed, err := a.tenantDeviceAllowed(r.Context(), p.UserID, deviceID, "device.settings.manage")
	if err != nil {
		http.Error(w, "tenant authorization unavailable", http.StatusServiceUnavailable)
		return
	}
	if !allowed {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodGet {
		setting, err := a.fetchSSHSetting(r.Context(), "device_id", deviceID)
		if errors.Is(err, sql.ErrNoRows) {
			jsonOut(w, map[string]any{"configured": false})
			return
		}
		if err != nil {
			http.Error(w, "SSH settings unavailable", 500)
			return
		}
		jsonOut(w, map[string]any{"configured": true, "port": setting.Port, "mode": setting.Mode, "identity": setting.Identity, "username": setting.Username, "authType": setting.AuthType})
		return
	}
	if r.Method != http.MethodPut {
		w.Header().Set("Allow", "GET, PUT")
		http.Error(w, "method not allowed", 405)
		return
	}
	var req sshConnectionSettingRequest
	if !decodeManagementJSON(w, r, &req) {
		return
	}
	setting, err := a.saveSSHSetting(r.Context(), "device_id", deviceID, req, p)
	if err != nil {
		http.Error(w, sshSettingSaveMessage(err), 400)
		return
	}
	_, _ = a.db.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,action,outcome,result,started_at,ended_at) VALUES(NULLIF($1,'')::uuid,'device_ssh_settings_save','success',$2,now(),now())`, p.UserID, "device:"+deviceID)
	jsonOut(w, map[string]any{"configured": true, "port": setting.Port, "mode": setting.Mode, "identity": setting.Identity, "username": setting.Username, "authType": setting.AuthType})
}

func (a *app) gatewaySSHSettings(w http.ResponseWriter, r *http.Request, gatewayID string) {
	if !a.auth(w, r) || a.db == nil {
		if a.db == nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		}
		return
	}
	p := principal(r)
	var id string
	allowed, err := a.tenantGatewayAllowed(r.Context(), p.UserID, gatewayID, "gateway.settings.manage")
	if err != nil {
		http.Error(w, "tenant authorization unavailable", http.StatusServiceUnavailable)
		return
	}
	if !allowed {
		http.NotFound(w, r)
		return
	}
	if err := a.db.QueryRowContext(r.Context(), `SELECT id::text FROM gateways WHERE gateway_id=$1`, gatewayID).Scan(&id); err != nil {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodGet {
		setting, err := a.fetchSSHSetting(r.Context(), "gateway_id", id)
		if errors.Is(err, sql.ErrNoRows) {
			jsonOut(w, map[string]any{"configured": false})
			return
		}
		if err != nil {
			http.Error(w, "SSH settings unavailable", 500)
			return
		}
		jsonOut(w, map[string]any{"configured": true, "port": setting.Port, "mode": setting.Mode, "identity": setting.Identity, "username": setting.Username, "authType": setting.AuthType})
		return
	}
	if r.Method != http.MethodPut {
		w.Header().Set("Allow", "GET, PUT")
		http.Error(w, "method not allowed", 405)
		return
	}
	var req sshConnectionSettingRequest
	if !decodeManagementJSON(w, r, &req) {
		return
	}
	setting, err := a.saveSSHSetting(r.Context(), "gateway_id", id, req, p)
	if err != nil {
		http.Error(w, sshSettingSaveMessage(err), 400)
		return
	}
	_, _ = a.db.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,action,outcome,result,started_at,ended_at) VALUES(NULLIF($1,'')::uuid,'gateway_ssh_settings_save','success',$2,now(),now())`, p.UserID, "gateway:"+gatewayID)
	jsonOut(w, map[string]any{"configured": true, "port": setting.Port, "mode": setting.Mode, "identity": setting.Identity, "username": setting.Username, "authType": setting.AuthType})
}

func (a *app) sshAuthForSession(ctx context.Context, s *remoteSession) (sshAuthMessage, error) {
	if a.db == nil || a.sshCipher == nil {
		return sshAuthMessage{}, errors.New("no SSH identity configured")
	}
	var username, authType string
	var sealed []byte
	if s.SSHIdentityID != "" {
		if err := a.db.QueryRowContext(ctx, `SELECT i.username,i.auth_type,i.secret_ciphertext FROM ssh_identities i JOIN gateways g ON g.gateway_id=$2 JOIN canteens c ON c.id=g.canteen_id WHERE i.id=$1::uuid AND i.school_id=c.school_id AND i.trash_batch IS NULL`, s.SSHIdentityID, s.GatewayID).Scan(&username, &authType, &sealed); err != nil {
			return sshAuthMessage{}, errors.New("saved SSH identity is unavailable")
		}
	} else if s.DeviceID == "" && s.Host != "127.0.0.1" {
		if err := a.db.QueryRowContext(ctx, `SELECT c.username,c.auth_type,c.secret_ciphertext FROM temporary_ssh_credentials c JOIN remote_sessions s ON s.id=c.session_id WHERE s.id=$1::uuid AND s.status IN ('created','active') AND s.expires_at>now()`, s.ID).Scan(&username, &authType, &sealed); err != nil {
			return sshAuthMessage{}, errors.New("temporary SSH credentials are unavailable")
		}
	} else if s.DeviceID != "" {
		if err := a.db.QueryRowContext(ctx, `SELECT direct_username,direct_auth_type,direct_secret_ciphertext FROM ssh_connection_settings WHERE device_id=$1::uuid AND identity_id IS NULL`, s.DeviceID).Scan(&username, &authType, &sealed); err != nil {
			return sshAuthMessage{}, errors.New("device SSH credentials are unavailable")
		}
	} else {
		if err := a.db.QueryRowContext(ctx, `SELECT s.direct_username,s.direct_auth_type,s.direct_secret_ciphertext FROM ssh_connection_settings s JOIN gateways g ON g.id=s.gateway_id WHERE g.gateway_id=$1 AND s.identity_id IS NULL`, s.GatewayID).Scan(&username, &authType, &sealed); err != nil {
			return sshAuthMessage{}, errors.New("gateway SSH credentials are unavailable")
		}
	}
	secret, err := a.sshCipher.open(sealed)
	if err != nil {
		return sshAuthMessage{}, err
	}
	auth := sshAuthMessage{Username: username}
	if authType == "password" {
		auth.Password = secret
	} else if authType == "private_key" {
		auth.PrivateKey = secret
	} else {
		return sshAuthMessage{}, errors.New("saved SSH identity type is invalid")
	}
	return auth, nil
}
