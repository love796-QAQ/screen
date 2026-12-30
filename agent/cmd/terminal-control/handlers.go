package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"example.edu/canteen-agent/internal/httpaddress"
)

type cachedAsset struct {
	raw  []byte
	gzip []byte
	etag string
}

var embeddedAssetCache sync.Map

const (
	gzipMinCompressLen = 1024
)

var inputLock sync.Mutex
var inputRequests sync.Map

func (s *service) installHandlers(mux *http.ServeMux, internal bool) {
	installNetworkHandlers(mux, internal)
	s.installUpdateHandlers(mux, internal)
	s.installRemoteHandlers(mux, internal)
	mux.HandleFunc("/api/v1/terminal/time", s.auth(internal, s.clock))
	mux.HandleFunc("/api/v1/terminal/info", s.auth(internal, s.info))
	mux.HandleFunc("/api/v1/terminal/capabilities", s.auth(internal, func(w http.ResponseWriter, r *http.Request) {
		jsonReply(w, map[string]bool{"read": true, "manage": true, "input": true})
	}))
	mux.HandleFunc("/api/v1/terminal/kiosk", s.auth(internal, s.kiosk))
	mux.HandleFunc("/api/v1/terminal/agent", s.auth(internal, s.agent))
	if !internal {
		mux.HandleFunc("/api/v1/terminal/address/validate", s.auth(false, s.validateAddress))
	}
	mux.HandleFunc("/api/v1/terminal/input", s.auth(internal, s.input))
	mux.HandleFunc("/api/v1/terminal/browser/cache-clear", s.auth(internal, s.cacheClear))
	mux.HandleFunc("/api/v1/terminal/jobs/", s.auth(internal, s.getJob))
	mux.HandleFunc("/style.css", func(w http.ResponseWriter, r *http.Request) {
		s.asset(w, r, "web/style.css", "text/css; charset=utf-8")
	})
	mux.HandleFunc("/app.js", func(w http.ResponseWriter, r *http.Request) {
		s.asset(w, r, "web/app.js", "text/javascript; charset=utf-8")
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && r.URL.Path != "/index.html" {
			http.NotFound(w, r)
			return
		}
		s.asset(w, r, "web/index.html", "text/html; charset=utf-8")
	})
}

func loadCachedAsset(name string) (*cachedAsset, error) {
	if cached, ok := embeddedAssetCache.Load(name); ok {
		return cached.(*cachedAsset), nil
	}
	data, err := webFiles.ReadFile(name)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	entry := &cachedAsset{
		raw:  data,
		etag: `W/"` + hex.EncodeToString(sum[:16]) + `"`,
	}
	if len(data) >= gzipMinCompressLen {
		var buf bytes.Buffer
		if zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression); err == nil {
			_, wErr := zw.Write(data)
			cErr := zw.Close()
			if wErr == nil && cErr == nil && buf.Len() < len(data) {
				entry.gzip = buf.Bytes()
			}
		}
	}
	embeddedAssetCache.Store(name, entry)
	return entry, nil
}

func acceptsGzipEncoding(header string) bool {
	bestQ := -1.0
	for _, item := range strings.Split(header, ",") {
		name, params, err := mime.ParseMediaType(strings.TrimSpace(item))
		if err != nil || (name != "gzip" && name != "x-gzip") {
			continue
		}
		q := 1.0
		if rawQ, ok := params["q"]; ok {
			v, err := strconv.ParseFloat(rawQ, 64)
			if err != nil || v < 0 || v > 1 {
				continue
			}
			q = v
		}
		if q > bestQ {
			bestQ = q
		}
	}
	return bestQ > 0
}

func etagMatches(ifNoneMatch, etag string) bool {
	if ifNoneMatch == "" || etag == "" {
		return false
	}
	for _, candidate := range strings.Split(ifNoneMatch, ",") {
		token := strings.TrimSpace(candidate)
		if token == "*" || token == etag || strings.TrimPrefix(token, "W/") == strings.TrimPrefix(etag, "W/") {
			return true
		}
	}
	return false
}

