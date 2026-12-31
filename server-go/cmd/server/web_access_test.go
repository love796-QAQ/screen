package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestWebProxyConfigurationFailsClosed(t *testing.T) {
	t.Setenv("WEB_PROXY_DOMAIN", "")
	if c, err := readWebProxyConfig(); err != nil || c.Domain != "" {
		t.Fatalf("disabled proxy: %+v %v", c, err)
	}
	t.Setenv("MANAGEMENT_HOSTS", "ops.example.edu")
	for _, domain := range []string{"localhost", "127.0.0.1", "*.proxy.example.edu", "proxy.example.edu:443", "a..example.edu", "-a.example.edu"} {
		t.Setenv("WEB_PROXY_DOMAIN", domain)
		if _, err := readWebProxyConfig(); err == nil {
			t.Errorf("accepted invalid domain %s", domain)
		}
	}
	t.Setenv("WEB_PROXY_DOMAIN", "proxy.example.edu")
	t.Setenv("WEB_PROXY_SCHEME", "http")
	if _, err := readWebProxyConfig(); err == nil {
		t.Fatal("production proxy silently allowed HTTP")
	}
	t.Setenv("WEB_PROXY_SCHEME", "https")
	t.Setenv("WEB_PROXY_PORT", "443")
	c, err := readWebProxyConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.cookieName() != "__Host-RemoteOpsSession" {
		t.Fatal("TLS proxy lacks protected host cookie")
	}
}

func TestProxyHostClassification(t *testing.T) {
	a := &app{proxyConfig: webProxyConfig{Domain: "proxy.example.edu", Scheme: "https", ManagementHosts: map[string]bool{"ops.example.edu": true}}}
	mux := a.routeWebProxy(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	for host, want := range map[string]int{
		"ops.example.edu":              204,
		"proxy.example.edu":            404,
		"s-not-uuid.proxy.example.edu": 404,
		"s-12345678-1234-1234-1234-123456789abc.proxy.example.edu":      503,
		"s-12345678-1234-1234-1234-123456789abc.proxy.example.edu:999":  421,
		"s-12345678-1234-1234-1234-123456789abc.proxy.example.edu.evil": 421,
		"unlisted.example.edu": 421,
	} {
		t.Run(host, func(t *testing.T) {
			r := httptest.NewRequest("GET", "https://"+host+"/admin", nil)
			r.Header.Set("X-Forwarded-Host", "ops.example.edu")
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			if w.Code != want {
				t.Fatalf("want %d, got %d", want, w.Code)
			}
		})
	}
}

func TestLANOriginUsesTheIncomingSinglePort(t *testing.T) {
	id := "12345678-1234-1234-1234-123456789abc"
	for rawURL, want := range map[string]string{
		"http://192.168.1.218:18080/admin":  "http://192.168.1.218:18080/__remote_ops/web/" + id,
		"https://ops.example.edu/ops/admin": "https://ops.example.edu/__remote_ops/web/" + id,
	} {
		t.Run(rawURL, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, rawURL, nil)
			got, err := (webProxyConfig{}).lanOrigin(r, id)
			if err != nil || got != want {
				t.Fatalf("origin = %q, %v; want %q", got, err, want)
			}
		})
	}
}

func TestTLSUpgradeIsBoundToCurrentProxyPathAndDevice(t *testing.T) {
	origin := "http://91.213.189.202:18080/__remote_ops/web/12345678-1234-1234-1234-123456789abc"
	root := "/__remote_ops/web/12345678-1234-1234-1234-123456789abc/"
	for _, good := range []string{root, root + "?lang=zh", root + "framework/Unified.js?x=1#next"} {
		if got, ok := validTLSUpgradeReturn(origin, good); !ok || got != good {
			t.Fatalf("valid return %q = %q, %v", good, got, ok)
		}
	}
	for _, bad := range []string{"https://evil.example/", "/admin", "/__remote_ops/web/other/", "//evil.example/", "/\\evil.example/", "/__remote_ops/web/12345678-1234-1234-1234-123456789abc/../../admin", "/__remote_ops/web/12345678-1234-1234-1234-123456789abc/..", "/__remote_ops/web/12345678-1234-1234-1234-123456789abc/x\r\nSet-Cookie: a=b"} {
		if _, ok := validTLSUpgradeReturn(origin, bad); ok {
			t.Fatalf("accepted unsafe return %q", bad)
		}
	}
	base := &remoteSession{GatewayID: "gateway-a", DeviceID: "12345678-1234-1234-1234-123456789abc", Host: "192.168.1.9", Port: 8080, Protocol: "http"}
	if secure, ok := webHTTPSUpgradeTarget(base, 443); !ok || secure.Host != base.Host || secure.Protocol != "https" || secure.Port != 443 {
		t.Fatalf("upgrade target = %#v, %v", secure, ok)
	}
	for _, blocked := range []*remoteSession{{Host: base.Host, Port: 80, Protocol: "http"}, {DeviceID: base.DeviceID, Host: base.Host, Port: 443, Protocol: "https"}} {
		if secure, ok := webHTTPSUpgradeTarget(blocked, 443); ok || secure != nil {
			t.Fatalf("unexpected upgrade target for %#v", blocked)
		}
	}
}

