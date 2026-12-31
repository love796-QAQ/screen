package main

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"
)

type sessionRequest struct {
	DeviceID       string `json:"deviceId"`
	Type           string `json:"type"`
	Port           int    `json:"port"`
	IdentityID     string `json:"identityId"`
	Protocol       string `json:"protocol"`
	TLSFingerprint string `json:"tlsFingerprint"`
	Purpose        string `json:"purpose"`
}
type temporarySessionRequest struct {
	Username       string `json:"username"`
	AuthType       string `json:"authType"`
	Password       string `json:"password"`
	PrivateKey     string `json:"privateKey"`
	Host           string `json:"host"`
	Port           int    `json:"port"`
	Type           string `json:"type"`
	Protocol       string `json:"protocol"`
	TLSFingerprint string `json:"tlsFingerprint"`
	IdentityID     string `json:"identityId"`
	Purpose        string `json:"purpose"`
}
type diagnosticRequest struct {
	Host string `json:"host"`
	Port int    `json:"port"`
	Type string `json:"type"`
}
type diagnosticResult struct {
	Host       string
	Port       int
	Type       string
	Open       bool
	DurationMS int64
	Error      string
}

// diagnosticWaiter ties an asynchronous Agent reply to both the generated
// task ID and the Gateway that was asked to perform it. Task IDs are random,
// but binding here prevents one connected Gateway from ever satisfying a
// diagnostic request issued to another Gateway.
type diagnosticWaiter struct {
	gatewayID string
	result    chan diagnosticResult
}