func (s *service) asset(w http.ResponseWriter, r *http.Request, name, contentType string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	entry, err := loadCachedAsset(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("ETag", entry.etag)
	w.Header().Add("Vary", "Accept-Encoding")
	if strings.HasPrefix(contentType, "text/html") {
		w.Header().Set("X-Frame-Options", "DENY")
	}
	if etagMatches(r.Header.Get("If-None-Match"), entry.etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	payload := entry.raw
	if len(entry.gzip) > 0 && acceptsGzipEncoding(r.Header.Get("Accept-Encoding")) {
		w.Header().Set("Content-Encoding", "gzip")
		payload = entry.gzip
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(payload)
}
func (s *service) auth(internal bool, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if internal {
			expires, err := time.Parse(time.RFC3339, r.Header.Get("X-Terminal-Expires"))
			if err != nil || time.Now().After(expires) || time.Until(expires) > 2*time.Minute || r.Header.Get("X-Terminal-User") == "" || r.Header.Get("X-Terminal-Gateway") == "" || r.Header.Get("X-Terminal-Request-ID") == "" || !internalPermissionAllowed(r.Header.Get("X-Terminal-Action"), r.URL.Path, r.Method) {
				http.Error(w, "internal authorization context invalid", 403)
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), managementContextKey{}, managementRequest{Gateway: r.Header.Get("X-Terminal-Gateway"), RequestID: r.Header.Get("X-Terminal-Request-ID")}))
		} else {
			if r.Method != http.MethodGet {
				origin := r.Header.Get("Origin")
				u, err := url.Parse(origin)
				requestScheme := "http"
				if r.TLS != nil {
					requestScheme = "https"
				}
				fetchSite := r.Header.Get("Sec-Fetch-Site")
				if origin == "" || err != nil || u.User != nil || u.Host != r.Host || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Scheme != requestScheme || (fetchSite != "" && fetchSite != "same-origin") {
					http.Error(w, "forbidden", 403)
					return
				}
			}
		}
		next(w, r)
	}
}
func internalPermissionAllowed(action, path, method string) bool {
	if required := updatePermission(path, method); required != "" {
		return action == required || (required == "terminal.read" && action == "terminal.manage")
	}
	if required := clockPermission(path, method); required != "" {
		return action == required || (required == "terminal.read" && action == "terminal.manage")
	}
	if required := networkPermission(path, method); required != "" {
		return action == required || (required == "terminal.read" && action == "terminal.manage")
	}
	if required := remotePermission(path, method); required != "" {
		return action == required
	}
	required := ""
	switch {
	case path == "/" || path == "/style.css" || path == "/app.js" || path == "/api/v1/terminal/info" || strings.HasPrefix(path, "/api/v1/terminal/jobs/"):
		if method == http.MethodGet || method == http.MethodHead {
			required = "terminal.read"
		}
	case path == "/api/v1/terminal/kiosk" || path == "/api/v1/terminal/agent":
		if method == http.MethodGet {
			required = "terminal.read"
		} else if method == http.MethodPut {
			required = "terminal.manage"
		}
	case path == "/api/v1/terminal/browser/cache-clear":
		if method == http.MethodPost {
			required = "terminal.manage"
		}
	case path == "/api/v1/terminal/input":
		if method == http.MethodPost {
			required = "terminal.input"
		}
	}
	return required != "" && (action == required || (required == "terminal.read" && action == "terminal.manage"))
}
func (s *service) info(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	host, _ := os.Hostname()
	versionData, versionErr := os.ReadFile(filepath.Join(stateDir, "version"))
	terminalVersion := "终端版本未提供"
	agentVersion := "未提供"
	commit := "未提供"
	installMode := "未提供"
	if versionErr == nil {
		lines := strings.Split(strings.TrimSpace(string(versionData)), "\n")
		if len(lines) > 0 && strings.TrimSpace(lines[0]) != "" {
			terminalVersion = strings.TrimSpace(lines[0])
		}
		for _, line := range lines[1:] {
			key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
			if !ok {
				continue
			}
			switch key {
			case "agent":
				agentVersion = value
			case "commit":
				commit = value
			case "install-mode":
				installMode = value
			}
		}
	}
	current, _ := os.ReadFile(filepath.Join(stateDir, "kiosk-url"))
	// The installed binary can be updated independently of terminal metadata.
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, "/usr/local/bin/canteen-agent", "--version").Output(); err == nil && strings.TrimSpace(string(output)) != "" {
		agentVersion = strings.TrimSpace(string(output))
	} else {
		agentVersion = "未提供"
	}
	jsonReply(w, map[string]any{"hostname": host, "version": terminalVersion, "terminalVersion": terminalVersion, "agentVersion": agentVersion, "commit": commit, "installMode": installMode, "versionMetadataAvailable": versionErr == nil, "kioskUrl": strings.TrimSpace(string(current)), "addresses": terminalIPv4Addresses(), "browserProcessRunning": kioskBrowserRunning()})
}

