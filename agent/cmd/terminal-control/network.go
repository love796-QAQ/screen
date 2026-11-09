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
	Token               string    `json:"token"`
	Checkpoint          string    `json:"checkpoint"`
	Profile             string    `json:"profile"`
	Device              string    `json:"device"`
	Applying            bool      `json:"applying"`
	PreserveProfile     bool      `json:"preserveProfile,omitempty"`
	AutoConfirm         bool      `json:"autoConfirm,omitempty"`
	OriginalAutoconnect string    `json:"originalAutoconnect,omitempty"`
	UsesWiFiIPDraft     bool      `json:"usesWiFiIPDraft,omitempty"`
	ExpiresAt           time.Time `json:"expiresAt"`
	activationInFlight  bool
}

type networkOperationResult struct {
	Token     string    `json:"token"`
	Status    string    `json:"status"`
	ExpiresAt time.Time `json:"expiresAt"`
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
	if json.Unmarshal(b, &p) != nil || !netTokenPattern.MatchString(p.Token) || p.Checkpoint == "" {
		return
	}
	if !time.Now().Before(p.ExpiresAt) {
		if p.AutoConfirm {
			recordNetworkResultLocked(p.Token, "expired")
			_ = os.WriteFile(networkWiFiFailedFile, []byte(fmt.Sprintf("%d", time.Now().Unix())), 0600)
		}
		_ = os.Remove(networkPendingFile)
		return
	}
	networkState.pending[p.Token] = p
	armNetworkExpiryLocked(p)
	if p.AutoConfirm {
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
			err := completeAutoNetworkLocked(current)
			networkState.Unlock()
			if err == nil {
				return
			}
		} else {
			networkState.Unlock()
		}
		time.Sleep(time.Second)
	}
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

func recordNetworkResultLocked(token, status string) {
	if !netTokenPattern.MatchString(token) || status != "connected" && status != "failed" && status != "expired" {
		return
	}
	result := networkOperationResult{Token: token, Status: status, ExpiresAt: time.Now().Add(networkResultLifetime)}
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
	if !p.AutoConfirm || !networkDeviceReady(p.Device, p.Profile) {
		return fmt.Errorf("automatic network is not active")
	}
	args := []string{"connection", "modify", p.Profile, "connection.autoconnect", "yes"}
	if !p.PreserveProfile {
		args = append(args, "connection.autoconnect-priority", "100")
	}
	if _, err := nmCommand(args...); err != nil {
		return err
	}
	if _, err := nmBusctl("--system", "call", "org.freedesktop.NetworkManager", "/org/freedesktop/NetworkManager", "org.freedesktop.NetworkManager", "CheckpointDestroy", "o", p.Checkpoint); err != nil {
		return err
	}
	recordNetworkResultLocked(p.Token, "connected")
	clearNetworkPendingLocked(p.Token)
	return nil
}

func armNetworkExpiryLocked(p networkPending) {
	time.AfterFunc(time.Until(p.ExpiresAt), func() {
		networkState.Lock()
		defer networkState.Unlock()
		if current, ok := networkState.pending[p.Token]; ok && current.Checkpoint == p.Checkpoint {
			if current.AutoConfirm {
				recordNetworkResultLocked(current.Token, "expired")
				_ = os.WriteFile(networkWiFiFailedFile, []byte(fmt.Sprintf("%d", time.Now().Unix())), 0600)
			}
			clearNetworkPendingLocked(p.Token)
		}
	})
}

