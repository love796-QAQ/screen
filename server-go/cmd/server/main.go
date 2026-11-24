package main

// Centre server foundation for the canteen remote-operations platform.

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gorilla/websocket"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

type Gateway struct {
	CanScan          bool       `json:"canScan"`
	GatewayID        string     `json:"gatewayId"`
	PublicKey        string     `json:"publicKey"`
	Hostname         string     `json:"hostname"`
	AgentVersion     string     `json:"agentVersion"`
	KernelVersion    string     `json:"kernelVersion,omitempty"`
	LANIP            string     `json:"lanIp"`
	ReportedLANCIDR  string     `json:"reportedLanCidr,omitempty"`
	Status           string     `json:"status"`
	Name             string     `json:"name,omitempty"`
	CanteenID        *string    `json:"canteenId,omitempty"`
	LastHeartbeat    *time.Time `json:"lastHeartbeat,omitempty"`
	LastSeen         *time.Time `json:"lastSeen,omitempty"`
	Connected        bool       `json:"connected"`
	UptimeSeconds    int64      `json:"uptimeSeconds,omitempty"`
	CPUPercent       float64    `json:"cpuPercent,omitempty"`
	MemoryTotalBytes int64      `json:"memoryTotalBytes,omitempty"`
	MemoryUsedBytes  int64      `json:"memoryUsedBytes,omitempty"`
	AllowedNetworks  []string   `json:"allowedNetworks"`
}
type registerMessage struct {
	Type             string  `json:"type"`
	GatewayID        string  `json:"gatewayId"`
	PublicKey        string  `json:"publicKey"`
	Hostname         string  `json:"hostname"`
	AgentVersion     string  `json:"agentVersion"`
	KernelVersion    string  `json:"kernelVersion"`
	LANIP            string  `json:"lanIp"`
	ReportedLANCIDR  string  `json:"reportedLanCidr,omitempty"`
	UptimeSeconds    int64   `json:"uptimeSeconds,omitempty"`
	CPUPercent       float64 `json:"cpuPercent,omitempty"`
	MemoryTotalBytes int64   `json:"memoryTotalBytes,omitempty"`
	MemoryUsedBytes  int64   `json:"memoryUsedBytes,omitempty"`
}

func gatewayConnected(last *time.Time, now time.Time) bool {
	return last != nil && now.Sub(*last) <= 60*time.Second
}

type gatewayAuthMessage struct {
	Type      string `json:"type"`
	GatewayID string `json:"gatewayId,omitempty"`
	Nonce     string `json:"nonce,omitempty"`
	Signature string `json:"signature,omitempty"`
	Error     string `json:"error,omitempty"`
}
type heartbeatMessage struct {
	Type             string    `json:"type"`
	GatewayID        string    `json:"gatewayId"`
	Timestamp        time.Time `json:"timestamp"`
	UptimeSeconds    int64     `json:"uptimeSeconds,omitempty"`
	CPUPercent       float64   `json:"cpuPercent,omitempty"`
	MemoryTotalBytes int64     `json:"memoryTotalBytes,omitempty"`
	MemoryUsedBytes  int64     `json:"memoryUsedBytes,omitempty"`
	ReportedLANCIDR  string    `json:"reportedLanCidr,omitempty"`
}
type scanResultMessageResult struct {
	IP               string `json:"ip"`
	MAC              string `json:"mac"`
	Port             int    `json:"port"`
	Open             bool   `json:"open"`
	Reachable        bool   `json:"reachable"`
	Protocol         string `json:"protocol"`
	Status           string `json:"status"`
	HTTPTitle        string `json:"httpTitle"`
	HTTPServer       string `json:"httpServer"`
	RedirectLocation string `json:"redirectLocation"`
	SSHBanner        string `json:"sshBanner"`
	HTTPSCertSubject string `json:"httpsCertSubject"`
}

type scanResultMessage struct {
	Type    string                    `json:"type"`
	TaskID  string                    `json:"taskId"`
	Results []scanResultMessageResult `json:"results"`
}
type bindRequest struct {
	CanteenID       string   `json:"canteenId"`
	Name            string   `json:"name"`
	AllowedNetworks []string `json:"allowedNetworks"`
}

// gatewaySettingsRequest only permits a bound gateway to move within its
// current organization.  Cross-organization movement remains a bind
// lifecycle operation with its separate archival safeguards.
type gatewaySettingsRequest struct {
	CanteenID       string   `json:"canteenId"`
	Name            string   `json:"name"`
	AllowedNetworks []string `json:"allowedNetworks"`
}

const gatewayNameMaxLength = 160

type gatewayNameRequest struct {
	Name string `json:"name"`
}

type schoolRequest struct {
	Name string `json:"name"`
}
type canteenRequest struct {
	SchoolID string `json:"schoolId"`
	Name     string `json:"name"`
}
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
type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}
type loginSession struct {
	token       string
	Version     int
	UserID      string
	Username    string
	Role        string
	ClientClass string
	ExpiresAt   time.Time
}

// Operator sessions are indexed by a one-way digest of the browser cookie,
// never by the bearer cookie itself. Keeping the record in Redis means a
// normal Server container rebuild does not invalidate a still-valid Web
// session. The database auth_version check remains the revocation authority.
const operatorSessionPrefix = "remote-ops:operator-session:"
const operatorClientPrefix = "remote-ops:operator-client:"
const operatorSessionIdle = 30 * time.Minute

type storedLoginSession struct {
	Version     int       `json:"version"`
	UserID      string    `json:"userId"`
	Username    string    `json:"username"`
	Role        string    `json:"role"`
	ClientClass string    `json:"clientClass,omitempty"`
	ExpiresAt   time.Time `json:"expiresAt"`
}

func operatorSessionKey(tokenID string) string { return operatorSessionPrefix + tokenID }
func operatorClientKey(userID, clientClass string) string {
	return operatorClientPrefix + userID + ":" + clientClass
}

// clientClass is intentionally derived by the server only. It limits concurrent
// browser slots; it is not an authentication or authorization signal.
func clientClass(userAgent string) string {
	ua := strings.ToLower(userAgent)
	if strings.Contains(ua, "iphone") || strings.Contains(ua, "ipod") || (strings.Contains(ua, "android") && strings.Contains(ua, "mobile")) || strings.Contains(ua, "blackberry") || strings.Contains(ua, "iemobile") || strings.Contains(ua, "opera mini") {
		return "mobile"
	}
	return "desktop"
}

var rotateOperatorLogin = redis.NewScript(`
local old = redis.call('GET', KEYS[2])
redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
redis.call('SET', KEYS[2], ARGV[3], 'PX', ARGV[2])
if old and old ~= ARGV[3] then redis.call('DEL', ARGV[4] .. old) end
return old
`)

var forgetOperatorLogin = redis.NewScript(`
redis.call('DEL', KEYS[1])
if KEYS[2] ~= '' and redis.call('GET', KEYS[2]) == ARGV[1] then redis.call('DEL', KEYS[2]) end
return 1
`)

// touchOperatorLogin renews only the currently indexed token.  The checks and
// both TTL updates run in one Redis script so an evicted/replaced token cannot
// be revived by a late browser activity request.
var touchOperatorLogin = redis.NewScript(`
if redis.call('GET', KEYS[2]) ~= ARGV[1] then return 0 end
if redis.call('EXISTS', KEYS[1]) ~= 1 then return 0 end
redis.call('SET', KEYS[1], ARGV[2], 'PX', ARGV[3])
redis.call('SET', KEYS[2], ARGV[1], 'PX', ARGV[3])
return 1
`)

func (a *app) rememberLogin(ctx context.Context, p loginSession) error {
	if p.token == "" || !time.Now().Before(p.ExpiresAt) {
		return errors.New("invalid operator session")
	}
	var previous string
	if a.redis != nil {
		record := storedLoginSession{Version: p.Version, UserID: p.UserID, Username: p.Username, Role: p.Role, ClientClass: p.ClientClass, ExpiresAt: p.ExpiresAt}
		raw, err := json.Marshal(record)
		if err != nil {
			return err
		}
		old, err := rotateOperatorLogin.Run(ctx, a.redis, []string{operatorSessionKey(p.token), operatorClientKey(p.UserID, p.ClientClass)}, raw, time.Until(p.ExpiresAt).Milliseconds(), p.token, operatorSessionPrefix).Result()
		if err != nil && !errors.Is(err, redis.Nil) {
			return err
		}
		if old != nil {
			previous, _ = old.(string)
		}
	}
	a.mu.Lock()
	if a.operatorTokens == nil {
		a.operatorTokens = make(map[string]loginSession)
	}
	if previous != "" && previous != p.token {
		delete(a.operatorTokens, previous)
	}
	for token, current := range a.operatorTokens {
		if token != p.token && current.UserID == p.UserID && current.ClientClass == p.ClientClass {
			delete(a.operatorTokens, token)
		}
	}
	a.operatorTokens[p.token] = p
	a.mu.Unlock()
	return nil
}

func (a *app) forgetLogin(ctx context.Context, tokenID string) {
	var userID, class string
	a.mu.RLock()
	if login, ok := a.operatorTokens[tokenID]; ok {
		userID, class = login.UserID, login.ClientClass
	}
	a.mu.RUnlock()
	a.forgetLoginClass(ctx, tokenID, userID, class)
}

// forgetLoginClass compares the index before deleting it, so a delayed logout
// for an already-rotated cookie cannot evict the replacement session.
func (a *app) forgetLoginClass(ctx context.Context, tokenID, userID, class string) {
	if tokenID == "" {
		return
	}
	a.mu.Lock()
	delete(a.operatorTokens, tokenID)
	a.mu.Unlock()
	if a.redis != nil {
		index := ""
		if userID != "" && class != "" {
			index = operatorClientKey(userID, class)
		}
		_ = forgetOperatorLogin.Run(ctx, a.redis, []string{operatorSessionKey(tokenID), index}, tokenID).Err()
	}
}

func (a *app) touchLogin(ctx context.Context, p loginSession) (loginSession, bool, error) {
	if p.token == "" || p.UserID == "" || p.ClientClass == "" {
		return loginSession{}, false, nil
	}
	p.ExpiresAt = time.Now().Add(operatorSessionIdle)
	record := storedLoginSession{Version: p.Version, UserID: p.UserID, Username: p.Username, Role: p.Role, ClientClass: p.ClientClass, ExpiresAt: p.ExpiresAt}
	raw, err := json.Marshal(record)
	if err != nil {
		return loginSession{}, false, err
	}
	if a.redis != nil {
		ok, err := touchOperatorLogin.Run(ctx, a.redis, []string{operatorSessionKey(p.token), operatorClientKey(p.UserID, p.ClientClass)}, p.token, raw, operatorSessionIdle.Milliseconds()).Int()
		if err != nil {
			return loginSession{}, false, err
		}
		if ok != 1 {
			return loginSession{}, false, nil
		}
	}
	a.mu.Lock()
	current, ok := a.operatorTokens[p.token]
	if ok && current.UserID == p.UserID && current.ClientClass == p.ClientClass {
		current.ExpiresAt = p.ExpiresAt
		a.operatorTokens[p.token] = current
	} else if a.redis == nil {
		a.mu.Unlock()
		return loginSession{}, false, nil
	}
	a.mu.Unlock()
	return p, true, nil
}

func (a *app) loadLogin(ctx context.Context, tokenID string) (loginSession, bool, error) {
	if tokenID == "" {
		return loginSession{}, false, nil
	}
	a.mu.RLock()
	p, ok := a.operatorTokens[tokenID]
	a.mu.RUnlock()
	if ok && time.Now().Before(p.ExpiresAt) {
		if p.ClientClass != "" && a.redis != nil {
			current, err := a.redis.Get(ctx, operatorClientKey(p.UserID, p.ClientClass)).Result()
			if errors.Is(err, redis.Nil) || (err == nil && current != tokenID) {
				a.forgetLoginClass(ctx, tokenID, p.UserID, p.ClientClass)
				return loginSession{}, false, nil
			}
			if err != nil {
				return loginSession{}, false, err
			}
		}
		p.token = tokenID
		return p, true, nil
	}
	if ok {
		a.forgetLogin(ctx, tokenID)
	}
	if a.redis == nil {
		return loginSession{}, false, nil
	}
	raw, err := a.redis.Get(ctx, operatorSessionKey(tokenID)).Bytes()
	if errors.Is(err, redis.Nil) {
		return loginSession{}, false, nil
	}
	if err != nil {
		return loginSession{}, false, err
	}
	var record storedLoginSession
	if err = json.Unmarshal(raw, &record); err != nil || record.UserID == "" || !time.Now().Before(record.ExpiresAt) {
		a.forgetLogin(ctx, tokenID)
		return loginSession{}, false, nil
	}
	p = loginSession{token: tokenID, Version: record.Version, UserID: record.UserID, Username: record.Username, Role: record.Role, ClientClass: record.ClientClass, ExpiresAt: record.ExpiresAt}
	if p.ClientClass != "" {
		current, indexErr := a.redis.Get(ctx, operatorClientKey(p.UserID, p.ClientClass)).Result()
		if errors.Is(indexErr, redis.Nil) || (indexErr == nil && current != tokenID) {
			a.forgetLoginClass(ctx, tokenID, p.UserID, p.ClientClass)
			return loginSession{}, false, nil
		}
		if indexErr != nil {
			return loginSession{}, false, indexErr
		}
	}
	a.mu.Lock()
	if a.operatorTokens == nil {
		a.operatorTokens = make(map[string]loginSession)
	}
	a.operatorTokens[tokenID] = p
	a.mu.Unlock()
	return p, true, nil
}

// login creates a short-lived operator token.  Passwords remain bcrypt hashes
// in PostgreSQL and are never returned to a browser or written to audit logs.
func (a *app) login(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	var in loginRequest
	if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in) != nil || strings.TrimSpace(in.Username) == "" || in.Password == "" {
		http.Error(w, "username and password are required", http.StatusBadRequest)
		return
	}
	var userID, hash, role string
	var version int
	if err := a.db.QueryRowContext(r.Context(), `SELECT id::text,password_hash,role,auth_version FROM users WHERE username=$1 AND NOT disabled AND deleted_at IS NULL`, strings.TrimSpace(in.Username)).Scan(&userID, &hash, &role, &version); err != nil || bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Password)) != nil {
		http.Error(w, "invalid username or password", http.StatusUnauthorized)
		return
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		http.Error(w, "token generation failed", 500)
		return
	}
	token := base64.RawURLEncoding.EncodeToString(b)
	expiry := time.Now().Add(operatorSessionIdle)
	if err := a.rememberLogin(r.Context(), loginSession{token: credentialHash(token), UserID: userID, Username: strings.TrimSpace(in.Username), Role: role, ClientClass: clientClass(r.UserAgent()), ExpiresAt: expiry, Version: version}); err != nil {
		http.Error(w, "login session unavailable", http.StatusServiceUnavailable)
		return
	}
	a.setOperatorCookie(w, r, token, expiry)
	jsonOut(w, map[string]any{"expiresAt": expiry, "userId": userID, "username": strings.TrimSpace(in.Username), "role": role})
}

func (a *app) setOperatorCookie(w http.ResponseWriter, r *http.Request, token string, expiry time.Time) {
	http.SetCookie(w, &http.Cookie{Name: "remote_ops_session", Value: token, Path: "/api/v1", HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode, Expires: expiry})
}

func (a *app) bootstrapAdmin(ctx context.Context) {
	username, password := strings.TrimSpace(os.Getenv("INITIAL_ADMIN_USERNAME")), os.Getenv("INITIAL_ADMIN_PASSWORD")
	if a.db == nil || username == "" || password == "" {
		return
	}
	if !validUsername(username) || !validNewPassword(password) {
		log.Printf("initial admin account rejected by password policy")
		return
	}
	var exists bool
	if a.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE username=$1)`, username).Scan(&exists) != nil || exists {
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		log.Printf("initial admin hash: %v", err)
		return
	}
	// Migration 021 promoted pre-existing administrators. A freshly bootstrapped
	// administrator is created after migrations, so it must receive the same
	// platform-management capability explicitly.
	if _, err = a.db.ExecContext(ctx, `INSERT INTO users(username,password_hash,role,platform_admin) VALUES($1,$2,'admin',true)`, username, string(hash)); err != nil {
		log.Printf("initial admin create: %v", err)
	} else {
		log.Printf("initial admin account created: %s", username)
	}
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
		rows, e := a.db.QueryContext(r.Context(), `SELECT s.id::text,g.gateway_id,s.session_type,host(s.target_host),s.target_port,s.status,s.created_at,s.expires_at,COALESCE(s.user_id::text,''),COALESCE(u.username,'unknown'),s.ended_at,COALESCE(s.access_action,'') FROM remote_sessions s JOIN gateways g ON g.id=s.gateway_id LEFT JOIN users u ON u.id=s.user_id WHERE s.user_id::text=$1 ORDER BY s.created_at DESC LIMIT 100`, p.UserID)
		if e != nil {
			http.Error(w, e.Error(), 500)
			return
		}
		defer rows.Close()
		out := []map[string]any{}
		for rows.Next() {
			var id, g, t, h, st, userID, username, action string
			var p int
			var cr, ex time.Time
			var ended *time.Time
			if rows.Scan(&id, &g, &t, &h, &p, &st, &cr, &ex, &userID, &username, &ended, &action) == nil {
				allowed, _ := a.tenantSessionBusinessAllowed(r.Context(), principal(r).UserID, id, action)
				if !allowed {
					continue
				}
				out = append(out, map[string]any{"id": id, "gatewayId": g, "type": t, "targetHost": h, "targetPort": p, "status": st, "createdAt": cr, "expiresAt": ex, "userId": userID, "username": username, "endedAt": ended})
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
	e := a.db.QueryRowContext(r.Context(), `SELECT g.gateway_id,d.current_ip::text,COALESCE(NULLIF($2,0),CASE WHEN $3='ssh' THEN COALESCE((SELECT port FROM ssh_connection_settings WHERE device_id=d.id),d.ssh_port) ELSE d.web_port END) FROM devices d JOIN gateways g ON g.id=d.gateway_id JOIN canteens c ON c.id=g.canteen_id WHERE d.id=$1::uuid AND g.status='online' AND (($3='web' AND d.web_enabled AND d.web_port IS NOT NULL) OR ($3='ssh' AND d.ssh_enabled AND d.ssh_port IS NOT NULL))`, v.DeviceID, v.Port, v.Type).Scan(&gid, &host, &port)
	if e != nil {
		if errors.Is(e, sql.ErrNoRows) {
			http.Error(w, "device not found or gateway offline", 404)
		} else {
			http.Error(w, e.Error(), 400)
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
	// PostgreSQL renders an inet value as "address/prefix"; tunnel dialing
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
		INSERT INTO remote_sessions(user_id,gateway_id,device_id,session_type,target_host,target_port,status,expires_at,protocol,tls_fingerprint,ssh_identity_id,access_action)
		SELECT NULLIF($5,'')::uuid,g.id,$6::uuid,$1,$2::inet,$3,'created',now()+interval '30 minutes',$7,$8,NULLIF($9,'')::uuid,$10 FROM gateways g WHERE g.gateway_id=$4 AND g.canteen_id IS NOT NULL RETURNING *
	), logged AS (
		INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,session_id,session_type,target_host,target_port,result,action,outcome,started_at,ended_at)
		SELECT s.user_id,c.school_id,g.canteen_id,g.id,s.id,s.session_type,s.target_host,s.target_port,'session_created','session_create','success',now(),now()
		FROM created s JOIN gateways g ON g.id=s.gateway_id JOIN canteens c ON c.id=g.canteen_id RETURNING id
	) SELECT id::text,expires_at FROM created`, v.Type, host, port, gid, p.UserID, v.DeviceID, v.Protocol, v.TLSFingerprint, sshIdentityID, v.Purpose).Scan(&id, &expiry)
	if e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	result := map[string]any{"id": id, "gatewayId": gid, "userId": p.UserID, "targetHost": host, "targetPort": port, "type": v.Type, "protocol": v.Protocol, "status": "created", "expiresAt": expiry}
	jsonOut(w, result)
}

