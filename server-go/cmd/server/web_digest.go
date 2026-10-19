package main

import (
	"bytes"
	"crypto/md5"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	deviceDigestPrefix    = "remote-ops:web:digest:"
	deviceDigestLoginPath = "/__remote_ops/device-login"
	deviceDigestMaxBody   = 16 << 10
	deviceDigestReplayMax = 4 << 20
)

type digestChallenge struct {
	Realm, Nonce, Opaque, Algorithm, QOP string
	Stale                                bool
}
type digestCredential struct {
	SessionID, Username, Realm, Algorithm, HA1, Opaque string
	QOP, Nonce                                         string
}

func deviceDigestKey(kind, sessionID, cookie string) string {
	return deviceDigestPrefix + kind + ":" + sessionID + ":" + credentialHash(cookie)
}

func parseDigestChallenge(header string) (digestChallenge, error) {
	var c digestChallenge
	for _, item := range splitAuthParams(strings.TrimSpace(strings.TrimPrefix(header, "Digest"))) {
		key, value, ok := strings.Cut(strings.TrimSpace(item), "=")
		if !ok {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"`)
		switch strings.ToLower(key) {
		case "realm":
			c.Realm = value
		case "nonce":
			c.Nonce = value
		case "opaque":
			c.Opaque = value
		case "algorithm":
			c.Algorithm = value
		case "qop":
			for _, q := range strings.Split(value, ",") {
				if strings.EqualFold(strings.TrimSpace(q), "auth") {
					c.QOP = "auth"
				}
			}
		case "stale":
			c.Stale = strings.EqualFold(value, "true")
		}
	}
	if c.Realm == "" || c.Nonce == "" {
		return c, errors.New("incomplete Digest challenge")
	}
	if c.Algorithm == "" {
		c.Algorithm = "MD5"
	}
	if strings.Contains(strings.ToLower(header), "qop=") && c.QOP == "" {
		if strings.Contains(strings.ToLower(header), "auth-int") {
			return c, errors.New("Digest auth-int is not supported")
		}
		return c, errors.New("unsupported Digest qop")
	}
	if _, _, err := digestHash(c.Algorithm, ""); err != nil {
		return c, err
	}
	return c, nil
}

func parseDigestChallengeHeader(values []string) (digestChallenge, error) {
	var lastErr error
	for _, value := range values {
		value = strings.TrimSpace(value)
		scheme, params, ok := strings.Cut(value, " ")
		if !ok || !strings.EqualFold(scheme, "Digest") {
			continue
		}
		challenge, err := parseDigestChallenge(params)
		if err == nil {
			return challenge, nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return digestChallenge{}, lastErr
	}
	return digestChallenge{}, errors.New("Digest challenge missing")
}

func splitAuthParams(s string) []string {
	var out []string
	start := 0
	quoted := false
	escaped := false
	for i, r := range s {
		if escaped {
			escaped = false
			continue
		}
		if r == '\\' && quoted {
			escaped = true
			continue
		}
		if r == '"' {
			quoted = !quoted
			continue
		}
		if r == ',' && !quoted {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

func digestHash(algorithm, value string) (string, func(string) string, error) {
	switch strings.ToUpper(algorithm) {
	case "MD5":
		return "MD5", func(s string) string { h := md5.Sum([]byte(s)); return hex.EncodeToString(h[:]) }, nil
	case "MD5-SESS":
		return "MD5-sess", func(s string) string { h := md5.Sum([]byte(s)); return hex.EncodeToString(h[:]) }, nil
	case "SHA-256":
		return "SHA-256", func(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }, nil
	case "SHA-256-SESS":
		return "SHA-256-sess", func(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }, nil
	default:
		return "", nil, errors.New("unsupported Digest algorithm")
	}
}

func digestProxyCookie(r *http.Request, config webProxyConfig, origin string) string {
	u, err := validProxyOrigin(origin)
	if err != nil {
		return ""
	}
	name := config.cookieName()
	if u.Path != "" {
		name = webCookieName
	}
	for _, c := range r.Cookies() {
		if c.Name == name && len(c.Value) == 43 {
			return c.Value
		}
	}
	return ""
}

type deviceDigestTransport struct {
	app            *app
	base           http.RoundTripper
	request        *http.Request
	session        *remoteSession
	origin, cookie string
}

func (a *app) wrapDeviceDigestTransport(base http.RoundTripper, r *http.Request, s *remoteSession, origin string) http.RoundTripper {
	return &deviceDigestTransport{app: a, base: base, request: r, session: s, origin: origin, cookie: digestProxyCookie(r, a.proxyConfig, origin)}
}

func (t *deviceDigestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.cookie == "" {
		return t.roundTripWithoutDigest(req)
	}
	replayable := prepareDigestReplay(req)
	var cred digestCredential
	var cached digestChallenge
	if t.app.redis != nil {
		if raw, e := t.app.redis.Get(req.Context(), deviceDigestKey("credential", t.session.ID, t.cookie)).Bytes(); e == nil {
			_ = jsonUnmarshal(raw, &cred)
		}
		if raw, e := t.app.redis.Get(req.Context(), deviceDigestKey("challenge", t.session.ID, t.cookie)).Bytes(); e == nil {
			_ = jsonUnmarshal(raw, &cached)
		}
	}
	if cred.HA1 != "" && cred.SessionID == t.session.ID && cached.Nonce != "" && cred.Realm == cached.Realm && strings.EqualFold(cred.Algorithm, cached.Algorithm) {
		auth, authErr := t.authorization(req, cached, cred)
		if authErr == nil {
			req.Header.Set("Authorization", auth)
		}
	}
	resp, err := t.base.RoundTrip(req)
	if err != nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		if resp != nil {
			resp.Header.Del("X-Remote-Ops-Digest-Page")
		}
		return resp, err
	}
	resp.Header.Del("X-Remote-Ops-Digest-Page")
	challengeCookies := resp.Cookies()
	challenge, parseErr := parseDigestChallengeHeader(resp.Header.Values("WWW-Authenticate"))
	if parseErr != nil {
		if strings.Contains(parseErr.Error(), "auth-int") {
			if resp.Body != nil {
				resp.Body.Close()
			}
			return t.digestError(req, "设备仅支持 Digest auth-int；代理暂不支持此模式"), nil
		}
		return resp, nil
	}
	credExists := cred.HA1 != "" && cred.SessionID == t.session.ID
	if credExists && resp.Body != nil {
		_ = resp.Body.Close()
	}
	// Try a changed challenge once, then honor one server-declared stale nonce
	// refresh. Request bytes were buffered before the first send, so this cannot
	// replay an unbounded or already-consumed POST.
	usedNonce := cached.Nonce
	for attempts := 0; attempts < 2 && credExists && replayable && challenge.Realm == cred.Realm && strings.EqualFold(challenge.Algorithm, cred.Algorithm) && challenge.Nonce != usedNonce; attempts++ {
		usedNonce = challenge.Nonce
		success, refreshed, refreshedCookies := t.retryDigest(req, challenge, cred, challengeCookies)
		if success != nil {
			challengeRaw, _ := jsonMarshal(challenge)
			_ = t.app.redis.Set(req.Context(), deviceDigestKey("challenge", t.session.ID, t.cookie), challengeRaw, shorterDuration(5*time.Minute, time.Until(t.session.ExpiresAt))).Err()
			prependDigestCookies(success, challengeCookies)
			return success, nil
		}
		if refreshed == nil {
			break
		}
		challenge = *refreshed
		challengeCookies = append(challengeCookies, refreshedCookies...)
		if !refreshed.Stale || refreshed.Nonce == usedNonce {
			break
		}
	}
	if t.app.redis == nil {
		return resp, nil
	}
	ttl := time.Until(t.session.ExpiresAt)
	if ttl <= 0 {
		return resp, nil
	}
	shortTTL := shorterDuration(5*time.Minute, ttl)
	challengeRaw, _ := jsonMarshal(challenge)
	if err := t.app.redis.Set(req.Context(), deviceDigestKey("challenge", t.session.ID, t.cookie), challengeRaw, shortTTL).Err(); err != nil {
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
		return digestHTMLResponse(req, "<!doctype html><meta charset=utf-8><style>body{background:#f5f7fc;color:#20254b;font:16px system-ui;padding:3rem}</style><h1>设备登录暂不可用</h1><p>认证状态无法保存，请稍后重新加载设备页面。</p>", http.StatusServiceUnavailable), nil
	}
	csrfKey := deviceDigestKey("csrf", t.session.ID, t.cookie)
	csrf, e := t.app.redis.Get(req.Context(), csrfKey).Result()
	if errors.Is(e, redis.Nil) {
		csrf, e = randomWebSecret()
		if e != nil {
			if resp.Body != nil {
				_ = resp.Body.Close()
			}
			return digestHTMLResponse(req, "<!doctype html><meta charset=utf-8><style>body{background:#f5f7fc;color:#20254b;font:16px system-ui;padding:3rem}</style><h1>设备登录暂不可用</h1><p>认证状态无法创建，请稍后重新加载设备页面。</p>", http.StatusServiceUnavailable), nil
		}
		if e = t.app.redis.Set(req.Context(), csrfKey, csrf, shortTTL).Err(); e != nil {
			if resp.Body != nil {
				_ = resp.Body.Close()
			}
			return digestHTMLResponse(req, "<!doctype html><meta charset=utf-8><style>body{background:#f5f7fc;color:#20254b;font:16px system-ui;padding:3rem}</style><h1>设备登录暂不可用</h1><p>认证状态无法保存，请稍后重新加载设备页面。</p>", http.StatusServiceUnavailable), nil
		}
	} else if e != nil {
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
		return digestHTMLResponse(req, "<!doctype html><meta charset=utf-8><style>body{background:#f5f7fc;color:#20254b;font:16px system-ui;padding:3rem}</style><h1>设备登录暂不可用</h1><p>认证状态无法读取，请稍后重新加载设备页面。</p>", http.StatusServiceUnavailable), nil
	}
	if resp.Body != nil {
		resp.Body.Close()
	}
	msg := "请输入设备账号和密码完成认证。"
	if credExists {
		msg = "设备认证失败，请检查用户名和密码后重试。"
	}
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		if credExists {
			msg += " 完成认证后，请返回页面重新提交此操作。"
		} else {
			msg = "该请求包含不可安全重放的数据。先完成认证，再返回页面重新提交该操作。"
		}
	}
	loginPage := t.loginPage(req, csrf, msg)
	prependDigestCookies(loginPage, challengeCookies)
	return loginPage, nil
}

func prependDigestCookies(resp *http.Response, cookies []*http.Cookie) {
	if resp == nil || len(cookies) == 0 {
		return
	}
	existing := resp.Header.Values("Set-Cookie")
	resp.Header.Del("Set-Cookie")
	for _, cookie := range cookies {
		resp.Header.Add("Set-Cookie", cookie.String())
	}
	for _, value := range existing {
		resp.Header.Add("Set-Cookie", value)
	}
}

func (t *deviceDigestTransport) roundTripWithoutDigest(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if resp != nil {
		resp.Header.Del("X-Remote-Ops-Digest-Page")
	}
	return resp, err
}

func (t *deviceDigestTransport) retryDigest(req *http.Request, challenge digestChallenge, cred digestCredential, challengeCookies []*http.Cookie) (*http.Response, *digestChallenge, []*http.Cookie) {
	retry, err := cloneDigestRequest(req)
	if err != nil {
		return nil, nil, nil
	}
	auth, err := t.authorization(req, challenge, cred)
	if err != nil {
		return nil, nil, nil
	}
	retry.Header.Set("Authorization", auth)
	if err := applyDigestChallengeCookies(retry, challengeCookies); err != nil {
		return nil, nil, nil
	}
	resp, err := t.base.RoundTrip(retry)
	if err != nil || resp == nil {
		return nil, nil, nil
	}
	resp.Header.Del("X-Remote-Ops-Digest-Page")
	if resp.StatusCode != http.StatusUnauthorized {
		return resp, nil, nil
	}
	newChallenge, parseErr := parseDigestChallengeHeader(resp.Header.Values("WWW-Authenticate"))
	newCookies := resp.Cookies()
	if resp.Body != nil {
		resp.Body.Close()
	}
	if parseErr != nil {
		return nil, nil, nil
	}
	return nil, &newChallenge, newCookies
}

func applyDigestChallengeCookies(req *http.Request, cookies []*http.Cookie) error {
	if len(cookies) == 0 {
		return nil
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return err
	}
	jar.SetCookies(req.URL, cookies)
	merged := make(map[string]string)
	for _, cookie := range req.Cookies() {
		merged[cookie.Name] = cookie.Value
	}
	for _, cookie := range jar.Cookies(req.URL) {
		merged[cookie.Name] = cookie.Value
	}
	values := make([]string, 0, len(merged))
	for name, value := range merged {
		values = append(values, (&http.Cookie{Name: name, Value: value}).String())
	}
	req.Header.Del("Cookie")
	if len(values) != 0 {
		req.Header.Set("Cookie", strings.Join(values, "; "))
	}
	return nil
}

func prepareDigestReplay(req *http.Request) bool {
	if req.Body == nil || req.Body == http.NoBody {
		return true
	}
	// Buffer at most the replay limit plus one byte before the first send. This
	// restores the original stream for the first request and provides GetBody
	// only when its complete size is within the bound.
	data, err := io.ReadAll(io.LimitReader(req.Body, deviceDigestReplayMax+1))
	if err != nil {
		original := req.Body
		req.Body = digestReplayBody{Reader: io.MultiReader(bytes.NewReader(data), original), Closer: original}
		return false
	}
	if len(data) <= deviceDigestReplayMax {
		_ = req.Body.Close()
		bodyBytes := append([]byte(nil), data...)
		req.Body = io.NopCloser(bytes.NewReader(bodyBytes))
		req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(bodyBytes)), nil }
		req.ContentLength = int64(len(bodyBytes))
		return true
	}
	original := req.Body
	req.Body = digestReplayBody{Reader: io.MultiReader(bytes.NewReader(data), original), Closer: original}
	req.GetBody = nil
	return false
}

type digestReplayBody struct {
	io.Reader
	io.Closer
}

func cloneDigestRequest(req *http.Request) (*http.Request, error) {
	if req.Body == nil || req.Body == http.NoBody {
		return req.Clone(req.Context()), nil
	}
	if req.ContentLength < 0 || req.ContentLength > deviceDigestReplayMax {
		return nil, errors.New("request body is not bounded for replay")
	}
	if req.GetBody == nil {
		return nil, errors.New("request body cannot be replayed")
	}
	body, err := req.GetBody()
	if err != nil {
		return nil, err
	}
	clone := req.Clone(req.Context())
	clone.Body = body
	return clone, nil
}

func (t *deviceDigestTransport) authorization(req *http.Request, c digestChallenge, cred digestCredential) (string, error) {
	alg, hash, err := digestHash(c.Algorithm, "")
	if err != nil {
		return "", err
	}
	uri := req.URL.RequestURI()
	if uri == "" {
		uri = "/"
	}
	ha1 := cred.HA1
	if strings.HasSuffix(strings.ToUpper(alg), "-SESS") {
		ha1 = hash(ha1 + ":" + c.Nonce + ":" + cred.Nonce)
	}
	ha2 := hash(req.Method + ":" + uri)
	count := int64(1)
	if t.app.redis != nil {
		var err error
		count, err = t.app.redis.Incr(req.Context(), deviceDigestKey("nonce-count", t.session.ID, t.cookie)+":"+credentialHash(c.Nonce)).Result()
		if err != nil {
			return "", errors.New("device Digest nonce state unavailable")
		}
		_ = t.app.redis.Expire(req.Context(), deviceDigestKey("nonce-count", t.session.ID, t.cookie)+":"+credentialHash(c.Nonce), time.Until(t.session.ExpiresAt)).Err()
	}
	nc := fmt.Sprintf("%08x", count)
	cnonce := cred.Nonce
	response := hash(ha1 + ":" + c.Nonce + ":" + nc + ":" + cnonce + ":auth:" + ha2)
	if c.QOP == "" {
		response = hash(ha1 + ":" + c.Nonce + ":" + ha2)
	}
	parts := []string{`username="` + digestQuote(cred.Username) + `"`, `realm="` + digestQuote(c.Realm) + `"`, `nonce="` + digestQuote(c.Nonce) + `"`, `uri="` + digestQuote(uri) + `"`, `response="` + response + `"`, `algorithm=` + alg}
	if c.Opaque != "" {
		parts = append(parts, `opaque="`+digestQuote(c.Opaque)+`"`)
	}
	if c.QOP != "" {
		parts = append(parts, "qop=auth", "nc="+nc, `cnonce="`+cnonce+`"`)
	} else if strings.HasSuffix(strings.ToUpper(alg), "-SESS") {
		parts = append(parts, `cnonce="`+cnonce+`"`)
	}
	return "Digest " + strings.Join(parts, ", "), nil
}

func digestQuote(s string) string { return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) }

