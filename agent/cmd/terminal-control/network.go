package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

const networkHelperSocket = "/run/screen-maintenance/control.sock"

var networkPendingFile = stateDir + "/network-pending.json"
var networkCheckpointLifetime = 90 * time.Second
var networkCheckpointSafety = 5 * time.Second
var nmCommand = runNetworkCommand
var nmContextCommand = runNetworkCommandContext
var nmBusctl = runBusctl

type networkPending struct {
	Token      string    `json:"token"`
	Checkpoint string    `json:"checkpoint"`
	Profile    string    `json:"profile"`
	Device     string    `json:"device"`
	Applying   bool      `json:"applying"`
	ExpiresAt  time.Time `json:"expiresAt"`
}

var networkState = struct {
	sync.Mutex
	pending map[string]networkPending
}{pending: map[string]networkPending{}}

// networkPermission is consumed by the internal authorization gate in handlers.go.
func networkPermission(path, method string) string {
	switch path {
	case "/api/v1/terminal/network", "/api/v1/terminal/network/wifi", "/api/v1/terminal/network/hotspot":
		if method == http.MethodGet {
			return "terminal.read"
		}
		if path == "/api/v1/terminal/network/hotspot" && method == http.MethodPost || path == "/api/v1/terminal/network" && method == http.MethodPost {
			return "terminal.manage"
		}
	case "/api/v1/terminal/network/apply", "/api/v1/terminal/network/confirm":
		if method == http.MethodPost || path == "/api/v1/terminal/network/confirm" && method == http.MethodGet {
			return "terminal.manage"
		}
	}
	return ""
}

// installNetworkHandlers is called by the parent router when network UI is enabled.
func installNetworkHandlers(mux *http.ServeMux, internal bool) {
	s := &service{}
	mux.HandleFunc("/api/v1/terminal/network", s.auth(internal, s.networkStatus))
	mux.HandleFunc("/api/v1/terminal/network/wifi", s.auth(internal, s.networkWiFi))
	mux.HandleFunc("/api/v1/terminal/network/apply", s.auth(internal, s.networkApply))
	mux.HandleFunc("/api/v1/terminal/network/confirm", s.auth(internal, s.networkConfirm))
	mux.HandleFunc("/api/v1/terminal/network/hotspot", s.auth(internal, s.networkHotspot))
}

func runNetworkCommand(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return runNetworkCommandContext(ctx, args...)
}

func runNetworkCommandContext(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "/usr/bin/nmcli", args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &bytes.Buffer{} // nmcli errors can include SSIDs or credentials
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func runBusctl(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/busctl", args...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &bytes.Buffer{}
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.String()), nil
}

func loadNetworkPendingLocked() {
	if len(networkState.pending) != 0 {
		return
	}
	b, err := os.ReadFile(networkPendingFile)
	if err != nil || len(b) > 4096 {
		return
	}
	var p networkPending
	if json.Unmarshal(b, &p) != nil || !netTokenPattern.MatchString(p.Token) || p.Checkpoint == "" {
		return
	}
	if !time.Now().Before(p.ExpiresAt) {
		_ = os.Remove(networkPendingFile)
		return
	}
	networkState.pending[p.Token] = p
	armNetworkExpiryLocked(p)
}

func saveNetworkPendingLocked(p networkPending) error {
	if err := writeAtomic(networkPendingFile, p, 0600); err != nil {
		return err
	}
	networkState.pending[p.Token] = p
	return nil
}

func clearNetworkPendingLocked(token string) {
	if _, ok := networkState.pending[token]; !ok {
		return
	}
	delete(networkState.pending, token)
	_ = os.Remove(networkPendingFile)
}

func armNetworkExpiryLocked(p networkPending) {
	time.AfterFunc(time.Until(p.ExpiresAt), func() {
		networkState.Lock()
		defer networkState.Unlock()
		if current, ok := networkState.pending[p.Token]; ok && current.Checkpoint == p.Checkpoint {
			clearNetworkPendingLocked(p.Token)
		}
	})
}

func refreshNetworkPendingLocked(p networkPending) networkPending {
	if p.Applying && p.Profile != "" && p.Device != "" {
		if networkDeviceReady(p.Device, p.Profile) {
			p.Applying = false
			_ = saveNetworkPendingLocked(p)
		}
	}
	return p
}