// Report only the kiosk browser process. This cannot establish page playback.
func kioskBrowserRunning() bool {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
		if err != nil {
			continue
		}
		// Chromium may rewrite argv as a single space-delimited process title.
 args := strings.Fields(strings.ReplaceAll(string(data), "\x00", " "))
		if len(args) == 0 || filepath.Base(args[0]) != "chromium" {
			continue
		}
		kiosk, profile, child := false, false, false
		for _, arg := range args[1:] {
			if arg == "--kiosk" {
				kiosk = true
			}
			if arg == "--user-data-dir=/var/lib/screen-kiosk/chromium-profile" {
				profile = true
			}
			if strings.HasPrefix(arg, "--type=") {
				child = true
			}
		}
		if kiosk && profile && !child {
			return true
		}
	}
	return false
}

func terminalIPv4Addresses() []string {
	addrs := []string{}
	ifaces, _ := net.Interfaces()
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		as, _ := iface.Addrs()
		for _, a := range as {
			if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.To4() != nil {
				addrs = append(addrs, iface.Name+": "+ipnet.IP.String())
			}
		}
	}
	return addrs
}
func agentConnectionStatus(configPath, statusDir string, now time.Time) (string, string) {
	connectedInfo, err := os.Stat(filepath.Join(statusDir, "connected"))
	if err != nil {
		if os.IsNotExist(err) {
			return "disconnected", "unknown"
		}
		return "unknown", "unknown"
	}
	age := now.Sub(connectedInfo.ModTime())
	if age < 0 || age >= 65*time.Second {
		return "disconnected", "unknown"
	}
	if configured, statErr := os.Stat(configPath); statErr == nil {
		if connectedInfo.ModTime().Before(configured.ModTime()) {
			return "disconnected", "unknown"
		}
	} else if !os.IsNotExist(statErr) {
		return "unknown", "unknown"
	}
	if _, err := os.Stat(filepath.Join(statusDir, "bound")); err == nil {
		return "connected", "bound"
	} else if os.IsNotExist(err) {
		return "connected", "unbound"
	}
	return "connected", "unknown"
}

func configuredAgentURL(overridePath, defaultPath string) string {
	if data, err := os.ReadFile(overridePath); err == nil {
		// An empty override disables the connection even if a default exists.
		return strings.TrimSpace(string(data))
	}
	var config struct {
		Server struct {
			URL string `json:"url"`
		} `json:"server"`
	}
	data, err := os.ReadFile(defaultPath)
	if err != nil || json.Unmarshal(data, &config) != nil {
		return ""
	}
	return strings.TrimSpace(config.Server.URL)
}

func normalizeSettingsAddress(kind, value string) (string, error) {
	switch kind {
	case "kiosk":
		if result, err := httpaddress.Kiosk(value); err == nil {
			return result, nil
		}
		return "", fmt.Errorf("请输入包含有效主机名和端口的完整 http:// 或 https:// 地址")
	case "server":
		if strings.TrimSpace(value) == "" {
			return "", nil
		}
		if result, err := httpaddress.Server(value); err == nil {
			return result, nil
		}
		return "", fmt.Errorf("请输入有效的运维平台地址，例如 192.0.2.10:18080")
	default:
		return "", fmt.Errorf("地址类型无效")
	}
}