// gatewaySelfSSH creates the fixed agent-local SSH target. It is never an
// arbitrary loopback tunnel: the Agent accepts only 127.0.0.1:22 when the
// Server explicitly marks this server-created request as gateway_self.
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
	allowed, tenantErr := a.tenantGatewayAllowed(r.Context(), p.UserID, gatewayID, "gateway.ssh")
	if tenantErr != nil {
		http.Error(w, "tenant authorization unavailable", 503)
		return
	}
	if !allowed {
		http.Error(w, "gateway unavailable or access denied", http.StatusNotFound)
		return
	}
	allowed, tenantErr = a.tenantGatewayAllowed(r.Context(), p.UserID, gatewayID, request.Purpose)
	if tenantErr != nil || !allowed {
		http.Error(w, "gateway unavailable or SSH terminal access denied", http.StatusNotFound)
		return
	}
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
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
		INSERT INTO remote_sessions(user_id,gateway_id,session_type,target_host,target_port,status,expires_at,protocol,ssh_identity_id,access_action)
		SELECT NULLIF($2,'')::uuid,g.id,'ssh','127.0.0.1'::inet,22,'created',now()+interval '30 minutes','http',NULLIF($3,'')::uuid,$4
		FROM gateways g WHERE g.gateway_id=$1 AND g.status='online' AND g.canteen_id IS NOT NULL
		RETURNING *
	), logged AS (
		INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,session_id,session_type,target_host,target_port,result,action,outcome,started_at,ended_at)
		SELECT s.user_id,c.school_id,g.canteen_id,g.id,s.id,s.session_type,s.target_host,s.target_port,'session_created','gateway_self_ssh_create','success',now(),now()
		FROM created s JOIN gateways g ON g.id=s.gateway_id JOIN canteens c ON c.id=g.canteen_id RETURNING id
	) SELECT id::text,expires_at FROM created`, gatewayID, p.UserID, sshIdentityID, request.Purpose).Scan(&id, &expiry)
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
	allowed, tenantErr := a.tenantGatewayAllowed(r.Context(), p.UserID, gatewayID, req.Purpose)
	if tenantErr != nil {
		http.Error(w, "tenant authorization unavailable", 503)
		return
	}
	if !allowed {
		http.Error(w, "gateway unavailable or access denied", http.StatusNotFound)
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
		kind, secret, valid := chooseSSHCredential(req.Username, req.Password, req.PrivateKey)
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
	var id string
	var expiry time.Time
	err := a.db.QueryRowContext(r.Context(), `WITH created AS (
		INSERT INTO remote_sessions(user_id,gateway_id,session_type,target_host,target_port,status,expires_at,protocol,tls_fingerprint,ssh_identity_id,access_action)
		SELECT NULLIF($2,'')::uuid,g.id,$4,$3::inet,$5,'created',now()+interval '30 minutes',$6,$7,NULLIF($8,'')::uuid,$12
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
	) SELECT id::text,expires_at FROM created`, gatewayID, p.UserID, ip.String(), req.Type, req.Port, req.Protocol, req.TLSFingerprint, sshIdentityID, strings.TrimSpace(req.Username), directType, directSealed, req.Purpose).Scan(&id, &expiry)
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
	allowed, tenantErr := a.tenantGatewayAllowed(r.Context(), p.UserID, gatewayID, "gateway.diagnose")
	if tenantErr != nil {
		http.Error(w, "tenant authorization unavailable", 503)
		return
	}
	if !allowed {
		http.Error(w, "gateway unavailable, target outside allowed networks, or access denied", http.StatusNotFound)
		return
	}
	var permitted bool
	err := a.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM gateways g WHERE g.gateway_id=$1 AND g.status='online' AND g.canteen_id IS NOT NULL AND EXISTS(SELECT 1 FROM gateway_allowed_networks n WHERE n.gateway_id=g.id AND $2::inet <<= n.cidr))`, gatewayID, ip.String()).Scan(&permitted)
	if err != nil || !permitted {
		http.Error(w, "gateway unavailable, target outside allowed networks, or access denied", http.StatusNotFound)
		return
	}
	taskID, err := newAgentStreamID()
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
	message := tunnelMessage{Type: "DIAG", TaskID: taskID, Host: ip.String(), DiagnosticType: diagnosticType}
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
		http.Error(w, e.Error(), 400)
		return
	}
	if !closed {
		http.NotFound(w, r)
		return
	}
	jsonOut(w, map[string]any{"id": id, "status": "closed"})
}

// expireScans prevents a lost Agent connection or dropped SCAN_RESULT from
// leaving the management UI with an apparently running task forever.
func (a *app) expireScans(ctx context.Context) {
	if a.db == nil {
		return
	}
	_, _ = a.db.ExecContext(ctx, `UPDATE network_scan_tasks SET status='failed',finished_at=now() WHERE status='running' AND started_at < now()-interval '2 minutes'`)
}
func (a *app) expireGateways(ctx context.Context) {
	if a.db == nil {
		return
	}
	_, _ = a.db.ExecContext(ctx, `UPDATE gateways SET status='offline' WHERE status='online' AND last_heartbeat < now()-interval '60 seconds'`)
}
func (a *app) audits(w http.ResponseWriter, r *http.Request) {
	if !a.auth(w, r) {
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", 503)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	p := principal(r)
	organizationID := r.URL.Query().Get("organizationId")
	rows, e := a.db.QueryContext(r.Context(), `SELECT a.id,COALESCE(a.session_type,''),COALESCE(host(a.target_host),''),COALESCE(a.target_port,0),COALESCE(a.result,''),a.created_at,
		COALESCE(a.user_id::text,''),COALESCE(u.username,'unknown'),COALESCE(a.school_id::text,''),COALESCE(sc.name,''),COALESCE(a.canteen_id::text,''),COALESCE(c.name,''),COALESCE(g.gateway_id,''),COALESCE(a.session_id::text,''),COALESCE(a.action,''),COALESCE(a.outcome,''),a.started_at,a.ended_at
		FROM audit_logs a LEFT JOIN users u ON u.id=a.user_id LEFT JOIN schools sc ON sc.id=a.school_id LEFT JOIN canteens c ON c.id=a.canteen_id LEFT JOIN gateways g ON g.id=a.gateway_id
		WHERE ($1='' OR a.session_id::text=$1) AND ($2='' OR a.school_id::text=$2) ORDER BY a.created_at DESC,a.id DESC LIMIT 200`, r.URL.Query().Get("sessionId"), organizationID)
	if e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id int64
		var typ, host, res string
		var userID, username, schoolID, schoolName, canteenID, canteenName, gatewayID, sessionID, action, outcome string
		var started, ended *time.Time
		var port int
		var t time.Time
		if rows.Scan(&id, &typ, &host, &port, &res, &t, &userID, &username, &schoolID, &schoolName, &canteenID, &canteenName, &gatewayID, &sessionID, &action, &outcome, &started, &ended) == nil {
			if schoolID == "" {
				continue
			}
			allowed, _ := a.tenantHistoricalAuditAllowed(r.Context(), p.UserID, schoolID, canteenID)
			if !allowed {
				continue
			}
			out = append(out, map[string]any{"id": id, "type": typ, "targetHost": host, "targetPort": port, "result": res, "createdAt": t,
				"userId": userID, "username": username, "schoolId": schoolID, "schoolName": schoolName, "canteenId": canteenID, "canteenName": canteenName, "gatewayId": gatewayID, "sessionId": sessionID, "action": action, "outcome": outcome, "startedAt": started, "endedAt": ended})
		}
	}
	jsonOut(w, out)
}