func networkDeviceReady(device, profile string) bool {
	active, err := nmCommand("-g", "GENERAL.CONNECTION", "device", "show", device)
	if err != nil || strings.TrimSpace(string(active)) != profile {
		return false
	}
	state, err := nmCommand("-g", "GENERAL.STATE", "device", "show", device)
	if err != nil {
		return false
	}
	fields := strings.Fields(strings.TrimSpace(string(state)))
	return len(fields) > 0 && fields[0] == "100"
}

func (s *service) networkStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	b, err := nmCommand("-t", "--escape", "yes", "-f", "DEVICE,TYPE,STATE,CONNECTION", "device", "status")
	if err != nil {
		http.Error(w, "无法读取网络设备状态", 503)
		return
	}
	devices := []map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		f := splitNMCLI(line)
		if len(f) < 4 || f[0] == "" {
			continue
		}
		dev := map[string]string{"device": f[0], "type": f[1], "state": f[2], "connection": f[3]}
		if validDeviceName(f[0]) {
			for _, field := range []struct{ nm, key string }{{"GENERAL.TYPE", "deviceType"}, {"GENERAL.STATE", "deviceState"}, {"GENERAL.CONNECTION", "activeConnection"}, {"IP4.ADDRESS", "ipv4"}, {"IP4.GATEWAY", "gateway"}, {"IP4.DNS", "dns"}} {
				cfg, e := nmCommand("-g", field.nm, "device", "show", f[0])
				if e == nil {
					dev[field.key] = strings.Join(nonEmptyLines(string(cfg)), ",")
				}
			}
			if uuid, e := nmCommand("-g", "GENERAL.CON-UUID", "device", "show", f[0]); e == nil && regexp.MustCompile(`^[0-9a-fA-F-]{36}$`).MatchString(strings.TrimSpace(string(uuid))) {
				if f[1] == "wifi" {
					for _, field := range []struct{ nm, key string }{{"802-11-wireless.ssid", "ssid"}, {"802-11-wireless.mode", "wifiMode"}} {
						if cfg, e := nmCommand("-g", field.nm, "connection", "show", strings.TrimSpace(string(uuid))); e == nil {
							dev[field.key] = strings.TrimSpace(string(cfg))
						}
					}
				}
				for _, field := range []struct{ nm, key string }{{"ipv4.method", "ipv4Method"}, {"ipv4.addresses", "configuredIPv4"}, {"ipv4.gateway", "configuredGateway"}, {"ipv4.dns", "configuredDNS"}} {
					cfg, e := nmCommand("-g", field.nm, "connection", "show", strings.TrimSpace(string(uuid)))
					if e == nil {
						dev[field.key] = strings.Join(nonEmptyLines(string(cfg)), ",")
					}
				}
			}
		}
		devices = append(devices, dev)
	}
	jsonReply(w, map[string]any{"devices": devices})
}

func (s *service) networkWiFi(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	args := []string{"--wait", "20", "-t", "--escape", "yes", "-f", "IN-USE,SSID,BSSID,SIGNAL,SECURITY", "device", "wifi", "list", "--rescan", "yes"}
	if device := r.URL.Query().Get("device"); device != "" {
		if !validDeviceName(device) {
			http.Error(w, "网卡名称无效", 400)
			return
		}
		args = append(args, "ifname", device)
	}
	b, err := nmCommand(args...)
	if err != nil {
		http.Error(w, "Wi-Fi 扫描失败", 503)
		return
	}
	networks := []map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		f := splitNMCLI(line)
		if len(f) < 5 || f[1] == "" {
			continue
		}
		networks = append(networks, map[string]string{"inUse": f[0], "ssid": f[1], "bssid": f[2], "signal": f[3], "security": f[4]})
	}
	jsonReply(w, map[string]any{"networks": networks})
}

type networkApplyRequest struct {
	Device   string   `json:"device"`
	Type     string   `json:"type"`
	Mode     string   `json:"mode"`
	Address  string   `json:"address"`
	Prefix   int      `json:"prefix"`
	Gateway  string   `json:"gateway"`
	DNS      []string `json:"dns"`
	SSID     string   `json:"ssid"`
	Password string   `json:"password"`
}

var netTokenPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

