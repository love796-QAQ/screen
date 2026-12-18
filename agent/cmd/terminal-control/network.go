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
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const networkHelperSocket = "/run/screen-maintenance/control.sock"

var networkPendingFile = stateDir + "/network-pending.json"
var networkResultFile = stateDir + "/network-result.json"
var networkWiFiFailedFile = stateDir + "/wifi-failed"
var networkWiFiIPDraftDir = stateDir
var networkCheckpointLifetime = 90 * time.Second
var networkAutoConnectLifetime = 90 * time.Second
var networkCheckpointSafety = 5 * time.Second
var networkResultLifetime = 5 * time.Minute
var nmCommand = runNetworkCommand
var nmContextCommand = runNetworkCommandContext
var nmBusctl = runBusctl

type networkPending struct {
	ManagementGateway   string    `json:"managementGateway,omitempty"`
	ManagementRequest   string    `json:"managementRequest,omitempty"`
	Token               string    `json:"token"`
	Checkpoint          string    `json:"checkpoint"`
	Profile             string    `json:"profile"`
	Device              string    `json:"device"`
	Applying            bool      `json:"applying"`
	PreserveProfile     bool      `json:"preserveProfile,omitempty"`
	AutoConfirm         bool      `json:"autoConfirm,omitempty"`
	OriginalAutoconnect string    `json:"originalAutoconnect,omitempty"`
	UsesWiFiIPDraft     bool      `json:"usesWiFiIPDraft,omitempty"`
	WiFi                bool      `json:"wifi,omitempty"`
	Kind                string    `json:"kind,omitempty"`
	Committing          bool      `json:"committing,omitempty"`
	Restoring           bool      `json:"restoring,omitempty"`
	RecoveryReady       bool      `json:"recoveryReady,omitempty"`
	FinalStatus         string    `json:"finalStatus,omitempty"`
	FinalMessage        string    `json:"finalMessage,omitempty"`
	DevicePath          string    `json:"devicePath,omitempty"`
	PreviousProfile     string    `json:"previousProfile,omitempty"`
	PreviousHotspot     bool      `json:"previousHotspot,omitempty"`
	Replaces            string    `json:"replaces,omitempty"`
	ExpiresAt           time.Time `json:"expiresAt"`
	BootID              string    `json:"bootID,omitempty"`
	ExpiresBootMillis   int64     `json:"expiresBootMillis,omitempty"`
	activationInFlight  bool
	cancelActivation    context.CancelFunc
}

type managementContextKey struct{}
type managementRequest struct{ Gateway, RequestID string }

func managementConfirmationAllowed(p networkPending, r *http.Request) bool {
	if p.ManagementGateway == "" {
		return true
	}
	m, ok := r.Context().Value(managementContextKey{}).(managementRequest)
	return ok && m.Gateway == p.ManagementGateway && m.RequestID != "" && m.RequestID != p.ManagementRequest
}

type networkOperationResult struct {
	Token     string    `json:"token"`
	Status    string    `json:"status"`
	ExpiresAt time.Time `json:"expiresAt"`
	Message   string    `json:"message,omitempty"`
	Recovery  string    `json:"recovery,omitempty"`
}

var networkState = struct {
	sync.Mutex
	pending map[string]networkPending
}{pending: map[string]networkPending{}}