func (t *deviceDigestTransport) loginPage(req *http.Request, csrf, message string) *http.Response {
	proxy, _ := validProxyOrigin(t.origin)
	next := strings.TrimSuffix(proxy.Path, "/") + req.URL.EscapedPath()
	if req.URL.RawQuery != "" {
		next += "?" + req.URL.RawQuery
	}
	body := `<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>设备登录</title><script src="` + html.EscapeString(strings.TrimSuffix(t.origin, "/")+"/__remote_ops/client.js") + `"></script><style>:root{color-scheme:light}*{box-sizing:border-box}body{margin:0;min-height:100vh;display:grid;place-items:center;padding:24px;background:#f5f7fc;color:#20254b;font:15px system-ui,"Microsoft YaHei",sans-serif}.card{width:min(100%,410px);padding:30px;border:1px solid #e1e4f3;border-radius:16px;background:#fff;box-shadow:0 18px 50px #20245b12}label{display:block;margin:14px 0 6px}input{width:100%;padding:11px;border:1px solid #cbd2e3;border-radius:8px;font:inherit}button{margin-top:18px;border:0;border-radius:8px;background:#585bd2;color:white;padding:11px 18px;font:inherit;cursor:pointer}.msg{color:#667085;line-height:1.6}</style><main class="card"><h1>登录设备</h1><p class="msg">` + html.EscapeString(message) + `</p><form method="post" action="` + html.EscapeString(t.origin+deviceDigestLoginPath) + `"><input type="hidden" name="csrf" value="` + html.EscapeString(csrf) + `"><input type="hidden" name="next" value="` + html.EscapeString(next) + `"><label>用户名</label><input name="username" autocomplete="username" required maxlength="256"><label>密码</label><input name="password" type="password" autocomplete="current-password" required maxlength="1024"><button>登录</button></form></main></html>`
	resp := digestHTMLResponse(req, body, http.StatusUnauthorized)
	resp.Header.Set("X-Remote-Ops-Digest-Page", "1")
	return resp
}