func (a *app) sessions(w http.ResponseWriter, r *http.Request) {
	if !a.auth(w, r) {
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", 503)
		return
	}
	p := principal(r)
	if r.Method == http.MethodGet {
		out := []map[string]any{}
		type sessionRow struct {
			id, gatewayID, deviceID, sessionType, targetHost, status, userID, username, purpose string
			port                                                                                int
			createdAt, expiresAt                                                                time.Time
			endedAt                                                                             *time.Time
		}
		type permissionKey struct {
			device, gateway, action string
			self                    bool
		}
		cache := map[permissionKey]bool{}
		var cursorAt *time.Time
		var cursorID any
		for len(out) < 100 {
			rows, e := a.db.QueryContext(r.Context(), sessionsBatchQuery, p.UserID, cursorAt, cursorID)
			if e != nil {
				managementQueryError(w, e)
				return
			}
			batch := make([]sessionRow, 0, 100)
			for rows.Next() {
				var v sessionRow
				if e = rows.Scan(&v.id, &v.gatewayID, &v.deviceID, &v.sessionType, &v.targetHost, &v.port, &v.status, &v.createdAt, &v.expiresAt, &v.userID, &v.username, &v.endedAt, &v.purpose); e != nil {
					break
				}
				batch = append(batch, v)
			}
			if e == nil {
				e = rows.Err()
			}
			_ = rows.Close()
			if e != nil {
				managementQueryError(w, e)
				return
			}
			if len(batch) == 0 {
				break
			}
			last := batch[len(batch)-1]
			cursorAt, cursorID = &last.createdAt, last.id
			for _, v := range batch {
				key := permissionKey{v.deviceID, v.gatewayID, v.purpose, v.targetHost == "127.0.0.1"}
				allowed, known := cache[key]
				if !known {
					var gateErr error
					allowed, gateErr = a.tenantSessionTargetAllowed(r.Context(), p.UserID, v.userID, v.deviceID, v.gatewayID, v.purpose, v.targetHost, v.purpose)
					if gateErr != nil {
						managementQueryError(w, gateErr)
						return
					}
					cache[key] = allowed
				}
				if !allowed {
					continue
				}
				out = append(out, map[string]any{"id": v.id, "gatewayId": v.gatewayID, "type": v.sessionType, "targetHost": v.targetHost, "targetPort": v.port, "status": v.status, "createdAt": v.createdAt, "expiresAt": v.expiresAt, "userId": v.userID, "username": v.username, "endedAt": v.endedAt})
				if len(out) == 100 {
					break
				}
			}
		}
		jsonOut(w, out)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	var v sessionRequest
	if json.NewDecoder(r.Body).Decode(&v) != nil || v.DeviceID == "" {
		http.Error(w, "deviceId is required", 400)
		return
	}
	if v.Type == "" {
		v.Type = "web"
	}
	if v.Type != "web" && v.Type != "ssh" {
		http.Error(w, "unsupported session type", 400)
		return
	}
	if v.Protocol != "" && (v.Type != "web" || (v.Protocol != "http" && v.Protocol != "https")) {
		http.Error(w, "protocol must be http or https for a web session", http.StatusBadRequest)
		return
	}
	v.TLSFingerprint = strings.ToLower(strings.ReplaceAll(v.TLSFingerprint, ":", ""))
	if v.TLSFingerprint != "" {
		if bytes, err := hex.DecodeString(v.TLSFingerprint); err != nil || len(bytes) != 32 || v.Type != "web" {
			http.Error(w, "invalid SHA256 certificate fingerprint", http.StatusBadRequest)
			return
		}
	}
	var gid, host string
	var port int
	if v.Port > 0 {
		port = v.Port
	}
	if v.Port < 0 || v.Port > 65535 {
		http.Error(w, "invalid port", 400)
		return
	}
	v.Purpose = sessionPurpose(v.Type, v.Purpose)
	if !validSessionPurpose(v.Type, v.Purpose) {
		http.Error(w, "invalid session purpose", http.StatusBadRequest)
		return
	}
	allowed, err := a.tenantDeviceAllowed(r.Context(), p.UserID, v.DeviceID, v.Purpose)
	if err != nil {
		http.Error(w, "tenant authorization unavailable", 503)
		return
	}
	if !allowed {
		http.Error(w, "device unavailable or access denied", http.StatusNotFound)
		return
	}
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	if !a.loginAvailableForSession(p.token) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	e := a.db.QueryRowContext(r.Context(), `SELECT g.gateway_id,d.current_ip::text,COALESCE(NULLIF($2,0),CASE WHEN $3='ssh' THEN COALESCE((SELECT port FROM ssh_connection_settings WHERE device_id=d.id),d.ssh_port) ELSE d.web_port END) FROM devices d JOIN gateways g ON g.id=d.gateway_id JOIN canteens c ON c.id=g.canteen_id WHERE d.id=$1::uuid AND g.status='online' AND (($3='web' AND d.web_enabled AND d.web_port IS NOT NULL) OR ($3='ssh' AND d.ssh_enabled AND d.ssh_port IS NOT NULL))`, v.DeviceID, v.Port, v.Type).Scan(&gid, &host, &port)
	if e != nil {
		if errors.Is(e, sql.ErrNoRows) {
			http.Error(w, "device not found or gateway offline", 404)
		} else {
			managementQueryError(w, e)
		}
		return
	}
	if v.Protocol == "" {
		v.Protocol = "http"
		if v.Type == "web" {
			var detected string
			_ = a.db.QueryRowContext(r.Context(), `SELECT COALESCE(web_protocol,'') FROM devices WHERE id=$1::uuid`, v.DeviceID).Scan(&detected)
			if detected == "https" || (detected == "" && (port == 443 || port == 8443)) {
				v.Protocol = "https"
			}
		}
	}
	if v.TLSFingerprint != "" && v.Protocol != "https" {
		http.Error(w, "certificate fingerprint requires https", http.StatusBadRequest)
		return
	}
	// PostgreSQL renders an inet value as "address/prefix"; session dialing
	// needs the host address only.
	if i := strings.IndexByte(host, '/'); i >= 0 {
		host = host[:i]
	}
	sshIdentityID := ""
	if v.Type == "ssh" {
		e := a.db.QueryRowContext(r.Context(), `SELECT COALESCE(s.identity_id::text,'') FROM ssh_connection_settings s WHERE s.device_id=$1::uuid`, v.DeviceID).Scan(&sshIdentityID)
		if e != nil {
			http.Error(w, "SSH settings are not configured; open SSH settings first", http.StatusConflict)
			return
		}
	}
	var id string
	var expiry time.Time
	e = a.db.QueryRowContext(r.Context(), `WITH created AS (
		INSERT INTO remote_sessions(user_id,gateway_id,device_id,session_type,target_host,target_port,status,expires_at,protocol,tls_fingerprint,ssh_identity_id,access_action,login_token_hash)
		SELECT NULLIF($5,'')::uuid,g.id,$6::uuid,$1,$2::inet,$3,'created',now()+$12::int*interval '1 minute',$7,$8,NULLIF($9,'')::uuid,$10,$11 FROM gateways g WHERE g.gateway_id=$4 AND g.canteen_id IS NOT NULL RETURNING *
	), logged AS (
		INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,session_id,session_type,target_host,target_port,result,action,outcome,started_at,ended_at)
		SELECT s.user_id,c.school_id,g.canteen_id,g.id,s.id,s.session_type,s.target_host,s.target_port,'session_created','session_create','success',now(),now()
		FROM created s JOIN gateways g ON g.id=s.gateway_id JOIN canteens c ON c.id=g.canteen_id RETURNING id
	) SELECT id::text,expires_at FROM created`, v.Type, host, port, gid, p.UserID, v.DeviceID, v.Protocol, v.TLSFingerprint, sshIdentityID, v.Purpose, p.token, a.remoteSessionIdleMinutes()).Scan(&id, &expiry)
	if e != nil {
		managementQueryError(w, e)
		return
	}
	result := map[string]any{"id": id, "gatewayId": gid, "userId": p.UserID, "targetHost": host, "targetPort": port, "type": v.Type, "protocol": v.Protocol, "status": "created", "expiresAt": expiry}
	jsonOut(w, result)
}

// Gateway SSH uses only the authorized port 22 route for this gateway.
func (a *app) gatewaySelfSSH(w http.ResponseWriter, r *http.Request, gatewayID string) {
	if !a.auth(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	p := principal(r)
	var request struct {
		Purpose string `json:"purpose"`
	}
	if !decodeManagementJSON(w, r, &request) {
		return
	}
	request.Purpose = sessionPurpose("ssh", request.Purpose)
	if request.Purpose != "ssh_terminal" && request.Purpose != "sftp_list" {
		http.Error(w, "invalid session purpose", http.StatusBadRequest)
		return
	}
	if !a.requireGatewayAction(w, r, gatewayID, "gateway.ssh", "gateway unavailable or access denied") {
		return
	}
	allowed, tenantErr := a.tenantGatewayAllowed(r.Context(), p.UserID, gatewayID, request.Purpose)
	if tenantErr != nil || !allowed {
		http.Error(w, "gateway unavailable or SSH terminal access denied", http.StatusNotFound)
		return
	}
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	if !a.loginAvailableForSession(p.token) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var sshIdentityID string
	if err := a.db.QueryRowContext(r.Context(), `SELECT COALESCE(s.identity_id::text,'') FROM ssh_connection_settings s JOIN gateways g ON g.id=s.gateway_id WHERE g.gateway_id=$1`, gatewayID).Scan(&sshIdentityID); err != nil {
		http.Error(w, "gateway SSH settings are not configured; open gateway SSH settings first", http.StatusConflict)
		return
	}
	var id string
	var expiry time.Time
	// protocol records the web transport scheme, so SSH rows use the schema's
	// neutral HTTP value while session_type remains the transport discriminator.
	err := a.db.QueryRowContext(r.Context(), `WITH created AS (
		INSERT INTO remote_sessions(user_id,gateway_id,session_type,target_host,target_port,status,expires_at,protocol,ssh_identity_id,access_action,login_token_hash)
		SELECT NULLIF($2,'')::uuid,g.id,'ssh','127.0.0.1'::inet,22,'created',now()+$6::int*interval '1 minute','http',NULLIF($3,'')::uuid,$4,$5
		FROM gateways g WHERE g.gateway_id=$1 AND g.status='online' AND g.canteen_id IS NOT NULL
		RETURNING *
	), logged AS (
		INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,session_id,session_type,target_host,target_port,result,action,outcome,started_at,ended_at)
		SELECT s.user_id,c.school_id,g.canteen_id,g.id,s.id,s.session_type,s.target_host,s.target_port,'session_created','gateway_self_ssh_create','success',now(),now()
		FROM created s JOIN gateways g ON g.id=s.gateway_id JOIN canteens c ON c.id=g.canteen_id RETURNING id
	) SELECT id::text,expires_at FROM created`, gatewayID, p.UserID, sshIdentityID, request.Purpose, p.token, a.remoteSessionIdleMinutes()).Scan(&id, &expiry)
	if err != nil {
		http.Error(w, "gateway unavailable or gateway SSH permission denied", http.StatusNotFound)
		return
	}
	jsonOut(w, map[string]any{"id": id, "gatewayId": gatewayID, "type": "ssh", "targetType": "gateway_self", "targetHost": "127.0.0.1", "targetPort": 22, "status": "created", "expiresAt": expiry})
}

// temporarySession is intentionally scoped by its URL Gateway. It never takes
// a Gateway ID from the body and cannot address loopback/local host targets.
func (a *app) temporarySession(w http.ResponseWriter, r *http.Request, gatewayID string) {
	if !a.auth(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	var req temporarySessionRequest
	if !decodeManagementJSON(w, r, &req) {
		return
	}
	ip := net.ParseIP(strings.TrimSpace(req.Host))
	if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || req.Port < 1 || req.Port > 65535 {
		http.Error(w, "target must be a non-loopback unicast IP address and valid port", http.StatusBadRequest)
		return
	}
	if req.Type != "web" && req.Type != "ssh" {
		http.Error(w, "type must be web or ssh", http.StatusBadRequest)
		return
	}
	if req.Protocol == "" {
		if req.Type == "web" && (req.Port == 443 || req.Port == 8443) {
			req.Protocol = "https"
		} else {
			req.Protocol = "http"
		}
	}
	if (req.Type != "web" && req.Protocol != "http") || (req.Type == "web" && req.Protocol != "http" && req.Protocol != "https") {
		http.Error(w, "protocol must be http or https for web access", http.StatusBadRequest)
		return
	}
	req.TLSFingerprint = strings.ToLower(strings.ReplaceAll(req.TLSFingerprint, ":", ""))
	if req.TLSFingerprint != "" && (req.Protocol != "https" || len(req.TLSFingerprint) != 64) {
		http.Error(w, "certificate fingerprint requires HTTPS and 64 hex digits", http.StatusBadRequest)
		return
	}
	if req.TLSFingerprint != "" {
		if _, err := hex.DecodeString(req.TLSFingerprint); err != nil {
			http.Error(w, "invalid certificate fingerprint", http.StatusBadRequest)
			return
		}
	}
	p := principal(r)
	req.Purpose = sessionPurpose(req.Type, req.Purpose)
	if !validSessionPurpose(req.Type, req.Purpose) {
		http.Error(w, "invalid session purpose", http.StatusBadRequest)
		return
	}
	if !a.requireGatewayAction(w, r, gatewayID, req.Purpose, "gateway unavailable or access denied") {
		return
	}
	sshIdentityID := ""
	if req.Type == "ssh" {
		sshIdentityID = strings.TrimSpace(req.IdentityID)
		if sshIdentityID != "" && (req.Username != "" || req.Password != "" || req.PrivateKey != "") {
			http.Error(w, "choose identity or direct credentials, not both", 400)
			return
		}
		var found bool
		if sshIdentityID != "" && (a.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM ssh_identities i JOIN gateways g ON g.gateway_id=$2 JOIN canteens c ON c.id=g.canteen_id WHERE i.id=$1::uuid AND i.school_id=c.school_id AND i.trash_batch IS NULL)`, sshIdentityID, gatewayID).Scan(&found) != nil || !found) {
			http.Error(w, "select a saved SSH identity", http.StatusBadRequest)
			return
		}
	}
	var directType string
	var directSealed []byte
	if req.Type == "ssh" && sshIdentityID == "" {
		kind, secret, valid, _ := requestedSSHCredentialForType(req.Username, req.AuthType, req.Password, req.PrivateKey)
		if !valid || a.sshCipher == nil {
			http.Error(w, "provide username and a valid password or private key", 400)
			return
		}
		var sealErr error
		directSealed, sealErr = a.sshCipher.seal(secret)
		if sealErr != nil {
			http.Error(w, "credential encryption unavailable", 500)
			return
		}
		directType = kind
	}
	req.Password, req.PrivateKey = "", ""
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	if !a.loginAvailableForSession(p.token) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var id string
	var expiry time.Time
	err := a.db.QueryRowContext(r.Context(), `WITH created AS (
		INSERT INTO remote_sessions(user_id,gateway_id,session_type,target_host,target_port,status,expires_at,protocol,tls_fingerprint,ssh_identity_id,access_action,login_token_hash)
		SELECT NULLIF($2,'')::uuid,g.id,$4,$3::inet,$5,'created',now()+$14::int*interval '1 minute',$6,$7,NULLIF($8,'')::uuid,$12,$13
		FROM gateways g WHERE g.gateway_id=$1 AND g.status='online' AND g.canteen_id IS NOT NULL
		AND EXISTS(SELECT 1 FROM gateway_allowed_networks n WHERE n.gateway_id=g.id AND $3::inet <<= n.cidr)
		AND (NULLIF($8,'')::uuid IS NULL OR EXISTS(SELECT 1 FROM ssh_identities i JOIN canteens c ON c.id=g.canteen_id WHERE i.id=NULLIF($8,'')::uuid AND i.school_id=c.school_id AND i.trash_batch IS NULL))
		RETURNING *
	), logged AS (
		INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,session_id,session_type,target_host,target_port,result,action,outcome,started_at,ended_at)
		SELECT s.user_id,c.school_id,g.canteen_id,g.id,s.id,s.session_type,s.target_host,s.target_port,'session_created','temporary_session_create','success',now(),now()
		FROM created s JOIN gateways g ON g.id=s.gateway_id JOIN canteens c ON c.id=g.canteen_id RETURNING id
	), credentials AS (
		INSERT INTO temporary_ssh_credentials(session_id,username,auth_type,secret_ciphertext)
		SELECT id,$9,$10,$11 FROM created WHERE $10<>'' RETURNING session_id
	) SELECT id::text,expires_at FROM created`, gatewayID, p.UserID, ip.String(), req.Type, req.Port, req.Protocol, req.TLSFingerprint, sshIdentityID, strings.TrimSpace(req.Username), directType, directSealed, req.Purpose, p.token, a.remoteSessionIdleMinutes()).Scan(&id, &expiry)
	if err != nil {
		http.Error(w, "gateway unavailable, target outside allowed networks, or access denied", http.StatusNotFound)
		return
	}
	result := map[string]any{"id": id, "gatewayId": gatewayID, "type": req.Type, "targetHost": ip.String(), "targetPort": req.Port, "protocol": req.Protocol, "status": "created", "expiresAt": expiry}

	jsonOut(w, result)
}

func (a *app) diagnoseGateway(w http.ResponseWriter, r *http.Request, gatewayID string) {
	if !a.auth(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	var req diagnosticRequest
	if !decodeManagementJSON(w, r, &req) {
		return
	}
	ip := net.ParseIP(strings.TrimSpace(req.Host))
	diagnosticType := strings.ToLower(strings.TrimSpace(req.Type))
	if diagnosticType == "" {
		diagnosticType = "tcp"
	}
	if diagnosticType != "tcp" && diagnosticType != "icmp" {
		http.Error(w, "diagnostic type must be tcp or icmp", http.StatusBadRequest)
		return
	}
	if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || (diagnosticType == "tcp" && (req.Port < 1 || req.Port > 65535)) || (diagnosticType == "icmp" && ip.To4() == nil) {
		http.Error(w, "target must be a non-loopback unicast IPv4 address; TCP also requires a valid port", http.StatusBadRequest)
		return
	}
	p := principal(r)
	if !a.requireGatewayAction(w, r, gatewayID, "gateway.diagnose", "gateway unavailable, target outside allowed networks, or access denied") {
		return
	}
	var permitted bool
	err := a.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM gateways g WHERE g.gateway_id=$1 AND g.status='online' AND g.canteen_id IS NOT NULL AND EXISTS(SELECT 1 FROM gateway_allowed_networks n WHERE n.gateway_id=g.id AND $2::inet <<= n.cidr))`, gatewayID, ip.String()).Scan(&permitted)
	if err != nil || !permitted {
		http.Error(w, "gateway unavailable, target outside allowed networks, or access denied", http.StatusNotFound)
		return
	}
	taskID, err := newRequestID()
	if err != nil {
		http.Error(w, "diagnostic id generation failed", 500)
		return
	}
	response := make(chan diagnosticResult, 1)
	a.mu.Lock()
	if a.diagnostics == nil {
		a.diagnostics = map[string]diagnosticWaiter{}
	}
	a.diagnostics[taskID] = diagnosticWaiter{gatewayID: gatewayID, result: response}
	conn := a.conns[gatewayID]
	a.mu.Unlock()
	defer func() { a.mu.Lock(); delete(a.diagnostics, taskID); a.mu.Unlock() }()
	message := agentMessage{Type: "DIAG", TaskID: taskID, Host: ip.String(), DiagnosticType: diagnosticType}
	if diagnosticType == "tcp" {
		message.Port = req.Port
	}
	if conn == nil || writeJSONAgent(conn, message) != nil {
		http.Error(w, "gateway connection unavailable", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	var result diagnosticResult
	select {
	case result = <-response:
	case <-ctx.Done():
		http.Error(w, "diagnostic timed out", http.StatusGatewayTimeout)
		return
	}
	auditPort := 0
	if diagnosticType == "tcp" {
		auditPort = req.Port
	}
	_, _ = a.db.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,session_type,target_host,target_port,result,action,outcome,started_at,ended_at) SELECT NULLIF($1,'')::uuid,c.school_id,g.canteen_id,g.id,'diagnostic',$3::inet,$4,$5,'network_diagnostic',CASE WHEN $6 THEN 'success' ELSE 'failed' END,now(),now() FROM gateways g JOIN canteens c ON c.id=g.canteen_id WHERE g.gateway_id=$2`, p.UserID, gatewayID, ip.String(), auditPort, result.Error, result.Open)
	jsonOut(w, map[string]any{"gatewayId": gatewayID, "host": result.Host, "type": diagnosticType, "port": result.Port, "open": result.Open, "durationMs": result.DurationMS, "error": result.Error})
}
func (a *app) closeSession(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/attach") || strings.HasSuffix(r.URL.Path, "/activity") {
		path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/sessions/"), "/")
		id, operation, _ := strings.Cut(path, "/")
		if operation == "attach" {
			a.attachSFTP(w, r, id)
		} else if operation == "activity" {
			a.sftpActivity(w, r, id)
		} else {
			http.NotFound(w, r)
		}
		return
	}
	if strings.HasSuffix(r.URL.Path, "/web-launch") {
		a.webLaunch(w, r)
		return
	}
	// The former API-based Web proxy has no compatibility path. Device pages
	// are reachable only through the isolated /__remote_ops/web/<session>/
	// origin created by web-launch.
	if strings.HasSuffix(r.URL.Path, "/web") {
		http.NotFound(w, r)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/terminal") {
		id := strings.TrimSuffix(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/sessions/"), "/"), "/terminal")
		a.sshTerminal(w, r, id)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/detach") {
		id := strings.TrimSuffix(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/sessions/"), "/"), "/detach")
		a.detachSession(w, r, id)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/sftp/list") {
		id := strings.TrimSuffix(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/sessions/"), "/"), "/sftp/list")
		a.sftpList(w, r, id)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/sftp/upload") {
		id := strings.TrimSuffix(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/sessions/"), "/"), "/sftp/upload")
		a.sftpUpload(w, r, id)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/sftp/download") {
		id := strings.TrimSuffix(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/sessions/"), "/"), "/sftp/download")
		a.sftpDownload(w, r, id)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/sftp/download-zip") {
		id := strings.TrimSuffix(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/sessions/"), "/"), "/sftp/download-zip")
		a.sftpDownloadZip(w, r, id)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/sftp/mkdir") {
		id := strings.TrimSuffix(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/sessions/"), "/"), "/sftp/mkdir")
		a.sftpMkdir(w, r, id)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/sftp/remove") {
		id := strings.TrimSuffix(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/sessions/"), "/"), "/sftp/remove")
		a.sftpRemove(w, r, id)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/sftp/rename") {
		id := strings.TrimSuffix(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/sessions/"), "/"), "/sftp/rename")
		a.sftpRename(w, r, id)
		return
	}
	if !a.auth(w, r) {
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", 503)
		return
	}
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/sessions/"), "/")
	if id == "" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", 405)
		return
	}
	closed, e := a.endSession(r.Context(), id, principal(r))
	if e != nil {
		managementQueryError(w, e)
		return
	}
	if !closed {
		http.NotFound(w, r)
		return
	}
	jsonOut(w, map[string]any{"id": id, "status": "closed"})
}