// canteenOperations is the scoped activity feed for the food-service view.
// It deliberately queries by canteen and Gateway permission, never by a LAN
// IP alone: different canteens may reuse the same address space.
func (a *app) canteenOperations(w http.ResponseWriter, r *http.Request, canteenID string) {
	if !a.auth(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	p := principal(r)
	var orgID string
	err := a.db.QueryRowContext(r.Context(), `SELECT school_id::text FROM canteens WHERE id=$1::uuid`, canteenID).Scan(&orgID)
	allowed, gateErr := a.tenantOperationAllowed(r.Context(), p.UserID, orgID, canteenID, "audit.read")
	if err != nil || gateErr != nil || !allowed {
		http.NotFound(w, r)
		return
	}
	type operation struct {
		kind, action, detail, gatewayID, status string
		at                                      time.Time
	}
	operations := []operation{}
	rows, err := a.db.QueryContext(r.Context(), `
		SELECT 'operation',COALESCE(a.action,a.session_type,'operation'),COALESCE(a.result,a.outcome,''),COALESCE(g.gateway_id,''),COALESCE(a.outcome,''),a.created_at
		FROM audit_logs a LEFT JOIN gateways g ON g.id=a.gateway_id
		WHERE a.canteen_id=$1::uuid
		UNION ALL
		SELECT 'scan','scan',('hosts='||t.hosts_found||', services='||t.services_found||', ports='||COALESCE(t.scan_ports::text,'{}')),g.gateway_id,t.status,COALESCE(t.finished_at,t.started_at,t.created_at)
		FROM network_scan_tasks t JOIN gateways g ON g.id=t.gateway_id
		WHERE g.canteen_id=$1::uuid
		UNION ALL
		SELECT 'device_event',e.event_type,COALESCE(d.current_ip::text,''),g.gateway_id,'',e.occurred_at
		FROM device_discovery_events e JOIN devices d ON d.id=e.device_id JOIN gateways g ON g.id=d.gateway_id
		WHERE g.canteen_id=$1::uuid
		ORDER BY 6 DESC LIMIT 50`, canteenID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var item operation
		if rows.Scan(&item.kind, &item.action, &item.detail, &item.gatewayID, &item.status, &item.at) == nil {
			operations = append(operations, item)
		}
	}
	out := make([]map[string]any, 0, len(operations))
	for _, item := range operations {
		out = append(out, map[string]any{"kind": item.kind, "action": item.action, "detail": item.detail, "gatewayId": item.gatewayID, "status": item.status, "at": item.at})
	}
	jsonOut(w, map[string]any{"canteenId": canteenID, "records": out})
}

type scanRequest struct {
	Scope string `json:"scope"`
	Ports []int  `json:"ports"`
}

var defaultScanPorts = []int{80, 443, 22, 8080, 8443, 8000, 8888, 554, 3389}

func normalizeScanPorts(input []int) ([]int, error) {
	if len(input) == 0 {
		return append([]int(nil), defaultScanPorts...), nil
	}
	if len(input) > 32 {
		return nil, errors.New("at most 32 scan ports are allowed")
	}
	seen := make(map[int]struct{}, len(input))
	ports := make([]int, 0, len(input))
	for _, port := range input {
		if port < 1 || port > 65535 {
			return nil, errors.New("scan ports must be between 1 and 65535")
		}
		if _, duplicate := seen[port]; duplicate {
			continue
		}
		seen[port] = struct{}{}
		ports = append(ports, port)
	}
	if len(ports) == 0 {
		return nil, errors.New("at least one scan port is required")
	}
	return ports, nil
}

func scanPortsArray(ports []int) string {
	parts := make([]string, len(ports))
	for i, port := range ports {
		parts[i] = strconv.Itoa(port)
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func parseScanPorts(raw string) []int {
	raw = strings.Trim(strings.TrimSpace(raw), "{}")
	if raw == "" {
		return []int{}
	}
	ports := []int{}
	for _, item := range strings.Split(raw, ",") {
		port, err := strconv.Atoi(item)
		if err == nil && port >= 1 && port <= 65535 {
			ports = append(ports, port)
		}
	}
	return ports
}

func (a *app) devices(w http.ResponseWriter, r *http.Request) {
	if !a.auth(w, r) {
		return
	}
	if r.Method == http.MethodPost {
		a.createFixedDevice(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if a.db == nil {
		jsonOut(w, []any{})
		return
	}
	gid := r.URL.Query().Get("gatewayId")
	p := principal(r)
	// Endpoint columns are configuration for fixed devices and a last-observed
	// convenience value for discovery records.  Return separate live discovery
	// evidence so callers never present an old port as a current scan result.
	q := `SELECT d.id::text,COALESCE(d.name,''),COALESCE(d.type,''),COALESCE(d.mac::text,''),COALESCE(d.current_ip::text,''),COALESCE(d.web_protocol,''),COALESCE(d.web_port,0),COALESCE(d.ssh_port,0),d.web_enabled,d.ssh_enabled,d.status,d.is_fixed,COALESCE(d.http_title,''),COALESCE(d.http_server,''),COALESCE(d.redirect_location,''),COALESCE(d.ssh_banner,''),COALESCE(d.https_cert_subject,''),d.last_seen_at,g.gateway_id,EXISTS(SELECT 1 FROM device_discovered_services s WHERE s.device_id=d.id AND s.service_kind='web' AND s.status='online' AND s.port=d.web_port),EXISTS(SELECT 1 FROM device_discovered_services s WHERE s.device_id=d.id AND s.service_kind='ssh' AND s.status='online' AND s.port=d.ssh_port) FROM devices d JOIN gateways g ON g.id=d.gateway_id WHERE g.deleted_at IS NULL`
	args := []any{}
	if gid != "" {
		q += ` AND g.gateway_id=$1`
		args = append(args, gid)
	}
	q += ` ORDER BY d.last_seen_at DESC`
	rows, e := a.db.QueryContext(r.Context(), q, args...)
	if e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, n, t, mac, ip, proto, status, title, server, location, banner, subject, g string
		var fixed, webEnabled, sshEnabled, webDiscoveredOnline, sshDiscoveredOnline bool
		var wp, sp int
		var seen time.Time
		if rows.Scan(&id, &n, &t, &mac, &ip, &proto, &wp, &sp, &webEnabled, &sshEnabled, &status, &fixed, &title, &server, &location, &banner, &subject, &seen, &g, &webDiscoveredOnline, &sshDiscoveredOnline) == nil {
			allowed, _ := a.tenantDeviceAllowed(r.Context(), p.UserID, id, "device.read")
			if !allowed {
				continue
			}
			out = append(out, map[string]any{"id": id, "name": n, "type": t, "mac": mac, "currentIp": ip, "webProtocol": proto, "webPort": wp, "sshPort": sp, "webEnabled": webEnabled, "sshEnabled": sshEnabled, "webDiscoveredOnline": webDiscoveredOnline, "sshDiscoveredOnline": sshDiscoveredOnline, "status": status, "isFixed": fixed, "lastSeenAt": seen, "gatewayId": g, "httpTitle": title, "httpServer": server, "redirectLocation": location, "sshBanner": banner, "httpsCertSubject": subject})
		}
	}
	jsonOut(w, out)
}

type fixedDeviceRequest struct {
	GatewayID     string `json:"gatewayId"`
	Name          string `json:"name"`
	Type          string `json:"type"`
	IP            string `json:"ip"`
	WebPort       int    `json:"webPort"`
	SSHPort       int    `json:"sshPort"`
	WebEnabled    *bool  `json:"webEnabled"`
	WebProtocol   string `json:"webProtocol"`
	SSHEnabled    *bool  `json:"sshEnabled"`
	SSHUsername   string `json:"sshUsername"`
	SSHAuthType   string `json:"sshAuthType"`
	SSHPassword   string `json:"sshPassword"`
	SSHPrivateKey string `json:"sshPrivateKey"`
}

func fixedWebProtocol(protocol string, port int) string {
	protocol = strings.TrimSpace(protocol)
	if protocol == "http" || protocol == "https" {
		return protocol
	}
	if port == 443 || port == 8443 {
		return "https"
	}
	return "http"
}

func (a *app) saveFixedDirectSSHSettingTx(ctx context.Context, tx *sql.Tx, deviceID string, port int, username, authType, password, privateKey string, p loginSession) error {
	username, authType = strings.TrimSpace(username), strings.TrimSpace(authType)
	if port < 1 || port > 65535 || (authType != "password" && authType != "private_key") {
		return errors.New("invalid SSH settings")
	}
	if (authType == "password" && (password == "" || strings.TrimSpace(privateKey) != "")) || (authType == "private_key" && (strings.TrimSpace(privateKey) == "" || password != "")) || !validSSHCredential(username, authType, map[string]string{"password": password, "private_key": privateKey}[authType]) {
		return errors.New("invalid SSH credential")
	}
	if a.sshCipher == nil {
		return errors.New("credential encryption unavailable")
	}
	secret := password
	if authType == "private_key" {
		secret = privateKey
	}
	sealed, err := a.sshCipher.seal(secret)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO ssh_connection_settings(device_id,port,identity_id,direct_username,direct_auth_type,direct_secret_ciphertext,updated_by,updated_at) VALUES($1::uuid,$2,NULL,$3,$4,$5,NULLIF($6,'')::uuid,now())`, deviceID, port, username, authType, sealed, p.UserID)
	return err
}

func (a *app) createFixedDevice(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	var v fixedDeviceRequest
	if json.NewDecoder(r.Body).Decode(&v) != nil {
		http.Error(w, "invalid device request", http.StatusBadRequest)
		return
	}
	v.GatewayID, v.Name, v.Type, v.IP = strings.TrimSpace(v.GatewayID), strings.TrimSpace(v.Name), strings.TrimSpace(v.Type), strings.TrimSpace(v.IP)
	if v.GatewayID == "" || v.IP == "" || net.ParseIP(v.IP) == nil {
		http.Error(w, "有效的网关和 IP 地址不能为空", http.StatusBadRequest)
		return
	}
	v.IP = net.ParseIP(v.IP).String()
	if v.WebPort < 0 || v.WebPort > 65535 || v.SSHPort < 0 || v.SSHPort > 65535 {
		http.Error(w, "端口必须在 1 到 65535 之间", http.StatusBadRequest)
		return
	}
	webEnabled := v.WebPort > 0
	if v.WebEnabled != nil {
		webEnabled = *v.WebEnabled
	}
	sshEnabled := v.SSHPort > 0
	if v.SSHEnabled != nil {
		sshEnabled = *v.SSHEnabled
	}
	if !webEnabled {
		if v.WebPort != 0 || strings.TrimSpace(v.WebProtocol) != "" {
			http.Error(w, "Web 未启用时不能提交 Web 配置", http.StatusBadRequest)
			return
		}
		v.WebPort = 0
	}
	if webEnabled && v.WebPort == 0 {
		http.Error(w, "请填写 Web 端口", http.StatusBadRequest)
		return
	}
	v.WebProtocol = fixedWebProtocol(v.WebProtocol, v.WebPort)
	if !sshEnabled {
		if v.SSHPort != 0 || strings.TrimSpace(v.SSHUsername) != "" || strings.TrimSpace(v.SSHAuthType) != "" || v.SSHPassword != "" || strings.TrimSpace(v.SSHPrivateKey) != "" {
			http.Error(w, "SSH 未启用时不能提交 SSH 配置", http.StatusBadRequest)
			return
		}
		v.SSHPort = 0
	}
	if sshEnabled && v.SSHPort == 0 {
		http.Error(w, "请填写 SSH 端口", http.StatusBadRequest)
		return
	}
	newSSH := v.SSHEnabled != nil && sshEnabled
	if newSSH && (v.SSHAuthType != "password" && v.SSHAuthType != "private_key") {
		http.Error(w, "请选择 SSH 认证方式", http.StatusBadRequest)
		return
	}
	p := principal(r)
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "创建固定设备失败", http.StatusServiceUnavailable)
		return
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(r.Context(), `SELECT pg_advisory_xact_lock(hashtext($1))`, v.GatewayID+"|"+v.IP); err != nil {
		http.Error(w, "创建固定设备失败", http.StatusServiceUnavailable)
		return
	}
	var allowed bool
	err = tx.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM gateways g WHERE g.gateway_id=$1 AND g.canteen_id IS NOT NULL
		AND EXISTS(SELECT 1 FROM gateway_allowed_networks n WHERE n.gateway_id=g.id AND $2::inet <<= n.cidr))`, v.GatewayID, v.IP).Scan(&allowed)
	if err != nil || !allowed {
		http.Error(w, "网关不可用或 IP 不在允许网段", http.StatusBadRequest)
		return
	}
	var duplicate bool
	if err := tx.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM devices d JOIN gateways g ON g.id=d.gateway_id WHERE g.gateway_id=$1 AND d.current_ip=$2::inet)`, v.GatewayID, v.IP).Scan(&duplicate); err != nil {
		http.Error(w, "检查固定设备失败", http.StatusServiceUnavailable)
		return
	}
	if duplicate {
		http.Error(w, "该网关已存在此 IP 的设备，请从现有记录管理", http.StatusConflict)
		return
	}
	var id string
	err = tx.QueryRowContext(r.Context(), `INSERT INTO devices(gateway_id,name,type,current_ip,web_protocol,web_port,web_settings_manual,web_enabled,ssh_port,ssh_settings_manual,ssh_enabled,status,is_fixed,last_seen_at)
		SELECT g.id,NULLIF($1,''),NULLIF($2,''),$3::inet,NULLIF($4,''),NULLIF($5,0),$6,$6,NULLIF($7,0),$8,$8,'offline',true,now()
		FROM gateways g WHERE g.gateway_id=$9 AND g.canteen_id IS NOT NULL RETURNING id::text`,
		v.Name, v.Type, v.IP, v.WebProtocol, v.WebPort, webEnabled, v.SSHPort, sshEnabled, v.GatewayID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "无权向该网关添加固定设备", http.StatusForbidden)
		return
	}
	if err != nil {
		http.Error(w, "创建固定设备失败", http.StatusServiceUnavailable)
		return
	}
	if newSSH {
		if err = a.saveFixedDirectSSHSettingTx(r.Context(), tx, id, v.SSHPort, v.SSHUsername, v.SSHAuthType, v.SSHPassword, v.SSHPrivateKey, p); err != nil {
			http.Error(w, "SSH 配置无效或保存失败", http.StatusBadRequest)
			return
		}
	}
	if _, err = tx.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,target_host,target_port,result,action,outcome,started_at,ended_at)
		SELECT NULLIF($2,'')::uuid,c.school_id,g.canteen_id,g.id,$3::inet,COALESCE(NULLIF($4,0),NULLIF($5,0),0),'fixed_device_created','device_fixed_add','success',now(),now()
		FROM gateways g JOIN canteens c ON c.id=g.canteen_id WHERE g.gateway_id=$1`, v.GatewayID, p.UserID, v.IP, v.WebPort, v.SSHPort); err != nil {
		http.Error(w, "创建固定设备失败", http.StatusServiceUnavailable)
		return
	}
	if err = tx.Commit(); err != nil {
		http.Error(w, "创建固定设备失败", http.StatusServiceUnavailable)
		return
	}
	jsonOut(w, map[string]any{"id": id, "gatewayId": v.GatewayID, "isFixed": true})
}

func (a *app) deviceDetail(w http.ResponseWriter, r *http.Request) {
	if !a.auth(w, r) {
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", 503)
		return
	}
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/devices/"), "/")
	allowed, tenantErr := a.tenantDeviceAllowed(r.Context(), principal(r).UserID, id, "device.read")
	if tenantErr != nil {
		http.Error(w, "tenant authorization unavailable", 503)
		return
	}
	if !allowed {
		http.NotFound(w, r)
		return
	}
	if id == "" {
		http.NotFound(w, r)
		return
	}
	var v map[string]any
	var name, typ, mac, ip, lastIP, ipMode, manufacturer, model, notes, proto, status, title, server, location, banner, subject, gid string
	var fixed bool
	var wp, sp int
	var seen, firstSeen time.Time
	var webEnabled, sshEnabled bool
	e := a.db.QueryRowContext(r.Context(), `SELECT COALESCE(d.name,''),COALESCE(d.type,''),COALESCE(d.mac::text,''),COALESCE(d.current_ip::text,''),COALESCE(d.last_ip::text,''),d.ip_mode,COALESCE(d.manufacturer,''),COALESCE(d.model,''),COALESCE(d.notes,''),COALESCE(d.web_protocol,''),COALESCE(d.web_port,0),COALESCE(d.ssh_port,0),d.web_enabled,d.ssh_enabled,d.status,d.is_fixed,COALESCE(d.http_title,''),COALESCE(d.http_server,''),COALESCE(d.redirect_location,''),COALESCE(d.ssh_banner,''),COALESCE(d.https_cert_subject,''),d.first_seen_at,d.last_seen_at,g.gateway_id FROM devices d JOIN gateways g ON g.id=d.gateway_id WHERE d.id::text=$1`, id).Scan(&name, &typ, &mac, &ip, &lastIP, &ipMode, &manufacturer, &model, &notes, &proto, &wp, &sp, &webEnabled, &sshEnabled, &status, &fixed, &title, &server, &location, &banner, &subject, &firstSeen, &seen, &gid)
	if errors.Is(e, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	events := []map[string]any{}
	rows, eventErr := a.db.QueryContext(r.Context(), `SELECT event_type,COALESCE(old_value::text,'null'),COALESCE(new_value::text,'null'),occurred_at FROM device_discovery_events WHERE device_id=$1::uuid ORDER BY occurred_at DESC,id DESC LIMIT 20`, id)
	if eventErr != nil {
		http.Error(w, eventErr.Error(), 500)
		return
	}
	for rows.Next() {
		var eventType, oldJSON, newJSON string
		var occurred time.Time
		if rows.Scan(&eventType, &oldJSON, &newJSON, &occurred) == nil {
			var oldValue, newValue any
			_ = json.Unmarshal([]byte(oldJSON), &oldValue)
			_ = json.Unmarshal([]byte(newJSON), &newValue)
			events = append(events, map[string]any{"type": eventType, "oldValue": oldValue, "newValue": newValue, "occurredAt": occurred})
		}
	}
	rows.Close()
	services := []map[string]any{}
	serviceRows, serviceErr := a.db.QueryContext(r.Context(), `SELECT service_kind,protocol,port,status,first_seen_at,last_seen_at FROM device_discovered_services WHERE device_id=$1::uuid ORDER BY CASE service_kind WHEN 'web' THEN 0 ELSE 1 END,port,protocol`, id)
	if serviceErr != nil {
		http.Error(w, serviceErr.Error(), http.StatusInternalServerError)
		return
	}
	for serviceRows.Next() {
		var kind, serviceProtocol, serviceStatus string
		var port int
		var serviceFirstSeen, serviceLastSeen time.Time
		if serviceRows.Scan(&kind, &serviceProtocol, &port, &serviceStatus, &serviceFirstSeen, &serviceLastSeen) == nil {
			services = append(services, map[string]any{"kind": kind, "protocol": serviceProtocol, "port": port, "status": serviceStatus, "firstSeenAt": serviceFirstSeen, "lastSeenAt": serviceLastSeen})
		}
	}
	serviceRows.Close()
	v = map[string]any{"id": id, "name": name, "type": typ, "mac": mac, "currentIp": ip, "lastIp": lastIP, "ipMode": ipMode, "manufacturer": manufacturer, "model": model, "notes": notes, "webProtocol": proto, "webPort": wp, "sshPort": sp, "webEnabled": webEnabled, "sshEnabled": sshEnabled, "status": status, "isFixed": fixed, "firstSeenAt": firstSeen, "lastSeenAt": seen, "gatewayId": gid, "httpTitle": title, "httpServer": server, "redirectLocation": location, "sshBanner": banner, "httpsCertSubject": subject, "discoveryEvents": events, "discoveredServices": services}
	jsonOut(w, v)
}

type deviceMetadataRequest struct {
	Name         *string `json:"name"`
	Type         *string `json:"type"`
	IPMode       *string `json:"ipMode"`
	Manufacturer *string `json:"manufacturer"`
	Model        *string `json:"model"`
	Notes        *string `json:"notes"`
}

func validDeviceMetadata(value string, max int) bool {
	return len(value) <= max && strings.IndexFunc(value, unicode.IsControl) < 0
}

func (a *app) updateDeviceMetadata(w http.ResponseWriter, r *http.Request, id string) {
	if !a.requireAdmin(w, r) {
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	var req deviceMetadataRequest
	if !decodeManagementJSON(w, r, &req) {
		return
	}
	var name, typ, ipMode, manufacturer, model, notes string
	err := a.db.QueryRowContext(r.Context(), `SELECT COALESCE(name,''),COALESCE(type,''),ip_mode,COALESCE(manufacturer,''),COALESCE(model,''),COALESCE(notes,'') FROM devices WHERE id=$1::uuid`, id).Scan(&name, &typ, &ipMode, &manufacturer, &model, &notes)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "device unavailable", http.StatusServiceUnavailable)
		return
	}
	if req.Name != nil {
		name = strings.TrimSpace(*req.Name)
	}
	if req.Type != nil {
		typ = strings.TrimSpace(*req.Type)
	}
	if req.Manufacturer != nil {
		manufacturer = strings.TrimSpace(*req.Manufacturer)
	}
	if req.Model != nil {
		model = strings.TrimSpace(*req.Model)
	}
	if req.Notes != nil {
		notes = strings.TrimSpace(*req.Notes)
	}
	if req.IPMode != nil {
		ipMode = strings.TrimSpace(*req.IPMode)
	}
	if !validDeviceMetadata(name, 160) || !validDeviceMetadata(typ, 160) || !validDeviceMetadata(manufacturer, 160) || !validDeviceMetadata(model, 160) || !validDeviceMetadata(notes, 8000) || (ipMode != "dhcp" && ipMode != "static") {
		http.Error(w, "invalid device metadata", http.StatusBadRequest)
		return
	}
	if _, err := a.db.ExecContext(r.Context(), `UPDATE devices SET name=$2,type=$3,ip_mode=$4,manufacturer=$5,model=$6,notes=$7 WHERE id=$1::uuid`, id, name, typ, ipMode, manufacturer, model, notes); err != nil {
		http.Error(w, "device update failed", http.StatusServiceUnavailable)
		return
	}
	p := principal(r)
	_, _ = a.db.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,target_host,target_port,result,action,outcome,started_at,ended_at)
		SELECT NULLIF($2,'')::uuid,c.school_id,g.canteen_id,g.id,d.current_ip,COALESCE(d.web_port,d.ssh_port,0),'device_metadata_updated','device_metadata_update','success',now(),now()
		FROM devices d JOIN gateways g ON g.id=d.gateway_id JOIN canteens c ON c.id=g.canteen_id WHERE d.id=$1::uuid`, id, p.UserID)
	jsonOut(w, map[string]any{"id": id, "name": name, "type": typ, "ipMode": ipMode, "manufacturer": manufacturer, "model": model, "notes": notes})
}

// fixDevice promotes an existing discovery record into the administrator's
// fixed device ledger. It deliberately changes no endpoint, credentials,
// permissions, or scan history; repeating it is safe.
func (a *app) fixDevice(w http.ResponseWriter, r *http.Request, id string) {
	if !a.requireAdmin(w, r) {
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil {
		http.Error(w, "设备名称不能为空", http.StatusBadRequest)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if !validDeviceMetadata(req.Name, 160) || req.Name == "" {
		http.Error(w, "设备名称不能为空", http.StatusBadRequest)
		return
	}
	var changed bool
	err := a.db.QueryRowContext(r.Context(), `UPDATE devices d SET is_fixed=true,name=$2,
		web_protocol=CASE WHEN d.web_settings_manual THEN d.web_protocol ELSE (SELECT s.protocol FROM device_discovered_services s WHERE s.device_id=d.id AND s.service_kind='web' AND s.status='online' ORDER BY s.last_seen_at DESC,s.port LIMIT 1) END,
		web_port=CASE WHEN d.web_settings_manual THEN d.web_port ELSE (SELECT s.port FROM device_discovered_services s WHERE s.device_id=d.id AND s.service_kind='web' AND s.status='online' ORDER BY s.last_seen_at DESC,s.port LIMIT 1) END,
		web_enabled=CASE WHEN d.web_settings_manual THEN d.web_enabled ELSE EXISTS(SELECT 1 FROM device_discovered_services s WHERE s.device_id=d.id AND s.service_kind='web' AND s.status='online') END,
		ssh_port=CASE WHEN d.ssh_settings_manual THEN d.ssh_port ELSE (SELECT s.port FROM device_discovered_services s WHERE s.device_id=d.id AND s.service_kind='ssh' AND s.status='online' ORDER BY s.last_seen_at DESC,s.port LIMIT 1) END,
		ssh_enabled=CASE WHEN d.ssh_settings_manual THEN d.ssh_enabled ELSE EXISTS(SELECT 1 FROM device_discovered_services s WHERE s.device_id=d.id AND s.service_kind='ssh' AND s.status='online') END
		WHERE d.id=$1::uuid AND d.is_fixed=false RETURNING true`, id, strings.TrimSpace(req.Name)).Scan(&changed)
	if errors.Is(err, sql.ErrNoRows) {
		var exists bool
		if e := a.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM devices WHERE id=$1::uuid)`, id).Scan(&exists); e != nil || !exists {
			http.NotFound(w, r)
			return
		}
		jsonOut(w, map[string]any{"id": id, "isFixed": true, "changed": false})
		return
	}
	if err != nil {
		http.Error(w, "device update failed", http.StatusServiceUnavailable)
		return
	}
	p := principal(r)
	_, _ = a.db.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,target_host,target_port,result,action,outcome,started_at,ended_at)
		SELECT NULLIF($2,'')::uuid,c.school_id,g.canteen_id,g.id,d.current_ip,COALESCE(d.web_port,d.ssh_port,0),'device_fixed','device_fixed_add','success',now(),now()
		FROM devices d JOIN gateways g ON g.id=d.gateway_id JOIN canteens c ON c.id=g.canteen_id WHERE d.id=$1::uuid`, id, p.UserID)
	jsonOut(w, map[string]any{"id": id, "isFixed": true, "changed": changed})
}

// unfixDevice removes a device from the fixed ledger without deleting its
// discovery record, service configuration, permissions, or SSH settings.
func (a *app) unfixDevice(w http.ResponseWriter, r *http.Request, id string) {
	if !a.requireAdmin(w, r) {
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	var changed bool
	err := a.db.QueryRowContext(r.Context(), `UPDATE devices SET is_fixed=false WHERE id=$1::uuid AND is_fixed=true RETURNING true`, id).Scan(&changed)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "移出固定设备失败", http.StatusServiceUnavailable)
		return
	}
	p := principal(r)
	_, _ = a.db.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,target_host,target_port,result,action,outcome,started_at,ended_at)
		SELECT NULLIF($2,'')::uuid,c.school_id,g.canteen_id,g.id,d.current_ip,COALESCE(d.web_port,d.ssh_port,0),'device_unfixed','device_fixed_remove','success',now(),now()
		FROM devices d JOIN gateways g ON g.id=d.gateway_id JOIN canteens c ON c.id=g.canteen_id WHERE d.id=$1::uuid`, id, p.UserID)
	jsonOut(w, map[string]any{"id": id, "isFixed": false, "changed": changed})
}

