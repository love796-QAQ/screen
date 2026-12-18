package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

const shareFixedSQL = `SELECT EXISTS(SELECT 1 FROM devices d JOIN gateways g ON g.id=d.gateway_id WHERE g.gateway_id=$1 AND host(d.current_ip)=$2 AND d.is_fixed)`

func (a *app) installShares(mux *http.ServeMux) {
	h := &shareHub{a: a, active: make(map[*deviceShare]context.CancelFunc)}
	mux.HandleFunc("/device-share.js", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "/web/device-share.js") })
	mux.HandleFunc("/api/v1/device-shares", h.admin)
	if a.db == nil {
		return
	}
	if addr := os.Getenv("SHARE_SSH_ADDR"); addr != "" {
		if err := h.startJump(addr); err != nil {
			log.Printf("SSH sharing disabled: %v", err)
		}
	}
	for _, addr := range strings.Split(os.Getenv("SHARE_WEB_ADDR"), ",") {
		addr = strings.TrimSpace(addr)
		if addr == "" {
			continue
		}
		if err := h.startWeb(addr); err != nil {
			log.Printf("Web sharing disabled: %v", err)
		}
	}
}

var shareAddress = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]+:[0-9]{1,5}$`)

func shareListen(addr, bind string) (net.Listener, error) {
	if !shareAddress.MatchString(addr) {
		return nil, fmt.Errorf("expected hostname:port")
	}
	_, port, _ := net.SplitHostPort(addr)
	n, _ := strconv.Atoi(port)
	if n < 1 || n > 65535 {
		return nil, fmt.Errorf("invalid port")
	}
	return net.Listen("tcp", net.JoinHostPort(bind, port))
}
func (h *shareHub) startJump(addr string) error {
	key, e := os.ReadFile(os.Getenv("SHARE_SSH_HOST_KEY"))
	if e != nil {
		return e
	}
	signer, e := ssh.ParsePrivateKey(key)
	if e != nil {
		return e
	}
	listener, e := shareListen(addr, os.Getenv("SHARE_BIND"))
	if e != nil {
		return e
	}
	h.jump = addr
	h.fingerprint = ssh.FingerprintSHA256(signer.PublicKey())
	go func() {
		slots := make(chan struct{}, 64)
		for {
			c, e := listener.Accept()
			if e != nil {
				return
			}
			select {
			case slots <- struct{}{}:
				go func() { defer func() { <-slots }(); h.serveJump(c, signer) }()
			default:
				c.Close()
			}
		}
	}()
	return nil
}
func (h *shareHub) serveJump(c net.Conn, key ssh.Signer) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(20 * time.Second))
	var s *deviceShare
	cfg := &ssh.ServerConfig{MaxAuthTries: 3, PasswordCallback: func(m ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
		ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		v := h.credential(ctx, m.User())
		if v == nil || v.SSHPort == 0 || !v.matches(string(p), false) {
			if v != nil && v.SSHPort != 0 {
				h.shareEvent(v.ID, "", "share_auth_failed", true)
			}
			return nil, fmt.Errorf("denied")
		}
		s = v
		return nil, nil
	}}
	cfg.AddHostKey(key)
	conn, channels, requests, e := ssh.NewServerConn(c, cfg)
	if e != nil {
		return
	}
	defer conn.Close()
	go ssh.DiscardRequests(requests)
	for ch := range channels {
		if !s.accepts(ch) {
			h.shareEvent(s.ID, "", "share_denied", true)
			ch.Reject(ssh.Prohibited, "target denied")
			continue
		}
		ctx, stop := context.WithCancel(context.Background())
		defer stop()
		if !h.ready(s, s.SSHPort) {
			ch.Reject(ssh.ConnectionFailed, "network not ready; retry shortly")
			h.shareEvent(s.ID, "", "share_offline", true)
			return
		}
		upstream, e := h.dial(ctx, s, "ssh")
		if e != nil {
			if err, ok := e.(net.Error); ok && err.Timeout() {
				ch.Reject(ssh.ConnectionFailed, "target timed out")
				h.shareEvent(s.ID, "", "share_timeout", true)
			} else {
				ch.Reject(ssh.ConnectionFailed, "target unavailable")
				h.shareEvent(s.ID, "", "share_unavailable", true)
			}
			return
		}
		defer upstream.Close()
		pipe, reqs, e := ch.Accept()
		if e != nil {
			return
		}
		defer pipe.Close()
		go ssh.DiscardRequests(reqs)
		c.SetDeadline(time.Time{})
		h.shareEvent(s.ID, "", "share_ssh", false)
		log.Printf("device share ssh id=%s source=%s", s.ID, c.RemoteAddr())
		// One forwarded stream per connection. No shell, agent or other forwards.
		go func() {
			for extra := range channels {
				extra.Reject(ssh.Prohibited, "single stream")
			}
		}()
		done := make(chan struct{}, 2)
		go func() { io.Copy(upstream, pipe); done <- struct{}{} }()
		go func() { io.Copy(pipe, upstream); done <- struct{}{} }()
		<-done
		return
	}
}
func (s *deviceShare) accepts(ch ssh.NewChannel) bool {
	var d struct {
		Host       string
		Port       uint32
		Origin     string
		OriginPort uint32
	}
	return ch.ChannelType() == "direct-tcpip" && ssh.Unmarshal(ch.ExtraData(), &d) == nil && d.Host == s.session("ssh").Host && d.Port == uint32(s.SSHPort)
}

func (h *shareHub) startWeb(addr string) error {
	cert, e := tls.LoadX509KeyPair(env("SHARE_WEB_CERT", os.Getenv("TLS_CERT_FILE")), env("SHARE_WEB_KEY", os.Getenv("TLS_KEY_FILE")))
	if e != nil {
		return e
	}
	host, _, e := net.SplitHostPort(addr)
	if e != nil {
		return e
	}
	if cert.Leaf == nil {
		cert.Leaf, e = x509.ParseCertificate(cert.Certificate[0])
		if e != nil {
			return e
		}
	}
	if e = cert.Leaf.VerifyHostname(host); e != nil {
		return e
	}
	listener, e := shareListen(addr, os.Getenv("SHARE_BIND"))
	if e != nil {
		return e
	}
	authority := strings.TrimSuffix(strings.ToLower(addr), ":443")
	h.web = append(h.web, authority)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.serveWeb(w, r, authority) }), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}}
	go func() { log.Printf("share web stopped: %v", srv.ServeTLS(listener, "", "")) }()
	return nil
}

const shareCookie = "__Host-device-share"

func (h *shareHub) serveWeb(w http.ResponseWriter, r *http.Request, authority string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.Host != authority || r.TLS == nil || r.TLS.ServerName != strings.Split(authority, ":")[0] || r.Method == "CONNECT" || r.URL.IsAbs() || r.Header.Get("Service-Worker") != "" || r.Header.Get("Sec-Fetch-Dest") == "serviceworker" {
		http.NotFound(w, r)
		return
	}
	var id string
	if h.a.db.QueryRowContext(r.Context(), "SELECT id FROM device_shares WHERE web_addr=$1 AND "+liveShare, authority).Scan(&id) != nil {
		http.NotFound(w, r)
		return
	}
	openPath := "/__share_open/" + id
	loginPath := "/__share_login/" + id
	if strings.HasPrefix(r.URL.Path, "/__share_") && r.URL.Path != openPath && r.URL.Path != loginPath {
		http.NotFound(w, r)
		return
	}
	cookieName := shareCookie + "-" + id
	prefix := "Share_" + id + "_"
	s := h.credential(r.Context(), id)
	if s == nil || s.WebPort == 0 {
		http.NotFound(w, r)
		return
	}
	if r.URL.Path == loginPath {
		if r.Method != "POST" || r.Header.Get("Origin") != "https://"+r.Host || !s.matches(r.Header.Get("X-Share-Secret"), true) {
			if r.Method == "POST" && r.Header.Get("Origin") == "https://"+r.Host {
				h.shareEvent(id, "", "share_auth_failed", true)
			}
			http.Error(w, "链接无效", 403)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: cookieName, Value: r.Header.Get("X-Share-Secret"), Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
		h.shareEvent(id, "", "share_web", false)
		log.Printf("device share web id=%s source=%s", s.ID, r.RemoteAddr)
		w.WriteHeader(204)
		return
	}
	cookie, e := r.Cookie(cookieName)
	if r.URL.Path == openPath || e != nil || !s.matches(cookie.Value, true) {
		if r.Method != "GET" || r.URL.Path != openPath {
			http.Error(w, "请重新打开分享链接", 403)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<!doctype html><meta charset="utf-8"><p>正在连接设备…</p><script>const key=location.hash.slice(1),login=location.pathname.replace("__share_open","__share_login");history.replaceState(null,'','/');fetch(login,{method:'POST',headers:{'X-Share-Secret':key}}).then(r=>{if(r.ok)location.replace('/');else document.querySelector('p').textContent='请打开完整的分享链接'}).catch(()=>document.querySelector('p').textContent='连接失败')</script>`)
		return
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "none" && site != "same-origin" {
		http.Error(w, "origin", 403)
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != "https://"+r.Host {
		http.Error(w, "origin", 403)
		return
	}
	if !h.ready(s, s.WebPort) {
		w.Header().Set("Retry-After", "3")
		http.Error(w, "组网暂未就绪，请稍后刷新", 503)
		return
	}
	if s.Target == "gateway" {
		const base = "/terminal-config/share"
		if r.URL.Path == "/" {
			http.Redirect(w, r, base+"/", http.StatusFound)
			return
		}
		if !strings.HasPrefix(r.URL.Path, base+"/") {
			http.NotFound(w, r)
			return
		}
		path := strings.TrimPrefix(r.URL.Path, base)
		if terminalPathAction(path, r.Method) != "terminal.read" || strings.Contains(path, "..") || strings.Contains(path, "\\") || r.Header.Get("Upgrade") != "" {
			http.Error(w, "只读分享", 403)
			return
		}
		if path == "/api/v1/terminal/capabilities" {
			jsonOut(w, map[string]bool{"read": true, "manage": false, "input": false})
			return
		}
		ctx := context.WithValue(r.Context(), principalKey{}, loginSession{UserID: s.owner})
		forward, err := terminalProxyRequest(r.WithContext(ctx), path, s.Gateway, "terminal.read")
		if err != nil {
			http.Error(w, "terminal unavailable", 502)
			return
		}
		transport := &http.Transport{DisableKeepAlives: true, ResponseHeaderTimeout: 30 * time.Second, DialContext: func(_ context.Context, _, _ string) (net.Conn, error) { return h.dial(ctx, s, "web") }}
		resp, err := transport.RoundTrip(forward)
		if err != nil {
			http.Error(w, "terminal unavailable", 502)
			return
		}
		defer resp.Body.Close()
		w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
		w.Header().Set("Content-Security-Policy", "worker-src 'none'; frame-ancestors 'self'")
		if encoding := resp.Header.Get("Content-Encoding"); encoding != "" {
			w.Header().Set("Content-Encoding", encoding)
		}
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, resp.Body)
		return
	}
	target := s.session("web")
	u := &url.URL{Scheme: "http", Host: net.JoinHostPort(target.Host, strconv.Itoa(target.Port))}
	if s.WebTLS {
		u.Scheme = "https"
	}
	transport := &http.Transport{DisableKeepAlives: true, ResponseHeaderTimeout: 30 * time.Second, TLSHandshakeTimeout: 10 * time.Second, DialContext: func(_ context.Context, _, _ string) (net.Conn, error) { return h.dial(r.Context(), s, "web") }}
	proxy := httputil.ReverseProxy{Transport: transport, Rewrite: func(p *httputil.ProxyRequest) {
		p.SetURL(u)
		hdr := p.Out.Header
		hdr.Del("Cookie")
		hdr.Del("X-Share-Secret")
		hdr.Del("Referer")
		proxyRequestCookies(p.In, p.Out, prefix)
		if hdr.Get("Origin") != "" {
			hdr.Set("Origin", u.String())
		}
	}, ModifyResponse: func(resp *http.Response) error {
		cookies := resp.Cookies()
		resp.Header.Del("Set-Cookie")
		for _, c := range cookies {
			if c.Name != "" {
				c.Name = deviceCookieName(c.Name, prefix)
				c.HttpOnly = true
				c.Domain = ""
				c.Secure = true
				resp.Header.Add("Set-Cookie", c.String())
			}
		}
		for _, k := range []string{"Clear-Site-Data", "Alt-Svc", "Service-Worker-Allowed"} {
			resp.Header.Del(k)
		}
		resp.Header.Set("Cache-Control", "no-store")
		resp.Header.Add("Content-Security-Policy", "worker-src 'none'; frame-ancestors 'self'")
		for k := range resp.Header {
			if strings.HasPrefix(k, "Access-Control-") {
				resp.Header.Del(k)
			}
		}
		resp.Header.Set("Referrer-Policy", "no-referrer")
		if loc, e := resp.Location(); e == nil && loc.IsAbs() && loc.Hostname() == target.Host {
			loc.Scheme = "https"
			loc.Host = r.Host
			resp.Header.Set("Location", loc.String())
		}
		return nil
	}}
	proxy.ServeHTTP(w, r)
}

func (h *shareHub) ready(s *deviceShare, port int) bool {
	if s.Client == "" {
		kind := "web"
		if port == s.SSHPort {
			kind = "ssh"
		}
		h.a.mu.RLock()
		_, ok := h.a.browserRoutes.lookup(s.session(kind))
		h.a.mu.RUnlock()
		return ok
	}
	_, ok := h.a.shareRoute(s, port)
	return ok
}