// networkPermission is consumed by the internal authorization gate in handlers.go.
func networkPermission(path, method string) string {
	switch path {
	case "/api/v1/terminal/network", "/api/v1/terminal/network/wifi", "/api/v1/terminal/network/hotspot", "/api/v1/terminal/network/known-wifi":
		if method == http.MethodGet {
			return "terminal.read"
		}
		if (path == "/api/v1/terminal/network/hotspot" || path == "/api/v1/terminal/network/known-wifi" || path == "/api/v1/terminal/network") && method == http.MethodPost {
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
	mux.HandleFunc("/api/v1/terminal/network/known-wifi", s.auth(internal, s.networkKnownWiFi))
}

func runNetworkCommand(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return runNetworkCommandContext(ctx, args...)
}

func runNetworkCommandContext(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "/usr/bin/nmcli", args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C.UTF-8")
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
	if json.Unmarshal(b, &p) != nil || !netTokenPattern.MatchString(p.Token) || p.Checkpoint == "" && p.Kind != "forget" {
		return
	}
	if now := networkBootMillis(); p.BootID != "" && now > 0 {
		if p.BootID == networkBootID {
			p.ExpiresAt = time.Now().Add(time.Duration(p.ExpiresBootMillis-now) * time.Millisecond)
		} else {
			p.ExpiresAt = time.Now()
		}
	}
	if p.AutoConfirm {
		p.WiFi = true
	}
	networkState.pending[p.Token] = p
	switch {
	case p.Restoring && p.RecoveryReady:
		go finishWiFiRecovery(p, p.FinalStatus, p.FinalMessage)
	case p.Kind == "forget":
		go resumeForget(p.Token)
	case p.Committing && !p.Restoring:
		go resumeNetworkCommit(p.Token)
	case p.Restoring || !time.Now().Before(p.ExpiresAt):
		go expireNetworkOperation(p.Token, p.ExpiresAt)
	default:
		armNetworkExpiryLocked(p)
	}
	if p.AutoConfirm && !p.Restoring && !p.Committing && p.Kind != "forget" && time.Now().Before(p.ExpiresAt) {
		go resumeAutoNetwork(p)
	}
}

// Only persisted transactions need this observer; live requests retain their
// activation worker, so polling never commits ahead of that worker's result.
func resumeAutoNetwork(saved networkPending) {
	for time.Now().Before(saved.ExpiresAt) {
		networkState.Lock()
		current, ok := networkState.pending[saved.Token]
		if !ok || current.Checkpoint != saved.Checkpoint {
			networkState.Unlock()
			return
		}
		if networkDeviceReady(current.Device, current.Profile) {
			var err error
			release, err := acquireNetworkGate()
			if err == nil {
				err = completeAutoNetworkLocked(current)
				release()
			}
			networkState.Unlock()
			if err == nil || err == errNetworkCommitUncertain {
				return
			}
		} else {
			networkState.Unlock()
		}
		time.Sleep(time.Second)
	}
}

func saveNetworkPendingLocked(p networkPending) error {
	if now := networkBootMillis(); networkBootID != "" && now > 0 {
		p.BootID = networkBootID
		p.ExpiresBootMillis = now + time.Until(p.ExpiresAt).Milliseconds()
	}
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

func recordNetworkResultLocked(token, status string) {
	recordNetworkOutcomeLocked(token, status, "", "")
}

func recordNetworkOutcomeLocked(token, status, message, recovery string) {
	if !netTokenPattern.MatchString(token) {
		return
	}
	result := networkOperationResult{Token: token, Status: status, ExpiresAt: time.Now().Add(networkResultLifetime), Message: message, Recovery: recovery}
	_ = writeAtomic(networkResultFile, result, 0600)
}

func loadNetworkResultLocked(token string) (networkOperationResult, bool) {
	b, err := os.ReadFile(networkResultFile)
	if err != nil || len(b) > 1024 {
		return networkOperationResult{}, false
	}
	var result networkOperationResult
	if json.Unmarshal(b, &result) != nil || !netTokenPattern.MatchString(result.Token) || (token != "" && token != result.Token) || !time.Now().Before(result.ExpiresAt) {
		return networkOperationResult{}, false
	}
	return result, true
}

func completeAutoNetworkLocked(p networkPending) error {
	if !p.AutoConfirm || !pendingNetworkReady(p) {
		return fmt.Errorf("automatic network is not active")
	}
	if err := commitNetwork(p); err != nil {
		return err
	}
	recordNetworkResultLocked(p.Token, "connected")
	clearNetworkPendingLocked(p.Token)
	return nil
}

func armNetworkExpiryLocked(p networkPending) {
	time.AfterFunc(time.Until(p.ExpiresAt), func() { expireNetworkOperation(p.Token, p.ExpiresAt) })
}

func refreshNetworkPendingLocked(p networkPending) networkPending {
	// A live worker owns activation. This check recovers its result after a restart.
	if p.Applying && !p.activationInFlight && p.Profile != "" && p.Device != "" {
		if !p.Restoring && pendingNetworkReady(p) {
			p.Applying = false
			_ = saveNetworkPendingLocked(p)
		}
	}
	return p
}

func networkDeviceReady(device, profile string) bool {
	if validNetworkUUID(profile) {
		active, err := nmCommand("-g", "GENERAL.CON-UUID", "device", "show", device)
		if err != nil || strings.TrimSpace(string(active)) != profile {
			return false
		}
	} else {
		active, err := nmCommand("-g", "GENERAL.CONNECTION", "device", "show", device)
		if err != nil || strings.TrimSpace(string(active)) != profile {
			return false
		}
	}
	state, err := nmCommand("-g", "GENERAL.STATE", "device", "show", device)
	if err != nil {
		return false
	}
	fields := strings.Fields(strings.TrimSpace(string(state)))
	return len(fields) > 0 && fields[0] == "100"
}

type wiredProfile struct {
	uuid     string
	priority int
	lastUsed int64
	bound    bool
}

// A device without carrier may have no available or active connections. Read
// the saved profiles and follow NetworkManager's autoconnect preference.
func preferredWiredProfile(device string) (wiredProfile, error) {
	var preferred wiredProfile
	list, err := nmCommand("-t", "--escape", "yes", "-f", "UUID,TYPE,AUTOCONNECT,AUTOCONNECT-PRIORITY,TIMESTAMP,DEVICE", "connection", "show")
	if err != nil {
		return preferred, err
	}
	var hwaddr string
	for _, line := range nonEmptyLines(string(list)) {
		fields := splitNMCLI(line)
		if len(fields) != 6 || !validNetworkUUID(fields[0]) || fields[1] != "802-3-ethernet" || fields[2] != "yes" || (fields[5] != "" && fields[5] != device) {
			continue
		}
		priority, err := strconv.Atoi(fields[3])
		if err != nil {
			return wiredProfile{}, err
		}
		lastUsed, err := strconv.ParseInt(fields[4], 10, 64)
		if err != nil {
			return wiredProfile{}, err
		}
		properties, err := nmCommand("--escape", "no", "-g", "connection.interface-name,802-3-ethernet.mac-address,connection.controller", "connection", "show", "uuid", fields[0])
		if err != nil {
			return wiredProfile{}, err
		}
		binding := strings.Split(strings.TrimSuffix(string(properties), "\n"), "\n")
		if len(binding) != 3 {
			return wiredProfile{}, fmt.Errorf("unexpected Ethernet profile settings")
		}
		iface, mac, controller := binding[0], binding[1], binding[2]
		if controller != "" || (iface != "" && iface != device) {
			continue
		}
		if mac != "" {
			if hwaddr == "" {
				address, err := nmCommand("--escape", "no", "-g", "GENERAL.HWADDR", "device", "show", device)
				if err != nil {
					return wiredProfile{}, err
				}
				hwaddr = strings.TrimSpace(string(address))
			}
			if !strings.EqualFold(mac, hwaddr) {
				continue
			}
		}
		bound := iface != "" || mac != ""
		if preferred.uuid == "" || priority > preferred.priority ||
			(priority == preferred.priority && (lastUsed > preferred.lastUsed || (lastUsed == preferred.lastUsed && bound && !preferred.bound))) {
			preferred = wiredProfile{uuid: fields[0], priority: priority, lastUsed: lastUsed, bound: bound}
		}
	}
	return preferred, nil
}

func wiredWithoutCarrier(device string) bool {
	carrier, err := nmCommand("-g", "WIRED-PROPERTIES.CARRIER", "device", "show", device)
	return err == nil && strings.TrimSpace(string(carrier)) == "off"
}

func ipv4Settings(req networkApplyRequest) []string {
	if req.Mode == "dhcp" {
		return []string{"ipv4.method", "auto", "ipv4.addresses", "", "ipv4.gateway", "", "ipv4.dns", ""}
	}
	return []string{"ipv4.method", "manual", "ipv4.addresses", fmt.Sprintf("%s/%d", req.Address, req.Prefix), "ipv4.gateway", req.Gateway, "ipv4.dns", strings.Join(req.DNS, ",")}
}

type wifiIPDraft struct {
	Address string   `json:"address"`
	Prefix  int      `json:"prefix"`
	Gateway string   `json:"gateway"`
	DNS     []string `json:"dns"`
}

func wifiIPDraftPath(device string) string {
	return filepath.Join(networkWiFiIPDraftDir, "wifi-ip-"+device+".json")
}

func readWiFiIPDraft(device string) (*wifiIPDraft, error) {
	data, err := os.ReadFile(wifiIPDraftPath(device))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var draft wifiIPDraft
	if json.Unmarshal(data, &draft) != nil || !validStaticConfig(networkApplyRequest{
		Address: draft.Address, Prefix: draft.Prefix, Gateway: draft.Gateway, DNS: draft.DNS,
	}) {
		return nil, fmt.Errorf("invalid saved Wi-Fi address settings")
	}
	return &draft, nil
}

func saveWiredProfile(req networkApplyRequest, profile wiredProfile) error {
	managed, err := nmCommand("-g", "GENERAL.NM-MANAGED", "device", "show", req.Device)
	if err != nil || strings.TrimSpace(string(managed)) != "yes" {
		return fmt.Errorf("Ethernet interface is not managed")
	}
	args := []string{"connection", "modify", "uuid", profile.uuid}
	if !profile.bound {
		// Leave profiles shared by other interfaces alone. The new profile must
		// take precedence over the previous generic autoconnect profile.
		priority := 100
		if profile.priority >= priority {
			if profile.priority >= 999 {
				return fmt.Errorf("cannot outrank the shared Ethernet profile")
			}
			priority = profile.priority + 1
		}
		args = []string{"connection", "add", "type", "ethernet", "ifname", req.Device,
			"con-name", "screen-wired-" + req.Device, "connection.autoconnect", "yes", "connection.autoconnect-priority", strconv.Itoa(priority)}
	}
	_, err = nmCommand(append(args, ipv4Settings(req)...)...)
	return err
}

func (s *service) networkStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	device := r.URL.Query().Get("device")
	if device != "" && !validDeviceName(device) {
		http.Error(w, "网卡名称无效", 400)
		return
	}
	inventoryContext, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	b, err := nmContextCommand(inventoryContext, "-t", "--escape", "yes", "-f", "DEVICE,TYPE,STATE,CONNECTION", "device", "status")
	cancel()
	if err != nil {
		if device != "" {
			http.Error(w, "无法读取网络设备状态", 503)
			return
		}
		writeNetworkOverview(w, r, []map[string]string{}, "NetworkManager 暂时不可用，网络配置暂时无法读取。")
		return
	}
	devices := []map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		f := splitNMCLI(line)
		if len(f) < 4 || f[0] == "" || (device != "" && f[0] != device) {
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
			active, e := nmCommand("-g", "GENERAL.CON-UUID", "device", "show", f[0])
			uuid := strings.TrimSpace(string(active))
			if f[1] == "ethernet" && (e != nil || !validNetworkUUID(uuid)) {
				profile, err := preferredWiredProfile(f[0])
				if err != nil && device != "" {
					http.Error(w, "无法读取已保存的有线配置", 503)
					return
				}
				uuid = profile.uuid
			}
			if validNetworkUUID(uuid) {
				if f[1] == "wifi" {
					dev["activeProfile"] = uuid
					if cfg, e := nmCommand("--escape", "no", "-g", "802-11-wireless.ssid", "connection", "show", "uuid", uuid); e == nil {
						dev["ssid"] = networkScalarValue(cfg)
					}
					if cfg, e := nmCommand("-g", "802-11-wireless.mode", "connection", "show", "uuid", uuid); e == nil {
						dev["wifiMode"] = strings.TrimSpace(string(cfg))
					}
				}
				for _, field := range []struct{ nm, key string }{{"ipv4.method", "ipv4Method"}, {"ipv4.addresses", "configuredIPv4"}, {"ipv4.gateway", "configuredGateway"}, {"ipv4.dns", "configuredDNS"}} {
					cfg, e := nmCommand("-g", field.nm, "connection", "show", "uuid", uuid)
					if e == nil {
						dev[field.key] = strings.Join(nonEmptyLines(string(cfg)), ",")
					}
				}
			}
		}
		devices = append(devices, dev)
	}
	if device != "" {
		jsonReply(w, map[string]any{"devices": devices})
		return
	}
	writeNetworkOverview(w, r, devices, "")
}

func writeNetworkOverview(w http.ResponseWriter, r *http.Request, devices []map[string]string, configurationError string) {
	active, dns := readActiveNetworkStatus(r.Context(), devices)
	jsonReply(w, map[string]any{
		"devices": devices, "activeInterfaces": active, "systemDNS": dns, "addresses": terminalIPv4Addresses(),
		"configurationError": configurationError,
	})
}

func wifiScanPolicy(device string) (cachedReason string, onHotspot bool) {
	networkState.Lock()
	loadNetworkPendingLocked()
	pending := len(networkState.pending) != 0
	networkState.Unlock()
	if pending {
		return "网络变更处理中，显示缓存的 Wi-Fi 列表。", false
	}
	if device == "" {
		return "暂时无法确定无线网卡，显示缓存的 Wi-Fi 列表。", false
	}
	state, err := nmCommand("-g", "GENERAL.STATE", "device", "show", device)
	if err != nil {
		return "暂时无法读取无线网卡状态，显示缓存的 Wi-Fi 列表。", false
	}
	code, _, _ := strings.Cut(strings.TrimSpace(string(state)), " ")
	if value, _ := strconv.Atoi(code); value >= 40 && value < 100 || value == 110 {
		return "Wi-Fi 正在切换，显示缓存的网络列表。", false
	}
	output, err := nmCommand("-g", "GENERAL.CON-UUID", "device", "show", device)
	if err != nil {
		return "暂时无法读取无线连接，显示缓存的网络列表。", false
	}
	if uuid := strings.TrimSpace(string(output)); validNetworkUUID(uuid) {
		mode, err := nmCommand("-g", "802-11-wireless.mode", "connection", "show", "uuid", uuid)
		if err != nil {
			return "暂时无法读取无线连接，显示缓存的网络列表。", false
		}
		if strings.TrimSpace(string(mode)) == "ap" {
			return "", true
		}
	}
	return "", false
}

func wifiLastScan(path string) (int64, bool) {
	if !strings.HasPrefix(path, networkManagerPath+"/Devices/") {
		return 0, false
	}
	data, err := nmBusctl("--system", "--timeout=1s", "get-property", "org.freedesktop.NetworkManager",
		path, "org.freedesktop.NetworkManager.Device.Wireless", "LastScan")
	value, ok := strings.CutPrefix(strings.TrimSpace(data), "x ")
	if err != nil || !ok {
		return 0, false
	}
	timestamp, err := strconv.ParseInt(value, 10, 64)
	return timestamp, err == nil
}

func localWiFiBSSIDs(ctx context.Context) map[string]bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	output, err := nmContextCommand(ctx, "-t", "--escape", "no", "-f",
		"GENERAL.TYPE,GENERAL.HWADDR,GENERAL.DBUS-PATH", "device", "show")
	if err != nil {
		return nil
	}
	addresses := map[string]bool{}
	add := func(value string) {
		if mac, err := net.ParseMAC(value); err == nil && len(mac) == 6 && mac.String() != "00:00:00:00:00:00" {
			addresses[mac.String()] = true
		}
	}
	for _, section := range strings.Split(strings.ReplaceAll(string(output), "\r\n", "\n"), "\n\n") {
		fields := map[string]string{}
		for _, line := range strings.Split(section, "\n") {
			if key, value, ok := strings.Cut(line, ":"); ok {
				fields[key] = strings.TrimSpace(value)
			}
		}
		if fields["GENERAL.TYPE"] != "wifi" {
			continue
		}
		add(fields["GENERAL.HWADDR"])
		// The cache may still hold the AP's hardware address after a change
		// to a client profile that uses a different MAC address.
		path := fields["GENERAL.DBUS-PATH"]
		if ctx.Err() != nil || !strings.HasPrefix(path, networkManagerPath+"/Devices/") {
			continue
		}
		property, err := nmBusctl("--system", "--timeout=1s", "get-property", "org.freedesktop.NetworkManager",
			path, "org.freedesktop.NetworkManager.Device.Wireless", "PermHwAddress")
		if value, ok := strings.CutPrefix(property, "s "); err == nil && ok {
			if address, err := strconv.Unquote(value); err == nil {
				add(address)
			}
		}
	}
	return addresses
}