func (a *app) renameFixedDevice(w http.ResponseWriter, r *http.Request, id string) {
	if !a.requireAdmin(w, r) {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil {
		http.Error(w, "设备名称不能为空", http.StatusBadRequest)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || !validDeviceMetadata(req.Name, 160) {
		http.Error(w, "设备名称无效", http.StatusBadRequest)
		return
	}
	result, err := a.db.ExecContext(r.Context(), `UPDATE devices SET name=$2 WHERE id=$1::uuid AND is_fixed=true`, id, req.Name)
	if err != nil {
		http.Error(w, "更新设备名称失败", http.StatusServiceUnavailable)
		return
	}
	if n, _ := result.RowsAffected(); n == 0 {
		http.NotFound(w, r)
		return
	}
	jsonOut(w, map[string]any{"id": id, "name": req.Name})
}
func (a *app) scans(w http.ResponseWriter, r *http.Request) {
	if !a.auth(w, r) {
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", 503)
		return
	}
	p := principal(r)
	if r.Method == http.MethodPost {
		var v *scanRequest
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
		if err := decoder.Decode(&v); err != nil || v == nil {
			http.Error(w, "invalid scan request", http.StatusBadRequest)
			return
		}
		var extra any
		if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
			http.Error(w, "invalid scan request", http.StatusBadRequest)
			return
		}
		v.Scope = strings.TrimSpace(v.Scope)
		if v.Scope != "" {
			if _, _, e := net.ParseCIDR(v.Scope); e != nil {
				http.Error(w, "scope must be a CIDR", 400)
				return
			}
		}
		ports, err := normalizeScanPorts(v.Ports)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gid := r.URL.Query().Get("gatewayId")
		if gid == "" {
			http.Error(w, "gatewayId is required", 400)
			return
		}
		allowed, authErr := a.tenantGatewayAllowed(r.Context(), p.UserID, gid, "gateway.scan")
		if authErr != nil {
			http.Error(w, "tenant authorization unavailable", 503)
			return
		}
		if !allowed {
			http.Error(w, "gateway unavailable", 404)
			return
		}
		tx, e := a.db.BeginTx(r.Context(), nil)
		if e != nil {
			http.Error(w, "scan unavailable", 503)
			return
		}
		defer tx.Rollback()
		// Serialize only this gateway.  A user can still scan different gateways
		// concurrently, while two browser tabs cannot create duplicate work.
		if _, e = tx.ExecContext(r.Context(), `SELECT pg_advisory_xact_lock(hashtext($1))`, gid); e != nil {
			http.Error(w, "scan unavailable", 503)
			return
		}
		var activeID string
		e = tx.QueryRowContext(r.Context(), `SELECT t.id::text FROM network_scan_tasks t JOIN gateways g ON g.id=t.gateway_id WHERE g.gateway_id=$1 AND t.status IN ('queued','running') ORDER BY t.created_at DESC LIMIT 1`, gid).Scan(&activeID)
		if e == nil {
			_ = tx.Commit()
			jsonOut(w, map[string]any{"id": activeID, "gatewayId": gid, "status": "running", "existing": true})
			return
		}
		if !errors.Is(e, sql.ErrNoRows) {
			http.Error(w, "scan unavailable", 503)
			return
		}
		var id string
		// The Agent independently enforces this too. Enforce it before task
		// creation so an attempted supernet scan cannot briefly appear as a
		// running task, while a safe /32 or subnet of an approved LAN works.
		if e := tx.QueryRowContext(r.Context(), `INSERT INTO network_scan_tasks(user_id,gateway_id,status,started_at,scope,scan_ports) SELECT NULLIF($2,'')::uuid,g.id,'running',now(),NULLIF($3,'')::cidr,$4::int[] FROM gateways g WHERE gateway_id=$1 AND canteen_id IS NOT NULL AND status='online' AND ($3='' OR EXISTS (SELECT 1 FROM gateway_allowed_networks n WHERE n.gateway_id=g.id AND NULLIF($3,'')::cidr <<= n.cidr)) RETURNING id::text`, gid, p.UserID, v.Scope, scanPortsArray(ports)).Scan(&id); e != nil {
			http.Error(w, "gateway unavailable", http.StatusNotFound)
			return
		}
		if e := tx.Commit(); e != nil {
			http.Error(w, "scan unavailable", 503)
			return
		}
		a.mu.RLock()
		c := a.conns[gid]
		a.mu.RUnlock()
		if c == nil {
			_, _ = a.db.ExecContext(r.Context(), `UPDATE network_scan_tasks SET status='failed',finished_at=now() WHERE id=$1::uuid`, id)
			jsonOut(w, map[string]any{"id": id, "gatewayId": gid, "status": "failed", "error": "gateway offline"})
			return
		}
		if err := writeJSONAgent(c, tunnelMessage{Type: "SCAN", TaskID: id, Scope: v.Scope, Ports: ports}); err != nil {
			_, _ = a.db.ExecContext(r.Context(), `UPDATE network_scan_tasks SET status='failed',finished_at=now() WHERE id=$1::uuid`, id)
			jsonOut(w, map[string]any{"id": id, "gatewayId": gid, "status": "failed", "error": "gateway connection failed"})
			return
		}
		jsonOut(w, map[string]any{"id": id, "gatewayId": gid, "status": "running", "ports": ports})
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	gid := r.URL.Query().Get("gatewayId")
	q := `SELECT t.id::text,t.status,t.started_at,t.finished_at,t.created_at,g.gateway_id,COALESCE(t.scan_ports::text,'{}'),COALESCE(t.hosts_found,0),COALESCE(t.services_found,0) FROM network_scan_tasks t JOIN gateways g ON g.id=t.gateway_id WHERE true`
	args := []any{}
	if gid != "" {
		q += ` AND g.gateway_id=$1`
		args = append(args, gid)
	}
	q += ` ORDER BY t.created_at DESC LIMIT 100`
	rows, e := a.db.QueryContext(r.Context(), q, args...)
	if e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, s, g string
		var st, fi, cr *time.Time
		var portsRaw string
		var hostsFound, servicesFound int
		if rows.Scan(&id, &s, &st, &fi, &cr, &g, &portsRaw, &hostsFound, &servicesFound) == nil {
			allowed, _ := a.tenantGatewayAllowed(r.Context(), p.UserID, g, "gateway.read")
			if !allowed {
				continue
			}
			out = append(out, map[string]any{"id": id, "status": s, "startedAt": st, "finishedAt": fi, "createdAt": cr, "gatewayId": g, "ports": parseScanPorts(portsRaw), "hostsFound": hostsFound, "servicesFound": servicesFound})
		}
	}
	jsonOut(w, out)
}

// scanResults returns the immutable host/service observations captured for a
// particular task. Authorization is evaluated through the task's Gateway;
// a matching private IP on another Gateway is never sufficient.
func (a *app) scanResults(w http.ResponseWriter, r *http.Request, taskID string) {
	if !a.auth(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	p := principal(r)
	var gatewayID, status, portsRaw string
	var started, finished, created *time.Time
	var hostsFound, servicesFound int
	err := a.db.QueryRowContext(r.Context(), `SELECT g.gateway_id,t.status,COALESCE(t.scan_ports::text,'{}'),t.started_at,t.finished_at,t.created_at,COALESCE(t.hosts_found,0),COALESCE(t.services_found,0) FROM network_scan_tasks t JOIN gateways g ON g.id=t.gateway_id WHERE t.id=$1::uuid`, taskID).Scan(&gatewayID, &status, &portsRaw, &started, &finished, &created, &hostsFound, &servicesFound)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "invalid scan id", http.StatusBadRequest)
		return
	}
	allowed, _ := a.tenantGatewayAllowed(r.Context(), p.UserID, gatewayID, "gateway.read")
	if !allowed {
		http.NotFound(w, r)
		return
	}
	hostRows, err := a.db.QueryContext(r.Context(), `SELECT id::text,ip::text,COALESCE(mac::text,''),reachable,created_at FROM network_scan_hosts WHERE scan_task_id=$1::uuid ORDER BY ip`, taskID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer hostRows.Close()
	hosts := []map[string]any{}
	for hostRows.Next() {
		var id, ip, mac string
		var reachable bool
		var observedAt time.Time
		if err := hostRows.Scan(&id, &ip, &mac, &reachable, &observedAt); err != nil {
			continue
		}
		serviceRows, err := a.db.QueryContext(r.Context(), `SELECT port,protocol,status,http_title,http_server,redirect_location,ssh_banner,https_cert_subject FROM network_scan_services WHERE scan_host_id=$1::uuid ORDER BY port`, id)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		services := []map[string]any{}
		for serviceRows.Next() {
			var port int
			var protocol, scanStatus, title, server, redirect, banner, certificate string
			if serviceRows.Scan(&port, &protocol, &scanStatus, &title, &server, &redirect, &banner, &certificate) == nil {
				services = append(services, map[string]any{"port": port, "protocol": protocol, "status": scanStatus, "httpTitle": title, "httpServer": server, "redirectLocation": redirect, "sshBanner": banner, "httpsCertSubject": certificate})
			}
		}
		serviceRows.Close()
		hosts = append(hosts, map[string]any{"ip": canonicalIPAddress(ip), "mac": mac, "reachable": reachable, "observedAt": observedAt, "services": services})
	}
	jsonOut(w, map[string]any{"id": taskID, "gatewayId": gatewayID, "status": status, "ports": parseScanPorts(portsRaw), "startedAt": started, "finishedAt": finished, "createdAt": created, "hostsFound": hostsFound, "servicesFound": servicesFound, "hosts": hosts})
}

func (a *app) schools(w http.ResponseWriter, r *http.Request) {
	if !a.auth(w, r) {
		return
	}
	if a.db == nil {
		jsonOut(w, []any{})
		return
	}
	if r.Method == http.MethodPost {
		if !a.requireAdmin(w, r) {
			return
		}
		var v schoolRequest
		if json.NewDecoder(r.Body).Decode(&v) != nil || strings.TrimSpace(v.Name) == "" {
			http.Error(w, "name is required", 400)
			return
		}
		var id string
		if e := a.db.QueryRowContext(r.Context(), `INSERT INTO schools(name) VALUES($1) RETURNING id::text`, strings.TrimSpace(v.Name)).Scan(&id); e != nil {
			http.Error(w, e.Error(), 400)
			return
		}
		jsonOut(w, map[string]any{"id": id, "name": v.Name})
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	p := principal(r)
	rows, e := a.db.QueryContext(r.Context(), `SELECT id::text,name,created_at FROM schools WHERE deleted_at IS NULL ORDER BY created_at DESC`)
	if e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, n string
		var t time.Time
		if rows.Scan(&id, &n, &t) == nil {
			allowed, _ := a.tenantOperationAllowed(r.Context(), p.UserID, id, "", "organization.read")
			if !allowed {
				continue
			}
			out = append(out, map[string]any{"id": id, "name": n, "createdAt": t})
		}
	}
	jsonOut(w, out)
}
func (a *app) canteens(w http.ResponseWriter, r *http.Request) {
	if !a.auth(w, r) {
		return
	}
	if a.db == nil {
		jsonOut(w, []any{})
		return
	}
	if r.Method == http.MethodPost {
		if !a.requireAdmin(w, r) {
			return
		}
		var v canteenRequest
		if json.NewDecoder(r.Body).Decode(&v) != nil || strings.TrimSpace(v.Name) == "" || strings.TrimSpace(v.SchoolID) == "" {
			http.Error(w, "部门 ID 和名称不能为空", 400)
			return
		}
		var id string
		if e := a.db.QueryRowContext(r.Context(), `INSERT INTO canteens(school_id,name) VALUES($1::uuid,$2) RETURNING id::text`, v.SchoolID, strings.TrimSpace(v.Name)).Scan(&id); e != nil {
			http.Error(w, e.Error(), 400)
			return
		}
		jsonOut(w, map[string]any{"id": id, "schoolId": v.SchoolID, "name": v.Name})
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	p := principal(r)
	rows, e := a.db.QueryContext(r.Context(), `SELECT id::text,school_id::text,name,created_at FROM canteens WHERE deleted_at IS NULL AND state='active' ORDER BY created_at DESC`)
	if e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, s, n string
		var t time.Time
		if rows.Scan(&id, &s, &n, &t) == nil {
			allowed, _ := a.tenantOperationAllowed(r.Context(), p.UserID, s, id, "department.read")
			if !allowed {
				continue
			}
			out = append(out, map[string]any{"id": id, "schoolId": s, "name": n, "createdAt": t})
		}
	}
	jsonOut(w, out)
}
func (a *app) recordDiscoveryEvent(ctx context.Context, deviceID, scanTaskID, eventType string, oldValue, newValue any) {
	oldJSON, err := json.Marshal(oldValue)
	if err != nil {
		return
	}
	newJSON, err := json.Marshal(newValue)
	if err != nil {
		return
	}
	_, _ = a.db.ExecContext(ctx, `INSERT INTO device_discovery_events(device_id,scan_task_id,event_type,old_value,new_value) VALUES($1::uuid,NULLIF($2,'')::uuid,$3,$4::jsonb,$5::jsonb)`, deviceID, scanTaskID, eventType, string(oldJSON), string(newJSON))
}

func (a *app) observeDiscoveredService(ctx context.Context, deviceID, scanTaskID, kind, protocol string, port int) {
	var prior string
	err := a.db.QueryRowContext(ctx, `SELECT status FROM device_discovered_services WHERE device_id=$1::uuid AND service_kind=$2 AND protocol=$3 AND port=$4`, deviceID, kind, protocol, port).Scan(&prior)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return
	}
	missing := errors.Is(err, sql.ErrNoRows)
	_, err = a.db.ExecContext(ctx, `INSERT INTO device_discovered_services(device_id,service_kind,protocol,port,status) VALUES($1::uuid,$2,$3,$4,'online') ON CONFLICT(device_id,service_kind,protocol,port) DO UPDATE SET last_seen_at=now(),status='online',status_changed_at=CASE WHEN device_discovered_services.status <> 'online' THEN now() ELSE device_discovered_services.status_changed_at END`, deviceID, kind, protocol, port)
	if err != nil {
		return
	}
	if missing || prior != "online" {
		a.recordDiscoveryEvent(ctx, deviceID, scanTaskID, kind+"_service_online", map[string]any{"status": prior}, map[string]any{"protocol": protocol, "port": port, "status": "online"})
	}
}

func isDiscoveredWebPort(port int) bool {
	switch port {
	case 80, 443, 8000, 8080, 8443, 8888:
		return true
	default:
		return false
	}
}

func hasScanPort(ports map[int]struct{}, port int) bool {
	_, ok := ports[port]
	return ok
}

func (a *app) markDiscoveredServicesOffline(ctx context.Context, gatewayID, scanTaskID, scope string, started time.Time) {
	q := `UPDATE device_discovered_services s SET status='offline',status_changed_at=now() FROM devices d JOIN gateways g ON g.id=d.gateway_id WHERE s.device_id=d.id AND g.gateway_id=$1 AND s.status <> 'offline' AND s.last_seen_at < $2`
	args := []any{gatewayID, started}
	if scope != "" {
		q += ` AND d.current_ip <<= $3::cidr`
		args = append(args, scope)
	} else {
		q += ` AND EXISTS (SELECT 1 FROM gateway_allowed_networks n WHERE n.gateway_id=g.id AND d.current_ip <<= n.cidr)`
	}
	q += ` RETURNING s.device_id::text,s.service_kind,s.protocol,s.port`
	rows, err := a.db.QueryContext(ctx, q, args...)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var deviceID, kind, protocol string
		var port int
		if rows.Scan(&deviceID, &kind, &protocol, &port) == nil {
			a.recordDiscoveryEvent(ctx, deviceID, scanTaskID, kind+"_service_offline", map[string]any{"protocol": protocol, "port": port, "status": "online"}, map[string]any{"status": "offline"})
		}
	}
}