func (t *deviceDigestTransport) digestError(req *http.Request, message string) *http.Response {
	return digestHTMLResponse(req, `<!doctype html><meta charset="utf-8"><style>body{background:#f5f7fc;color:#20254b;font:16px system-ui;padding:3rem}</style><h1>设备认证不可用</h1><p>`+html.EscapeString(message)+`</p>`, http.StatusBadGateway)
}
func digestHTMLResponse(req *http.Request, body string, status int) *http.Response {
	return &http.Response{StatusCode: status, Status: strconv.Itoa(status) + " " + http.StatusText(status), Header: http.Header{"Content-Type": []string{"text/html; charset=utf-8"}, "Cache-Control": []string{"no-store"}, "Content-Security-Policy": []string{"default-src 'none'; script-src 'self'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'none'; frame-ancestors 'self'"}}, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)), Request: req}
}

// deviceDigestLogin is called only after the isolated proxy has authenticated
// its session cookie and enforced the normal origin checks.
func (a *app) deviceDigestLogin(w http.ResponseWriter, r *http.Request, s *remoteSession, origin string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", 405)
		return
	}
	proxyOrigin, originErr := validProxyOrigin(origin)
	if originErr != nil || !sameProxyOrigin(r, proxyOrigin.Scheme+"://"+proxyOrigin.Host) {
		http.Error(w, "cross-origin device login denied", 403)
		return
	}
	if a.redis == nil {
		http.Error(w, "device login unavailable", 503)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, deviceDigestMaxBody)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid login form", 400)
		return
	}
	cookie := digestProxyCookie(r, a.proxyConfig, origin)
	if cookie == "" {
		http.Error(w, "proxy login required", 401)
		return
	}
	csrfKey := deviceDigestKey("csrf", s.ID, cookie)
	expected, err := a.redis.Get(r.Context(), csrfKey).Result()
	if err != nil || subtle.ConstantTimeCompare([]byte(expected), []byte(r.Form.Get("csrf"))) != 1 {
		http.Error(w, "login form expired; reload the device page", http.StatusConflict)
		return
	}
	var challenge digestChallenge
	raw, err := a.redis.Get(r.Context(), deviceDigestKey("challenge", s.ID, cookie)).Bytes()
	if err != nil || jsonUnmarshal(raw, &challenge) != nil {
		http.Error(w, "device challenge expired; reload the device page", http.StatusConflict)
		return
	}
	username, password := r.Form.Get("username"), r.Form.Get("password")
	if username == "" || len(username) > 256 || len(password) > 1024 {
		http.Error(w, "invalid username or password", 400)
		return
	}
	if challenge.QOP != "" && challenge.QOP != "auth" {
		http.Error(w, "device Digest auth-int is not supported", http.StatusNotImplemented)
		return
	}
	_, hash, err := digestHash(challenge.Algorithm, "")
	if err != nil {
		http.Error(w, "unsupported device Digest algorithm", http.StatusNotImplemented)
		return
	}
	ha1 := hash(username + ":" + challenge.Realm + ":" + password)
	cnonce, e := randomWebSecret()
	if e != nil {
		http.Error(w, "device login unavailable", 503)
		return
	}
	next := r.Form.Get("next")
	u, err := url.Parse(next)
	base := strings.TrimSuffix(proxyOrigin.Path, "/")
	if err != nil || u.IsAbs() || u.Host != "" || !strings.HasPrefix(u.Path, "/") || u.Path == deviceDigestLoginPath || (base != "" && !strings.HasPrefix(u.Path, base+"/")) {
		http.Error(w, "invalid return path", 400)
		return
	}
	cred := digestCredential{SessionID: s.ID, Username: username, Realm: challenge.Realm, Algorithm: challenge.Algorithm, HA1: ha1, Opaque: challenge.Opaque, QOP: challenge.QOP, Nonce: cnonce}
	data, _ := jsonMarshal(cred)
	ttl := time.Until(s.ExpiresAt)
	if ttl <= 0 {
		http.Error(w, "session expired", 410)
		return
	}
	if err = a.redis.Set(r.Context(), deviceDigestKey("credential", s.ID, cookie), data, ttl).Err(); err != nil {
		http.Error(w, "device login could not be saved", 503)
		return
	}
	_ = a.redis.Del(r.Context(), csrfKey).Err()
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// Local aliases keep JSON storage details explicit at the call sites.
var jsonMarshal = json.Marshal
var jsonUnmarshal = json.Unmarshal
