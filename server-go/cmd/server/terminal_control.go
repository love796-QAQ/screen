package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func terminalPathAction(path, method string) string {
	if path == "/api/v1/terminal/updates" && method == http.MethodGet {
		return "terminal.read"
	}
	if (path == "/api/v1/terminal/updates/check" || path == "/api/v1/terminal/updates/start") && method == http.MethodPost {
		return "terminal.manage"
	}
	if path == "/api/v1/terminal/time" {
		if method == http.MethodGet {
			return "terminal.read"
		}
		if method == http.MethodPost {
			return "terminal.manage"
		}
		return ""
	}
	if method == http.MethodGet {
		switch path {
		case "/api/v1/terminal/network", "/api/v1/terminal/network/wifi", "/api/v1/terminal/network/hotspot", "/api/v1/terminal/network/known-wifi":
			return "terminal.read"
		case "/api/v1/terminal/network/confirm":
			return "terminal.manage"
		case "/api/v1/terminal/remote/screen", "/api/v1/terminal/remote/keyboard-state":
			return "terminal.input"
		case "/api/v1/terminal/remote/desktop":
			return "terminal.input"
		case "/api/v1/terminal/remote/input-stream":
			return "terminal.input"
		case "/api/v1/terminal/remote/desktop/status":
			return "terminal.input"
		}
	}
	if method == http.MethodPost {
		switch path {
		case "/api/v1/terminal/network/apply", "/api/v1/terminal/network/confirm", "/api/v1/terminal/network/hotspot", "/api/v1/terminal/network/known-wifi":
			return "terminal.manage"
		case "/api/v1/terminal/remote/input":
			return "terminal.input"
		}
	}
	if (path == "" || path == "/" || path == "/style.css" || path == "/app.js" || path == "/api/v1/terminal/info" || path == "/api/v1/terminal/capabilities" || strings.HasPrefix(path, "/api/v1/terminal/jobs/")) && (method == http.MethodGet || method == http.MethodHead) {
		return "terminal.read"
	}
	if method == http.MethodGet && safeNoVNCPath(path) {
		return "terminal.read"
	}
	if path == "/api/v1/terminal/kiosk" || path == "/api/v1/terminal/agent" {
		if method == http.MethodGet {
			return "terminal.read"
		}
		if method == http.MethodPut {
			return "terminal.manage"
		}
	}
	if path == "/api/v1/terminal/browser/cache-clear" && method == http.MethodPost {
		return "terminal.manage"
	}
	if path == "/api/v1/terminal/input" && method == http.MethodPost {
		return "terminal.input"
	}
	return ""
}

func safeNoVNCPath(path string) bool {
	if !strings.HasPrefix(path, "/novnc/") || strings.ContainsAny(path, "\\%:") || strings.Contains(path, "//") {
		return false
	}
	for _, component := range strings.Split(strings.TrimPrefix(path, "/novnc/"), "/") {
		if component == "" || component == "." || component == ".." {
			return false
		}
	}
	name := strings.ToLower(path)
	if strings.HasSuffix(name, "/license") {
		return true
	}
	for _, ext := range []string{".js", ".mjs", ".css", ".html", ".json", ".png", ".svg", ".gif", ".woff", ".woff2", ".ttf", ".ico", ".txt", ".md", ".webmanifest"} {
		if strings.HasSuffix(name, ext) {
			return true
		}
	}
	return false
}