func (s *service) networkApply(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	var req networkApplyRequest
	if decodeJSON(w, r, &req) != nil {
		return
	}
	if !validDeviceName(req.Device) || (req.Type != "ethernet" && req.Type != "wifi") || (req.Mode != "dhcp" && req.Mode != "static") {
		http.Error(w, "网络参数无效", 400)
		return
	}
	if req.Mode == "static" && !validStaticConfig(req) {
		http.Error(w, "静态地址参数无效", 400)
		return
	}
	if req.Type == "wifi" && (len(req.SSID) == 0 || len([]byte(req.SSID)) > 32 || strings.ContainsAny(req.SSID, "\r\n\x00") || !validWiFiPassword(req.Password)) {
		http.Error(w, "Wi-Fi 参数无效", 400)
		return
	}
	devType, err := nmCommand("-g", "GENERAL.TYPE", "device", "show", req.Device)
	if err != nil || strings.TrimSpace(string(devType)) != req.Type {
		http.Error(w, "网卡类型与请求不匹配", 400)
		return
	}
	networkState.Lock()
	defer networkState.Unlock()
	loadNetworkPendingLocked()
	if len(networkState.pending) != 0 {
		http.Error(w, "已有网络变更等待确认", 409)
		return
	}
	token, e := randomHex(16)
	if e != nil {
		http.Error(w, "内部错误", 500)
		return
	}
	nameSuffix, e := randomHex(8)
	if e != nil {
		http.Error(w, "内部错误", 500)
		return
	}
	name := "screen-terminal-" + nameSuffix
	// Empty device list checkpoints all NM managed devices. DELETE_NEW_CONNECTIONS
	// makes expiry remove the cloned profile and restore the previous activation.
	expires := time.Now().Add(networkCheckpointLifetime)
	cp, err := nmBusctl("--system", "call", "org.freedesktop.NetworkManager", "/org/freedesktop/NetworkManager", "org.freedesktop.NetworkManager", "CheckpointCreate", "aouu", "0", fmt.Sprintf("%d", int(networkCheckpointLifetime/time.Second)), "2")
	if err != nil {
		http.Error(w, "NetworkManager 无法建立自动回滚检查点", 503)
		return
	}
	checkpoint := parseObjectPath(cp)
	if checkpoint == "" {
		http.Error(w, "无法确认网络回滚检查点", 503)
		return
	}
	if time.Until(expires) < networkCheckpointSafety+time.Second {
		_, _ = nmBusctl("--system", "call", "org.freedesktop.NetworkManager", "/org/freedesktop/NetworkManager", "org.freedesktop.NetworkManager", "CheckpointRollback", "o", checkpoint)
		http.Error(w, "网络回滚期限不足，请重试", 503)
		return
	}
	pending := networkPending{Token: token, Checkpoint: checkpoint, Profile: name, Device: req.Device, Applying: true, ExpiresAt: expires}
	if err = saveNetworkPendingLocked(pending); err != nil {
		_, _ = nmBusctl("--system", "call", "org.freedesktop.NetworkManager", "/org/freedesktop/NetworkManager", "org.freedesktop.NetworkManager", "CheckpointRollback", "o", checkpoint)
		http.Error(w, "无法记录网络回滚期限", 503)
		return
	}
	armNetworkExpiryLocked(pending)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{"pending": true, "confirmationRequired": true, "token": token, "expiresAt": expires.UTC().Format(time.RFC3339)})
	workerCtx, cancelWorker := context.WithDeadline(context.Background(), expires.Add(-networkCheckpointSafety))
	go func() {
		defer cancelWorker()
		workerCommand := func(args ...string) ([]byte, error) { return nmContextCommand(workerCtx, args...) }
		// Let the accepted response leave the old interface before activating a new profile.
		time.Sleep(350 * time.Millisecond)
		args := []string{}
		if req.Type == "ethernet" {
			active, e := workerCommand("-g", "GENERAL.CON-UUID", "device", "show", req.Device)
			uuid := strings.TrimSpace(string(active))
			if e == nil && regexp.MustCompile(`^[0-9a-fA-F-]{36}$`).MatchString(uuid) {
				args = []string{"connection", "clone", uuid, name}
			} else {
				args = []string{"connection", "add", "type", req.Type, "ifname", req.Device, "con-name", name, "connection.autoconnect", "no"}
			}
		} else {
			active, e := workerCommand("-g", "GENERAL.CON-UUID", "device", "show", req.Device)
			activeUUID := strings.TrimSpace(string(active))
			if e == nil && regexp.MustCompile(`^[0-9a-fA-F-]{36}$`).MatchString(activeUUID) && req.Password == "" {
				ssid, _ := workerCommand("-g", "802-11-wireless.ssid", "connection", "show", activeUUID)
				mode, _ := workerCommand("-g", "802-11-wireless.mode", "connection", "show", activeUUID)
				if strings.TrimSpace(string(ssid)) == req.SSID && strings.TrimSpace(string(mode)) != "ap" {
					args = []string{"connection", "clone", activeUUID, name}
				}
			}
			if len(args) == 0 {
				args = []string{"connection", "add", "type", req.Type, "ifname", req.Device, "con-name", name, "ssid", req.SSID, "connection.autoconnect", "no"}
				if req.Password != "" {
					args = append(args, "wifi-sec.key-mgmt", "wpa-psk", "wifi-sec.psk", req.Password)
				}
			}
		}
		if _, e := workerCommand(args...); e == nil {
			if workerCtx.Err() != nil {
				goto applyFailed
			}
			modify := []string{"connection", "modify", name, "connection.autoconnect", "no"}
			if req.Mode == "dhcp" {
				modify = append(modify, "ipv4.method", "auto", "ipv4.addresses", "", "ipv4.gateway", "", "ipv4.dns", "")
			} else {
				modify = append(modify, "ipv4.method", "manual", "ipv4.addresses", fmt.Sprintf("%s/%d", req.Address, req.Prefix), "ipv4.dns", strings.Join(req.DNS, ","))
				if req.Gateway != "" {
					modify = append(modify, "ipv4.gateway", req.Gateway)
				} else {
					modify = append(modify, "ipv4.gateway", "")
				}
			}
			_, e := workerCommand(modify...)
			if e == nil && workerCtx.Err() == nil {
				_, e = workerCommand("--wait", "20", "connection", "up", name, "ifname", req.Device)
			}
			if e == nil && workerCtx.Err() == nil && time.Now().Before(expires) {
				networkState.Lock()
				p, stillPending := networkState.pending[token]
				if stillPending && time.Now().Before(expires) {
					p.Applying = false
					_ = saveNetworkPendingLocked(p)
					networkState.Unlock()
					return
				}
				networkState.Unlock()
			}
		}
	applyFailed:
		_, rollbackErr := nmBusctl("--system", "call", "org.freedesktop.NetworkManager", "/org/freedesktop/NetworkManager", "org.freedesktop.NetworkManager", "CheckpointRollback", "o", checkpoint)
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 8*time.Second)
		_, _ = nmContextCommand(cleanupCtx, "connection", "delete", name)
		cleanupCancel()
		if rollbackErr == nil || !time.Now().Before(expires) {
			networkState.Lock()
			clearNetworkPendingLocked(token)
			networkState.Unlock()
			if req.Type == "wifi" && rollbackErr == nil {
				// Tell the AP monitor that this attempt failed, rather than a live Wi-Fi link dropping.
				_ = os.WriteFile(stateDir+"/wifi-failed", []byte(fmt.Sprintf("%d", time.Now().Unix())), 0600)
			}
		}
	}()
}