func (a *app) markDevicesOffline(ctx context.Context, gatewayID, scanTaskID, scope string, started time.Time) {
	q := `UPDATE devices d SET status='offline',status_changed_at=now() FROM gateways g WHERE d.gateway_id=g.id AND g.gateway_id=$1 AND d.last_seen_at < $2 AND d.status <> 'offline'`
	args := []any{gatewayID, started}
	if scope != "" {
		q += ` AND d.current_ip <<= $3::cidr`
		args = append(args, scope)
	} else {
		q += ` AND EXISTS (SELECT 1 FROM gateway_allowed_networks n WHERE n.gateway_id=g.id AND d.current_ip <<= n.cidr)`
	}
	q += ` RETURNING d.id::text`
	rows, err := a.db.QueryContext(ctx, q, args...)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var deviceID string
		if rows.Scan(&deviceID) == nil {
			a.recordDiscoveryEvent(ctx, deviceID, scanTaskID, "offline", map[string]any{"status": "online"}, map[string]any{"status": "offline"})
		}
	}
}
func (a *app) saveScanResult(ctx context.Context, gatewayID string, m scanResultMessage) {
	if a.db == nil {
		return
	}
	var started time.Time
	var scope sql.NullString
	var taskPortsRaw string
	hosts := make(map[string]struct{}, len(m.Results))
	servicesFound := 0
	for _, result := range m.Results {
		if net.ParseIP(result.IP) != nil && (result.Reachable || result.Open) {
			hosts[result.IP] = struct{}{}
		}
		if result.Open && result.Port >= 1 && result.Port <= 65535 {
			servicesFound++
		}
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, `UPDATE network_scan_tasks SET status='completed',finished_at=now(),hosts_found=$3,services_found=$4 WHERE id=$1::uuid AND status='running' AND gateway_id=(SELECT id FROM gateways WHERE gateway_id=$2) RETURNING started_at,scope::text,COALESCE(scan_ports::text,'{}')`, m.TaskID, gatewayID, len(hosts), servicesFound).Scan(&started, &scope, &taskPortsRaw)
	if err != nil {
		log.Printf("save scan result update task %s gateway %s: %v", m.TaskID, gatewayID, err)
		return
	}
	if err := a.saveScanResultHistory(ctx, tx, m); err != nil {
		log.Printf("save scan result history task %s gateway %s: %v", m.TaskID, gatewayID, err)
		return
	}
	if err := tx.Commit(); err != nil {
		log.Printf("save scan result commit task %s gateway %s: %v", m.TaskID, gatewayID, err)
		return
	}
	// Agent workers append results concurrently, so process one host at a time
	// and select services using the requested port order rather than result order.
	type hostObservation struct {
		ip        string
		mac       string
		reachable bool
		openPorts map[int]struct{}
		services  map[int]scanResultMessageResult
	}
	observed := make(map[string]*hostObservation)
	for _, result := range m.Results {
		if net.ParseIP(result.IP) == nil || (!result.Open && !result.Reachable) || (result.Port != 0 && (result.Port < 1 || result.Port > 65535)) {
			continue
		}
		ip := canonicalIPAddress(result.IP)
		host := observed[ip]
		if host == nil {
			host = &hostObservation{ip: ip, openPorts: make(map[int]struct{}), services: make(map[int]scanResultMessageResult)}
			observed[ip] = host
		}
		if result.MAC != "" {
			host.mac = result.MAC
		}
		host.reachable = host.reachable || result.Reachable
		if result.Open && result.Port > 0 {
			host.openPorts[result.Port] = struct{}{}
			host.services[result.Port] = result
		}
	}
	taskPorts := parseScanPorts(taskPortsRaw)
	if len(taskPorts) == 0 {
		// Compatibility for legacy tasks created before scan_ports was stored.
		taskPortSetFromResults := make(map[int]struct{})
		for _, result := range m.Results {
			if result.Open && result.Port > 0 && result.Port <= 65535 && !hasScanPort(taskPortSetFromResults, result.Port) {
				taskPorts = append(taskPorts, result.Port)
				taskPortSetFromResults[result.Port] = struct{}{}
			}
		}
		sort.Ints(taskPorts)
	}
	taskPortSet := make(map[int]struct{}, len(taskPorts))
	for _, port := range taskPorts {
		taskPortSet[port] = struct{}{}
	}
	observedIPs := make([]string, 0, len(observed))
	for ip := range observed {
		observedIPs = append(observedIPs, ip)
	}
	sort.Strings(observedIPs)
	for _, ip := range observedIPs {
		host := observed[ip]
		v := scanResultMessageResult{IP: host.ip, MAC: host.mac, Reachable: host.reachable}
		webPort, sshPort := 0, 0
		for _, port := range taskPorts {
			result, ok := host.services[port]
			if !ok {
				continue
			}
			if webPort == 0 && isDiscoveredWebPort(port) {
				webPort = port
				v.Protocol, v.Status = result.Protocol, result.Status
				v.HTTPTitle, v.HTTPServer = result.HTTPTitle, result.HTTPServer
				v.RedirectLocation, v.HTTPSCertSubject = result.RedirectLocation, result.HTTPSCertSubject
			}
			if sshPort == 0 && port == 22 {
				sshPort = port
				v.SSHBanner = result.SSHBanner
			}
		}
		if webPort > 0 {
			v.Port, v.Open = webPort, true
		} else if sshPort > 0 {
			v.Port, v.Open = sshPort, true
		} else if len(host.openPorts) > 0 {
			for _, port := range taskPorts {
				if _, ok := host.openPorts[port]; ok {
					v.Port, v.Open = port, true
					break
				}
			}
		}
		// A single host commonly exposes both Web and SSH. Match the device as a
		// Gateway-local identity before accumulating each discovered service.
		var deviceID, currentIP, currentStatus string
		var currentWebPort, currentSSHPort int
		match := `g.gateway_id=$1 AND d.current_ip=$2::inet`
		args := []any{gatewayID, host.ip}
		if v.MAC != "" {
			match = `g.gateway_id=$1 AND d.mac=$2::macaddr`
			args = []any{gatewayID, v.MAC}
		}
		err := a.db.QueryRowContext(ctx, `SELECT d.id::text,COALESCE(d.current_ip::text,''),d.status,COALESCE(d.web_port,0),COALESCE(d.ssh_port,0) FROM devices d JOIN gateways g ON g.id=d.gateway_id WHERE `+match+` ORDER BY d.last_seen_at DESC LIMIT 1`, args...).Scan(&deviceID, &currentIP, &currentStatus, &currentWebPort, &currentSSHPort)
		// A device can first be saved without a MAC and gain one from a later
		// ARP observation. Keep the existing Gateway/IP identity in that case
		// rather than creating a duplicate host and leaving the old record
		// offline. MAC remains the preferred match for DHCP IP changes.
		if err == sql.ErrNoRows && v.MAC != "" {
			err = a.db.QueryRowContext(ctx, `SELECT d.id::text,COALESCE(d.current_ip::text,''),d.status,COALESCE(d.web_port,0),COALESCE(d.ssh_port,0) FROM devices d JOIN gateways g ON g.id=d.gateway_id WHERE g.gateway_id=$1 AND d.current_ip=$2::inet ORDER BY d.last_seen_at DESC LIMIT 1`, gatewayID, host.ip).Scan(&deviceID, &currentIP, &currentStatus, &currentWebPort, &currentSSHPort)
		}
		webScanned := currentWebPort > 0 && hasScanPort(taskPortSet, currentWebPort)
		sshScanned := currentSSHPort > 0 && hasScanPort(taskPortSet, currentSSHPort)
		webOpen := webPort > 0 || currentWebPort > 0 && hasScanPort(host.openPorts, currentWebPort)
		sshOpen := sshPort > 0 || currentSSHPort > 0 && hasScanPort(host.openPorts, currentSSHPort)
		updateWeb := webPort > 0 || webScanned
		updateSSH := sshPort > 0 || sshScanned
		if webPort == 0 && webOpen {
			webPort = currentWebPort
		}
		if sshPort == 0 && sshOpen {
			sshPort = currentSSHPort
		}
		created, ipChanged := false, false
		if err == sql.ErrNoRows {
			deviceType := "tcp"
			if v.Port == 0 && v.Reachable {
				deviceType = "icmp"
			}
			err = a.db.QueryRowContext(ctx, `INSERT INTO devices(gateway_id,name,type,mac,current_ip,web_protocol,web_port,web_enabled,ssh_port,ssh_enabled,http_title,http_server,redirect_location,ssh_banner,https_cert_subject,last_seen_at) SELECT g.id,$1,$2,NULLIF($3,'')::macaddr,$4::inet,NULLIF($7,''),NULLIF($5,0),$5>0,NULLIF($6,0),$6>0,NULLIF($9,''),NULLIF($10,''),NULLIF($11,''),NULLIF($12,''),NULLIF($13,''),now() FROM gateways g WHERE g.gateway_id=$8 RETURNING id::text`, host.ip, deviceType, v.MAC, host.ip, webPort, sshPort, v.Protocol, gatewayID, v.HTTPTitle, v.HTTPServer, v.RedirectLocation, v.SSHBanner, v.HTTPSCertSubject).Scan(&deviceID)
			created = err == nil
		} else if err == nil {
			// PostgreSQL renders an inet column as address/prefix (for example
			// 192.168.1.13/32), whereas Agent scan reports are plain addresses.
			// Compare canonical addresses so an unchanged host does not generate a
			// false DHCP/IP-change history entry on every scan.
			currentIP = canonicalIPAddress(currentIP)
			reportedIP := canonicalIPAddress(host.ip)
			ipChanged = currentIP != "" && currentIP != reportedIP
			_, err = a.db.ExecContext(ctx, `UPDATE devices SET current_ip=$2::inet,last_ip=CASE WHEN current_ip IS DISTINCT FROM $2::inet THEN current_ip ELSE last_ip END,last_seen_at=now(),status='online',status_changed_at=CASE WHEN status IS DISTINCT FROM 'online' THEN now() ELSE status_changed_at END,type=CASE WHEN type='icmp' AND $4 THEN 'tcp' ELSE type END,web_protocol=CASE WHEN web_settings_manual OR is_fixed OR NOT $5 OR $6=0 OR $11='' THEN web_protocol ELSE $11 END,web_port=CASE WHEN web_settings_manual OR is_fixed OR NOT $5 OR $6=0 THEN web_port ELSE $6 END,web_enabled=CASE WHEN web_settings_manual OR is_fixed OR NOT $5 THEN web_enabled ELSE $7 END,ssh_port=CASE WHEN ssh_settings_manual OR is_fixed OR NOT $8 OR $9=0 THEN ssh_port ELSE $9 END,ssh_enabled=CASE WHEN ssh_settings_manual OR is_fixed OR NOT $8 THEN ssh_enabled ELSE $10 END,name=COALESCE(NULLIF(name,''),$3),http_title=COALESCE(NULLIF($12,''),http_title),http_server=COALESCE(NULLIF($13,''),http_server),redirect_location=COALESCE(NULLIF($14,''),redirect_location),ssh_banner=COALESCE(NULLIF($15,''),ssh_banner),https_cert_subject=COALESCE(NULLIF($16,''),https_cert_subject) WHERE id=$1::uuid`, deviceID, host.ip, host.ip, v.Port > 0, updateWeb, webPort, webOpen, updateSSH, sshPort, sshOpen, v.Protocol, v.HTTPTitle, v.HTTPServer, v.RedirectLocation, v.SSHBanner, v.HTTPSCertSubject)
		}
		if err == nil && deviceID != "" {
			if created {
				a.recordDiscoveryEvent(ctx, deviceID, m.TaskID, "discovered", nil, map[string]any{"ip": v.IP, "mac": v.MAC})
			}
			if ipChanged {
				_, _ = a.db.ExecContext(ctx, `INSERT INTO device_ip_history(device_id,ip) VALUES($1::uuid,$2::inet)`, deviceID, v.IP)
				a.recordDiscoveryEvent(ctx, deviceID, m.TaskID, "ip_changed", map[string]any{"ip": currentIP}, map[string]any{"ip": canonicalIPAddress(v.IP)})
			}
			if !created && currentStatus != "online" {
				a.recordDiscoveryEvent(ctx, deviceID, m.TaskID, "online", map[string]any{"status": currentStatus}, map[string]any{"status": "online"})
			}
			for _, port := range taskPorts {
				result, exists := host.services[port]
				if !exists {
					continue
				}
				if isDiscoveredWebPort(port) {
					a.observeDiscoveredService(ctx, deviceID, m.TaskID, "web", result.Protocol, port)
				} else if port == 22 {
					a.observeDiscoveredService(ctx, deviceID, m.TaskID, "ssh", "ssh", port)
				}
			}
		}
	}
	completedScope := ""
	if scope.Valid {
		completedScope = scope.String
	}
	a.markDiscoveredServicesOffline(ctx, gatewayID, m.TaskID, completedScope, started)
	a.markDevicesOffline(ctx, gatewayID, m.TaskID, completedScope, started)
}

// failGatewayScan accepts an Agent error only for that Agent's own running
// task. A task id alone is not an authorization boundary between gateways.
func (a *app) failGatewayScan(ctx context.Context, gatewayID, taskID string) {
	if a.db == nil || gatewayID == "" || taskID == "" {
		return
	}
	_, _ = a.db.ExecContext(ctx, `UPDATE network_scan_tasks SET status='failed',finished_at=now() WHERE id=$1::uuid AND status='running' AND gateway_id=(SELECT id FROM gateways WHERE gateway_id=$2)`, taskID, gatewayID)
}

func canonicalIPAddress(value string) string {
	value = strings.TrimSpace(value)
	if ip, _, err := net.ParseCIDR(value); err == nil {
		return ip.String()
	}
	if ip := net.ParseIP(value); ip != nil {
		return ip.String()
	}
	return value
}

// saveScanResultHistory keeps a per-task snapshot separate from the mutable
// current device state. It is called in the transaction that marks the task
// completed, so a completed scan is always available for later inspection.
func (a *app) saveScanResultHistory(ctx context.Context, tx *sql.Tx, m scanResultMessage) error {
	type service struct {
		port                                                           int
		protocol, status, title, server, redirect, banner, certificate string
	}
	type host struct {
		ip, mac   string
		reachable bool
		services  map[int]service
	}
	hosts := map[string]*host{}
	for _, result := range m.Results {
		if net.ParseIP(result.IP) == nil || (!result.Open && !result.Reachable) || (result.Port != 0 && (result.Port < 1 || result.Port > 65535)) {
			continue
		}
		ip := canonicalIPAddress(result.IP)
		entry := hosts[ip]
		if entry == nil {
			entry = &host{ip: ip, services: map[int]service{}}
			hosts[ip] = entry
		}
		if result.MAC != "" {
			entry.mac = result.MAC
		}
		entry.reachable = entry.reachable || result.Reachable
		if result.Open && result.Port > 0 {
			entry.services[result.Port] = service{result.Port, result.Protocol, result.Status, result.HTTPTitle, result.HTTPServer, result.RedirectLocation, result.SSHBanner, result.HTTPSCertSubject}
		}
	}
	for _, item := range hosts {
		var hostID string
		if err := tx.QueryRowContext(ctx, `INSERT INTO network_scan_hosts(scan_task_id,ip,mac,reachable) VALUES($1::uuid,$2::inet,NULLIF($3,'')::macaddr,$4) RETURNING id::text`, m.TaskID, item.ip, item.mac, item.reachable).Scan(&hostID); err != nil {
			return err
		}
		for _, itemService := range item.services {
			if _, err := tx.ExecContext(ctx, `INSERT INTO network_scan_services(scan_host_id,port,protocol,status,http_title,http_server,redirect_location,ssh_banner,https_cert_subject) VALUES($1::uuid,$2,$3,$4,$5,$6,$7,$8,$9)`, hostID, itemService.port, itemService.protocol, itemService.status, itemService.title, itemService.server, itemService.redirect, itemService.banner, itemService.certificate); err != nil {
				return err
			}
		}
	}
	return nil
}

type agentConn struct {
	ws      *websocket.Conn
	writeMu sync.Mutex
}
type clientConn struct {
	receive func(tunnelMessage) error
}

// streamBridge ties one management-client stream to one Agent TCP stream.
// A stream id is only unique within a client WebSocket, therefore the map key
// also contains the gateway id.
type streamBridge struct {
	client         *clientConn
	agent          *agentConn
	gatewayID      string
	clientStreamID string
	agentStreamID  string
}
type app struct {
	db                *sql.DB
	redis             *redis.Client
	sshCipher         *sshCredentialCipher
	mu                sync.RWMutex
	memory            map[string]*Gateway
	conns             map[string]*agentConn
	streams           map[string]*streamBridge
	operatorTokens    map[string]loginSession
	proxyConfig       webProxyConfig
	sessionMu         sync.Mutex
	sessionUses       map[string]map[*sessionUse]struct{}
	terminalInputUses map[*terminalInputUse]struct{}
	webLeases         map[string]*webLease
	diagnostics       map[string]diagnosticWaiter
}

// tunnelMessage is shared by the management-side and Agent-side WebSocket
// control protocol. Agent links use WebSocket binary DATA.
type tunnelMessage struct {
	Type           string `json:"type"`
	GatewayID      string `json:"gatewayId,omitempty"`
	StreamID       string `json:"streamId,omitempty"`
	Host           string `json:"host,omitempty"`
	Target         string `json:"target,omitempty"`
	TargetType     string `json:"targetType,omitempty"`
	TaskID         string `json:"taskId,omitempty"`
	Scope          string `json:"scope,omitempty"`
	Port           int    `json:"port,omitempty"`
	DiagnosticType string `json:"diagnosticType,omitempty"`
	// Bytes is process-local only. TCP payloads are never JSON/Base64 encoded.
	Bytes           []byte   `json:"-"`
	Bound           bool     `json:"bound,omitempty"`
	AllowedNetworks []string `json:"allowedNetworks,omitempty"`
	Error           string   `json:"error,omitempty"`
	Open            bool     `json:"open,omitempty"`
	DurationMS      int64    `json:"durationMs,omitempty"`
	Ports           []int    `json:"ports,omitempty"`
}

func streamKey(gatewayID, streamID string) string { return gatewayID + "\x00" + streamID }

func newAgentStreamID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func writeJSONAgent(c *agentConn, v any) error {
	if c == nil || c.ws == nil {
		return errors.New("agent connection is unavailable")
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
	err := c.ws.WriteJSON(v)
	if err != nil {
		_ = c.ws.Close()
	}
	return err
}

func writeAgentData(c *agentConn, gatewayID, streamID string, data []byte) error {
	if c == nil || c.ws == nil {
		return errors.New("agent connection is unavailable")
	}
	frame, err := encodeTunnelBinary(streamID, data)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
	err = c.ws.WriteMessage(websocket.BinaryMessage, frame)
	if err != nil {
		_ = c.ws.Close()
	}
	return err
}

func writeJSONClient(c *clientConn, v any) error {
	if c == nil || c.receive == nil {
		return errors.New("session receiver is unavailable")
	}
	m, ok := v.(tunnelMessage)
	if !ok {
		return errors.New("invalid session message")
	}
	return c.receive(m)
}

func env(k, f string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return f
}
func (a *app) loadGateway(ctx context.Context, id string) (*Gateway, error) {
	if a.db == nil {
		a.mu.RLock()
		g, ok := a.memory[id]
		if !ok {
			a.mu.RUnlock()
			return nil, sql.ErrNoRows
		}
		cp := *g
		a.mu.RUnlock()
		return &cp, nil
	}
	var g Gateway
	var last sql.NullTime
	var cid, name sql.NullString
	err := a.db.QueryRowContext(ctx, `SELECT gateway_id,public_key,COALESCE(hostname,''),COALESCE(agent_version,''),COALESCE(kernel_version,''),COALESCE(lan_ip::text,''),COALESCE(reported_lan_cidr::text,''),status::text,name,canteen_id::text,last_heartbeat,COALESCE(uptime_seconds,0),COALESCE(cpu_percent,0),COALESCE(memory_total_bytes,0),COALESCE(memory_used_bytes,0) FROM gateways WHERE gateway_id=$1`, id).Scan(&g.GatewayID, &g.PublicKey, &g.Hostname, &g.AgentVersion, &g.KernelVersion, &g.LANIP, &g.ReportedLANCIDR, &g.Status, &name, &cid, &last, &g.UptimeSeconds, &g.CPUPercent, &g.MemoryTotalBytes, &g.MemoryUsedBytes)
	if err != nil {
		return nil, err
	}
	if name.Valid {
		g.Name = name.String
	}
	if cid.Valid {
		g.CanteenID = &cid.String
	}
	if last.Valid {
		g.LastHeartbeat = &last.Time
		g.LastSeen = &last.Time
		g.Connected = gatewayConnected(g.LastHeartbeat, time.Now())
	}
	rows, e := a.db.QueryContext(ctx, `SELECT cidr::text FROM gateway_allowed_networks WHERE gateway_id=(SELECT id FROM gateways WHERE gateway_id=$1) ORDER BY cidr`, id)
	if e == nil {
		defer rows.Close()
		for rows.Next() {
			var n string
			if rows.Scan(&n) == nil {
				g.AllowedNetworks = append(g.AllowedNetworks, n)
			}
		}
	}
	return &g, nil
}
func gatewayProofPayload(gatewayID, nonce string) []byte {
	return []byte("canteen-agent-auth-v1\n" + gatewayID + "\n" + nonce)
}

func decodeGatewayPublicKey(encoded string) (ed25519.PublicKey, error) {
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return nil, errors.New("publicKey must be a base64 Ed25519 public key")
	}
	return ed25519.PublicKey(key), nil
}