func (a *app) terminalConfig(w http.ResponseWriter, r *http.Request) {
	// Keep the settings page inside the existing /api/v1 cookie scope. Do not
	// broaden the operator cookie to pages served by the device Web proxy.
	const prefix = "/api/v1/terminal-config/"
	if strings.HasPrefix(r.URL.Path, "/terminal-config/") {
		target := prefix + strings.TrimPrefix(r.URL.Path, "/terminal-config/")
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusPermanentRedirect)
		return
	}
	if !a.auth(w, r) {
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodPut && r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, prefix)
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) == 0 || parts[0] == "" || strings.ContainsAny(parts[0], ".%\\") {
		http.NotFound(w, r)
		return
	}
	gatewayID := parts[0]
	if len(parts) == 1 {
		http.Redirect(w, r, prefix+gatewayID+"/", http.StatusPermanentRedirect)
		return
	}
	path := "/"
	if len(parts) == 2 {
		path = "/" + parts[1]
	}
	if terminalInputWebSocketPath(path) && r.URL.RawQuery != "" {
		http.Error(w, "query parameters are not allowed", http.StatusBadRequest)
		return
	}
	if strings.Contains(path, "..") || strings.Contains(path, "\\") {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		if !sameProxyOrigin(r, requestScheme(r)+"://"+r.Host) {
			http.Error(w, "same-origin request required", http.StatusForbidden)
			return
		}
		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "application/json" {
			http.Error(w, "application/json required", http.StatusUnsupportedMediaType)
			return
		}
	}
	action := terminalPathAction(path, r.Method)
	if action == "" {
		http.NotFound(w, r)
		return
	}
	if path == "/api/v1/terminal/capabilities" {
		read, err := a.tenantGatewayAllowed(r.Context(), principal(r).UserID, gatewayID, "terminal.read")
		if err != nil {
			http.Error(w, "authorization unavailable", 503)
			return
		}
		manage, err := a.tenantGatewayAllowed(r.Context(), principal(r).UserID, gatewayID, "terminal.manage")
		if err != nil {
			http.Error(w, "authorization unavailable", 503)
			return
		}
		input, err := a.tenantGatewayAllowed(r.Context(), principal(r).UserID, gatewayID, "terminal.input")
		if err != nil {
			http.Error(w, "authorization unavailable", 503)
			return
		}
		if !read && !manage {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		jsonOut(w, map[string]bool{"read": read || manage, "manage": manage, "input": input})
		return
	}
	allowed, err := a.tenantGatewayAllowed(r.Context(), principal(r).UserID, gatewayID, action)
	if err != nil {
		http.Error(w, "authorization unavailable", http.StatusServiceUnavailable)
		return
	}
	if !allowed && action == "terminal.read" {
		allowed, err = a.tenantGatewayAllowed(r.Context(), principal(r).UserID, gatewayID, "terminal.manage")
	}
	if err != nil {
		http.Error(w, "authorization unavailable", http.StatusServiceUnavailable)
		return
	}
	if !allowed {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	started := time.Now()
	if terminalInputWebSocketPath(path) {
		ctx, release, ok := a.beginTerminalInput(r.Context(), principal(r), gatewayID)
		if !ok {
			http.Error(w, "login expired", http.StatusUnauthorized)
			return
		}
		defer release()
		a.proxyTerminalDesktop(w, r.WithContext(ctx), gatewayID, action, started)
		return
	}
	if r.Method == http.MethodGet && (path == "/" || path == "/style.css" || path == "/app.js") {
		w.Header().Set("Cache-Control", "no-store")
	}
	session := &remoteSession{ID: "terminal-config", GatewayID: gatewayID, Type: "web", TargetType: "terminal_config", UserID: principal(r).UserID, AccessAction: action}
	transport := &http.Transport{DisableKeepAlives: true, DisableCompression: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		if r.Method != http.MethodGet {
			return a.dialSessionTarget(ctx, session)
		}
		return a.dialTerminalRead(r.Context(), session)
	}}
	defer transport.CloseIdleConnections()
	forward, err := terminalProxyRequest(r, path, gatewayID, action)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if path == "/" {
		forward.Header.Set("Accept-Encoding", "identity")
	}
	resp, err := transport.RoundTrip(forward)
	if err != nil {
		http.Error(w, "terminal unavailable", http.StatusBadGateway)
		a.auditTerminalConfig(r, gatewayID, action, "failed", path, started)
		return
	}
	defer resp.Body.Close()
	for key, values := range resp.Header {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	var body io.Reader = resp.Body
	if path == "/" && r.Method == http.MethodGet && resp.StatusCode == 200 && strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") && resp.Header.Get("Content-Encoding") == "" {
		// Only the managed terminal shell gets the platform activity listener.
		html, err := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
		if err != nil || len(html) > 2<<20 {
			http.Error(w, "invalid terminal page", http.StatusBadGateway)
			return
		}
		body = bytes.NewReader(bytes.Replace(html, []byte("</head>"), []byte(`<script defer data-terminal-control src="/auth.js?v=20261218-session"></script></head>`), 1))
		w.Header().Del("Content-Length")
		w.Header().Del("ETag")
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, body)
	outcome := "success"
	if resp.StatusCode >= 400 {
		outcome = "failed"
	}
	a.auditTerminalConfig(r, gatewayID, action, outcome, path, started)
}