func (s *service) networkConfirm(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		token := r.URL.Query().Get("token")
		networkState.Lock()
		loadNetworkPendingLocked()
		p, ok := networkState.pending[token]
		if ok {
			p = refreshNetworkPendingLocked(p)
		}
		networkState.Unlock()
		jsonReply(w, map[string]any{"pending": ok, "applying": ok && p.Applying, "token": token, "expiresAt": p.ExpiresAt.UTC().Format(time.RFC3339)})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	var req struct {
		Token     string `json:"token"`
		Confirmed bool   `json:"confirmed"`
	}
	if decodeJSON(w, r, &req) != nil {
		return
	}
	if !netTokenPattern.MatchString(req.Token) {
		http.Error(w, "确认令牌无效", 400)
		return
	}
	networkState.Lock()
	defer networkState.Unlock()
	loadNetworkPendingLocked()
	p, ok := networkState.pending[req.Token]
	if !ok {
		http.Error(w, "网络变更已过期或令牌无效", 410)
		return
	}
	p = refreshNetworkPendingLocked(p)
	if !time.Now().Before(p.ExpiresAt) {
		clearNetworkPendingLocked(req.Token)
		http.Error(w, "网络变更已过期", 410)
		return
	}
	if p.Applying {
		http.Error(w, "网络配置仍在切换，请稍后确认", 409)
		return
	}
	if req.Confirmed {
		if !networkDeviceReady(p.Device, p.Profile) {
			http.Error(w, "新网络尚未确认处于活动状态", 409)
			return
		}
		if _, err := nmCommand("connection", "modify", p.Profile, "connection.autoconnect", "yes", "connection.autoconnect-priority", "100"); err != nil {
			http.Error(w, "无法保存网络配置", 503)
			return
		}
	}
	method := "CheckpointRollback"
	if req.Confirmed {
		method = "CheckpointDestroy"
	}
	if _, err := nmBusctl("--system", "call", "org.freedesktop.NetworkManager", "/org/freedesktop/NetworkManager", "org.freedesktop.NetworkManager", method, "o", p.Checkpoint); err != nil {
		http.Error(w, "NetworkManager 未确认检查点操作", 503)
		return
	}
	clearNetworkPendingLocked(req.Token)
	jsonReply(w, map[string]bool{"confirmed": req.Confirmed, "rolledBack": !req.Confirmed})
}