// GTK finishes closing its windows before restarting the kiosk browser, so it
// validates locally before saving through its existing window lifecycle.
func (s *service) validateAddress(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		http.Error(w, "forbidden", 403)
		return
	}
	var req struct {
		Kind string `json:"kind"`
		URL  string `json:"url"`
	}
	if decodeJSON(w, r, &req) != nil {
		return
	}
	value, err := normalizeSettingsAddress(req.Kind, req.URL)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	jsonReply(w, map[string]string{"url": value})
}

func (s *service) kiosk(w http.ResponseWriter, r *http.Request) {
	path := filepath.Join(stateDir, "kiosk-url")
	if r.Method == http.MethodGet {
		b, _ := os.ReadFile(path)
		jsonReply(w, map[string]string{"url": strings.TrimSpace(string(b))})
		return
	}
	if r.Method != http.MethodPut {
		http.Error(w, "method not allowed", 405)
		return
	}
	var req struct {
		URL string `json:"url"`
	}
	if decodeJSON(w, r, &req) != nil {
		return
	}
	value, err := normalizeSettingsAddress("kiosk", req.URL)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if err := writeText(path, value+"\n", 0600); err != nil {
		http.Error(w, "保存失败", 500)
		return
	}
	cmd := exec.Command("/usr/local/bin/screen-kiosk-clear-cache", "--stop-browser")
	if out, err := cmd.CombinedOutput(); err != nil {
		http.Error(w, "网址已保存，但大屏重启失败："+strings.TrimSpace(string(out)), 503)
		return
	}
	jsonReply(w, map[string]any{"saved": true, "restarting": true, "url": value})
}
func (s *service) agent(w http.ResponseWriter, r *http.Request) {
	path := "/home/screen/.config/canteen-agent/server-url"
	if r.Method == http.MethodGet {
		connectionStatus, bindingStatus := agentConnectionStatus(path, "/var/lib/canteen-agent", time.Now())
		jsonReply(w, map[string]string{
			"url":              configuredAgentURL(path, "/etc/canteen-agent/config.json"),
			"connectionStatus": connectionStatus,
			"bindingStatus":    bindingStatus,
		})
		return
	}
	if r.Method != http.MethodPut {
		http.Error(w, "method not allowed", 405)
		return
	}
	var req struct {
		URL *string `json:"url"`
	}
	if decodeJSON(w, r, &req) != nil {
		return
	}
	if req.URL == nil {
		http.Error(w, "请提供服务端地址，清空时传入空字符串", 400)
		return
	}
	value, err := normalizeSettingsAddress("server", *req.URL)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	idHex, err := randomHex(16)
	if err != nil {
		http.Error(w, "内部错误", 500)
		return
	}
	id := fmt.Sprintf("%s-%s-%s-%s-%s", idHex[:8], idHex[8:12], idHex[12:16], idHex[16:20], idHex[20:])
	summary, pending := "地址已保存", "正在等待 Agent 重新连接"
	if value == "" {
		summary, pending = "运维平台地址已清空", "正在等待 Agent 断开平台连接"
	}
	j := job{ID: id, Type: "agent-restart", Status: "accepted", Message: summary + "，" + pending, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err = os.MkdirAll(filepath.Join(stateDir, "terminal-jobs"), 0700); err != nil {
		http.Error(w, "无法保存重启任务", 500)
		return
	}
	if err = saveJob(j); err != nil {
		http.Error(w, "无法保存重启任务", 500)
		return
	}
	if err = writeText(path, value+"\n", 0600); err != nil {
		_ = os.Remove(filepath.Join(stateDir, "terminal-jobs", id+".json"))
		http.Error(w, "保存失败", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(struct {
		job
		URL string `json:"url"`
	}{j, value})
	go func() {
		time.Sleep(400 * time.Millisecond)
		cmd := exec.Command("systemctl", "--no-block", "restart", "canteen-agent.service")
		out, restartErr := cmd.CombinedOutput()
		current, readErr := readJob(id)
		if readErr != nil {
			return
		}
		current.UpdatedAt = time.Now()
		if restartErr != nil {
			current.Status = "failed"
			current.Message = summary + "，Agent 重启失败：" + strings.TrimSpace(string(out))
		} else {
			current.Status = "completed"
			current.Message = summary + "，Agent 重启请求已发送"
		}
		_ = saveJob(current)
	}()
}
func (s *service) input(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	var req struct {
		Text    string `json:"text"`
		Action  string `json:"action"`
		Session string `json:"session"`
	}
	if decodeJSON(w, r, &req) != nil {
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(key) {
		http.Error(w, "Idempotency-Key must be a UUID", 400)
		return
	}
	if req.Session != "" && !validPointerSession(req.Session) {
		http.Error(w, "输入会话无效", 400)
		return
	}
	inputLock.Lock()
	defer inputLock.Unlock()
	remoteActionLock.Lock()
	allowed := (!desktopActive.Load() || desktopInputOwner != "" && desktopInputOwner == req.Session) &&
		(remoteStreamOwner == "" || remoteStreamOwner == req.Session) &&
		(remotePointerOwner == "" || remotePointerOwner == req.Session)
	remoteActionLock.Unlock()
	if !allowed {
		http.Error(w, "另一个远程会话正在控制大屏", http.StatusConflict)
		return
	}
	if _, loaded := inputRequests.Load(key); loaded {
		jsonReply(w, map[string]bool{"sent": true})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	if req.Action == "enter" || req.Action == "clear" {
		keys := []string{"Return"}
		if req.Action == "clear" {
			keys = []string{"ctrl+a", "BackSpace"}
		}
		if _, err := remoteInputExec(ctx, append([]string{"key", "--clearmodifiers"}, keys...)); err != nil {
			http.Error(w, "按键操作失败", 503)
			return
		}
		inputRequests.Store(key, time.Now())
		jsonReply(w, map[string]bool{"sent": true})
		return
	}
	if len(req.Text) == 0 || len(req.Text) > 4096 {
		http.Error(w, "输入内容为空或过长", 400)
		return
	}
	if err := prepareRemoteClipboard(ctx, req.Text); err != nil {
		http.Error(w, "剪贴板未就绪，未发送粘贴按键", 503)
		return
	}
	if _, err := remoteInputExec(ctx, []string{"key", "--clearmodifiers", "ctrl+v"}); err != nil {
		http.Error(w, "文字输入失败", 503)
		return
	}
	inputRequests.Store(key, time.Now())
	jsonReply(w, map[string]bool{"sent": true})
}

var prepareRemoteClipboard = writeRemoteClipboard

func writeRemoteClipboard(ctx context.Context, value string) error {
	// xclip's background owner keeps the selection available for the target
	// application. The parent returns promptly; verify the selection before
	// sending a paste so a failed owner cannot paste an earlier value.
	clip := exec.CommandContext(ctx, "xclip", "-silent", "-selection", "clipboard", "-in")
	clip.Env = remoteXEnvironment()
	clip.Stdin = strings.NewReader(value)
	if err := clip.Run(); err != nil {
		return err
	}
	read := exec.CommandContext(ctx, "xclip", "-selection", "clipboard", "-out")
	read.Env = clip.Env
	output := limitedBuffer{limit: len(value)}
	read.Stdout = &output
	if err := read.Run(); err != nil || output.overflow || output.buf.String() != value {
		return fmt.Errorf("clipboard does not match the submitted text")
	}
	return nil
}
func (s *service) cacheClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	idempotencyKey := r.Header.Get("Idempotency-Key")
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(idempotencyKey) {
		http.Error(w, "Idempotency-Key must be a UUID", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	jobsDir := filepath.Join(stateDir, "terminal-jobs")
	idemDir := filepath.Join(stateDir, "terminal-idempotency")
	if err := os.MkdirAll(jobsDir, 0700); err != nil {
		http.Error(w, "无法创建任务目录", 500)
		return
	}
	if err := os.MkdirAll(idemDir, 0700); err != nil {
		http.Error(w, "无法创建任务目录", 500)
		return
	}
	idemPath := filepath.Join(idemDir, idempotencyKey+".json")
	if prior, err := os.ReadFile(idemPath); err == nil {
		var ref struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(prior, &ref) == nil {
			if existing, e := readJob(ref.ID); e == nil {
				jsonReply(w, existing)
				return
			}
		}
	}
	idHex, err := randomHex(16)
	if err != nil {
		http.Error(w, "内部错误", 500)
		return
	}
	id := fmt.Sprintf("%s-%s-%s-%s-%s", idHex[:8], idHex[8:12], idHex[12:16], idHex[16:20], idHex[20:])
	j := job{ID: id, Type: "cache-clear", Status: "accepted", Message: "清理任务已提交", IdempotencyKey: idempotencyKey, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	requestPath := filepath.Join(stateDir, "cache-clear.request")
	if _, err := os.Stat(filepath.Join(stateDir, "cache-clear.processing")); err == nil {
		http.Error(w, "已有缓存清理请求正在处理", 409)
		return
	} else if !os.IsNotExist(err) {
		http.Error(w, "无法检查清理状态", 500)
		return
	}
	if _, err := os.Stat(requestPath); err == nil {
		http.Error(w, "已有缓存清理请求正在处理", 409)
		return
	} else if !os.IsNotExist(err) {
		http.Error(w, "无法检查清理状态", 500)
		return
	}
	resultPath := filepath.Join(stateDir, "cache-clear.result")
	if old, err := os.ReadFile(resultPath); err == nil {
		var previous struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(old, &previous) == nil && jobIDPattern.MatchString(previous.ID) {
			if err = writeBytesAtomic(filepath.Join(jobsDir, previous.ID+".result.json"), old, 0600); err != nil {
				http.Error(w, "无法归档旧任务结果", 500)
				return
			}
		}
	}
	tmp := requestPath + "." + id + ".tmp"
	data, _ := json.Marshal(map[string]string{"id": id})
	data = append(data, '\n')
	if err = os.WriteFile(tmp, data, 0600); err != nil {
		http.Error(w, "无法提交清理请求", 500)
		return
	}
	if err = os.Link(tmp, requestPath); err != nil {
		_ = os.Remove(tmp)
		j.Status = "failed"
		j.Message = "已有缓存清理请求正在处理"
		j.UpdatedAt = time.Now()
		_ = saveJob(j)
		http.Error(w, "已有缓存清理请求正在处理", 409)
		return
	}
	_ = os.Remove(tmp)
	if err = saveJob(j); err != nil {
		_ = removeRequestForID(requestPath, id)
		http.Error(w, "无法保存任务", 500)
		return
	}
	ref, _ := json.Marshal(map[string]string{"id": id})
	if err = writeBytesAtomic(idemPath, append(ref, '\n'), 0600); err != nil {
		_ = removeRequestForID(requestPath, id)
		j.Status = "failed"
		j.Message = "无法记录幂等请求"
		j.UpdatedAt = time.Now()
		_ = saveJob(j)
		http.Error(w, j.Message, 500)
		return
	}
	// Job state is persisted on disk and read via readJob(id); do not retain
	// accepted-only entries in memory in s.jobs indefinitely.
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(j)
	go s.stopBrowserForCache(id)
}
func (s *service) getJob(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/terminal/jobs/")
	if !jobIDPattern.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	j, err := readJob(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if j.Type == "cache-clear" {
		j = refreshCacheJob(j)
	}
	jsonReply(w, j)
}
func (s *service) stopBrowserForCache(id string) {
	cmd := exec.Command("/usr/local/bin/screen-kiosk-clear-cache", "--stop-browser")
	out, err := cmd.CombinedOutput()
	if err != nil {
		requestPath := filepath.Join(stateDir, "cache-clear.request")
		if b, e := os.ReadFile(requestPath); e == nil && strings.Contains(string(b), id) {
			_ = os.Remove(requestPath)
		}
		if j, e := readJob(id); e == nil && j.Status == "accepted" {
			j.Status = "failed"
			j.Message = "浏览器停止失败：" + strings.TrimSpace(string(out))
			j.UpdatedAt = time.Now()
			_ = saveJob(j)
		}
		return
	}
	s.watchCacheResult(id)
}

func (s *service) watchCacheResult(id string) {
	deadline := time.Now().Add(15 * time.Minute)
	for time.Now().Before(deadline) {
		if j, e := readJob(id); e == nil {
			j = refreshCacheJob(j)
			if j.Status != "accepted" {
				return
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	if j, e := readJob(id); e == nil && j.Status == "accepted" {
		j.Status = "failed"
		j.Message = "清理结果未知，请查看大屏状态后再重试"
		j.UpdatedAt = time.Now()
		_ = saveJob(j)
	}
}

func (s *service) recoverCacheJobs() {
	entries, err := os.ReadDir(filepath.Join(stateDir, "terminal-jobs"))
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		if !jobIDPattern.MatchString(id) {
			continue
		}
		j, e := readJob(id)
		if e != nil || j.Type != "cache-clear" || j.Status != "accepted" {
			continue
		}
		if refreshCacheJob(j).Status != "accepted" {
			continue
		}
		if req, readErr := readRequestID(filepath.Join(stateDir, "cache-clear.processing")); readErr == nil && req == id {
			go s.watchCacheResult(id)
			continue
		}
		if req, readErr := readRequestID(filepath.Join(stateDir, "cache-clear.request")); readErr == nil && req == id {
			go s.stopBrowserForCache(id)
			continue
		}
		j.Status = "failed"
		j.Message = "服务重启时清理任务已中断，没有自动重试"
		j.UpdatedAt = time.Now()
		_ = saveJob(j)
	}
}

func refreshCacheJob(j job) job {
	paths := []string{filepath.Join(stateDir, "terminal-jobs", j.ID+".result.json"), filepath.Join(stateDir, "cache-clear.result")}
	for _, path := range paths {
		if b, err := os.ReadFile(path); err == nil {
			var res struct {
				ID    string `json:"id"`
				OK    bool   `json:"ok"`
				Error string `json:"error"`
			}
			if json.Unmarshal(b, &res) == nil && res.ID == j.ID {
				j.Status = "completed"
				j.Message = "网页缓存已清理，大屏正在恢复"
				if !res.OK {
					j.Status = "failed"
					j.Message = res.Error
				}
				j.UpdatedAt = time.Now()
				_ = saveJob(j)
				if path == paths[1] {
					_ = writeBytesAtomic(paths[0], b, 0600)
				}
				return j
			}
		}
	}
	return j
}

func readRequestID(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var req struct {
		ID string `json:"id"`
	}
	err = json.Unmarshal(b, &req)
	if err != nil || !jobIDPattern.MatchString(req.ID) {
		return "", fmt.Errorf("invalid cache request")
	}
	return req.ID, nil
}
func removeRequestForID(path, id string) error {
	found, err := readRequestID(path)
	if err != nil {
		return err
	}
	if found == id {
		return os.Remove(path)
	}
	return nil
}
func readJob(id string) (job, error) {
	var j job
	b, err := os.ReadFile(filepath.Join(stateDir, "terminal-jobs", id+".json"))
	if err != nil {
		return j, err
	}
	err = json.Unmarshal(b, &j)
	return j, err
}
func saveJob(j job) error {
	return writeAtomic(filepath.Join(stateDir, "terminal-jobs", j.ID+".json"), j, 0600)
}
func decodeJSON(w http.ResponseWriter, r *http.Request, out any) error {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(out); err != nil {
		http.Error(w, "请求内容无效", 400)
		return err
	}
	return nil
}
func writeText(path, text string, mode os.FileMode) error {
	return writeBytesAtomic(path, []byte(text), mode)
}
func writeBytesAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	suffix, err := randomHex(8)
	if err != nil {
		return err
	}
	tmp := path + "." + suffix + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err = os.Chmod(tmp, mode); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
func jsonReply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}
