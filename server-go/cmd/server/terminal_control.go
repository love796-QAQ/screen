package main

import (
	"context"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func terminalPathAction(path, method string) string {
	if method == http.MethodGet {
		switch path {
		case "/api/v1/terminal/network", "/api/v1/terminal/network/wifi", "/api/v1/terminal/network/hotspot":
			return "terminal.read"
		case "/api/v1/terminal/network/confirm":
			return "terminal.manage"
		case "/api/v1/terminal/remote/screen":
			return "terminal.input"
		}
	}
	if method == http.MethodPost {
		switch path {
		case "/api/v1/terminal/network/apply", "/api/v1/terminal/network/confirm", "/api/v1/terminal/network/hotspot":
			return "terminal.manage"
		case "/api/v1/terminal/remote/input":
			return "terminal.input"
		}
	}
	if (path == "" || path == "/" || path == "/style.css" || path == "/app.js" || path == "/api/v1/terminal/info" || path == "/api/v1/terminal/capabilities" || strings.HasPrefix(path, "/api/v1/terminal/jobs/")) && (method == http.MethodGet || method == http.MethodHead) {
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
	if r.Method == http.MethodGet && (path == "/" || path == "/style.css" || path == "/app.js") {
		w.Header().Set("Cache-Control", "no-store")
	}
	session := &remoteSession{ID: "terminal-config", GatewayID: gatewayID, Type: "web", TargetType: "terminal_config", UserID: principal(r).UserID, AccessAction: action}
	transport := &http.Transport{DisableKeepAlives: true, DisableCompression: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return a.dialSessionTarget(ctx, session) }}
	defer transport.CloseIdleConnections()
	forward := r.Clone(r.Context())
	forward.URL = &url.URL{Scheme: "http", Host: "terminal-control", Path: path, RawQuery: r.URL.RawQuery}
	forward.Host = "terminal-control"
	forward.Header = forward.Header.Clone()
	forward.Header.Del("Authorization")
	forward.Header.Del("Cookie")
	forward.Header.Del("Origin")
	forward.Header.Del("Referer")
	requestID, err := newAgentStreamID()
	if err != nil {
		http.Error(w, "internal error", 500)
		return
	}
	forward.Header.Set("X-Terminal-User", principal(r).UserID)
	forward.Header.Set("X-Terminal-Gateway", gatewayID)
	forward.Header.Set("X-Terminal-Action", action)
	forward.Header.Set("X-Terminal-Expires", time.Now().Add(90*time.Second).UTC().Format(time.RFC3339))
	forward.Header.Set("X-Terminal-Request-ID", requestID)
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
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
	outcome := "success"
	if resp.StatusCode >= 400 {
		outcome = "failed"
	}
	a.auditTerminalConfig(r, gatewayID, action, outcome, path, started)
}

func (a *app) auditTerminalConfig(r *http.Request, gatewayID, action, outcome, path string, started time.Time) {
	if a.db == nil {
		return
	}
	_, _ = a.db.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,target_port,result,action,outcome,started_at,ended_at) SELECT NULLIF($1,'')::uuid,c.school_id,g.canteen_id,g.id,0,$4,$2,$3,$5,now() FROM gateways g JOIN canteens c ON c.id=g.canteen_id WHERE g.gateway_id=$6`, principal(r).UserID, action, outcome, path, started, gatewayID)
}