func (s *service) networkHotspot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	var body map[string]string
	if r.Method == http.MethodPost {
		if decodeJSON(w, r, &body) != nil {
			return
		}
		if body["action"] != "start" && body["action"] != "stop" && body["action"] != "credentials" {
			http.Error(w, "热点操作无效", 400)
			return
		}
		if body["action"] != "credentials" && !validDeviceName(body["interface"]) {
			http.Error(w, "网卡名称无效", 400)
			return
		}
	}
	path := "/status"
	forward := map[string]string{}
	if r.Method == http.MethodPost {
		path = "/" + body["action"]
		forward["interface"] = body["interface"]
	}
	payload, _ := json.Marshal(forward)
	ctx, cancel := context.WithTimeout(r.Context(), 65*time.Second)
	defer cancel()
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", networkHelperSocket)
	}}
	defer tr.CloseIdleConnections()
	req, _ := http.NewRequestWithContext(ctx, r.Method, "http://maintenance"+path, bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Transport: tr, Timeout: 65 * time.Second}).Do(req)
	if err != nil {
		http.Error(w, "维护热点服务不可用", 503)
		return
	}
	defer resp.Body.Close()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 64*1024))
}

func validDeviceName(s string) bool {
	return len(s) > 0 && len(s) <= 15 && regexp.MustCompile(`^[A-Za-z0-9_.:-]+$`).MatchString(s)
}

func validWiFiPassword(s string) bool {
	if strings.ContainsAny(s, "\r\n\x00") {
		return false
	}
	if s == "" {
		return true
	}
	if len(s) >= 8 && len(s) <= 63 {
		return true
	}
	return len(s) == 64 && regexp.MustCompile(`^[a-fA-F0-9]{64}$`).MatchString(s)
}
func validStaticConfig(r networkApplyRequest) bool {
	ip, n, err := net.ParseCIDR(fmt.Sprintf("%s/%d", r.Address, r.Prefix))
	if err != nil || ip.To4() == nil || r.Prefix < 1 || r.Prefix > 32 || n.IP.To4() == nil {
		return false
	}
	if r.Gateway != "" {
		g := net.ParseIP(r.Gateway)
		if g == nil || g.To4() == nil {
			return false
		}
	}
	if len(r.DNS) > 6 {
		return false
	}
	for _, d := range r.DNS {
		x := net.ParseIP(d)
		if x == nil || x.To4() == nil {
			return false
		}
	}
	return true
}
func splitNMCLI(line string) []string {
	fields := []string{}
	var b strings.Builder
	escaped := false
	for _, r := range line {
		if escaped {
			b.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' {
			escaped = true
			continue
		}
		if r == ':' {
			fields = append(fields, b.String())
			b.Reset()
			continue
		}
		b.WriteRune(r)
	}
	if escaped {
		b.WriteRune('\\')
	}
	fields = append(fields, b.String())
	return fields
}

func nonEmptyLines(s string) []string {
	result := []string{}
	for _, line := range strings.Split(strings.TrimSpace(s), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			result = append(result, line)
		}
	}
	return result
}
func parseObjectPath(s string) string {
	match := regexp.MustCompile(`^o\s+"(/org/freedesktop/NetworkManager/Checkpoint/[A-Za-z0-9_]+)"$`).FindStringSubmatch(strings.TrimSpace(s))
	if len(match) == 2 {
		return match[1]
	}
	return ""
}