func (a *app) proxyTerminalDesktop(w http.ResponseWriter, r *http.Request, gatewayID, action string, started time.Time) {
	a.proxyTerminalDesktopWithDial(w, r, gatewayID, action, started, a.dialSessionTarget)
}

func (a *app) proxyTerminalDesktopWithDial(w http.ResponseWriter, r *http.Request, gatewayID, action string, started time.Time, dial func(context.Context, *remoteSession) (net.Conn, error)) {
	_, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/api/v1/terminal-config/"), "/")
	path := "/" + rest
	if !terminalInputWebSocketPath(path) || r.Method != http.MethodGet || r.URL.RawQuery != "" || !sameProxyOrigin(r, requestScheme(r)+"://"+r.Host) || !websocketUpgrade(r) {
		http.Error(w, "same-origin websocket upgrade required", http.StatusForbidden)
		a.auditTerminalConfig(r, gatewayID, action, "failed", r.URL.Path, started)
		return
	}
	session := &remoteSession{ID: "terminal-config", GatewayID: gatewayID, Type: "web", TargetType: "terminal_config", UserID: principal(r).UserID, AccessAction: action}
	conn, err := dial(r.Context(), session)
	if err != nil {
		http.Error(w, "terminal unavailable", http.StatusBadGateway)
		a.auditTerminalConfig(r, gatewayID, action, "failed", r.URL.Path, started)
		return
	}
	defer conn.Close()
	forward, err := terminalProxyRequest(r, path, gatewayID, action)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if err = conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		http.Error(w, "terminal unavailable", http.StatusBadGateway)
		return
	}
	if err = forward.Write(conn); err != nil {
		http.Error(w, "terminal unavailable", http.StatusBadGateway)
		a.auditTerminalConfig(r, gatewayID, action, "failed", r.URL.Path, started)
		return
	}
	upstream := bufio.NewReader(conn)
	response, err := http.ReadResponse(upstream, forward)
	if err != nil || response.StatusCode != http.StatusSwitchingProtocols || !headerToken(response.Header, "Connection", "upgrade") || !strings.EqualFold(response.Header.Get("Upgrade"), "websocket") || response.Header.Get("Sec-WebSocket-Accept") != websocketAccept(r.Header.Get("Sec-WebSocket-Key")) {
		if err == nil {
			defer response.Body.Close()
			for key, values := range response.Header {
				for _, value := range values {
					w.Header().Add(key, value)
				}
			}
			status := response.StatusCode
			if status == http.StatusSwitchingProtocols || status < 400 || status > 599 {
				status = http.StatusBadGateway
			}
			http.Error(w, "terminal websocket upgrade rejected", status)
		} else {
			http.Error(w, "terminal unavailable", http.StatusBadGateway)
		}
		a.auditTerminalConfig(r, gatewayID, action, "failed", r.URL.Path, started)
		return
	}
	if err = conn.SetDeadline(time.Time{}); err != nil {
		return
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "websocket unsupported", http.StatusInternalServerError)
		return
	}
	client, rw, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer client.Close()
	stopCancellation := context.AfterFunc(r.Context(), func() {
		_ = conn.Close()
		_ = client.Close()
	})
	defer stopCancellation()
	_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
	for key, values := range response.Header {
		for _, value := range values {
			_, _ = rw.WriteString(key + ": " + value + "\r\n")
		}
	}
	_, _ = rw.WriteString("\r\n")
	if err = rw.Flush(); err != nil {
		return
	}
	clientReader := rw.Reader
	copyDone := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(conn, clientReader)
		if cw, ok := conn.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
		copyDone <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(client, upstream)
		if cw, ok := client.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
		copyDone <- struct{}{}
	}()
	<-copyDone
	_ = conn.Close()
	_ = client.Close()
	<-copyDone
	a.auditTerminalConfig(r, gatewayID, action, "success", r.URL.Path, started)
}