func refreshNetworkPendingLocked(p networkPending) networkPending {
	// A live worker owns activation. This check recovers its result after a restart.
	if p.Applying && !p.activationInFlight && p.Profile != "" && p.Device != "" {
		if networkDeviceReady(p.Device, p.Profile) {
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
	b, err := nmCommand("-t", "--escape", "yes", "-f", "DEVICE,TYPE,STATE,CONNECTION", "device", "status")
	if err != nil {
		http.Error(w, "无法读取网络设备状态", 503)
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
					for _, field := range []struct{ nm, key string }{{"802-11-wireless.ssid", "ssid"}, {"802-11-wireless.mode", "wifiMode"}} {
						if cfg, e := nmCommand("-g", field.nm, "connection", "show", uuid); e == nil {
							dev[field.key] = strings.TrimSpace(string(cfg))
						}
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
		networks = append(networks, map[string]string{"inUse": strings.TrimSpace(f[0]), "ssid": f[1], "bssid": f[2], "signal": f[3], "security": f[4]})
	}
	jsonReply(w, map[string]any{"networks": networks})
}

type knownWiFiNetwork struct {
	UUID              string `json:"uuid"`
	SSID              string `json:"ssid"`
	Active            bool   `json:"active"`
	Autoconnect       bool   `json:"autoconnect"`
	IPv4Method        string `json:"ipv4Method"`
	ConfiguredIPv4    string `json:"configuredIPv4"`
	ConfiguredGateway string `json:"configuredGateway"`
	ConfiguredDNS     string `json:"configuredDNS"`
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
	activeOut, _ := nmCommand("-t", "--escape", "yes", "-f", "UUID", "connection", "show", "--active")
	active := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(activeOut)), "\n") {
		if id := strings.TrimSpace(line); validNetworkUUID(id) {
			active[id] = true
		}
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
		network := knownWiFiNetwork{UUID: f[0], SSID: ssidValue, Active: active[f[0]], Autoconnect: strings.TrimSpace(string(auto)) == "yes"}
		settings, e := nmCommand("--escape", "no", "-g", "ipv4.method,ipv4.addresses,ipv4.gateway,ipv4.dns", "connection", "show", "uuid", f[0])
		if fields := strings.Split(networkScalarValue(settings), "\n"); e == nil && len(fields) == 4 {
			network.IPv4Method, network.ConfiguredIPv4, network.ConfiguredGateway, network.ConfiguredDNS = fields[0], fields[1], fields[2], fields[3]
		}
		networks = append(networks, network)
	}
	return networks, nil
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
		Action string `json:"action"`
		UUID   string `json:"uuid"`
	}
	if decodeJSON(w, r, &body) != nil {
		return
	}
	if (body.Action != "forget" && body.Action != "connect") || !validNetworkUUID(body.UUID) {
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
		if _, err := nmCommand("connection", "delete", body.UUID); err != nil {
			http.Error(w, "无法删除已保存的 Wi-Fi", 503)
			return
		}
		jsonReply(w, map[string]bool{"forgotten": true})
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
	applyBody, _ := json.Marshal(networkApplyRequest{Device: device, Type: "wifi", Profile: body.UUID, AutoConfirm: true})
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
	if req.Profile != "" && (req.Type != "wifi" || !validNetworkUUID(req.Profile) || req.SSID != "" || req.Password != "" || req.Hidden) {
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
	// Restrict the checkpoint to the selected device so rollback cannot disturb
	// unrelated NetworkManager devices. DELETE_NEW_CONNECTIONS cleans temporary
	// profiles created by regular networkApply requests.
	lifetime := networkCheckpointLifetime
	if req.AutoConfirm {
		lifetime = networkAutoConnectLifetime
	}
	expires := time.Now().Add(lifetime)
	path, pathErr := nmCommand("-g", "GENERAL.DBUS-PATH", "device", "show", req.Device)
	devicePath := strings.TrimSpace(string(path))
	if pathErr != nil || !regexp.MustCompile(`^/org/freedesktop/NetworkManager/Devices/[0-9]+$`).MatchString(devicePath) {
		http.Error(w, "无法确认网卡检查点", 503)
		return
	}
	checkpointArgs := []string{"--system", "call", "org.freedesktop.NetworkManager", "/org/freedesktop/NetworkManager", "org.freedesktop.NetworkManager", "CheckpointCreate", "aouu", "1", devicePath, fmt.Sprintf("%d", int(lifetime/time.Second)), "2"}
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
	if profileApply {
		pendingProfile = req.Profile
	}
	pending := networkPending{
		Token: token, Checkpoint: checkpoint, Profile: pendingProfile, Device: req.Device,
		Applying: true, activationInFlight: true, ExpiresAt: expires,
		PreserveProfile: profileApply, AutoConfirm: req.AutoConfirm, OriginalAutoconnect: originalAutoconnect,
		UsesWiFiIPDraft: usesWiFiIPDraft,
	}
	if err = saveNetworkPendingLocked(pending); err != nil {
		_, _ = nmBusctl("--system", "call", "org.freedesktop.NetworkManager", "/org/freedesktop/NetworkManager", "org.freedesktop.NetworkManager", "CheckpointRollback", "o", checkpoint)
		http.Error(w, "无法记录网络回滚期限", 503)
		return
	}
	armNetworkExpiryLocked(pending)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{"pending": true, "confirmationRequired": !req.AutoConfirm, "operationStatus": "applying", "token": token, "expiresAt": expires.UTC().Format(time.RFC3339), "expiresInSeconds": remainingNetworkSeconds(expires)})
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
		} else if profileApply {
			args = []string{"--wait", "20", "connection", "up", req.Profile, "ifname", req.Device}
		} else if profileEdit {
			active, err := workerCommand("-g", "GENERAL.CON-UUID", "device", "show", req.Device)
			if err == nil && strings.TrimSpace(string(active)) == req.Profile {
				args = []string{"connection", "clone", "uuid", req.Profile, name}
			}
		} else {
			active, e := workerCommand("-g", "GENERAL.CON-UUID", "device", "show", req.Device)
			activeUUID := strings.TrimSpace(string(active))
			if e == nil && regexp.MustCompile(`^[0-9a-fA-F-]{36}$`).MatchString(activeUUID) && req.Password == "" {
				ssid, _ := workerCommand("--escape", "no", "-g", "802-11-wireless.ssid", "connection", "show", activeUUID)
				mode, _ := workerCommand("-g", "802-11-wireless.mode", "connection", "show", activeUUID)
				if strings.TrimSpace(string(ssid)) == req.SSID && strings.TrimSpace(string(mode)) != "ap" {
					args = []string{"connection", "clone", activeUUID, name}
				}
			}
			if len(args) == 0 {
				args = wifiAddArgs(req, name)
			}
		}
		if len(args) != 0 {
			if _, e := workerCommand(args...); e != nil {
				goto applyFailed
			}
			if workerCtx.Err() != nil {
				goto applyFailed
			}
			if profileApply {
				if req.AutoConfirm {
					networkState.Lock()
					p, stillPending := networkState.pending[token]
					if !stillPending {
						result, completed := loadNetworkResultLocked(token)
						networkState.Unlock()
						if completed && result.Status == "connected" {
							return
						}
						goto applyFailed
					}
					err := completeAutoNetworkLocked(p)
					networkState.Unlock()
					if err != nil {
						goto applyFailed
					}
					return
				}
				if workerCtx.Err() == nil && time.Now().Before(expires) {
					networkState.Lock()
					p, stillPending := networkState.pending[token]
					if stillPending && time.Now().Before(expires) {
						p.Applying = false
						p.activationInFlight = false
						_ = saveNetworkPendingLocked(p)
						networkState.Unlock()
						return
					}
					networkState.Unlock()
				}
				goto applyFailed
			}
			modify := []string{"connection", "modify", name, "connection.autoconnect", "no"}
			if req.Type == "wifi" && req.Hidden {
				modify = append(modify, "802-11-wireless.hidden", "yes")
			}
			modify = append(modify, ipv4Settings(req)...)
			_, e := workerCommand(modify...)
			if e == nil && workerCtx.Err() == nil {
				_, e = workerCommand("--wait", "20", "connection", "up", name, "ifname", req.Device)
			}
			if e == nil && workerCtx.Err() == nil && time.Now().Before(expires) {
				networkState.Lock()
				p, stillPending := networkState.pending[token]
				if !stillPending {
					result, completed := loadNetworkResultLocked(token)
					networkState.Unlock()
					if completed && result.Status == "connected" {
						return
					}
					goto applyFailed
				}
				if stillPending && time.Now().Before(expires) {
					if req.AutoConfirm {
						autoErr := completeAutoNetworkLocked(p)
						networkState.Unlock()
						if autoErr != nil {
							goto applyFailed
						}
						return
					}
					p.Applying = false
					p.activationInFlight = false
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
		if !profileApply {
			_, _ = nmContextCommand(cleanupCtx, "connection", "delete", name)
		}
		if req.AutoConfirm && profileApply && originalAutoconnect != "" {
			_, _ = nmContextCommand(cleanupCtx, "connection", "modify", req.Profile, "connection.autoconnect", originalAutoconnect)
		}
		cleanupCancel()
		if rollbackErr == nil || !time.Now().Before(expires) {
			networkState.Lock()
			if req.AutoConfirm {
				status := "failed"
				if !time.Now().Before(expires) {
					status = "expired"
				}
				recordNetworkResultLocked(token, status)
			}
			clearNetworkPendingLocked(token)
			networkState.Unlock()
			if req.Type == "wifi" && rollbackErr == nil {
				// Tell the AP monitor that this attempt failed, rather than a live Wi-Fi link dropping.
				_ = os.WriteFile(networkWiFiFailedFile, []byte(fmt.Sprintf("%d", time.Now().Unix())), 0600)
			}
		}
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
			if p.AutoConfirm {
				operationStatus = "applying"
			} else {
				operationStatus = "awaiting_confirmation"
				confirmationRequired = true
			}
		}
		if hasResult {
			operationStatus = result.Status
		}
		resultStatus := ""
		if hasResult {
			resultStatus = result.Status
		}
		jsonReply(w, map[string]any{"pending": ok, "applying": ok && p.Applying, "confirmationRequired": confirmationRequired, "operationStatus": operationStatus, "result": resultStatus, "token": token, "expiresAt": p.ExpiresAt.UTC().Format(time.RFC3339), "expiresInSeconds": remainingNetworkSeconds(p.ExpiresAt)})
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
	if p.AutoConfirm {
		http.Error(w, "Wi-Fi 正在自动连接，无需手动确认", 409)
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
		if p.PreserveProfile {
			if _, err := nmCommand("connection", "modify", p.Profile, "connection.autoconnect", "yes"); err != nil {
				http.Error(w, "无法保存网络配置", 503)
				return
			}
		} else {
			if _, err := nmCommand("connection", "modify", p.Profile, "connection.autoconnect", "yes", "connection.autoconnect-priority", "100"); err != nil {
				http.Error(w, "无法保存网络配置", 503)
				return
			}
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
	if req.Confirmed && p.UsesWiFiIPDraft && validDeviceName(p.Device) {
		_ = os.Remove(wifiIPDraftPath(p.Device))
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