func (s *service) networkWiFi(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	device := r.URL.Query().Get("device")
	if device != "" && !validDeviceName(device) {
		http.Error(w, "网卡名称无效", 400)
		return
	}
	message, onHotspot := wifiScanPolicy(device)
	rescan := "yes"
	wait := "20"
	if message != "" {
		rescan = "no"
	}
	var path string
	var before int64
	var beforeKnown bool
	if onHotspot {
		wait = "15"
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		raw, err := nmContextCommand(ctx, "-g", "GENERAL.DBUS-PATH", "device", "show", device)
		cancel()
		if err == nil {
			path = strings.TrimSpace(string(raw))
			before, beforeKnown = wifiLastScan(path)
		}
	}
	scan := func(wait, rescan string) ([]byte, error) {
		args := []string{"--wait", wait, "-t", "--escape", "yes", "-f", "IN-USE,SSID,BSSID,SIGNAL,SECURITY", "device", "wifi", "list", "--rescan", rescan}
		if device != "" {
			args = append(args, "ifname", device)
		}
		return nmCommand(args...)
	}
	b, err := scan(wait, rescan)
	if onHotspot {
		// NetworkManager can scan on some AP adapters while leaving the AP
		// active. Keep a cache fallback for drivers that do not refresh it.
		if err != nil {
			message = "热点开启期间未能实时扫描，显示缓存的 Wi-Fi 列表。"
			b, err = scan("2", "no")
		} else if after, known := wifiLastScan(path); !beforeKnown || !known || after <= before {
			message = "热点开启期间暂无法确认扫描已刷新，显示最近可读取的 Wi-Fi 列表。"
		}
	}
	if err != nil {
		if message != "" {
			jsonReply(w, map[string]any{"networks": []map[string]string{}, "message": "暂时无法读取附近 Wi-Fi 列表，可手动输入网络名称。"})
			return
		}
		http.Error(w, "Wi-Fi 扫描失败", 503)
		return
	}
	var localBSSIDs map[string]bool
	if len(b) > 0 {
		localBSSIDs = localWiFiBSSIDs(r.Context())
	}
	networks := parseWiFiScan(string(b), localBSSIDs)
	if onHotspot && message != "" && len(networks) == 0 {
		message = "热点开启期间暂未取得附近 Wi-Fi 扫描结果，可手动输入网络名称。"
	}
	jsonReply(w, map[string]any{"networks": networks, "message": message})
}