func (a *app) upsertRegister(ctx context.Context, m registerMessage) (*Gateway, error) {
	now := time.Now().UTC()
	if m.GatewayID == "" || m.PublicKey == "" {
		return nil, errors.New("gatewayId and publicKey are required")
	}
	if _, err := decodeGatewayPublicKey(m.PublicKey); err != nil {
		return nil, err
	}
	if a.db == nil {
		a.mu.Lock()
		g := a.memory[m.GatewayID]
		if g == nil {
			g = &Gateway{GatewayID: m.GatewayID, PublicKey: m.PublicKey, Status: "pending"}
			a.memory[m.GatewayID] = g
		} else if g.PublicKey != m.PublicKey {
			a.mu.Unlock()
			return nil, errors.New("gateway identity does not match enrolled public key")
		}
		g.Hostname = m.Hostname
		g.AgentVersion = m.AgentVersion
		g.KernelVersion = m.KernelVersion
		g.LANIP = m.LANIP
		g.ReportedLANCIDR = m.ReportedLANCIDR
		g.LastHeartbeat = &now
		g.LastSeen = &now
		g.UptimeSeconds, g.CPUPercent, g.MemoryTotalBytes, g.MemoryUsedBytes = m.UptimeSeconds, m.CPUPercent, m.MemoryTotalBytes, m.MemoryUsedBytes
		if g.Status == "offline" || g.Status == "pending" {
			g.Status = "online"
		}
		cp := *g
		a.mu.Unlock()
		return &cp, nil
	}
	result, e := a.db.ExecContext(ctx, `INSERT INTO gateways(gateway_id,public_key,hostname,agent_version,kernel_version,lan_ip,reported_lan_cidr,status,last_heartbeat,uptime_seconds,cpu_percent,memory_total_bytes,memory_used_bytes) VALUES($1,$2,$3,$4,$5,NULLIF($6,'')::inet,NULLIF($7,'')::cidr,'pending',now(),$8,$9,$10,$11) ON CONFLICT(gateway_id) DO UPDATE SET hostname=EXCLUDED.hostname,agent_version=EXCLUDED.agent_version,kernel_version=EXCLUDED.kernel_version,lan_ip=EXCLUDED.lan_ip,reported_lan_cidr=EXCLUDED.reported_lan_cidr,status=CASE WHEN gateways.deleted_at IS NOT NULL THEN 'pending' WHEN gateways.status='disabled' THEN gateways.status WHEN gateways.canteen_id IS NULL THEN 'pending' ELSE 'online' END,last_heartbeat=now(),uptime_seconds=EXCLUDED.uptime_seconds,cpu_percent=EXCLUDED.cpu_percent,memory_total_bytes=EXCLUDED.memory_total_bytes,memory_used_bytes=EXCLUDED.memory_used_bytes WHERE gateways.public_key=EXCLUDED.public_key`, m.GatewayID, m.PublicKey, m.Hostname, m.AgentVersion, m.KernelVersion, m.LANIP, m.ReportedLANCIDR, m.UptimeSeconds, m.CPUPercent, m.MemoryTotalBytes, m.MemoryUsedBytes)
	if e != nil {
		return nil, e
	}
	if affected, err := result.RowsAffected(); err != nil {
		return nil, err
	} else if affected == 0 {
		return nil, errors.New("gateway identity does not match enrolled public key")
	}
	_, _ = a.db.ExecContext(ctx, `INSERT INTO gateway_physical_registry(physical_id,public_key,last_authenticated_at) VALUES($1,$2,now()) ON CONFLICT(physical_id) DO UPDATE SET last_authenticated_at=now() WHERE gateway_physical_registry.public_key=EXCLUDED.public_key`, m.GatewayID, m.PublicKey)
	_, _ = a.db.ExecContext(ctx, `INSERT INTO gateway_registry_presence(gateway_id,status,last_heartbeat,reappeared_at,updated_at) SELECT id,CASE WHEN deleted_at IS NOT NULL OR canteen_id IS NULL THEN 'pending' ELSE 'online' END,now(),CASE WHEN deleted_at IS NOT NULL THEN now() ELSE NULL END,now() FROM gateways WHERE gateway_id=$1 ON CONFLICT(gateway_id) DO UPDATE SET status=EXCLUDED.status,last_heartbeat=now(),reappeared_at=COALESCE(EXCLUDED.reappeared_at,gateway_registry_presence.reappeared_at),updated_at=now()`, m.GatewayID)
	return a.loadGateway(ctx, m.GatewayID)
}
func (a *app) heartbeat(ctx context.Context, id string, m heartbeatMessage) (*Gateway, error) {
	now := time.Now().UTC()
	if a.db == nil {
		a.mu.Lock()
		g := a.memory[id]
		if g == nil {
			a.mu.Unlock()
			return nil, sql.ErrNoRows
		}
		g.LastHeartbeat = &now
		g.LastSeen = &now
		g.UptimeSeconds, g.CPUPercent, g.MemoryTotalBytes, g.MemoryUsedBytes = m.UptimeSeconds, m.CPUPercent, m.MemoryTotalBytes, m.MemoryUsedBytes
		if m.ReportedLANCIDR != "" {
			g.ReportedLANCIDR = m.ReportedLANCIDR
		}
		if g.Status == "offline" {
			g.Status = "pending"
		}
		cp := *g
		a.mu.Unlock()
		return &cp, nil
	}
	if _, e := a.db.ExecContext(ctx, `UPDATE gateways SET last_heartbeat=now(),status=CASE WHEN deleted_at IS NOT NULL THEN 'pending' WHEN status='disabled' THEN status WHEN canteen_id IS NULL THEN 'pending' ELSE 'online' END,uptime_seconds=$2,cpu_percent=$3,memory_total_bytes=$4,memory_used_bytes=$5,reported_lan_cidr=COALESCE(NULLIF($6,'')::cidr,reported_lan_cidr) WHERE gateway_id=$1`, id, m.UptimeSeconds, m.CPUPercent, m.MemoryTotalBytes, m.MemoryUsedBytes, m.ReportedLANCIDR); e != nil {
		return nil, e
	}
	_, _ = a.db.ExecContext(ctx, `INSERT INTO gateway_registry_presence(gateway_id,status,last_heartbeat,reappeared_at,updated_at) SELECT id,CASE WHEN deleted_at IS NOT NULL OR canteen_id IS NULL THEN 'pending' ELSE 'online' END,now(),CASE WHEN deleted_at IS NOT NULL THEN now() ELSE NULL END,now() FROM gateways WHERE gateway_id=$1 ON CONFLICT(gateway_id) DO UPDATE SET status=EXCLUDED.status,last_heartbeat=now(),reappeared_at=COALESCE(EXCLUDED.reappeared_at,gateway_registry_presence.reappeared_at),updated_at=now()`, id)
	return a.loadGateway(ctx, id)
}

func (a *app) markOffline(ctx context.Context, id string) {
	if id == "" {
		return
	}
	if a.db == nil {
		a.mu.Lock()
		if g := a.memory[id]; g != nil && g.Status != "disabled" {
			g.Status = "offline"
		}
		a.mu.Unlock()
		return
	}
	_, _ = a.db.ExecContext(ctx, `UPDATE gateways SET status='offline' WHERE gateway_id=$1 AND status <> 'disabled'`, id)
}
func (a *app) bind(ctx context.Context, id string, r bindRequest) (*Gateway, error) {
	if r.CanteenID == "" {
		return nil, errors.New("canteenId is required")
	}
	var err error
	if r.Name, err = normalizedGatewayName(r.Name, id); err != nil {
		return nil, err
	}
	if a.db == nil {
		a.mu.Lock()
		g := a.memory[id]
		if g == nil {
			a.mu.Unlock()
			return nil, sql.ErrNoRows
		}
		g.CanteenID = &r.CanteenID
		g.Name = r.Name
		g.Status = "online"
		g.AllowedNetworks = append([]string(nil), r.AllowedNetworks...)
		cp := *g
		a.mu.Unlock()
		a.pushAck(id, &cp)
		return &cp, nil
	}
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	tx, e := a.db.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	if e = lockTenantStructure(ctx, tx); e != nil {
		return nil, e
	}
	var dbid, oldCanteen, oldSchool, targetSchool string
	if e = tx.QueryRowContext(ctx, `SELECT g.id::text,COALESCE(g.canteen_id::text,''),COALESCE(c.school_id::text,'') FROM gateways g LEFT JOIN canteens c ON c.id=g.canteen_id WHERE g.gateway_id=$1 FOR UPDATE OF g`, id).Scan(&dbid, &oldCanteen, &oldSchool); e != nil {
		return nil, e
	}
	// FOR SHARE keeps the target department stable through the assignment. The
	// shared tenant structure lock above also covers the recursive delete path.
	if e = tx.QueryRowContext(ctx, `SELECT school_id::text FROM canteens WHERE id=$1::uuid AND deleted_at IS NULL AND state='active' FOR SHARE`, r.CanteenID).Scan(&targetSchool); e != nil {
		return nil, errors.New("target department is unavailable")
	}
	// A gateway row owns devices, SSH settings, and audit relationships. Moving
	// that row across organizations would expose all of those objects. Archive
	// the old *business* row under a generation-qualified logical id and create
	// a clean row for the same authenticated physical registry instead.
	if oldSchool != "" && oldSchool != targetSchool {
		archivedID := fmt.Sprintf("%s#archived#%d", id, time.Now().UTC().UnixNano())
		oldDBID := dbid
		if _, e = tx.ExecContext(ctx, `UPDATE gateways SET gateway_id=$2,status='offline',assignment_generation=assignment_generation+1 WHERE id=$1::uuid`, oldDBID, archivedID); e != nil {
			return nil, e
		}
		if e = tx.QueryRowContext(ctx, `INSERT INTO gateways(gateway_id,canteen_id,name,status,public_key,hostname,agent_version,kernel_version,lan_ip,reported_lan_cidr,last_heartbeat,uptime_seconds,cpu_percent,memory_total_bytes,memory_used_bytes,assignment_generation)
			SELECT $1,$2::uuid,NULLIF($3,''),'online',public_key,hostname,agent_version,kernel_version,lan_ip,reported_lan_cidr,last_heartbeat,uptime_seconds,cpu_percent,memory_total_bytes,memory_used_bytes,assignment_generation+1 FROM gateways WHERE id=$4::uuid RETURNING id::text`, id, r.CanteenID, r.Name, oldDBID).Scan(&dbid); e != nil {
			return nil, e
		}
		if _, e = tx.ExecContext(ctx, `DELETE FROM gateway_registry_presence WHERE gateway_id=$1::uuid`, oldDBID); e != nil {
			return nil, e
		}
		if _, e = tx.ExecContext(ctx, `INSERT INTO gateway_registry_presence(gateway_id,status,last_heartbeat,updated_at) VALUES($1::uuid,'online',now(),now())`, dbid); e != nil {
			return nil, e
		}
		if _, e = tx.ExecContext(ctx, `INSERT INTO gateway_assignment_history(gateway_id,school_id,canteen_id,generation,state) VALUES($1::uuid,$2::uuid,$3::uuid,1,'unbound')`, oldDBID, oldSchool, oldCanteen); e != nil {
			return nil, e
		}
	} else if _, e = tx.ExecContext(ctx, `UPDATE gateways SET canteen_id=$1::uuid,name=NULLIF($2,''),status='online',deleted_at=NULL,deleted_by=NULL WHERE id=$3::uuid`, r.CanteenID, r.Name, dbid); e != nil {
		return nil, e
	}
	if _, e = tx.ExecContext(ctx, `DELETE FROM gateway_allowed_networks WHERE gateway_id=$1::uuid`, dbid); e != nil {
		return nil, e
	}
	for _, n := range r.AllowedNetworks {
		if _, _, x := net.ParseCIDR(strings.TrimSpace(n)); x != nil {
			return nil, fmt.Errorf("invalid allowed network: %s", n)
		}
		if _, e = tx.ExecContext(ctx, `INSERT INTO gateway_allowed_networks(gateway_id,cidr) VALUES($1::uuid,$2::cidr)`, dbid, n); e != nil {
			return nil, e
		}
	}
	actor, _ := ctx.Value(principalKey{}).(loginSession)
	closed, e := revokeSessions(ctx, tx, "", actor.UserID, true, dbid)
	if e != nil {
		return nil, e
	}
	if _, e = tx.ExecContext(ctx, `INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,action,outcome,result,started_at,ended_at) SELECT NULLIF($1,'')::uuid,c.school_id,c.id,$2::uuid,'gateway_bind','success','bound',now(),now() FROM canteens c WHERE c.id=$3::uuid`, actor.UserID, dbid, r.CanteenID); e != nil {
		return nil, e
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	for _, session := range closed {
		a.cancelSessionLocked(session)
	}
	g, e := a.loadGateway(ctx, id)
	if e == nil {
		a.pushAck(id, g)
	}
	return g, e
}

func normalizedGatewayName(name, gatewayID string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = gatewayID
	}
	if utf8.RuneCountInString(name) > gatewayNameMaxLength {
		return "", fmt.Errorf("gateway name must be at most %d characters", gatewayNameMaxLength)
	}
	return name, nil
}

func normalizedAllowedNetworks(networks []string) ([]string, error) {
	seen := make(map[string]struct{}, len(networks))
	result := make([]string, 0, len(networks))
	for _, value := range networks {
		_, cidr, err := net.ParseCIDR(strings.TrimSpace(value))
		if err != nil {
			return nil, fmt.Errorf("invalid allowed network: %s", value)
		}
		canonical := cidr.String()
		if _, ok := seen[canonical]; ok {
			continue
		}
		seen[canonical] = struct{}{}
		result = append(result, canonical)
	}
	if len(result) == 0 {
		return nil, errors.New("at least one allowed network is required")
	}
	return result, nil
}