func TestTLSConfirmationCSRFAndPreviewBinding(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "http://ops.example/__remote_ops/web/id/__remote_ops/upgrade-https", nil)
	r.Header.Set("Origin", "http://ops.example")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if !sameProxyOrigin(r, "http://ops.example") {
		t.Fatal("same-origin POST rejected")
	}
	r.Header.Del("Origin")
	if sameProxyOrigin(r, "http://ops.example") {
		t.Fatal("POST without Origin accepted")
	}
	r.Header.Set("Origin", "null")
	if sameProxyOrigin(r, "http://ops.example") {
		t.Fatal("POST with null Origin accepted")
	}
	r.Header.Set("Origin", "http://ops.example")
	r.Header.Del("Sec-Fetch-Site")
	if !sameProxyOrigin(r, "http://ops.example") {
		t.Fatal("same-origin POST without optional Fetch Metadata rejected")
	}
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	if sameProxyOrigin(r, "http://ops.example") {
		t.Fatal("cross-site Fetch Metadata accepted")
	}
	const session = "12345678-1234-1234-1234-123456789abc"
	const fingerprint = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	const nonce = "1234567890123456789012345678901234567890123"
	if got, ok := decodeTLSPreview(encodeTLSPreview(session, tlsPreview{Fingerprint: fingerprint}, nonce), session, nonce); !ok || got != fingerprint {
		t.Fatalf("preview binding = %q, %v", got, ok)
	}
	if _, ok := decodeTLSPreview(encodeTLSPreview(session, tlsPreview{Fingerprint: fingerprint}, nonce), "other-session", nonce); ok {
		t.Fatal("preview was reusable by another session")
	}
	if _, ok := decodeTLSPreview(encodeTLSPreview(session, tlsPreview{Fingerprint: fingerprint}, nonce), session, nonce+"x"); ok {
		t.Fatal("preview was reusable with another nonce")
	}
	html := tlsConfirmationHTML(tlsPreview{Fingerprint: fingerprint}, true, "http://ops.example/__remote_ops/web/id", "/__remote_ops/web/id/a?b=1", nonce, "192.168.1.9")
	if !strings.Contains(html, "设备证书已变更") || !strings.Contains(html, `action="http://ops.example/__remote_ops/web/id/__remote_ops/upgrade-https"`) {
		t.Fatalf("confirmation page missing changed certificate protection: %s", html)
	}
}

func TestTLSConfirmationPageUsesSameOriginReferrerPolicyOnly(t *testing.T) {
	w := httptest.NewRecorder()
	writeTLSConfirmationPage(w, tlsPreview{Fingerprint: strings.Repeat("a", 64)}, false, "http://91.213.189.202:18080/__remote_ops/web/id", "/__remote_ops/web/id/", strings.Repeat("n", 43), "192.168.1.9")
	if got := w.Header().Get("Referrer-Policy"); got != "same-origin" {
		t.Fatalf("confirmation Referrer-Policy = %q, want same-origin", got)
	}
	if got := w.Header().Get("Content-Security-Policy"); !strings.Contains(got, "form-action 'self'") {
		t.Fatalf("confirmation CSP lost form restriction: %q", got)
	}
	// The ordinary proxy wrapper remains intentionally stricter for device pages.
	a := &app{}
	mux := a.routeWebProxy(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	plain := httptest.NewRecorder()
	mux.ServeHTTP(plain, httptest.NewRequest(http.MethodGet, "http://ops.example/device", nil))
	if got := plain.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("ordinary proxy Referrer-Policy = %q, want no-referrer", got)
	}
}

func TestTLSConfirmationPostRedirectSimulation(t *testing.T) {
	const nonce = "1234567890123456789012345678901234567890123"
	const next = "/__remote_ops/web/12345678-1234-1234-1234-123456789abc/"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/confirm" && r.Method == http.MethodGet {
			writeTLSConfirmationPage(w, tlsPreview{Fingerprint: strings.Repeat("a", 64)}, false, serverURLOrigin(r), next, nonce, "192.168.1.9")
			return
		}
		if r.URL.Path == "/confirm" && r.Method == http.MethodPost {
			if !sameProxyOrigin(r, serverURLOrigin(r)) || r.FormValue("nonce") != nonce {
				http.Error(w, "confirmation denied", http.StatusForbidden)
				return
			}
			http.Redirect(w, r, next, http.StatusSeeOther)
			return
		}
		if r.URL.Path == next {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	// Keep the test origin dynamic so it exercises the actual local HTTP listener.
	form, err := http.Get(server.URL + "/confirm")
	if err != nil {
		t.Fatal(err)
	}
	if got := form.Header.Get("Referrer-Policy"); got != "same-origin" {
		t.Fatalf("GET confirmation policy = %q", got)
	}
	_ = form.Body.Close()
	req, err := http.NewRequest(http.MethodPost, server.URL+"/confirm", strings.NewReader("nonce="+nonce))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", server.URL)
	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != next {
		t.Fatalf("confirmation POST = %d Location=%q, want 303 to %q", resp.StatusCode, resp.Header.Get("Location"), next)
	}
	bad, err := http.NewRequest(http.MethodPost, server.URL+"/confirm", strings.NewReader("nonce="+nonce))
	if err != nil {
		t.Fatal(err)
	}
	bad.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	bad.Header.Set("Origin", "null")
	badResp, err := client.Do(bad)
	if err != nil {
		t.Fatal(err)
	}
	defer badResp.Body.Close()
	if badResp.StatusCode != http.StatusForbidden {
		body, _ := io.ReadAll(badResp.Body)
		t.Fatalf("null Origin POST = %d body=%q, want 403", badResp.StatusCode, body)
	}
}

func serverURLOrigin(r *http.Request) string {
	u := url.URL{Scheme: "http", Host: r.Host}
	return u.String()
}
