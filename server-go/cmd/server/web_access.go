package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

type webProxyConfig struct {
	Domain, Scheme, Port string
	ManagementHosts      map[string]bool
}

var sessionHostPattern = regexp.MustCompile(`^s-([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})$`)
var domainPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?$`)
var sessionIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func readWebProxyConfig() (webProxyConfig, error) {
	c := webProxyConfig{Domain: strings.ToLower(strings.TrimSpace(os.Getenv("WEB_PROXY_DOMAIN"))), Scheme: env("WEB_PROXY_SCHEME", "https"), Port: strings.TrimSpace(os.Getenv("WEB_PROXY_PORT"))}
	if c.Domain == "" {
		return c, nil
	}
	if len(c.Domain) > 210 || !domainPattern.MatchString(c.Domain) || strings.Contains(c.Domain, "..") || !strings.Contains(c.Domain, ".") || net.ParseIP(c.Domain) != nil {
		return c, errors.New("WEB_PROXY_DOMAIN must be a DNS domain without wildcard or port")
	}
	for _, label := range strings.Split(c.Domain, ".") {
		if len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return c, errors.New("invalid WEB_PROXY_DOMAIN")
		}
	}
	if c.Scheme != "https" && c.Scheme != "http" {
		return c, errors.New("WEB_PROXY_SCHEME must be https or http")
	}
	if c.Scheme == "http" && !strings.HasSuffix(c.Domain, ".localhost") {
		return c, errors.New("HTTP Web proxy is allowed only for localhost development domains")
	}
	if c.Port != "" {
		port, err := strconv.Atoi(c.Port)
		if err != nil || port < 1 || port > 65535 {
			return c, errors.New("invalid WEB_PROXY_PORT")
		}
	}
	c.ManagementHosts = map[string]bool{}
	for _, host := range strings.Split(os.Getenv("MANAGEMENT_HOSTS"), ",") {
		host = strings.ToLower(strings.TrimSpace(host))
		if host != "" {
			c.ManagementHosts[host] = true
		}
	}
	if len(c.ManagementHosts) == 0 {
		return c, errors.New("MANAGEMENT_HOSTS is required with WEB_PROXY_DOMAIN")
	}
	return c, nil
}

func (c webProxyConfig) origin(id string) string {
	host := "s-" + id + "." + c.Domain
	if c.Port != "" {
		host = net.JoinHostPort(host, c.Port)
	}
	return c.Scheme + "://" + host
}

func requestHostname(r *http.Request) string {
	u := &url.URL{Host: r.Host}
	return strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
}

const lanWebPrefix = "/__remote_ops/web/"

func lanWebBase(id string) string { return lanWebPrefix + id }

func requestScheme(r *http.Request) string {
	// COOKIE_SECURE also declares HTTPS termination at the reverse proxy.
	// Never infer the public scheme from client-supplied forwarding headers.
	if operatorCookieSecure(r) {
		return "https"
	}
	return "http"
}

func (c webProxyConfig) lanOrigin(r *http.Request, id string) (string, error) {
	host := strings.TrimSpace(r.Host)
	if host == "" || (&url.URL{Host: host}).Hostname() == "" || !sessionIDPattern.MatchString(id) {
		return "", errDeviceURL
	}
	// Path-isolated sessions deliberately retain the exact origin that opened
	// the management page: no extra listener, public port, or hostname is used.
	return (&url.URL{Scheme: requestScheme(r), Host: host, Path: lanWebBase(id)}).String(), nil
}

func lanSessionPath(path string) (id, rest string, ok bool) {
	if !strings.HasPrefix(path, lanWebPrefix) {
		return "", "", false
	}
	remaining := strings.TrimPrefix(path, lanWebPrefix)
	parts := strings.SplitN(remaining, "/", 2)
	if !sessionIDPattern.MatchString(parts[0]) {
		return "", "", false
	}
	if len(parts) == 1 {
		return parts[0], "/", true
	}
	return parts[0], "/" + parts[1], true
}

func (a *app) routeWebProxy(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		w.Header().Set("Origin-Agent-Cluster", "?1")
		if id, rest, ok := lanSessionPath(r.URL.Path); ok {
			origin, err := a.proxyConfig.lanOrigin(r, id)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			copy := r.Clone(r.Context())
			copyURL := *r.URL
			copy.URL = &copyURL
			copy.URL.Path, copy.URL.RawPath = rest, ""
			// Retain escaped device path segments (%2F is not a directory
			// separator) after removing only the ASCII session prefix.
			if escaped := strings.TrimPrefix(r.URL.EscapedPath(), lanWebBase(id)); escaped != "" && escaped != rest {
				if decoded, decodeErr := url.PathUnescape(escaped); decodeErr == nil && decoded == rest {
					copy.URL.RawPath = escaped
				}
			}
			a.isolatedWebProxy(w, copy, id, origin)
			return
		}
		host := requestHostname(r)
		domain := a.proxyConfig.Domain
		if domain != "" && (host == domain || strings.HasSuffix(host, "."+domain)) {
			prefix := strings.TrimSuffix(host, "."+domain)
			match := sessionHostPattern.FindStringSubmatch(prefix)
			if len(match) != 2 {
				http.NotFound(w, r)
				return
			}
			expected, _ := url.Parse(a.proxyConfig.origin(match[1]))
			if !strings.EqualFold(r.Host, expected.Host) {
				http.Error(w, "unexpected proxy host", http.StatusMisdirectedRequest)
				return
			}
			a.isolatedWebProxy(w, r, match[1], a.proxyConfig.origin(match[1]))
			return
		}
		if domain != "" && !a.proxyConfig.ManagementHosts[strings.ToLower(r.Host)] {
			http.Error(w, "unexpected management host", http.StatusMisdirectedRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type webGrant struct {
	SessionID      string `json:"sessionId"`
	CredentialHash string `json:"credentialHash"`
}

func credentialHash(token string) string {
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}
func webGrantKey(purpose, token string) string {
	return "remote-ops:web:" + purpose + ":" + credentialHash(token)
}
func randomWebSecret() (string, error) {
	var raw [32]byte
	_, err := rand.Read(raw[:])
	return base64.RawURLEncoding.EncodeToString(raw[:]), err
}

func (a *app) webLaunch(w http.ResponseWriter, r *http.Request) {
	if !a.auth(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	if a.redis == nil {
		http.Error(w, "isolated Web proxy domain is not configured", 503)
		return
	}
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/sessions/"), "/web-launch")
	ctx, s, done, ok := a.beginSessionWithAction(w, r, id, "web", "web_request")
	if !ok {
		return
	}
	defer done()
	code, err := randomWebSecret()
	if err != nil {
		http.Error(w, "launch unavailable", 503)
		return
	}
	// principal.token is already the one-way operator-session identifier. Do
	// not hash it again: the isolated Web cookie must remain usable after a
	// Server restart, when its login session is restored from Redis.
	grant, _ := json.Marshal(webGrant{SessionID: s.ID, CredentialHash: principal(r).token})
	ttl := time.Minute
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < ttl {
		ttl = time.Until(deadline)
	}
	if ttl <= 0 {
		http.Error(w, "session expired", 410)
		return
	}
	if err = a.redis.Set(ctx, webGrantKey("launch", code), grant, ttl).Err(); err != nil {
		http.Error(w, "launch unavailable", 503)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	origin := a.proxyConfig.origin(s.ID)
	if a.proxyConfig.Domain == "" {
		origin, err = a.proxyConfig.lanOrigin(r, s.ID)
		if err != nil {
			http.Error(w, "launch unavailable", 503)
			return
		}
	}
	jsonOut(w, map[string]any{"url": origin + "/__remote_ops/launch?ticket=" + url.QueryEscape(code), "expiresAt": time.Now().Add(ttl)})
}

// Redis contains only a non-authenticating digest of the login credential.
// A Server restart, logout, account disable or password change invalidates it.
func (a *app) authenticateWebGrant(w http.ResponseWriter, r *http.Request, g webGrant) bool {
	principal, ok, loadErr := a.loadLogin(r.Context(), g.CredentialHash)
	if loadErr != nil {
		http.Error(w, "authentication unavailable", http.StatusServiceUnavailable)
		return false
	}
	if !ok {
		http.Error(w, "proxy login expired", http.StatusUnauthorized)
		return false
	}
	if a.db != nil {
		var role string
		var version int
		err := a.db.QueryRowContext(r.Context(), `SELECT role,auth_version FROM users WHERE id::text=$1 AND NOT disabled AND deleted_at IS NULL`, principal.UserID).Scan(&role, &version)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && version != principal.Version) {
			a.forgetLogin(r.Context(), principal.token)
			http.Error(w, "proxy login expired", http.StatusUnauthorized)
			return false
		}
		if err != nil {
			http.Error(w, "authentication unavailable", http.StatusServiceUnavailable)
			return false
		}
		principal.Role = role
	}
	if !time.Now().Before(principal.ExpiresAt) {
		http.Error(w, "proxy login expired", http.StatusUnauthorized)
		return false
	}
	// Preserve the device's own Authorization header for its Basic/Digest login.
	*r = *r.WithContext(context.WithValue(r.Context(), principalKey{}, principal))
	return true
}

const webCookieName = "RemoteOpsSession"

func (c webProxyConfig) cookieName() string {
	if c.Scheme == "https" {
		return "__Host-" + webCookieName
	}
	return webCookieName
}

func isProxyCookie(name string) bool {
	return name == webCookieName || strings.HasPrefix(name, "__Host-"+webCookieName)
}

func validTLSUpgradeReturn(origin, raw string) (string, bool) {
	// Browsers treat "\" like "/" and normalise dot segments, so "/\evil.com"
	// or prefix/../.. escapes the proxy path even though url.Parse reports a
	// relative path. Reject those forms before the prefix check.
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || strings.ContainsAny(raw, "\\") {
		return "", false
	}
	for _, c := range raw {
		if c < 0x20 || c == 0x7f {
			return "", false
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.IsAbs() || u.Host != "" || u.User != nil || !strings.HasPrefix(u.Path, "/") {
		return "", false
	}
	cleaned := path.Clean(u.Path)
	if cleaned != u.Path && cleaned+"/" != u.Path {
		return "", false
	}
	base, err := validProxyOrigin(origin)
	if err != nil {
		return "", false
	}
	prefix := strings.TrimSuffix(base.Path, "/")
	// The normalized path above may end with a slash. Keep it for the
	// session root itself, e.g. /__remote_ops/web/<id>/?lang=zh.
	if prefix != "" && !strings.HasPrefix(u.Path, prefix+"/") {
		return "", false
	}
	return raw, true
}

// platformAdminPrincipal checks the persisted platform_admin grant instead of
// the legacy users.role column. Device certificate trust changes affect every
// organization, so only platform administrators may confirm them.
func (a *app) platformAdminPrincipal(ctx context.Context, p loginSession) (bool, error) {
	if a.db == nil {
		return false, errors.New("database unavailable")
	}
	var ok bool
	err := a.db.QueryRowContext(ctx, `SELECT platform_admin AND NOT disabled AND deleted_at IS NULL FROM users WHERE id::text=$1 AND auth_version=$2`, p.UserID, p.Version).Scan(&ok)
	return ok, err
}

func sameProxyOrigin(r *http.Request, expected string) bool {
	// Fetch Metadata is optional on HTTP and older browsers. The Origin value
	// remains mandatory for this state-changing confirmation; when metadata is
	// present it must still attest to same-origin navigation.
	site := r.Header.Get("Sec-Fetch-Site")
	return r.Header.Get("Origin") == expected && (site == "" || site == "same-origin")
}

func tlsConfirmationCSP(origin string) string {
	digest := sha256.Sum256([]byte(tlsPresenceScript(origin)))
	return "default-src 'none'; style-src 'self' 'unsafe-inline'; script-src 'sha256-" + base64.StdEncoding.EncodeToString(digest[:]) + "'; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"
}

func shorterDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

func (a *app) isolatedWebProxy(w http.ResponseWriter, r *http.Request, id, origin string) {
	w.Header().Set("Cache-Control", "no-store")
	if a.redis == nil {
		http.Error(w, "proxy unavailable", 503)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodPost && r.Method != http.MethodPut && r.Method != http.MethodPatch && r.Method != http.MethodDelete && r.Method != http.MethodOptions {
		http.Error(w, "method not allowed", 405)
		return
	}
	if r.URL.Path == "/__remote_ops/launch" {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", 405)
			return
		}
		code := r.URL.Query().Get("ticket")
		if len(code) != 43 {
			http.Error(w, "invalid launch ticket", 401)
			return
		}
		raw, err := a.redis.GetDel(r.Context(), webGrantKey("launch", code)).Bytes()
		var grant webGrant
		if err != nil || json.Unmarshal(raw, &grant) != nil || grant.SessionID != id {
			http.Error(w, "invalid or consumed launch ticket", 401)
			return
		}
		if !a.authenticateWebGrant(w, r, grant) {
			return
		}
		ctx, _, done, ok := a.beginSessionWithAction(w, r, id, "web", "web_request")
		if !ok {
			return
		}
		defer done()
		secret, err := randomWebSecret()
		if err != nil {
			http.Error(w, "proxy unavailable", 503)
			return
		}
		expires, _ := ctx.Deadline()
		if err = a.redis.Set(ctx, webGrantKey("cookie", secret), raw, time.Until(expires)).Err(); err != nil {
			http.Error(w, "proxy unavailable", 503)
			return
		}
		proxyOrigin, proxyErr := validProxyOrigin(origin)
		if proxyErr != nil {
			http.Error(w, "proxy unavailable", 503)
			return
		}
		cookieName, cookiePath := a.proxyConfig.cookieName(), proxyOrigin.Path
		if cookiePath == "" {
			cookiePath = "/"
		} else {
			cookieName, cookiePath = webCookieName, strings.TrimSuffix(cookiePath, "/")+"/"
		}
		http.SetCookie(w, &http.Cookie{Name: cookieName, Value: secret, Path: cookiePath, HttpOnly: true, Secure: proxyOrigin.Scheme == "https", SameSite: http.SameSiteStrictMode, Expires: expires})
		// Start a same-origin navigation after the one-time ticket exchange.
		script := "location.replace(" + strconv.Quote(strings.TrimSuffix(origin, "/")+"/") + ")"
		digest := sha256.Sum256([]byte(script))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'sha256-"+base64.StdEncoding.EncodeToString(digest[:])+"'; base-uri 'none'; frame-ancestors 'none'")
		w.Header().Set("Location", strings.TrimSuffix(origin, "/")+"/")
		_, _ = w.Write([]byte("<!doctype html><meta charset=utf-8><script>" + script + "</script>"))
		return
	}
	proxyOrigin, proxyErr := validProxyOrigin(origin)
	if proxyErr != nil {
		http.Error(w, "proxy unavailable", 503)
		return
	}
	cookieName := a.proxyConfig.cookieName()
	if proxyOrigin.Path != "" {
		cookieName = webCookieName
	}
	var cookie *http.Cookie
	for _, candidate := range r.Cookies() {
		if candidate.Name == cookieName {
			if cookie != nil {
				http.Error(w, "duplicate proxy credential", 401)
				return
			}
			cookie = candidate
		}
	}
	if cookie == nil || len(cookie.Value) != 43 {
		http.Error(w, "proxy login required", 401)
		return
	}
	raw, err := a.redis.Get(r.Context(), webGrantKey("cookie", cookie.Value)).Bytes()
	var grant webGrant
	if err != nil || json.Unmarshal(raw, &grant) != nil || grant.SessionID != id {
		http.Error(w, "proxy login expired", 401)
		return
	}
	if !a.authenticateWebGrant(w, r, grant) {
		return
	}
	ctx, s, done, ok := a.beginSessionWithAction(w, r, id, "web", "web_request")
	if !ok {
		return
	}
	defer done()
	expectedOrigin := proxyOrigin.Scheme + "://" + proxyOrigin.Host
	if value := r.Header.Get("Origin"); value != "" && value != expectedOrigin {
		log.Printf("web proxy origin denied: origin=%q expected=%q fetch_site=%q path=%q", value, expectedOrigin, r.Header.Get("Sec-Fetch-Site"), r.URL.Path)
		http.Error(w, "cross-origin device request denied", http.StatusForbidden)
		return
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		log.Printf("web proxy fetch metadata denied: origin=%q fetch_site=%q path=%q", r.Header.Get("Origin"), site, r.URL.Path)
		http.Error(w, "cross-origin device request denied", 403)
		return
	}
	if r.URL.Path != "/__remote_ops/upgrade-https" {
		if fingerprint, err := a.redis.Get(ctx, tlsUpgradeKey(cookie.Value)).Result(); err == nil {
			tlsPort, portErr := a.discoveredHTTPSPort(ctx, s)
			if portErr != nil {
				http.Error(w, "HTTPS upgrade destination unavailable", http.StatusConflict)
				return
			}
			if secure := secureSessionWithFingerprint(s, fingerprint, tlsPort); secure != nil {
				s = secure
			}
		} else if !errors.Is(err, redis.Nil) {
			http.Error(w, "HTTPS upgrade state unavailable", http.StatusServiceUnavailable)
			return
		}
	}
	if r.URL.Path == "/__remote_ops/device-login" {
		a.deviceDigestLogin(w, r.WithContext(ctx), s, origin)
		return
	}
	if r.URL.Path == "/__remote_ops/client.js" {
		a.serveProxyClient(w, r, s, origin)
		return
	}
	if r.URL.Path == "/__remote_ops/presence" {
		a.serveWebPresence(w, r.WithContext(ctx), s)
		return
	}
	if r.URL.Path == "/__remote_ops/activity" {
		a.webActivity(w, r.WithContext(ctx), s)
		return
	}
	if r.URL.Path == "/__remote_ops/upgrade-https" {
		tlsPort, portErr := a.discoveredHTTPSPort(ctx, s)
		if requested := r.URL.Query().Get("port"); requested != "" && requested != strconv.Itoa(tlsPort) {
			http.Error(w, "HTTPS redirect port does not match the approved device endpoint", http.StatusConflict)
			return
		}
		secure, allowed := webHTTPSUpgradeTarget(s, tlsPort)
		if portErr != nil || !allowed {
			http.Error(w, "HTTPS upgrade unavailable for this session", http.StatusConflict)
			return
		}
		next := r.URL.Query().Get("next")
		if r.Method == http.MethodPost {
			if err := r.ParseForm(); err != nil {
				http.Error(w, "invalid certificate confirmation", http.StatusBadRequest)
				return
			}
			next = r.Form.Get("next")
		}
		returnTo, ok := validTLSUpgradeReturn(origin, next)
		if !ok {
			http.Error(w, "invalid upgrade return path", http.StatusBadRequest)
			return
		}
		if r.Method == http.MethodPost {
			isPlatformAdmin, adminErr := a.platformAdminPrincipal(ctx, principal(r))
			if adminErr != nil {
				http.Error(w, "administrator confirmation unavailable", http.StatusServiceUnavailable)
				return
			}
			if !isPlatformAdmin {
				http.Error(w, "administrator confirmation required", http.StatusForbidden)
				return
			}
			if !sameProxyOrigin(r, expectedOrigin) {
				http.Error(w, "cross-origin certificate confirmation denied", http.StatusForbidden)
				return
			}
			nonce := r.Form.Get("nonce")
			rawPreview, err := a.redis.GetDel(ctx, tlsPreviewKey(cookie.Value)).Result()
			fingerprint, validPreview := decodeTLSPreview(rawPreview, s.ID, nonce)
			if err != nil || !validPreview {
				http.Error(w, "certificate preview expired; review it again", http.StatusConflict)
				return
			}
			preview, err := a.previewDeviceTLS(ctx, secure)
			if err != nil || preview.Fingerprint != fingerprint {
				http.Error(w, "device certificate changed during confirmation; review it again", http.StatusConflict)
				return
			}
			if err = a.storeDeviceTLS(ctx, secure, fingerprint, principal(r)); err != nil {
				http.Error(w, "certificate trust could not be saved", http.StatusServiceUnavailable)
				return
			}
			expires, _ := ctx.Deadline()
			if err = a.redis.Set(ctx, tlsUpgradeKey(cookie.Value), fingerprint, time.Until(expires)).Err(); err != nil {
				http.Error(w, "HTTPS upgrade unavailable", http.StatusServiceUnavailable)
				return
			}
			http.Redirect(w, r, returnTo, http.StatusSeeOther)
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		trusted, trustErr := a.trustedDeviceTLS(ctx, secure)
		if trustErr == nil {
			// Probe again before switching the upstream. A changed certificate is
			// never silently accepted just because an older pin exists.
			preview, err := a.previewDeviceTLS(ctx, secure)
			if err != nil {
				http.Error(w, webProxyFailureMessage(tlsPreviewError(err)), http.StatusBadGateway)
				return
			}
			if preview.Fingerprint != trusted {
				isPlatformAdmin, adminErr := a.platformAdminPrincipal(ctx, principal(r))
				if adminErr != nil {
					http.Error(w, "certificate trust unavailable", http.StatusServiceUnavailable)
					return
				}
				if !isPlatformAdmin {
					w.Header().Set("Content-Type", "text/html; charset=utf-8")
					w.WriteHeader(http.StatusForbidden)
					_, _ = w.Write([]byte(tlsAdminRequiredHTML()))
					return
				}
				nonce, err := randomWebSecret()
				if err != nil {
					http.Error(w, "certificate preview unavailable", http.StatusServiceUnavailable)
					return
				}
				expires, _ := ctx.Deadline()
				if err = a.redis.Set(ctx, tlsPreviewKey(cookie.Value), encodeTLSPreview(s.ID, preview, nonce), shorterDuration(5*time.Minute, time.Until(expires))).Err(); err != nil {
					http.Error(w, "certificate preview unavailable", http.StatusServiceUnavailable)
					return
				}
				writeTLSConfirmationPage(w, preview, true, origin, returnTo, nonce, s.Host)
				return
			}
			expires, _ := ctx.Deadline()
			if err := a.redis.Set(ctx, tlsUpgradeKey(cookie.Value), trusted, time.Until(expires)).Err(); err != nil {
				http.Error(w, "HTTPS upgrade unavailable", http.StatusServiceUnavailable)
				return
			}
			http.Redirect(w, r, returnTo, http.StatusSeeOther)
			return
		}
		if !errors.Is(trustErr, sql.ErrNoRows) {
			http.Error(w, "certificate trust unavailable", http.StatusServiceUnavailable)
			return
		}
		preview, err := a.previewDeviceTLS(ctx, secure)
		if err != nil {
			http.Error(w, webProxyFailureMessage(tlsPreviewError(err)), http.StatusBadGateway)
			return
		}
		isPlatformAdmin, adminErr := a.platformAdminPrincipal(ctx, principal(r))
		if adminErr != nil {
			http.Error(w, "certificate trust unavailable", http.StatusServiceUnavailable)
			return
		}
		if !isPlatformAdmin {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(tlsAdminRequiredHTML()))
			return
		}
		nonce, err := randomWebSecret()
		if err != nil {
			http.Error(w, "certificate preview unavailable", http.StatusServiceUnavailable)
			return
		}
		expires, _ := ctx.Deadline()
		if err = a.redis.Set(ctx, tlsPreviewKey(cookie.Value), encodeTLSPreview(s.ID, preview, nonce), shorterDuration(5*time.Minute, time.Until(expires))).Err(); err != nil {
			http.Error(w, "certificate preview unavailable", http.StatusServiceUnavailable)
			return
		}
		writeTLSConfirmationPage(w, preview, false, origin, returnTo, nonce, s.Host)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/__remote_ops/") {
		http.NotFound(w, r)
		return
	}
	a.proxyDevice(w, r.WithContext(ctx), s, r.URL, origin, true)
}

func watchProxyCancellation(ctx context.Context, w http.ResponseWriter) func() {
	controller := http.NewResponseController(w)
	finished := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(finished)
		_ = controller.SetReadDeadline(time.Now())
		_ = controller.SetWriteDeadline(time.Now())
	})
	return func() {
		if !stop() {
			<-finished
		}
	}
}