// updateGatewaySettings changes the display, allowed networks, and department
// atomically without changing the physical gateway's organization or lifecycle.
func (a *app) updateGatewaySettings(ctx context.Context, id string, r gatewaySettingsRequest) (*Gateway, error) {
	name, err := normalizedGatewayName(r.Name, id)
	if err != nil {
		return nil, err
	}
	networks, err := normalizedAllowedNetworks(r.AllowedNetworks)
	if err != nil {
		return nil, err
	}
	if r.CanteenID == "" {
		return nil, errors.New("canteenId is required")
	}
	if a.db == nil {
		a.mu.Lock()
		g := a.memory[id]
		if g == nil || g.CanteenID == nil {
			a.mu.Unlock()
			return nil, sql.ErrNoRows
		}
		g.CanteenID = &r.CanteenID
		g.Name, g.AllowedNetworks = name, networks
		copy := *g
		a.mu.Unlock()
		a.pushAck(id, &copy)
		return &copy, nil
	}
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = lockTenantStructure(ctx, tx); err != nil {
		return nil, err
	}
	var dbID, currentOrg, currentDepartment, targetOrg string
	if err = tx.QueryRowContext(ctx, `SELECT g.id::text,c.school_id::text,c.id::text FROM gateways g JOIN canteens c ON c.id=g.canteen_id WHERE g.gateway_id=$1 AND g.deleted_at IS NULL FOR UPDATE OF g`, id).Scan(&dbID, &currentOrg, &currentDepartment); err != nil {
		return nil, err
	}
	if err = tx.QueryRowContext(ctx, `SELECT school_id::text FROM canteens WHERE id=$1::uuid AND deleted_at IS NULL AND state='active' FOR SHARE`, r.CanteenID).Scan(&targetOrg); err != nil {
		return nil, errors.New("target department is unavailable")
	}
	if currentOrg != targetOrg {
		return nil, errors.New("gateway settings cannot move a gateway across organizations")
	}
	var oldNetworks []string
	rows, err := tx.QueryContext(ctx, `SELECT cidr::text FROM gateway_allowed_networks WHERE gateway_id=$1::uuid ORDER BY cidr`, dbID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var value string
		if err = rows.Scan(&value); err != nil {
			rows.Close()
			return nil, err
		}
		oldNetworks = append(oldNetworks, value)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	networksChanged := len(oldNetworks) != len(networks)
	if !networksChanged {
		for i := range networks {
			if oldNetworks[i] != networks[i] {
				networksChanged = true
				break
			}
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE gateways SET canteen_id=$1::uuid,name=$2 WHERE id=$3::uuid`, r.CanteenID, name, dbID); err != nil {
		return nil, err
	}
	if networksChanged {
		if _, err = tx.ExecContext(ctx, `DELETE FROM gateway_allowed_networks WHERE gateway_id=$1::uuid`, dbID); err != nil {
			return nil, err
		}
		for _, network := range networks {
			if _, err = tx.ExecContext(ctx, `INSERT INTO gateway_allowed_networks(gateway_id,cidr) VALUES($1::uuid,$2::cidr)`, dbID, network); err != nil {
				return nil, err
			}
		}
	}
	closed := []string{}
	if networksChanged || currentDepartment != r.CanteenID {
		actor, _ := ctx.Value(principalKey{}).(loginSession)
		if closed, err = revokeSessions(ctx, tx, "", actor.UserID, true, dbID); err != nil {
			return nil, err
		}
	}
	actor, _ := ctx.Value(principalKey{}).(loginSession)
	if _, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,action,outcome,result,started_at,ended_at) VALUES(NULLIF($1,'')::uuid,$2::uuid,$3::uuid,$4::uuid,'gateway_settings_update','success','updated',now(),now())`, actor.UserID, currentOrg, r.CanteenID, dbID); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	for _, session := range closed {
		a.cancelSessionLocked(session)
	}
	g, err := a.loadGateway(ctx, id)
	if err == nil {
		a.pushAck(id, g)
	}
	return g, err
}

// renameGateway intentionally changes only the display name. In particular it
// does not bind, unbind, acknowledge, or revoke active sessions.
func (a *app) renameGateway(ctx context.Context, id, name string) (*Gateway, error) {
	name, err := normalizedGatewayName(name, id)
	if err != nil {
		return nil, err
	}
	if a.db == nil {
		a.mu.Lock()
		g := a.memory[id]
		if g == nil {
			a.mu.Unlock()
			return nil, sql.ErrNoRows
		}
		g.Name = name
		cp := *g
		a.mu.Unlock()
		return &cp, nil
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var dbID string
	if err = tx.QueryRowContext(ctx, `SELECT id::text FROM gateways WHERE gateway_id=$1 FOR UPDATE`, id).Scan(&dbID); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE gateways SET name=$1 WHERE id=$2::uuid`, name, dbID); err != nil {
		return nil, err
	}
	actor, _ := ctx.Value(principalKey{}).(loginSession)
	if _, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,action,outcome,result,started_at,ended_at)
		SELECT NULLIF($1,'')::uuid,c.school_id,g.canteen_id,g.id,'gateway_name_update','success',$3,now(),now()
		FROM gateways g LEFT JOIN canteens c ON c.id=g.canteen_id WHERE g.id=$2::uuid`, actor.UserID, dbID, name); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return a.loadGateway(ctx, id)
}

func (a *app) gatewayName(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPut {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !a.requireAdmin(w, r) {
		return
	}
	var body gatewayNameRequest
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	g, err := a.renameGateway(r.Context(), id, body.Name)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	jsonOut(w, g)
}

// unbind preserves devices, connection settings, and allowed networks for a later rebind.
func (a *app) unbind(ctx context.Context, id string) (*Gateway, error) {
	if a.db == nil {
		a.mu.Lock()
		g := a.memory[id]
		if g == nil {
			a.mu.Unlock()
			return nil, sql.ErrNoRows
		}
		g.CanteenID = nil
		cp := *g
		a.mu.Unlock()
		a.pushAck(id, &cp)
		return &cp, nil
	}
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var dbid string
	var canteenID sql.NullString
	if err = tx.QueryRowContext(ctx, `SELECT id::text,canteen_id::text FROM gateways WHERE gateway_id=$1 FOR UPDATE`, id).Scan(&dbid, &canteenID); err != nil {
		return nil, err
	}
	closed := []string{}
	if canteenID.Valid {
		actor, _ := ctx.Value(principalKey{}).(loginSession)
		if closed, err = revokeSessions(ctx, tx, "", actor.UserID, true, dbid); err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,action,outcome,result,started_at,ended_at) SELECT NULLIF($1,'')::uuid,c.school_id,c.id,$2::uuid,'gateway_unbind','success','unbound',now(),now() FROM canteens c WHERE c.id=$3::uuid`, actor.UserID, dbid, canteenID.String); err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE gateways SET canteen_id=NULL WHERE id=$1::uuid`, dbid); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	for _, session := range closed {
		a.cancelSessionLocked(session)
	}
	g, err := a.loadGateway(ctx, id)
	if err == nil {
		a.pushAck(id, g)
	}
	return g, err
}
func (a *app) pushAck(id string, g *Gateway) {
	a.mu.RLock()
	c := a.conns[id]
	a.mu.RUnlock()
	if c != nil {
		_ = writeJSONAgent(c, map[string]any{"type": "ACK", "bound": g.CanteenID != nil, "gatewayId": id, "allowedNetworks": g.AllowedNetworks})
	}
}

// relayAgentMessage forwards a response produced by an Agent to the
// management client that owns the corresponding stream. It is called only by
// the Agent read loop, so a stale Agent connection can never steal a stream
// from a newer connection.
func (a *app) relayAgentMessage(gatewayID string, m tunnelMessage) {
	if m.StreamID == "" {
		return
	}
	key := streamKey(gatewayID, m.StreamID)
	a.mu.RLock()
	b := a.streams[key]
	a.mu.RUnlock()
	if b == nil || b.agent == nil {
		return
	}
	m.GatewayID = gatewayID
	m.StreamID = b.clientStreamID
	if err := writeJSONClient(b.client, m); err != nil {
		// The client is gone; remove only this bridge. The Agent loop will
		// receive the subsequent CLOSE/disconnect and clean its own socket.
		if a.removeBridge(key, b) {
			_ = writeJSONAgent(b.agent, tunnelMessage{Type: "CLOSE", GatewayID: gatewayID, StreamID: b.agentStreamID})
		}
		return
	}
	if m.Type == "OPEN_ERROR" || m.Type == "CLOSE" {
		a.removeBridge(key, b)
	}
}

func (a *app) removeBridge(key string, want *streamBridge) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if cur := a.streams[key]; cur == want {
		delete(a.streams, key)
		return true
	}
	return false
}

// cleanupAgentStreams closes all management sockets whose streams depended on
// an Agent connection. The close frame is best effort; map removal is always
// performed so a reconnect cannot inherit stale streams.
func (a *app) cleanupAgentStreams(ac *agentConn, gatewayID string) {
	a.mu.Lock()
	type staleBridge struct {
		key string
		b   *streamBridge
	}
	bridges := make([]staleBridge, 0)
	for key, b := range a.streams {
		if b != nil && b.agent == ac {
			delete(a.streams, key)
			bridges = append(bridges, staleBridge{key: key, b: b})
		}
	}
	a.mu.Unlock()
	for _, stale := range bridges {
		_ = writeJSONClient(stale.b.client, tunnelMessage{Type: "CLOSE", GatewayID: gatewayID, StreamID: stale.b.clientStreamID})
	}
}

func (a *app) auth(w http.ResponseWriter, r *http.Request) bool {
	return a.authenticate(w, r, false)
}

// authSession uses the same HttpOnly session cookie as management requests.
// Browser session WebSockets must never receive credentials through URL parameters.
func (a *app) authSession(w http.ResponseWriter, r *http.Request) bool {
	return a.authenticate(w, r, false)
}

func (a *app) loadValidatedLogin(ctx context.Context, tokenID string) (loginSession, bool, error) {
	p, ok, err := a.loadLogin(ctx, tokenID)
	if err != nil || !ok || a.db == nil {
		return p, ok, err
	}
	var currentVersion int
	err = a.db.QueryRowContext(ctx, `SELECT role,auth_version FROM users WHERE id::text=$1 AND NOT disabled AND deleted_at IS NULL`, p.UserID).Scan(&p.Role, &currentVersion)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && currentVersion != p.Version) {
		a.forgetLogin(ctx, tokenID)
		return loginSession{}, false, nil
	}
	if err != nil {
		return loginSession{}, false, err
	}
	return p, true, nil
}

func (a *app) authenticate(w http.ResponseWriter, r *http.Request, allowQuery bool) bool {
	c, err := r.Cookie("remote_ops_session")
	if err != nil || strings.TrimSpace(c.Value) == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	p, ok, err := a.loadValidatedLogin(r.Context(), credentialHash(c.Value))
	if err != nil {
		http.Error(w, "authentication unavailable", http.StatusServiceUnavailable)
		return false
	}
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	*r = *r.WithContext(context.WithValue(r.Context(), principalKey{}, p))
	return true
}

