package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}
type loginSession struct {
	token             string
	Version           int
	UserID            string
	Username          string
	Role              string
	ClientClass       string
	ExpiresAt         time.Time
	IssuedAt          time.Time
	LastActivityAt    time.Time
	AbsoluteExpiresAt time.Time
}

// Operator sessions are indexed by a one-way digest of the browser cookie,
// never by the bearer cookie itself. Keeping the record in Redis means a
// normal Server container rebuild does not invalidate a still-valid Web
// session. The database auth_version check remains the revocation authority.
const operatorSessionPrefix = "remote-ops:operator-session:"
const operatorClientPrefix = "remote-ops:operator-client:"

type storedLoginSession struct {
	Version           int       `json:"version"`
	UserID            string    `json:"userId"`
	Username          string    `json:"username"`
	Role              string    `json:"role"`
	ClientClass       string    `json:"clientClass,omitempty"`
	ExpiresAt         time.Time `json:"expiresAt"`
	IssuedAt          time.Time `json:"issuedAt,omitempty"`
	LastActivityAt    time.Time `json:"lastActivityAt,omitempty"`
	AbsoluteExpiresAt time.Time `json:"absoluteExpiresAt,omitempty"`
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
		record := storedLoginSession{Version: p.Version, UserID: p.UserID, Username: p.Username, Role: p.Role, ClientClass: p.ClientClass, ExpiresAt: p.ExpiresAt, IssuedAt: p.IssuedAt, LastActivityAt: p.LastActivityAt, AbsoluteExpiresAt: p.AbsoluteExpiresAt}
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
	retired := map[string]struct{}{}
	if a.operatorTokens == nil {
		a.operatorTokens = make(map[string]loginSession)
	}
	if previous != "" && previous != p.token {
		delete(a.operatorTokens, previous)
		retired[previous] = struct{}{}
	}
	for token, current := range a.operatorTokens {
		if token != p.token && current.UserID == p.UserID && current.ClientClass == p.ClientClass {
			delete(a.operatorTokens, token)
			retired[token] = struct{}{}
		}
	}
	a.operatorTokens[p.token] = p
	a.mu.Unlock()
	for token := range retired {
		a.closeLoginConnections(ctx, token)
	}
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
	// Long-lived connections retain their original principal. Use the latest
	// login state so an earlier idle deadline cannot undo a valid renewal.
	current, ok, err := a.loadLogin(ctx, p.token)
	if err != nil || !ok || current.UserID != p.UserID || current.ClientClass != p.ClientClass {
		return loginSession{}, false, err
	}
	p = current
	now := time.Now()
	p = a.applyLoginPolicy(p, now)
	if !now.Before(p.ExpiresAt) {
		return loginSession{}, false, nil
	}
	p.LastActivityAt = now
	p.ExpiresAt = earlierTime(now.Add(time.Duration(a.securitySettings().IdleMinutes)*time.Minute), p.AbsoluteExpiresAt)
	record := storedLoginSession{Version: p.Version, UserID: p.UserID, Username: p.Username, Role: p.Role, ClientClass: p.ClientClass, ExpiresAt: p.ExpiresAt, IssuedAt: p.IssuedAt, LastActivityAt: p.LastActivityAt, AbsoluteExpiresAt: p.AbsoluteExpiresAt}
	raw, err := json.Marshal(record)
	if err != nil {
		return loginSession{}, false, err
	}
	if a.redis != nil {
		ok, err := touchOperatorLogin.Run(ctx, a.redis, []string{operatorSessionKey(p.token), operatorClientKey(p.UserID, p.ClientClass)}, p.token, raw, time.Until(p.ExpiresAt).Milliseconds()).Int()
		if err != nil {
			return loginSession{}, false, err
		}
		if ok != 1 {
			return loginSession{}, false, nil
		}
	}
	a.mu.Lock()
	current, ok = a.operatorTokens[p.token]
	if ok && current.UserID == p.UserID && current.ClientClass == p.ClientClass {
		a.operatorTokens[p.token] = p
	} else {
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
	if ok {
		p = a.applyLoginPolicy(p, time.Now())
	}
	if ok && time.Now().Before(p.ExpiresAt) {
		if p.ClientClass != "" && a.redis != nil {
			current, err := a.redis.Get(ctx, operatorClientKey(p.UserID, p.ClientClass)).Result()
			if errors.Is(err, redis.Nil) || (err == nil && current != tokenID) {
				a.forgetLoginClass(ctx, tokenID, p.UserID, p.ClientClass)
				a.closeLoginConnections(ctx, tokenID)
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
		// Another server may have renewed the Redis record since this cache
		// expired. Drop only the local copy and consult Redis below.
		a.mu.Lock()
		delete(a.operatorTokens, tokenID)
		a.mu.Unlock()
		if a.redis == nil {
			a.closeLoginConnections(ctx, tokenID)
		}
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
	if err = json.Unmarshal(raw, &record); err != nil || record.UserID == "" {
		a.forgetLogin(ctx, tokenID)
		a.closeLoginConnections(ctx, tokenID)
		return loginSession{}, false, nil
	}
	p = loginSession{token: tokenID, Version: record.Version, UserID: record.UserID, Username: record.Username, Role: record.Role, ClientClass: record.ClientClass, ExpiresAt: record.ExpiresAt, IssuedAt: record.IssuedAt, LastActivityAt: record.LastActivityAt, AbsoluteExpiresAt: record.AbsoluteExpiresAt}
	p = a.applyLoginPolicy(p, time.Now())
	if !time.Now().Before(p.ExpiresAt) {
		a.forgetLoginClass(ctx, tokenID, p.UserID, p.ClientClass)
		a.closeLoginConnections(ctx, tokenID)
		return loginSession{}, false, nil
	}
	if p.ClientClass != "" {
		current, indexErr := a.redis.Get(ctx, operatorClientKey(p.UserID, p.ClientClass)).Result()
		if errors.Is(indexErr, redis.Nil) || (indexErr == nil && current != tokenID) {
			a.forgetLoginClass(ctx, tokenID, p.UserID, p.ClientClass)
			a.closeLoginConnections(ctx, tokenID)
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
	username := strings.TrimSpace(in.Username)
	finish, wait := a.logins.begin(r.RemoteAddr, username, time.Now())
	if finish == nil {
		w.Header().Set("Retry-After", strconv.Itoa(wait))
		http.Error(w, "登录尝试过于频繁，请稍后重试", http.StatusTooManyRequests)
		return
	}
	var userID, hash, role string
	var version int
	err := a.db.QueryRowContext(r.Context(), `SELECT id::text,password_hash,role,auth_version FROM users WHERE username=$1 AND NOT disabled AND deleted_at IS NULL`, username).Scan(&userID, &hash, &role, &version)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		finish(false)
		http.Error(w, "登录服务暂不可用", http.StatusServiceUnavailable)
		return
	}
	invalid := err != nil || bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Password)) != nil
	finish(invalid)
	if invalid {
		http.Error(w, "invalid username or password", http.StatusUnauthorized)
		return
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		http.Error(w, "token generation failed", 500)
		return
	}
	token := base64.RawURLEncoding.EncodeToString(b)
	now := time.Now()
	settings := a.securitySettings()
	expiry := now.Add(time.Duration(settings.IdleMinutes) * time.Minute)
	p := loginSession{token: credentialHash(token), UserID: userID, Username: strings.TrimSpace(in.Username), Role: role, ClientClass: clientClass(r.UserAgent()), ExpiresAt: expiry, IssuedAt: now, LastActivityAt: now, AbsoluteExpiresAt: now.Add(time.Duration(settings.MaxHours) * time.Hour), Version: version}
	if err := a.rememberLogin(r.Context(), p); err != nil {
		http.Error(w, "login session unavailable", http.StatusServiceUnavailable)
		return
	}
	// The server enforces both deadlines. A session cookie can remain usable
	// while a separate device tab renews the login.
	a.setOperatorCookie(w, r, token)
	response := a.loginResponse(p)
	response["userId"], response["username"], response["role"] = userID, strings.TrimSpace(in.Username), role
	jsonOut(w, response)
}

func (a *app) setOperatorCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{Name: "remote_ops_session", Value: token, Path: "/api/v1", HttpOnly: true, Secure: operatorCookieSecure(r), SameSite: http.SameSiteStrictMode})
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
		a.closeLoginConnections(ctx, tokenID)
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