func parseWiFiScan(output string, localBSSIDs map[string]bool) []map[string]string {
	networks := []map[string]string{}
	index := map[string]int{}
	for _, line := range strings.Split(output, "\n") {
		f := splitNMCLI(line)
		if len(f) < 5 || f[1] == "" || localBSSIDs[strings.ToLower(f[2])] {
			continue
		}
		signal, _ := strconv.Atoi(f[3])
		security := strings.TrimSpace(f[4])
		if security == "--" {
			security = ""
		}
		row := map[string]string{"ssid": f[1], "bssid": f[2], "signal": strconv.Itoa(max(0, min(100, signal))), "security": security, "inUse": strings.TrimSpace(f[0])}
		if i, ok := index[f[1]]; ok {
			previous := networks[i]
			active := row["inUse"] == "*" || previous["inUse"] == "*"
			if wifiSignal(previous) >= wifiSignal(row) {
				row = previous
			}
			if active {
				row["inUse"] = "*"
			}
			networks[i] = row
		} else {
			index[f[1]] = len(networks)
			networks = append(networks, row)
		}
	}
	sort.SliceStable(networks, func(i, j int) bool {
		a, b := networks[i], networks[j]
		if (a["inUse"] == "*") != (b["inUse"] == "*") {
			return a["inUse"] == "*"
		}
		if sa, sb := wifiSignal(a), wifiSignal(b); sa != sb {
			return sa > sb
		}
		return a["ssid"] < b["ssid"]
	})
	return networks
}

func wifiSignal(row map[string]string) int {
	signal, _ := strconv.Atoi(row["signal"])
	return signal
}

type knownWiFiNetwork struct {
	UUID               string `json:"uuid"`
	SSID               string `json:"ssid"`
	Active             bool   `json:"active"`
	Device             string `json:"device,omitempty"`
	Autoconnect        bool   `json:"autoconnect"`
	CanReplacePassword bool   `json:"canReplacePassword"`
	Open               bool   `json:"open,omitempty"`
	IPv4Method         string `json:"ipv4Method"`
	ConfiguredIPv4     string `json:"configuredIPv4"`
	ConfiguredGateway  string `json:"configuredGateway"`
	ConfiguredDNS      string `json:"configuredDNS"`
}

var networkUUIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func validNetworkUUID(s string) bool { return networkUUIDPattern.MatchString(s) }

func networkScalarValue(b []byte) string { return strings.TrimSuffix(string(b), "\n") }

func remainingNetworkSeconds(expiresAt time.Time) int {
	remaining := time.Until(expiresAt)
	if remaining <= 0 {
		return 0
	}
	return int((remaining + time.Second - 1) / time.Second)
}

func knownWiFiProfiles() ([]knownWiFiNetwork, error) {
	profiles, err := nmCommand("-t", "--escape", "yes", "-f", "UUID,TYPE", "connection", "show")
	if err != nil {
		return nil, err
	}
	active, err := activeConnectionDevices()
	if err != nil {
		return nil, err
	}
	networks := []knownWiFiNetwork{}
	for _, line := range strings.Split(strings.TrimSpace(string(profiles)), "\n") {
		f := splitNMCLI(line)
		if len(f) < 2 || !validNetworkUUID(f[0]) || f[1] != "802-11-wireless" && f[1] != "wifi" {
			continue
		}
		mode, e := nmCommand("-g", "802-11-wireless.mode", "connection", "show", f[0])
		modeValue := strings.TrimSpace(string(mode))
		if e != nil || (modeValue != "" && modeValue != "infrastructure") {
			continue
		}
		ssid, e := nmCommand("--escape", "no", "-g", "802-11-wireless.ssid", "connection", "show", f[0])
		ssidValue := networkScalarValue(ssid)
		if e != nil || ssidValue == "" {
			continue
		}
		auto, e := nmCommand("-g", "connection.autoconnect", "connection", "show", f[0])
		if e != nil {
			continue
		}
		device := active[f[0]]
		network := knownWiFiNetwork{UUID: f[0], SSID: ssidValue, Device: device, Active: device != "" && networkDeviceReady(device, f[0]) && networkHasIPv4(device), Autoconnect: strings.TrimSpace(string(auto)) == "yes"}
		security, err := nmCommand("-g", "802-11-wireless-security.key-mgmt", "connection", "show", "uuid", f[0])
		if err == nil {
			keyManagement := strings.TrimSpace(string(security))
			network.Open = keyManagement == "" || keyManagement == "--"
			network.CanReplacePassword = keyManagement == "wpa-psk" || keyManagement == "sae"
		}
		settings, e := nmCommand("--escape", "no", "-g", "ipv4.method,ipv4.addresses,ipv4.gateway,ipv4.dns", "connection", "show", "uuid", f[0])
		if fields := strings.Split(networkScalarValue(settings), "\n"); e == nil && len(fields) == 4 {
			network.IPv4Method, network.ConfiguredIPv4, network.ConfiguredGateway, network.ConfiguredDNS = fields[0], fields[1], fields[2], fields[3]
		}
		networks = append(networks, network)
	}
	return networks, nil
}