func (a *app) requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	if !a.auth(w, r) {
		return false
	}
	if a.db == nil {
		// The in-memory mode is used only by the standalone/test server; it has
		// no users table from which platform_admin can be resolved.
		if principal(r).Role == "admin" {
			return true
		}
		http.Error(w, "platform administrator role required", http.StatusForbidden)
		return false
	}
	var platform bool
	if err := a.db.QueryRowContext(r.Context(), `SELECT platform_admin AND NOT disabled AND deleted_at IS NULL FROM users WHERE id::text=$1 AND auth_version=$2`, principal(r).UserID, principal(r).Version).Scan(&platform); err != nil {
		http.Error(w, "authorization unavailable", http.StatusServiceUnavailable)
		return false
	}
	if platform {
		return true
	}
	http.Error(w, "platform administrator role required", http.StatusForbidden)
	return false
}
func jsonOut(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
func (a *app) list(w http.ResponseWriter, r *http.Request) {
	if !a.auth(w, r) {
		return
	}
	ctx := r.Context()
	if a.db == nil {
		a.mu.RLock()
		out := make([]*Gateway, 0, len(a.memory))
		for _, g := range a.memory {
			cp := *g
			out = append(out, &cp)
		}
		a.mu.RUnlock()
		jsonOut(w, out)
		return
	}
	p := principal(r)
	pending := strings.HasSuffix(r.URL.Path, "/pending")
	if pending {
		// Pending inventory is a platform-wide physical registry.  It includes
		// unbound rows (which have no tenant join) and deleted rows that have
		// reappeared, so it must never be filtered through tenantGatewayAllowed.
		// Keep the endpoint itself platform-only rather than silently returning an
		// empty list to a tenant administrator.
		var platform bool
		if err := a.db.QueryRowContext(ctx, `SELECT platform_admin AND NOT disabled AND deleted_at IS NULL FROM users WHERE id::text=$1`, p.UserID).Scan(&platform); err != nil && !errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "tenant authorization unavailable", http.StatusServiceUnavailable)
			return
		}
		if !platform {
			http.Error(w, "platform administrator role required", http.StatusForbidden)
			return
		}
	}
	rows, e := a.db.QueryContext(ctx, `SELECT g.gateway_id,g.deleted_at IS NOT NULL
		FROM gateways g LEFT JOIN gateway_registry_presence presence ON presence.gateway_id=g.id
		WHERE (NOT $1 AND g.deleted_at IS NULL)
		   OR ($1 AND (
			(g.deleted_at IS NULL AND g.canteen_id IS NULL)
			OR (g.deleted_at IS NOT NULL AND presence.status='pending' AND presence.reappeared_at IS NOT NULL AND presence.reappeared_at>=g.deleted_at)
		)) ORDER BY g.created_at DESC`, pending)
	if e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	defer rows.Close()
	out := []*Gateway{}
	for rows.Next() {
		var id string
		var deleted bool
		if rows.Scan(&id, &deleted) == nil {
			// The pending endpoint was authorized above.  For the regular list,
			// retain the existing tenant boundary for every active gateway.
			view := pending
			if !pending && !deleted {
				view, _ = a.tenantGatewayAllowed(ctx, p.UserID, id, "gateway.read")
			}
			if !view {
				continue
			}
			operate := false
			if !deleted {
				operate, _ = a.tenantGatewayAllowed(ctx, p.UserID, id, "gateway.scan")
			}
			if g, x := a.loadGateway(ctx, id); x == nil {
				g.CanScan = operate && g.Status == "online" && g.CanteenID != nil
				out = append(out, g)
			}
		}
	}
	jsonOut(w, out)
}
func (a *app) ws(w http.ResponseWriter, r *http.Request) {
	// Native Agents do not send a browser Origin header. Reject browser-originated connection attempts before authentication.
	u := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return r.Header.Get("Origin") == "" }}
	c, e := u.Upgrade(w, r, nil)
	if e != nil {
		return
	}
	defer c.Close()
	c.SetReadLimit(2 << 20)
	var id string
	var pending *registerMessage
	var pendingNonce string
	var pendingUntil time.Time
	ac := &agentConn{ws: c}
	defer func() {
		if id != "" {
			wasCurrent := false
			a.mu.Lock()
			if cur := a.conns[id]; cur == ac {
				delete(a.conns, id)
				wasCurrent = true
			}
			a.mu.Unlock()
			if wasCurrent {
				a.markOffline(context.Background(), id)
			}
			a.cleanupAgentStreams(ac, id)
		}
	}()
	for {
		kind, payload, readErr := c.ReadMessage()
		if readErr != nil {
			return
		}
		if kind == websocket.BinaryMessage {
			if id == "" {
				return
			}
			streamID, data, frameErr := decodeTunnelBinary(payload)
			if frameErr != nil {
				return
			}
			a.relayAgentMessage(id, tunnelMessage{Type: "DATA", StreamID: streamID, Bytes: data})
			continue
		}
		if kind != websocket.TextMessage {
			return
		}
		var raw map[string]any
		if e = json.Unmarshal(payload, &raw); e != nil {
			return
		}
		typ, _ := raw["type"].(string)
		switch typ {
		case "REGISTER":
			if id != "" {
				_ = writeJSONAgent(ac, gatewayAuthMessage{Type: "ERROR", Error: "gateway is already authenticated"})
				return
			}
			b, _ := json.Marshal(raw)
			var m registerMessage
			if e = json.Unmarshal(b, &m); e != nil {
				return
			}
			if m.GatewayID == "" || m.PublicKey == "" {
				_ = writeJSONAgent(ac, gatewayAuthMessage{Type: "ERROR", Error: "gatewayId and publicKey are required"})
				return
			}
			if _, x := decodeGatewayPublicKey(m.PublicKey); x != nil {
				_ = writeJSONAgent(ac, gatewayAuthMessage{Type: "ERROR", Error: x.Error()})
				return
			}
			nonceBytes := make([]byte, 32)
			if _, x := rand.Read(nonceBytes); x != nil {
				return
			}
			pending = &m
			pendingNonce = base64.RawURLEncoding.EncodeToString(nonceBytes)
			pendingUntil = time.Now().Add(30 * time.Second)
			if writeJSONAgent(ac, gatewayAuthMessage{Type: "CHALLENGE", GatewayID: m.GatewayID, Nonce: pendingNonce}) != nil {
				return
			}
		case "PROOF":
			if id != "" || pending == nil || time.Now().After(pendingUntil) {
				_ = writeJSONAgent(ac, gatewayAuthMessage{Type: "ERROR", Error: "registration challenge is missing or expired"})
				return
			}
			b, _ := json.Marshal(raw)
			var proof gatewayAuthMessage
			if json.Unmarshal(b, &proof) != nil || proof.GatewayID != pending.GatewayID || proof.Nonce != pendingNonce {
				_ = writeJSONAgent(ac, gatewayAuthMessage{Type: "ERROR", Error: "registration proof does not match challenge"})
				return
			}
			publicKey, x := decodeGatewayPublicKey(pending.PublicKey)
			if x != nil {
				return
			}
			signature, x := base64.StdEncoding.DecodeString(proof.Signature)
			if x != nil || len(signature) != ed25519.SignatureSize || !ed25519.Verify(publicKey, gatewayProofPayload(proof.GatewayID, proof.Nonce), signature) {
				_ = writeJSONAgent(ac, gatewayAuthMessage{Type: "ERROR", Error: "invalid gateway identity proof"})
				return
			}
			g, x := a.upsertRegister(r.Context(), *pending)
			if x != nil {
				_ = writeJSONAgent(ac, gatewayAuthMessage{Type: "ERROR", Error: x.Error()})
				return
			}
			id = pending.GatewayID
			pending = nil
			pendingNonce = ""
			a.mu.Lock()
			previous := a.conns[id]
			a.conns[id] = ac
			a.mu.Unlock()
			if previous != nil && previous != ac {
				_ = previous.ws.Close()
			}
			a.pushAck(id, g)
		case "HEARTBEAT":
			if id == "" {
				_ = writeJSONAgent(ac, gatewayAuthMessage{Type: "ERROR", Error: "gateway is not authenticated"})
				return
			}
			b, _ := json.Marshal(raw)
			var heartbeat heartbeatMessage
			if json.Unmarshal(b, &heartbeat) != nil {
				return
			}
			g, x := a.heartbeat(r.Context(), id, heartbeat)
			if x != nil {
				return
			}
			a.pushAck(id, g)
		case "OPEN_OK", "OPEN_ERROR", "CLOSE":
			// Agent responses are relayed to the management WebSocket that
			// opened the stream. The gateway id from the frame is ignored when
			// the registered connection already has an id, preventing spoofing.
			if id != "" {
				b, _ := json.Marshal(raw)
				var m tunnelMessage
				if json.Unmarshal(b, &m) == nil {
					a.relayAgentMessage(id, m)
				}
			}
		case "SCAN_RESULT":
			if id != "" {
				b, _ := json.Marshal(raw)
				var m scanResultMessage
				if json.Unmarshal(b, &m) == nil {
					a.saveScanResult(r.Context(), id, m)
				}
			}
		case "SCAN_ERROR":
			if id != "" {
				if task, ok := raw["taskId"].(string); ok && a.db != nil {
					a.failGatewayScan(r.Context(), id, task)
				}
			}
		case "DIAG_RESULT":
			if id != "" {
				b, _ := json.Marshal(raw)
				var m tunnelMessage
				if json.Unmarshal(b, &m) == nil && m.TaskID != "" {
					a.mu.RLock()
					waiter, ok := a.diagnostics[m.TaskID]
					a.mu.RUnlock()
					if ok && waiter.gatewayID == id {
						select {
						case waiter.result <- diagnosticResult{Host: m.Host, Port: m.Port, Type: m.DiagnosticType, Open: m.Open, DurationMS: m.DurationMS, Error: m.Error}:
						default:
						}
					}
				}
			}
		}
	}
}
func main() {
	ctx := context.Background()
	a := &app{memory: map[string]*Gateway{}, conns: map[string]*agentConn{}, streams: map[string]*streamBridge{}, operatorTokens: map[string]loginSession{}, diagnostics: map[string]diagnosticWaiter{}}
	var cipherErr error
	a.sshCipher, cipherErr = newSSHCredentialCipher()
	if cipherErr != nil {
		log.Fatal(cipherErr)
	}
	var err error
	a.proxyConfig, err = readWebProxyConfig()
	if err != nil {
		log.Fatal(err)
	}
	if d := strings.TrimSpace(os.Getenv("DATABASE_URL")); d != "" {
		db, e := sql.Open("pgx", d)
		if e == nil {
			db.SetMaxOpenConns(20)
			db.SetMaxIdleConns(5)
			for attempt := 0; attempt < 15; attempt++ {
				if e = db.PingContext(ctx); e == nil {
					break
				}
				log.Printf("postgres not ready (attempt %d/15): %v", attempt+1, e)
				time.Sleep(2 * time.Second)
			}
			if e == nil {
				a.db = db
				if err := migrate(ctx, db); err != nil {
					log.Fatalf("database migration failed: %v", err)
				}
				for _, q := range []string{`CREATE INDEX IF NOT EXISTS idx_gateways_status ON gateways(status)`, `CREATE INDEX IF NOT EXISTS idx_devices_gateway_ip ON devices(gateway_id,current_ip,web_port)`, `CREATE INDEX IF NOT EXISTS idx_scan_tasks_gateway_created ON network_scan_tasks(gateway_id,created_at DESC)`, `CREATE INDEX IF NOT EXISTS idx_sessions_status_expiry ON remote_sessions(status,expires_at)`, `CREATE INDEX IF NOT EXISTS idx_audit_created ON audit_logs(created_at DESC)`} {
					if _, x := db.ExecContext(ctx, q); x != nil {
						log.Printf("index migration: %v", x)
					}
				}
				log.Println("postgres connected")
			} else {
				db.Close()
				log.Fatalf("configured postgres unavailable: %v", e)
			}
		} else {
			log.Fatalf("invalid database configuration: %v", e)
		}
	}
	a.bootstrapAdmin(ctx)
	if u := os.Getenv("REDIS_URL"); u != "" {
		if o, e := redis.ParseURL(u); e == nil {
			a.redis = redis.NewClient(o)
			if e = a.redis.Ping(ctx).Err(); e != nil {
				log.Printf("redis unavailable: %v", e)
			}
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		pgOK := a.db != nil && a.db.PingContext(ctx) == nil
		redisOK := false
		if a.redis != nil {
			redisOK = a.redis.Ping(ctx).Err() == nil
		}
		w.Header().Set("Content-Type", "application/json")
		if !pgOK || !redisOK {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		jsonOut(w, healthzPayload(pgOK, redisOK))
	})
	mux.HandleFunc("/admin", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, "/web/admin.html")
	})
	mux.HandleFunc("/admin/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, "/web/admin.html")
	})
	mux.HandleFunc("/admin-ui.css", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "/web/admin-ui.css") })
	mux.HandleFunc("/scrollbars.css", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "/web/scrollbars.css") })
	mux.HandleFunc("/select-ui.css", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "/web/select-ui.css") })
	mux.HandleFunc("/select-ui.js", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "/web/select-ui.js") })
	mux.HandleFunc("/terminal.html", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "/web/terminal.html") })
	mux.HandleFunc("/terminal-config/", a.terminalConfig)
	mux.HandleFunc("/api/v1/terminal-config/", a.terminalConfig)
	mux.HandleFunc("/api/v1/admin/terminal-updates", a.adminTerminalUpdates)
	mux.HandleFunc("/api/v1/admin/terminal-updates/", a.adminTerminalUpdates)
	mux.HandleFunc("/api/v1/terminal-updates/", a.publicTerminalUpdates)
	mux.HandleFunc("/sftp.html", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "/web/sftp.html") })
	mux.HandleFunc("/auth.js", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "/web/auth.js") })
	mux.HandleFunc("/time.js", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "/web/time.js") })
	mux.HandleFunc("/host-trust.js", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "/web/host-trust.js") })
	mux.HandleFunc("/vendor/xterm/xterm.js", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "/web/vendor/xterm/xterm.js") })
	mux.HandleFunc("/vendor/xterm/xterm.css", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "/web/vendor/xterm/xterm.css") })
	mux.HandleFunc("/agent/connect", a.ws)
	mux.HandleFunc("/api/v1/auth/login", a.login)
	mux.HandleFunc("/api/v1/auth/logout", a.logout)
	mux.HandleFunc("/api/v1/auth/me", a.me)
	mux.HandleFunc("/api/v1/auth/activity", a.activity)
	mux.HandleFunc("/api/v1/users", a.users)
	mux.HandleFunc("/api/v1/users/", a.userDetail)
	mux.HandleFunc("/api/v1/platform-administrators", a.platformAdministrators)
	mux.HandleFunc("/api/v1/platform-administrators/", a.platformAdministratorDetail)
	mux.HandleFunc("/api/v1/accounts", a.tenantAccounts)
	mux.HandleFunc("/api/v1/ssh-identities", a.sshIdentities)
	mux.HandleFunc("/api/v1/ssh-identities/", func(w http.ResponseWriter, r *http.Request) {
		a.sshIdentityDetail(w, r, strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/ssh-identities/"), "/"))
	})
	mux.HandleFunc("/api/v1/schools", a.schools)
	mux.HandleFunc("/api/v1/canteens", a.canteens)
	mux.HandleFunc("/api/v1/organization-directory", a.tenantOrganizationDirectory)
	mux.HandleFunc("/api/v1/organizations", a.tenantOrganizations)
	mux.HandleFunc("/api/v1/trash/organizations", a.tenantOrganizationTrash)
	mux.HandleFunc("/api/v1/organizations/", func(w http.ResponseWriter, r *http.Request) {
		p := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/organizations/"), "/")
		if strings.Contains(p, "/trash/") {
			parts := strings.SplitN(p, "/trash/", 2)
			bits := strings.Split(strings.Trim(parts[1], "/"), "/")
			if len(bits) == 3 && bits[2] == "restore" {
				a.tenantTrashRestore(w, r, parts[0], bits[0], bits[1])
				return
			}
			if len(bits) == 3 && bits[2] == "purge" {
				a.tenantTrashPurge(w, r, parts[0], bits[0], bits[1])
				return
			}
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(p, "/trash") {
			org := strings.TrimSuffix(p, "/trash")
			if r.URL.Query().Get("kind") == "gateway" {
				a.tenantGatewayTrashList(w, r, org)
			} else {
				a.tenantTrash(w, r, org)
			}
			return
		}
		if strings.HasSuffix(p, "/restore") {
			a.tenantTrashOrganization(w, r, strings.TrimSuffix(p, "/restore"), true)
			return
		}
		if strings.HasSuffix(p, "/purge") {
			a.tenantTrashOrganizationPurge(w, r, strings.TrimSuffix(p, "/purge"))
			return
		}
		if strings.Contains(p, "/roles/") {
			parts := strings.SplitN(p, "/roles/", 2)
			a.tenantRoleDetail(w, r, parts[0], parts[1])
			return
		}
		if strings.HasSuffix(p, "/members/new-account") {
			a.tenantCreateMemberAccount(w, r, strings.TrimSuffix(p, "/members/new-account"))
			return
		}
		if strings.HasSuffix(p, "/my-role-summary") {
			a.tenantMyRoleSummary(w, r, strings.TrimSuffix(p, "/my-role-summary"))
			return
		}
		if strings.Contains(p, "/members/") && strings.HasSuffix(p, "/password") {
			parts := strings.SplitN(strings.TrimSuffix(p, "/password"), "/members/", 2)
			a.tenantResetMemberPassword(w, r, parts[0], parts[1])
			return
		}
		if strings.Contains(p, "/members/") {
			parts := strings.SplitN(p, "/members/", 2)
			a.tenantMemberDetail(w, r, parts[0], parts[1])
			return
		}
		if strings.HasSuffix(p, "/departments") {
			a.tenantDepartments(w, r, strings.TrimSuffix(p, "/departments"))
			return
		}
		if strings.HasSuffix(p, "/members") {
			a.tenantMembers(w, r, strings.TrimSuffix(p, "/members"))
			return
		}
		if strings.HasSuffix(p, "/roles") {
			a.tenantRoles(w, r, strings.TrimSuffix(p, "/roles"))
			return
		}
		if !strings.Contains(p, "/") {
			a.tenantOrganizationDetail(w, r, p)
			return
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("/api/v1/departments/", func(w http.ResponseWriter, r *http.Request) {
		p := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/departments/"), "/")
		if strings.HasSuffix(p, "/move") {
			if r.Method != http.MethodPost {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			r.Method = http.MethodPatch
			a.tenantDepartmentDetail(w, r, strings.TrimSuffix(p, "/move"), false)
			return
		}
		if strings.HasSuffix(p, "/restore") {
			a.tenantDepartmentDetail(w, r, strings.TrimSuffix(p, "/restore"), true)
			return
		}
		a.tenantDepartmentDetail(w, r, p, false)
	})
	mux.HandleFunc("/api/v1/canteens/", func(w http.ResponseWriter, r *http.Request) {
		p := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/canteens/"), "/")
		if strings.HasSuffix(p, "/operations") {
			a.canteenOperations(w, r, strings.TrimSuffix(p, "/operations"))
			return
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("/api/v1/devices", a.devices)
	mux.HandleFunc("/api/v1/sessions", a.sessions)
	mux.HandleFunc("/api/v1/sessions/", a.closeSession)
	mux.HandleFunc("/api/v1/audits", a.audits)
	mux.HandleFunc("/api/v1/ssh-host-trust/confirm", a.confirmSSHHostTrust)
	mux.HandleFunc("/api/v1/ssh-host-trust/sessions/", func(w http.ResponseWriter, r *http.Request) {
		a.sshHostTrustSession(w, r, strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/ssh-host-trust/sessions/"), "/"))
	})
	mux.HandleFunc("/api/v1/devices/", func(w http.ResponseWriter, r *http.Request) {
		p := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/devices/"), "/")
		if strings.HasSuffix(p, "/ssh-host-trust") {
			a.sshHostTrustSettings(w, r, strings.TrimSuffix(p, "/ssh-host-trust"), false)
			return
		}
		if strings.HasSuffix(p, "/name") {
			if r.Method != http.MethodPut {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			a.renameFixedDevice(w, r, strings.TrimSuffix(p, "/name"))
			return
		}
		if strings.HasSuffix(p, "/unfix") {
			if r.Method != http.MethodPost {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			a.unfixDevice(w, r, strings.TrimSuffix(p, "/unfix"))
			return
		}
		if strings.HasSuffix(p, "/fix") {
			if r.Method != http.MethodPost {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			a.fixDevice(w, r, strings.TrimSuffix(p, "/fix"))
			return
		}
		if strings.HasSuffix(p, "/ssh-settings") {
			a.deviceSSHSettings(w, r, strings.TrimSuffix(p, "/ssh-settings"))
			return
		}
		if strings.HasSuffix(p, "/service-settings") {
			a.deviceServiceSettings(w, r, strings.TrimSuffix(p, "/service-settings"))
			return
		}
		if strings.HasSuffix(p, "/web-settings") {
			a.deviceWebSettings(w, r, strings.TrimSuffix(p, "/web-settings"))
			return
		}
		if r.Method == http.MethodPut {
			a.updateDeviceMetadata(w, r, p)
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		a.deviceDetail(w, r)
	})
	mux.HandleFunc("/api/v1/scans", a.scans)
	mux.HandleFunc("/api/v1/scans/", func(w http.ResponseWriter, r *http.Request) {
		path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/scans/"), "/")
		if strings.HasSuffix(path, "/results") {
			a.scanResults(w, r, strings.TrimSuffix(path, "/results"))
			return
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("/api/v1/gateways/", func(w http.ResponseWriter, r *http.Request) {
		p := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/gateways/"), "/")
		if r.Method == http.MethodDelete && !strings.Contains(p, "/") {
			a.platformGatewayTrash(w, r, p)
			return
		}
		if strings.HasSuffix(p, "/ssh-host-trust") {
			a.sshHostTrustSettings(w, r, strings.TrimSuffix(p, "/ssh-host-trust"), true)
			return
		}
		// The former browser-managed TCP tunnel is intentionally gone. Keep an
		// explicit 404 here so stale callers cannot mistake this for a usable
		// transport endpoint.
		if strings.HasSuffix(p, "/tunnel") {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(p, "/trash") {
			a.tenantGatewayTrash(w, r, strings.TrimSuffix(p, "/trash"))
			return
		}
		if strings.HasSuffix(p, "/restore") {
			a.tenantGatewayRestore(w, r, strings.TrimSuffix(p, "/restore"))
			return
		}
		if strings.HasSuffix(p, "/purge") {
			a.tenantGatewayPurge(w, r, strings.TrimSuffix(p, "/purge"))
			return
		}
		if strings.HasSuffix(p, "/self-ssh") {
			a.gatewaySelfSSH(w, r, strings.TrimSuffix(p, "/self-ssh"))
			return
		}
		if strings.HasSuffix(p, "/ssh-settings") {
			a.gatewaySSHSettings(w, r, strings.TrimSuffix(p, "/ssh-settings"))
			return
		}
		if strings.HasSuffix(p, "/temporary-sessions") {
			a.temporarySession(w, r, strings.TrimSuffix(p, "/temporary-sessions"))
			return
		}
		if strings.HasSuffix(p, "/diagnostics") {
			a.diagnoseGateway(w, r, strings.TrimSuffix(p, "/diagnostics"))
			return
		}
		if strings.HasSuffix(p, "/name") && r.Method == http.MethodPut {
			a.gatewayName(w, r, strings.TrimSuffix(p, "/name"))
			return
		}
		if !a.auth(w, r) {
			return
		}
		if strings.HasSuffix(p, "/bind") && r.Method == http.MethodPost {
			if !a.auth(w, r) || a.db == nil {
				return
			}
			id := strings.TrimSuffix(p, "/bind")
			var b bindRequest
			if json.NewDecoder(r.Body).Decode(&b) != nil {
				http.Error(w, "invalid json", 400)
				return
			}
			var targetOrg, existingOrg string
			if err := a.db.QueryRowContext(r.Context(), `SELECT school_id::text FROM canteens WHERE id=$1::uuid AND deleted_at IS NULL AND state='active'`, b.CanteenID).Scan(&targetOrg); err != nil {
				http.Error(w, "target department is unavailable", 400)
				return
			}
			allowed, err := a.tenantOperationAllowed(r.Context(), principal(r).UserID, targetOrg, b.CanteenID, "gateway.bind")
			if err != nil {
				http.Error(w, "tenant authorization unavailable", 503)
				return
			}
			if !allowed {
				http.Error(w, "gateway binding access denied", 403)
				return
			}
			_ = a.db.QueryRowContext(r.Context(), `SELECT COALESCE(c.school_id::text,'') FROM gateways g LEFT JOIN canteens c ON c.id=g.canteen_id WHERE g.gateway_id=$1`, id).Scan(&existingOrg)
			var platform bool
			_ = a.db.QueryRowContext(r.Context(), `SELECT platform_admin AND NOT disabled AND deleted_at IS NULL FROM users WHERE id::text=$1`, principal(r).UserID).Scan(&platform)
			if existingOrg != "" && existingOrg != targetOrg && !platform {
				http.Error(w, "only a platform administrator may move a physical registry between organizations", 403)
				return
			}
			g, e := a.bind(r.Context(), id, b)
			if errors.Is(e, sql.ErrNoRows) {
				http.NotFound(w, r)
				return
			}
			if e != nil {
				http.Error(w, e.Error(), 400)
				return
			}
			jsonOut(w, g)
			return
		}
		if strings.HasSuffix(p, "/settings") && r.Method == http.MethodPut {
			id := strings.TrimSuffix(p, "/settings")
			var body gatewaySettingsRequest
			if json.NewDecoder(r.Body).Decode(&body) != nil {
				http.Error(w, "invalid json", http.StatusBadRequest)
				return
			}
			allowed, err := a.tenantGatewayAllowed(r.Context(), principal(r).UserID, id, "gateway.bind")
			if err != nil {
				http.Error(w, "tenant authorization unavailable", http.StatusServiceUnavailable)
				return
			}
			if !allowed {
				http.Error(w, "gateway settings access denied", http.StatusForbidden)
				return
			}
			var targetOrg string
			if err = a.db.QueryRowContext(r.Context(), `SELECT school_id::text FROM canteens WHERE id=$1::uuid AND deleted_at IS NULL AND state='active'`, body.CanteenID).Scan(&targetOrg); err != nil {
				http.Error(w, "target department is unavailable", http.StatusBadRequest)
				return
			}
			allowed, err = a.tenantOperationAllowed(r.Context(), principal(r).UserID, targetOrg, body.CanteenID, "gateway.bind")
			if err != nil {
				http.Error(w, "tenant authorization unavailable", http.StatusServiceUnavailable)
				return
			}
			if !allowed {
				http.Error(w, "target department access denied", http.StatusForbidden)
				return
			}
			g, err := a.updateGatewaySettings(r.Context(), id, body)
			if errors.Is(err, sql.ErrNoRows) {
				http.NotFound(w, r)
				return
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			jsonOut(w, g)
			return
		}
		if strings.HasSuffix(p, "/unbind") && r.Method == http.MethodPost {
			id := strings.TrimSuffix(p, "/unbind")
			allowed, err := a.tenantGatewayAllowed(r.Context(), principal(r).UserID, id, "gateway.bind")
			if err != nil {
				http.Error(w, "tenant authorization unavailable", 503)
				return
			}
			if !allowed {
				http.NotFound(w, r)
				return
			}
			g, e := a.unbind(r.Context(), id)
			if errors.Is(e, sql.ErrNoRows) {
				http.NotFound(w, r)
				return
			}
			if e != nil {
				http.Error(w, e.Error(), 400)
				return
			}
			jsonOut(w, g)
			return
		}
		if r.Method == http.MethodGet {
			caller := principal(r)
			view, err := a.tenantGatewayAllowed(r.Context(), caller.UserID, p, "gateway.read")
			if err != nil {
				http.Error(w, "tenant authorization unavailable", 503)
				return
			}
			if !view {
				http.NotFound(w, r)
				return
			}
			operate, _ := a.tenantGatewayAllowed(r.Context(), caller.UserID, p, "gateway.scan")
			g, e := a.loadGateway(r.Context(), p)
			if errors.Is(e, sql.ErrNoRows) {
				http.NotFound(w, r)
				return
			}
			if e != nil {
				http.Error(w, e.Error(), 500)
				return
			}
			g.CanScan = operate && g.Status == "online" && g.CanteenID != nil
			jsonOut(w, g)
			return
		}
		http.Error(w, "method not allowed", 405)
	})
	mux.HandleFunc("/api/v1/gateways", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			a.list(w, r)
			return
		}
		http.Error(w, "method not allowed", 405)
	})
	mux.HandleFunc("/api/v1/gateways/pending", a.list)
	if a.db != nil {
		go func() {
			t := time.NewTicker(time.Second)
			defer t.Stop()
			for range t.C {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				a.revalidateTerminalInputs(ctx)
				a.expireSessions(ctx)
				a.revalidateActiveSessions(ctx)
				cancel()
			}
		}()
		go func() {
			t := time.NewTicker(time.Minute)
			defer t.Stop()
			for range t.C {
				a.pruneLoginTokens()
				a.expireScans(context.Background())
				a.expireGateways(context.Background())
				if _, err := a.purgeTenantTrash(context.Background()); err != nil {
					log.Printf("tenant trash purge: %v", err)
				}
			}
		}()
	}
	log.Printf("listening on %s", env("LISTEN_ADDR", ":18080"))
	cert, key := os.Getenv("TLS_CERT_FILE"), os.Getenv("TLS_KEY_FILE")
	if (cert == "") != (key == "") {
		log.Fatal("TLS_CERT_FILE and TLS_KEY_FILE must be configured together")
	}
	server := &http.Server{Addr: env("LISTEN_ADDR", ":18080"), Handler: a.routeWebProxy(mux), ReadHeaderTimeout: 10 * time.Second, MaxHeaderBytes: 1 << 20}
	if cert != "" {
		log.Fatal(server.ListenAndServeTLS(cert, key))
	}
	log.Fatal(server.ListenAndServe())
}