func terminalInputWebSocketPath(path string) bool {
	return path == "/api/v1/terminal/remote/desktop" || path == "/api/v1/terminal/remote/input-stream"
}

func websocketAccept(key string) string {
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func websocketUpgrade(r *http.Request) bool {
	key, err := base64.StdEncoding.DecodeString(r.Header.Get("Sec-WebSocket-Key"))
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") && headerToken(r.Header, "Connection", "upgrade") && r.Header.Get("Sec-WebSocket-Version") == "13" && err == nil && len(key) == 16
}

func headerToken(h http.Header, key, token string) bool {
	for _, value := range h.Values(key) {
		for _, item := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(item), token) {
				return true
			}
		}
	}
	return false
}

func (a *app) auditTerminalConfig(r *http.Request, gatewayID, action, outcome, path string, started time.Time) {
	if a.db == nil {
		return
	}
	_, _ = a.db.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,target_port,result,action,outcome,started_at,ended_at) SELECT NULLIF($1,'')::uuid,c.school_id,g.canteen_id,g.id,0,$4,$2,$3,$5,now() FROM gateways g JOIN canteens c ON c.id=g.canteen_id WHERE g.gateway_id=$6`, principal(r).UserID, action, outcome, path, started, gatewayID)
}

func terminalProxyRequest(r *http.Request, path, gatewayID, action string) (*http.Request, error) {
	requestID, err := newRequestID()
	if err != nil {
		return nil, err
	}
	forward := r.Clone(r.Context())
	forward.URL = &url.URL{Scheme: "http", Host: "terminal-control", Path: path, RawQuery: r.URL.RawQuery}
	forward.Host = "terminal-control"
	forward.RequestURI = ""
	for _, key := range []string{"Authorization", "Cookie", "Origin", "Referer", "Proxy-Authorization", "Proxy-Connection"} {
		forward.Header.Del(key)
	}
	forward.Header.Set("X-Terminal-User", principal(r).UserID)
	forward.Header.Set("X-Terminal-Gateway", gatewayID)
	forward.Header.Set("X-Terminal-Action", action)
	forward.Header.Set("X-Terminal-Expires", time.Now().Add(90*time.Second).UTC().Format(time.RFC3339))
	forward.Header.Set("X-Terminal-Request-ID", requestID)
	return forward, nil
}

// On startup a valid gateway can still be absent from conns. Give it a
// bounded window to register and obtain an authorized route before dialing.
// No HTTP request has been sent yet. Writes are never replayed.
func (a *app) dialTerminalRead(ctx context.Context, s *remoteSession) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for {
		conn, err := a.dialSessionTarget(ctx, s)
		if err == nil || ctx.Err() != nil {
			return conn, err
		}
		a.mu.RLock()
		agent := a.conns[s.GatewayID]
		recovering := time.Since(a.startedAt) < 45*time.Second || (agent != nil && time.Since(agent.registeredAt) < 45*time.Second)
		a.mu.RUnlock()
		if !recovering {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(750 * time.Millisecond):
		}
	}
}