func activeConnectionDevices() (map[string]string, error) {
	output, err := nmCommand("-t", "--escape", "yes", "-f", "UUID,DEVICE", "connection", "show", "--active")
	if err != nil {
		return nil, err
	}
	devices := map[string]string{}
	for _, line := range nonEmptyLines(string(output)) {
		fields := splitNMCLI(line)
		if len(fields) == 2 && validNetworkUUID(fields[0]) && validDeviceName(fields[1]) && fields[1] != "--" {
			devices[fields[0]] = fields[1]
		}
	}
	return devices, nil
}

func (s *service) networkKnownWiFi(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		device := r.URL.Query().Get("device")
		if device != "" && !validDeviceName(device) {
			http.Error(w, "网卡名称无效", 400)
			return
		}
		networks, err := knownWiFiProfiles()
		if err != nil {
			http.Error(w, "无法读取已保存的 Wi-Fi", 503)
			return
		}
		result := map[string]any{"networks": networks}
		if device != "" {
			if draft, err := readWiFiIPDraft(device); err == nil && draft != nil {
				result["ipDraft"] = draft
			}
		}
		jsonReply(w, result)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	var body struct {
		Action        string `json:"action"`
		UUID          string `json:"uuid"`
		Password      string `json:"password,omitempty"`
		Device        string `json:"device,omitempty"`
		ConfirmActive bool   `json:"confirmActive,omitempty"`
	}
	if decodeJSON(w, r, &body) != nil {
		return
	}
	if (body.Action != "forget" && body.Action != "connect") || !validNetworkUUID(body.UUID) || body.Device != "" && !validDeviceName(body.Device) || body.Action == "forget" && body.Password != "" {
		http.Error(w, "已保存的 Wi-Fi 操作无效", 400)
		return
	}
	// Resolve and validate the requested saved infrastructure profile.
	typ, err := nmCommand("-g", "connection.type", "connection", "show", body.UUID)
	if err != nil || strings.TrimSpace(string(typ)) != "802-11-wireless" && strings.TrimSpace(string(typ)) != "wifi" {
		http.Error(w, "找不到已保存的 Wi-Fi", 404)
		return
	}
	mode, err := nmCommand("-g", "802-11-wireless.mode", "connection", "show", body.UUID)
	if err != nil {
		http.Error(w, "找不到已保存的 Wi-Fi", 404)
		return
	}
	ssid, err := nmCommand("--escape", "no", "-g", "802-11-wireless.ssid", "connection", "show", body.UUID)
	modeValue := strings.TrimSpace(string(mode))
	if err != nil || networkScalarValue(ssid) == "" || (modeValue != "" && modeValue != "infrastructure") {
		http.Error(w, "仅支持已保存的基础设施 Wi-Fi", 400)
		return
	}
	if body.Action == "forget" {
		networkState.Lock()
		defer networkState.Unlock()
		loadNetworkPendingLocked()
		if len(networkState.pending) != 0 {
			http.Error(w, "已有网络变更等待确认", 409)
			return
		}
		release, err := acquireNetworkGate()
		if err != nil {
			http.Error(w, "设备正在切换网络，请稍后重试", 409)
			return
		}
		active, err := activeConnectionDevices()
		if err != nil {
			release()
			http.Error(w, "无法核对 Wi-Fi 是否正在使用，请刷新后重试", 503)
			return
		}
		device := active[body.UUID]
		if device == "" {
			defer release()
			if err := deleteSavedWiFi(body.UUID); err != nil {
				http.Error(w, err.Error(), 503)
				return
			}
			jsonReply(w, map[string]bool{"forgotten": true})
			return
		}
		if !body.ConfirmActive {
			release()
			http.Error(w, "此 Wi-Fi 正在使用。请刷新已保存列表，确认会断开后再忘记", 409)
			return
		}
		token, err := randomHex(16)
		if err != nil {
			release()
			http.Error(w, "无法创建网络操作", 500)
			return
		}
		p := networkPending{Token: token, Profile: body.UUID, Device: device, WiFi: true, Kind: "forget",
			AutoConfirm: true, Restoring: true, ExpiresAt: time.Now().Add(networkRecoveryWindow)}
		if err := saveNetworkPendingLocked(p); err != nil {
			release()
			http.Error(w, "无法记录网络操作", 503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{"pending": true, "kind": "forget", "token": token, "expiresInSeconds": remainingNetworkSeconds(p.ExpiresAt)})
		go func() {
			time.Sleep(350 * time.Millisecond)
			completeForget(p, release)
		}()
		return
	}
	devices, err := nmCommand("-t", "--escape", "yes", "-f", "DEVICE,TYPE", "device", "status")
	if err != nil {
		http.Error(w, "无法读取 Wi-Fi 网卡", 503)
		return
	}
	device := ""
	iface, _ := nmCommand("-g", "connection.interface-name", "connection", "show", body.UUID)
	wantedDevice := strings.TrimSpace(string(iface))
	if wantedDevice == "" {
		wantedDevice = body.Device
	}
	for _, line := range strings.Split(strings.TrimSpace(string(devices)), "\n") {
		f := splitNMCLI(line)
		if len(f) >= 2 && f[1] == "wifi" && validDeviceName(f[0]) && (wantedDevice == "" || wantedDevice == f[0]) {
			devType, e := nmCommand("-g", "GENERAL.TYPE", "device", "show", f[0])
			if e == nil && strings.TrimSpace(string(devType)) == "wifi" {
				device = f[0]
				break
			}
		}
	}
	if device == "" {
		http.Error(w, "没有可用的 Wi-Fi 网卡", 503)
		return
	}
	applyBody, _ := json.Marshal(networkApplyRequest{Device: device, Type: "wifi", Profile: body.UUID, Password: body.Password, AutoConfirm: true})
	s.networkApply(w, requestForNetworkApply(r, applyBody))
}

func requestForNetworkApply(r *http.Request, body []byte) *http.Request {
	clone := r.Clone(r.Context())
	clone.Body = io.NopCloser(bytes.NewReader(body))
	clone.ContentLength = int64(len(body))
	return clone
}

type networkApplyRequest struct {
	Device      string   `json:"device"`
	Type        string   `json:"type"`
	Mode        string   `json:"mode"`
	Address     string   `json:"address"`
	Prefix      int      `json:"prefix"`
	Gateway     string   `json:"gateway"`
	DNS         []string `json:"dns"`
	SSID        string   `json:"ssid"`
	Password    string   `json:"password"`
	Profile     string   `json:"profile,omitempty"`
	AutoConfirm bool     `json:"autoConfirm,omitempty"`
	Hidden      bool     `json:"hidden,omitempty"`
	SaveOnly    bool     `json:"saveOnly,omitempty"`
	DraftOnly   bool     `json:"draftOnly,omitempty"`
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
	replaceCredentials := req.Profile != "" && req.Password != "" && req.AutoConfirm && req.Mode == ""
	if req.Profile != "" && (req.Type != "wifi" || !validNetworkUUID(req.Profile) || req.SSID != "" || req.Hidden || req.Password != "" && (!replaceCredentials || !validWiFiPassword(req.Password))) {
		http.Error(w, "已保存的 Wi-Fi 配置无效", 400)
		return
	}
	if req.SaveOnly && (req.Type != "wifi" || req.Profile != "" || req.AutoConfirm) {
		http.Error(w, "仅支持预存 Wi-Fi 配置", 400)
		return
	}
	saveWiFiIPDraft := req.SaveOnly && req.SSID == ""
	if saveWiFiIPDraft && (req.Password != "" || req.Hidden) {
		http.Error(w, "预存无线 IP 参数无需 Wi-Fi 凭据", 400)
		return
	}
	profileApply := req.Profile != "" && req.Mode == ""
	profileEdit := req.Profile != "" && req.Mode != ""
	if !validDeviceName(req.Device) || (req.Type != "ethernet" && req.Type != "wifi") || (!profileApply && req.Mode != "dhcp" && req.Mode != "static") {
		http.Error(w, "网络参数无效", 400)
		return
	}
	if req.Mode == "static" && !validStaticConfig(req) {
		http.Error(w, "静态地址参数无效", 400)
		return
	}
	if req.AutoConfirm && (req.Type != "wifi" || profileEdit || (!profileApply && req.Mode != "dhcp")) {
		http.Error(w, "自动确认仅支持 DHCP Wi-Fi 连接", 400)
		return
	}
	connectNewWiFi := req.Type == "wifi" && req.AutoConfirm && req.Profile == ""
	if req.DraftOnly && !connectNewWiFi {
		http.Error(w, "仅支持将预存地址用于新的 Wi-Fi 连接", 400)
		return
	}
	if req.Type == "wifi" && req.Profile == "" && !saveWiFiIPDraft && (len(req.SSID) == 0 || len([]byte(req.SSID)) > 32 || strings.ContainsAny(req.SSID, "\r\n\x00") || !validWiFiPassword(req.Password)) {
		http.Error(w, "Wi-Fi 参数无效", 400)
		return
	}
	if req.Profile != "" {
		profileType, typeErr := nmCommand("-g", "connection.type", "connection", "show", req.Profile)
		profileMode, modeErr := nmCommand("-g", "802-11-wireless.mode", "connection", "show", req.Profile)
		mode := strings.TrimSpace(string(profileMode))
		if typeErr != nil || modeErr != nil || (strings.TrimSpace(string(profileType)) != "802-11-wireless" && strings.TrimSpace(string(profileType)) != "wifi") || (mode != "" && mode != "infrastructure") {
			http.Error(w, "仅支持已保存的基础设施 Wi-Fi", 400)
			return
		}
		if replaceCredentials {
			security, err := nmCommand("-g", "802-11-wireless-security.key-mgmt", "connection", "show", "uuid", req.Profile)
			mode := strings.TrimSpace(string(security))
			if err != nil || mode != "wpa-psk" && mode != "sae" {
				http.Error(w, "重新输入密码仅适用于个人密码 Wi-Fi", 400)
				return
			}
		}
	}
	originalAutoconnect := ""
	if profileApply && req.AutoConfirm {
		value, e := nmCommand("-g", "connection.autoconnect", "connection", "show", req.Profile)
		if e != nil || (strings.TrimSpace(string(value)) != "yes" && strings.TrimSpace(string(value)) != "no") {
			http.Error(w, "无法读取已保存网络的自动连接设置", 503)
			return
		}
		originalAutoconnect = strings.TrimSpace(string(value))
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
	gate, err := acquireNetworkGate()
	if err != nil {
		http.Error(w, "设备正在切换网络，请稍后重试", 409)
		return
	}
	releaseGate := sync.OnceFunc(gate)
	workerStarted := false
	defer func() {
		if !workerStarted {
			releaseGate()
		}
	}()
	if saveWiFiIPDraft {
		path := wifiIPDraftPath(req.Device)
		if req.Mode == "dhcp" {
			err = os.Remove(path)
			if os.IsNotExist(err) {
				err = nil
			}
		} else {
			err = writeAtomic(path, wifiIPDraft{Address: req.Address, Prefix: req.Prefix, Gateway: req.Gateway, DNS: req.DNS}, 0600)
		}
		if err != nil {
			http.Error(w, "无法保存无线 IP 参数", 503)
			return
		}
		jsonReply(w, map[string]bool{"saved": true, "pending": false})
		return
	}
	usesWiFiIPDraft := false
	if connectNewWiFi {
		draft, err := readWiFiIPDraft(req.Device)
		if err != nil {
			http.Error(w, "无法读取预存的无线 IP 参数", 503)
			return
		}
		if draft != nil {
			req.Mode, req.Address, req.Prefix, req.Gateway, req.DNS = "static", draft.Address, draft.Prefix, draft.Gateway, draft.DNS
			// Applying a static address for the first time needs the same rollback protection as an IP edit.
			req.AutoConfirm = false
			usesWiFiIPDraft = true
		} else if req.DraftOnly {
			jsonReply(w, map[string]bool{"pending": false})
			return
		}
	}
	if req.SaveOnly {
		networks, err := knownWiFiProfiles()
		if err != nil {
			http.Error(w, "无法读取已保存的 Wi-Fi", 503)
			return
		}
		for _, network := range networks {
			if network.SSID == req.SSID {
				http.Error(w, "该 Wi-Fi 已保存，请选择已有配置修改", 409)
				return
			}
		}
		// Saving a new network never asks NetworkManager or the hotspot monitor
		// to switch the radio. Connecting it later enables autoconnect as usual.
		args := wifiAddArgs(req, req.SSID)
		if req.Hidden {
			args = append(args, "802-11-wireless.hidden", "yes")
		}
		if _, err = nmCommand(append(args, ipv4Settings(req)...)...); err != nil {
			http.Error(w, "无法保存 Wi-Fi 配置", 503)
			return
		}
		jsonReply(w, map[string]bool{"saved": true, "pending": false})
		return
	}
	if profileEdit {
		active, err := nmCommand("-t", "--escape", "yes", "-f", "UUID,DEVICE", "connection", "show", "--active")
		if err != nil {
			http.Error(w, "无法读取 Wi-Fi 连接状态", 503)
			return
		}
		inUse := false
		for _, line := range nonEmptyLines(string(active)) {
			fields := splitNMCLI(line)
			if len(fields) == 2 && fields[0] == req.Profile {
				if fields[1] != req.Device || !networkDeviceReady(req.Device, req.Profile) {
					http.Error(w, "此 Wi-Fi 正在切换或由其他网卡使用", 409)
					return
				}
				inUse = true
			}
		}
		if !inUse {
			args := append([]string{"connection", "modify", "uuid", req.Profile}, ipv4Settings(req)...)
			if _, err = nmCommand(args...); err != nil {
				http.Error(w, "无法保存 Wi-Fi 配置", 503)
				return
			}
			jsonReply(w, map[string]bool{"saved": true, "pending": false})
			return
		}
		value, e := nmCommand("-g", "connection.autoconnect", "connection", "show", req.Profile)
		originalAutoconnect = strings.TrimSpace(string(value))
		if e != nil || originalAutoconnect != "yes" && originalAutoconnect != "no" {
			http.Error(w, "无法读取已保存网络的自动连接设置", 503)
			return
		}
	}
	if req.Type == "ethernet" && wiredWithoutCarrier(req.Device) {
		profile, err := preferredWiredProfile(req.Device)
		if err != nil {
			http.Error(w, "无法读取已保存的有线配置", 503)
			return
		}
		// If the cable was just plugged in, use the usual activation and
		// confirmation flow rather than committing a connected change silently.
		if wiredWithoutCarrier(req.Device) {
			if err := saveWiredProfile(req, profile); err != nil {
				http.Error(w, "无法保存有线网络配置", 503)
				return
			}
			jsonReply(w, map[string]bool{"saved": true, "pending": false})
			return
		}
	}
	management, _ := r.Context().Value(managementContextKey{}).(managementRequest)
	// A management request must return over the new connection before commit.
	if management.Gateway != "" {
		req.AutoConfirm = false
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
	wait := 20
	lifetime := networkCheckpointLifetime
	if req.AutoConfirm {
		lifetime = networkAutoConnectLifetime
	}
	if req.Type == "wifi" {
		wait = wifiActivationWait(req.Profile, req.Mode)
		activation := time.Duration(wait+10) * time.Second
		if req.AutoConfirm {
			lifetime = max(lifetime, activation+networkCheckpointSafety)
		} else {
			lifetime += activation
		}
	}
	expires := time.Now().Add(lifetime)
	path, pathErr := nmCommand("-g", "GENERAL.DBUS-PATH", "device", "show", req.Device)
	devicePath := strings.TrimSpace(string(path))
	if pathErr != nil || !regexp.MustCompile(`^/org/freedesktop/NetworkManager/Devices/[0-9]+$`).MatchString(devicePath) {
		http.Error(w, "无法确认网卡检查点", 503)
		return
	}
	// Remove only the candidate we created. Broad checkpoint flags can delete
	// unrelated profiles added by an administrator during confirmation.
	checkpointArgs := []string{"--system", "call", "org.freedesktop.NetworkManager", networkManagerPath, "org.freedesktop.NetworkManager", "CheckpointCreate", "aouu", "1", devicePath, fmt.Sprintf("%d", int(lifetime/time.Second)), "0"}
	cp, err := nmBusctl(checkpointArgs...)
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
	pendingProfile := name
	if profileApply && !replaceCredentials {
		pendingProfile = req.Profile
	}
	previous, _ := nmCommand("-g", "GENERAL.CON-UUID", "device", "show", req.Device)
	previousProfile := strings.TrimSpace(string(previous))
	var previousHotspot bool
	if req.Type == "wifi" && validNetworkUUID(previousProfile) {
		mode, _ := nmCommand("-g", "802-11-wireless.mode", "connection", "show", "uuid", previousProfile)
		previousHotspot = strings.TrimSpace(string(mode)) == "ap"
	}
	workerCtx, cancelWorker := context.WithDeadline(context.Background(), minTime(expires.Add(-networkCheckpointSafety), time.Now().Add(time.Duration(wait+10)*time.Second)))
	pending := networkPending{
		ManagementGateway: management.Gateway, ManagementRequest: management.RequestID,
		Token: token, Checkpoint: checkpoint, Profile: pendingProfile, Device: req.Device,
		Applying: true, activationInFlight: true, ExpiresAt: expires,
		PreserveProfile: profileApply && !replaceCredentials, AutoConfirm: req.AutoConfirm, OriginalAutoconnect: originalAutoconnect,
		UsesWiFiIPDraft: usesWiFiIPDraft, WiFi: req.Type == "wifi", Kind: "connect", DevicePath: devicePath,
		PreviousProfile: previousProfile, PreviousHotspot: previousHotspot, cancelActivation: cancelWorker,
	}
	if profileEdit || replaceCredentials {
		pending.Replaces = req.Profile
	}
	if err = saveNetworkPendingLocked(pending); err != nil {
		cancelWorker()
		_, _ = nmBusctl("--system", "call", "org.freedesktop.NetworkManager", "/org/freedesktop/NetworkManager", "org.freedesktop.NetworkManager", "CheckpointRollback", "o", checkpoint)
		http.Error(w, "无法记录网络回滚期限", 503)
		return
	}
	armNetworkExpiryLocked(pending)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{"pending": true, "applying": true, "confirmationRequired": !req.AutoConfirm, "operationStatus": "applying", "token": token, "expiresAt": expires.UTC().Format(time.RFC3339), "expiresInSeconds": remainingNetworkSeconds(expires)})
	workerStarted = true
	go func() {
		defer cancelWorker()
		defer releaseGate()
		// Let the accepted response leave the old interface before activating a new profile.
		time.Sleep(350 * time.Millisecond)
		err := activateNetworkRequest(workerCtx, req, pending, wait)
		networkState.Lock()
		current, ok := networkState.pending[token]
		if !ok {
			networkState.Unlock()
			return
		}
		if err == nil && workerCtx.Err() == nil && !current.Restoring {
			if req.AutoConfirm {
				err = completeAutoNetworkLocked(current)
				if err == nil || err == errNetworkCommitUncertain {
					networkState.Unlock()
					return
				}
			} else {
				current.Applying, current.activationInFlight = false, false
				current.cancelActivation = nil
				if current.WiFi {
					_, adjustErr := nmBusctl("--system", "call", "org.freedesktop.NetworkManager", networkManagerPath,
						"org.freedesktop.NetworkManager", "CheckpointAdjustRollbackTimeout", "ou", current.Checkpoint,
						strconv.Itoa(int(networkCheckpointLifetime/time.Second)+3))
					if adjustErr == nil {
						current.ExpiresAt = time.Now().Add(networkCheckpointLifetime)
					}
				}
				if saveErr := saveNetworkPendingLocked(current); saveErr == nil {
					armNetworkExpiryLocked(current)
					networkState.Unlock()
					return
				} else {
					err = saveErr
				}
			}
		}
		status, reason := "failed", "网络连接失败"
		if current.Restoring {
			status, reason = "rolled_back", "已取消连接"
		} else if workerCtx.Err() == context.DeadlineExceeded {
			status, reason = "expired", "等待连接或地址超时"
		} else if err != nil {
			reason = err.Error()
		}
		current = markNetworkRestoringLocked(current)
		networkState.Unlock()
		runNetworkRollback(current, status, reason, releaseGate)
	}()
}

func wifiAddArgs(req networkApplyRequest, name string) []string {
	args := []string{"connection", "add", "type", "wifi", "ifname", req.Device, "con-name", name, "ssid", req.SSID, "connection.autoconnect", "no"}
	if req.Password != "" {
		args = append(args, "wifi-sec.key-mgmt", "wpa-psk", "wifi-sec.psk", req.Password)
	}
	return args
}

func (s *service) networkConfirm(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		token := r.URL.Query().Get("token")
		networkState.Lock()
		loadNetworkPendingLocked()
		p, ok := networkState.pending[token]
		if token == "" {
			for id, pending := range networkState.pending {
				token, p, ok = id, pending, true
				break
			}
		}
		result, hasResult := loadNetworkResultLocked(token)
		if token == "" && !ok && hasResult {
			token = result.Token
		}
		if ok {
			p = refreshNetworkPendingLocked(p)
		}
		networkState.Unlock()
		operationStatus := "none"
		confirmationRequired := false
		if ok {
			if p.Restoring {
				operationStatus = "recovering"
			} else if p.AutoConfirm {
				operationStatus = "applying"
			} else {
				operationStatus = "awaiting_confirmation"
				confirmationRequired = true
			}
		}
		if hasResult && !ok {
			operationStatus = result.Status
		}
		resultStatus := ""
		if hasResult && !ok {
			resultStatus = result.Status
		}
		jsonReply(w, map[string]any{"pending": ok, "applying": ok && (p.Applying || p.Committing), "confirmationRequired": confirmationRequired,
			"operationStatus": operationStatus, "result": resultStatus, "message": result.Message, "recovery": result.Recovery,
			"kind": p.Kind, "token": token, "expiresAt": p.ExpiresAt.UTC().Format(time.RFC3339), "expiresInSeconds": remainingNetworkSeconds(p.ExpiresAt)})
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
	if req.Confirmed && !managementConfirmationAllowed(p, r) {
		http.Error(w, "请通过管理端重新连接后确认网络", 403)
		return
	}
	if p.Kind == "forget" || p.Restoring {
		http.Error(w, "设备正在恢复接入，请稍后查看结果", 409)
		return
	}
	if p.Committing {
		http.Error(w, "网络配置正在保存，请稍后查看结果", 409)
		return
	}
	if p.AutoConfirm && req.Confirmed {
		http.Error(w, "Wi-Fi 正在自动连接，无需手动确认", 409)
		return
	}
	p = refreshNetworkPendingLocked(p)
	if !time.Now().Before(p.ExpiresAt) {
		go expireNetworkOperation(p.Token, p.ExpiresAt)
		http.Error(w, "网络变更已过期", 410)
		return
	}
	if p.Applying && req.Confirmed {
		http.Error(w, "网络配置仍在切换，请稍后确认", 409)
		return
	}
	if !req.Confirmed && p.activationInFlight && p.cancelActivation != nil {
		p.Restoring = true
		if err := saveNetworkPendingLocked(p); err != nil {
			http.Error(w, "无法记录恢复请求", 503)
			return
		}
		p.cancelActivation()
		writeRecoveryAccepted(w, p)
		return
	}
	release, err := acquireNetworkGate()
	if err != nil {
		http.Error(w, "设备正在切换网络，请稍后重试", 409)
		return
	}
	if !req.Confirmed && p.WiFi {
		p = markNetworkRestoringLocked(p)
		writeRecoveryAccepted(w, p)
		go runNetworkRollback(p, "rolled_back", "已请求恢复原配置", release)
		return
	}
	defer release()
	if req.Confirmed {
		if !pendingNetworkReady(p) {
			http.Error(w, "新网络尚未确认处于活动状态", 409)
			return
		}
		if err := commitNetwork(p); err != nil {
			message := "无法保存并确认网络配置"
			if err == errNetworkCommitUncertain {
				message = err.Error()
			}
			http.Error(w, message, 503)
			return
		}
		if p.WiFi {
			recordNetworkOutcomeLocked(p.Token, "connected", "网络配置已确认保存。", "wifi")
		}
	} else {
		if err := rollbackCheckpoint(p); err != nil {
			http.Error(w, err.Error(), 503)
			return
		}
		if !p.PreserveProfile && p.Profile != "" {
			_, _ = nmCommand("connection", "delete", p.Profile)
		}
	}
	clearNetworkPendingLocked(req.Token)
	jsonReply(w, map[string]bool{"confirmed": req.Confirmed, "rolledBack": !req.Confirmed})
}

func writeRecoveryAccepted(w http.ResponseWriter, p networkPending) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{"pending": true, "operationStatus": "recovering", "token": p.Token, "expiresInSeconds": int(networkRecoveryWindow / time.Second)})
}

func (s *service) networkHotspot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	var body struct {
		Action            string `json:"action"`
		Interface         string `json:"interface"`
		ConfirmDisruption bool   `json:"confirmDisruption,omitempty"`
	}
	if r.Method == http.MethodPost {
		if decodeJSON(w, r, &body) != nil {
			return
		}
		if body.Action != "start" && body.Action != "stop" && body.Action != "credentials" {
			http.Error(w, "热点操作无效", 400)
			return
		}
		if body.Interface != "" && !validDeviceName(body.Interface) {
			http.Error(w, "网卡名称无效", 400)
			return
		}
	}
	path := "/status"
	forward := map[string]any{}
	if r.Method == http.MethodPost {
		path = "/" + body.Action
		forward["interface"] = body.Interface
		if body.ConfirmDisruption && hotspotDisruptionAllowed(r) {
			forward["allowDisruption"] = true
		}
	}
	payload, _ := json.Marshal(forward)
	ctx, cancel := context.WithTimeout(r.Context(), 110*time.Second)
	defer cancel()
	resp, err := maintenanceRequest(ctx, r.Method, path, payload)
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
