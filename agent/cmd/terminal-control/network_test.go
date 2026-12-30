package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNetworkPermission(t *testing.T) {
	cases := []struct{ path, method, want string }{
		{"/api/v1/terminal/network", http.MethodGet, "terminal.read"},
		{"/api/v1/terminal/network/wifi", http.MethodGet, "terminal.read"},
		{"/api/v1/terminal/network/known-wifi", http.MethodGet, "terminal.read"},
		{"/api/v1/terminal/network/known-wifi", http.MethodPost, "terminal.manage"},
		{"/api/v1/terminal/network/hotspot", http.MethodPost, "terminal.manage"},
		{"/api/v1/terminal/network/apply", http.MethodPost, "terminal.manage"},
		{"/api/v1/terminal/network/confirm", http.MethodGet, "terminal.manage"},
		{"/api/v1/terminal/network/else", http.MethodPost, ""},
	}
	for _, tc := range cases {
		if got := networkPermission(tc.path, tc.method); got != tc.want {
			t.Errorf("networkPermission(%q,%q)=%q, want %q", tc.path, tc.method, got, tc.want)
		}
	}
}

func TestActiveNetworkStatusMatchesLocalInterfaceRules(t *testing.T) {
	addresses := `3: wlp1s0   inet 192.168.1.85/24 scope global dynamic wlp1s0
3: wlp1s0    inet 192.168.1.86/24 scope global secondary wlp1s0
4: wlan1     inet 192.168.50.1/24 scope global wlan1
5: tailscale0 inet 100.64.0.2/32 scope global tailscale0`
	routes := `default via 192.168.1.1 dev wlp1s0 proto dhcp
default via 10.0.0.1 dev tun0
default via 192.168.50.1 dev wlan1
default dev tailscale0`
	resolver := "nameserver 9.9.9.9\nnameserver 9.9.9.9\n"
	devices := []map[string]string{
		{"device": "wlp1s0", "wifiMode": "infrastructure", "state": "connected", "dns": "192.168.1.1,192.168.1.1"},
		{"device": "enp2s0", "state": "unavailable", "configuredIPv4": "192.168.8.50/24"},
		{"device": "wlan1", "wifiMode": "ap"},
	}
	got, dns := parseActiveNetworkStatus(addresses, routes, resolver, devices)
	want := []*activeNetworkInterface{
		{Device: "wlp1s0", WiFi: true, Addresses: []string{"192.168.1.85/24", "192.168.1.86/24"}, Masks: []string{"255.255.255.0"}, Gateways: []string{"192.168.1.1"}, DNS: []string{"192.168.1.1"}},
		{Device: "tun0", Gateways: []string{"10.0.0.1"}},
	}
	if !reflect.DeepEqual(got, want) || len(dns) != 0 {
		gotJSON, _ := json.Marshal(got)
		t.Fatalf("unexpected network status %s, system DNS %v", gotJSON, dns)
	}
	delete(devices[0], "dns")
	_, dns = parseActiveNetworkStatus(addresses, routes, resolver, devices)
	if !reflect.DeepEqual(dns, []string{"9.9.9.9"}) {
		t.Fatalf("system DNS fallback is %v", dns)
	}
	devices[0]["deviceState"] = "70 (connecting (getting IP configuration))"
	got, _ = parseActiveNetworkStatus(addresses, routes, resolver, devices)
	if len(got) == 0 || got[0].WiFi {
		t.Fatal("an old address must not mark an activating Wi-Fi profile as connected")
	}
}

func TestNetworkStatusKeepsOverviewWhenNetworkManagerFails(t *testing.T) {
	previous := nmContextCommand
	t.Cleanup(func() { nmContextCommand = previous })
	nmContextCommand = func(context.Context, ...string) ([]byte, error) { return nil, fmt.Errorf("NetworkManager unavailable") }
	s := &service{}
	response := httptest.NewRecorder()
	s.networkStatus(response, httptest.NewRequest(http.MethodGet, "/api/v1/terminal/network", nil))
	var status struct {
		Error  string                    `json:"configurationError"`
		Active []*activeNetworkInterface `json:"activeInterfaces"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil || response.Code != http.StatusOK || status.Error == "" || status.Active == nil {
		t.Fatalf("overview response = %d %s", response.Code, response.Body.String())
	}
	response = httptest.NewRecorder()
	s.networkStatus(response, httptest.NewRequest(http.MethodGet, "/api/v1/terminal/network?device=eth0", nil))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("specific device response = %d %s", response.Code, response.Body.String())
	}
}

func TestWiFiScanKeepsActiveMarkerAndStrongestSignal(t *testing.T) {
	rows := parseWiFiScan(" : Office\\:East :strong:99:WPA2\n*: Office\\:East :current:40:WPA2\n :Guest:other:80:--\n", nil)
	if len(rows) != 2 || rows[0]["ssid"] != " Office:East " || rows[0]["signal"] != "99" || rows[0]["inUse"] != "*" || rows[1]["inUse"] != "" || rows[1]["security"] != "" {
		t.Fatalf("unexpected scan rows: %v", rows)
	}
}

func TestWiFiScanPrefersFreshResultsOnHotspotInterface(t *testing.T) {
	previous, previousContext, previousBus := nmCommand, nmContextCommand, nmBusctl
	t.Cleanup(func() { nmCommand, nmContextCommand, nmBusctl = previous, previousContext, previousBus })
	const devicePath = "/org/freedesktop/NetworkManager/Devices/3"
	const rows = `*:Screen-Local:F0\:42\:1C\:1C\:32\:E8:99:WPA2
 :Screen-Local:F0\:42\:1C\:1C\:32\:E9:98:WPA2
 :Screen-Local:F0\:42\:1C\:1C\:32\:EA:52:WPA2
 :Office:B0\:11\:22\:33\:44\:55:82:WPA2
`
	for _, tc := range []struct {
		name, wantMessage  string
		refused, unchanged bool
	}{
		{name: "fresh scan"},
		{name: "scan refused", refused: true, wantMessage: "缓存"},
		{name: "scan did not complete", unchanged: true, wantMessage: "暂无法确认扫描已刷新"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var freshAttempts, cacheReads int
			nmCommand = func(args ...string) ([]byte, error) {
				command := strings.Join(args, " ")
				switch {
				case strings.HasPrefix(command, "-g GENERAL.STATE "):
					return []byte("100 (connected)\n"), nil
				case strings.HasPrefix(command, "-g GENERAL.CON-UUID "):
					return []byte("f02a2fed-344c-455f-9a13-dba079ea6111\n"), nil
				case strings.HasPrefix(command, "-g 802-11-wireless.mode "):
					return []byte("ap\n"), nil
				case strings.HasSuffix(command, "--rescan yes ifname wlan0"):
					freshAttempts++
					if tc.refused {
						return nil, fmt.Errorf("scan unsupported in hotspot mode")
					}
					return []byte(rows), nil
				case strings.HasSuffix(command, "--rescan no ifname wlan0"):
					cacheReads++
					return []byte(rows), nil
				}
				t.Fatalf("unexpected nmcli command: %v", args)
				return nil, nil
			}
			nmContextCommand = func(_ context.Context, args ...string) ([]byte, error) {
				switch command := strings.Join(args, " "); {
				case command == "-g GENERAL.DBUS-PATH device show wlan0":
					return []byte(devicePath), nil
				case strings.Contains(command, "GENERAL.TYPE,GENERAL.HWADDR,GENERAL.DBUS-PATH"):
					return []byte("GENERAL.TYPE:ethernet\nGENERAL.HWADDR:B0:11:22:33:44:55\n\n" +
						"GENERAL.TYPE:wifi\nGENERAL.HWADDR:F0:42:1C:1C:32:E8\nGENERAL.DBUS-PATH:" + devicePath + "\n"), nil
				}
				t.Fatalf("unexpected device inventory request: %v", args)
				return nil, nil
			}
			nmBusctl = func(args ...string) (string, error) {
				switch args[len(args)-1] {
				case "LastScan":
					if freshAttempts > 0 && !tc.unchanged {
						return "x 200", nil
					}
					return "x 100", nil
				case "PermHwAddress":
					return `s "f0:42:1c:1c:32:e9"`, nil
				}
				t.Fatalf("unexpected NetworkManager property: %v", args)
				return "", nil
			}
			response := httptest.NewRecorder()
			(&service{}).networkWiFi(response, httptest.NewRequest(http.MethodGet, "/api/v1/terminal/network/wifi?device=wlan0", nil))
			var scan struct {
				Networks []map[string]string `json:"networks"`
				Message  string              `json:"message"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &scan); err != nil || response.Code != http.StatusOK ||
				len(scan.Networks) != 2 || scan.Networks[0]["ssid"] != "Office" || scan.Networks[1]["ssid"] != "Screen-Local" ||
				scan.Networks[1]["bssid"] != "F0:42:1C:1C:32:EA" || scan.Networks[1]["inUse"] != "" {
				t.Fatalf("scan must keep other access points but filter local BSSIDs before deduplication: %s", response.Body.String())
			}
			if freshAttempts != 1 || (cacheReads == 1) != tc.refused || (tc.wantMessage == "" && scan.Message != "") ||
				(tc.wantMessage != "" && !strings.Contains(scan.Message, tc.wantMessage)) {
				t.Fatalf("scan attempts=%d cache reads=%d message=%q", freshAttempts, cacheReads, scan.Message)
			}
		})
	}
}

func TestReloadedAutoWiFiCompletesAfterActivation(t *testing.T) {
	oldNM, oldBus, oldPending, oldResult, oldState := nmCommand, nmBusctl, networkPendingFile, networkResultFile, networkState.pending
	t.Cleanup(func() {
		networkState.Lock()
		defer networkState.Unlock()
		nmCommand, nmBusctl, networkPendingFile, networkResultFile, networkState.pending = oldNM, oldBus, oldPending, oldResult, oldState
	})
	dir := t.TempDir()
	networkPendingFile, networkResultFile = filepath.Join(dir, "pending"), filepath.Join(dir, "result")
	p := networkPending{Token: strings.Repeat("e", 32), Checkpoint: "/org/freedesktop/NetworkManager/Checkpoint/99", Device: "wlan0", Profile: "Office", AutoConfirm: true, Applying: true, ExpiresAt: time.Now().Add(5 * time.Second)}
	if err := writeAtomic(networkPendingFile, p, 0600); err != nil {
		t.Fatal(err)
	}
	var ready bool
	var mu sync.Mutex
	destroyed := false
	nmCommand = func(args ...string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		switch strings.Join(args, " ") {
		case "-g GENERAL.CONNECTION device show wlan0":
			if ready {
				return []byte("Office"), nil
			}
			return nil, nil
		case "-g GENERAL.STATE device show wlan0":
			return []byte("100 (connected)"), nil
		case "-g IP4.ADDRESS device show wlan0":
			return []byte("192.0.2.8/24"), nil
		case "connection modify Office connection.autoconnect yes connection.autoconnect-priority 100":
			return nil, nil
		}
		return nil, fmt.Errorf("unexpected command: %v", args)
	}
	nmBusctl = func(args ...string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if strings.Contains(strings.Join(args, " "), "CheckpointDestroy") {
			destroyed = true
		}
		return "", nil
	}
	networkState.Lock()
	networkState.pending = map[string]networkPending{}
	loadNetworkPendingLocked()
	networkState.Unlock()
	mu.Lock()
	ready = true
	mu.Unlock()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		networkState.Lock()
		result, ok := loadNetworkResultLocked(p.Token)
		_, pending := networkState.pending[p.Token]
		networkState.Unlock()
		if ok && result.Status == "connected" && !pending {
			mu.Lock()
			didDestroy := destroyed
			mu.Unlock()
			if !didDestroy {
				t.Fatal("recovered connection did not commit its checkpoint")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("reloaded successful Wi-Fi operation was left pending")
}

func TestResumeWiFiCommitNeverRollsBackAfterCheckpointDisappears(t *testing.T) {
	oldNM, oldBus, oldPending, oldResult, oldState := nmCommand, nmBusctl, networkPendingFile, networkResultFile, networkState.pending
	t.Cleanup(func() {
		nmCommand, nmBusctl, networkPendingFile, networkResultFile, networkState.pending = oldNM, oldBus, oldPending, oldResult, oldState
	})
	const candidate = "screen-terminal-test"
	const previous = "12345678-1234-4234-8234-123456789abc"
	for _, test := range []struct {
		name        string
		active      bool
		listError   bool
		resultSaved bool
		wantOutcome string
	}{
		{name: "committed with old profile already removed", active: true, wantOutcome: "connected"},
		{name: "candidate no longer active", wantOutcome: "unknown"},
		{name: "checkpoint status unavailable", active: true, listError: true, wantOutcome: "unknown"},
		{name: "successful result already recorded", resultSaved: true, wantOutcome: "connected"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			networkPendingFile, networkResultFile = filepath.Join(dir, "pending"), filepath.Join(dir, "result")
			p := networkPending{
				Token: strings.Repeat("a", 32), Checkpoint: "/org/freedesktop/NetworkManager/Checkpoint/5",
				Device: "wlan0", Profile: candidate, Replaces: previous, WiFi: true, Committing: true,
				ExpiresAt: time.Now().Add(-time.Second), OriginalAutoconnect: "yes",
			}
			networkState.pending = map[string]networkPending{}
			if err := saveNetworkPendingLocked(p); err != nil {
				t.Fatal(err)
			}
			if test.resultSaved {
				recordNetworkResultLocked(p.Token, "connected")
			}
			nmBusctl = func(args ...string) (string, error) {
				if test.resultSaved {
					t.Errorf("finished commit unexpectedly queried NetworkManager: %v", args)
				}
				if args[len(args)-1] != "Checkpoints" {
					t.Errorf("commit recovery attempted a destructive checkpoint operation: %v", args)
					return "", fmt.Errorf("unexpected checkpoint operation")
				}
				if test.listError {
					return "", fmt.Errorf("NetworkManager unavailable")
				}
				return "ao 0", nil
			}
			nmCommand = func(args ...string) ([]byte, error) {
				switch strings.Join(args, " ") {
				case "-g GENERAL.CONNECTION device show wlan0":
					if test.active {
						return []byte(candidate), nil
					}
					return []byte("--"), nil
				case "-g GENERAL.STATE device show wlan0":
					return []byte("100 (connected)"), nil
				case "-g IP4.ADDRESS device show wlan0":
					return []byte("192.0.2.8/24"), nil
				case "connection delete uuid " + previous:
					return nil, fmt.Errorf("old UUID already deleted before restart")
				default:
					t.Errorf("commit recovery unexpectedly modified a profile: %v", args)
					return nil, fmt.Errorf("unexpected profile operation")
				}
			}
			// A pending-record expiry can race a restart, so it must use the
			// same reconciliation as the regular commit-resume callback.
			expireNetworkOperation(p.Token, p.ExpiresAt)
			result, ok := loadNetworkResultLocked(p.Token)
			if !ok || result.Status != test.wantOutcome || len(networkState.pending) != 0 {
				t.Fatalf("unexpected recovery result %+v, pending=%d", result, len(networkState.pending))
			}
		})
	}
}

func TestForgetActiveWiFiRequiresFreshConsentAndRecoversAfterDeletion(t *testing.T) {
	oldNM, oldRecovery, oldPending, oldResult := nmCommand, verifyNetworkRecovery, networkPendingFile, networkResultFile
	oldState := networkState.pending
	t.Cleanup(func() {
		networkState.Lock()
		defer networkState.Unlock()
		nmCommand, verifyNetworkRecovery, networkPendingFile, networkResultFile = oldNM, oldRecovery, oldPending, oldResult
		networkState.pending = oldState
	})
	dir := t.TempDir()
	networkPendingFile, networkResultFile = filepath.Join(dir, "pending"), filepath.Join(dir, "result")
	networkState.pending = map[string]networkPending{}
	const uuid = "12345678-1234-4234-8234-123456789abc"
	deleted := false
	nmCommand = func(args ...string) ([]byte, error) {
		switch strings.Join(args, " ") {
		case "-g connection.type connection show " + uuid:
			return []byte("wifi"), nil
		case "-g 802-11-wireless.mode connection show " + uuid:
			return []byte("infrastructure"), nil
		case "--escape no -g 802-11-wireless.ssid connection show " + uuid:
			return []byte("Office"), nil
		case "-t --escape yes -f UUID,DEVICE connection show --active":
			return []byte(uuid + ":wlan0"), nil
		case "connection delete uuid " + uuid:
			deleted = true
			return nil, nil
		case "-g UUID connection show":
			if deleted {
				return nil, nil
			}
			return []byte(uuid), nil
		default:
			return nil, fmt.Errorf("unexpected nmcli args %v", args)
		}
	}
	verified := make(chan bool, 1)
	verifyNetworkRecovery = func(p networkPending) (string, string) {
		verified <- deleted && p.Profile == uuid && p.Device == "wlan0" && p.RecoveryReady
		return "ethernet", ""
	}
	post := func(consent bool) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		body := fmt.Sprintf(`{"action":"forget","uuid":%q,"confirmActive":%t}`, uuid, consent)
		(&service{}).networkKnownWiFi(rec, httptest.NewRequest(http.MethodPost, "/api/v1/terminal/network/known-wifi", strings.NewReader(body)))
		return rec
	}
	if w := post(false); w.Code != 409 || deleted {
		t.Fatalf("unconfirmed active forget: %d %s", w.Code, w.Body.String())
	}
	if w := post(true); w.Code != 202 {
		t.Fatalf("confirmed active forget: %d %s", w.Code, w.Body.String())
	}
	select {
	case ok := <-verified:
		if !ok {
			t.Fatal("fallback began before the intended profile was deleted and verified")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("forget did not reach fallback verification")
	}
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		networkState.Lock()
		result, ok := loadNetworkResultLocked("")
		networkState.Unlock()
		if ok && result.Status == "forgotten" && result.Recovery == "ethernet" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("forget did not publish its verified recovery path")
}

func TestRollbackChecksTargetDeviceResult(t *testing.T) {
	oldBus := nmBusctl
	t.Cleanup(func() { nmBusctl = oldBus })
	p := networkPending{DevicePath: "/org/freedesktop/NetworkManager/Devices/4"}
	for _, tc := range []struct {
		output string
		ok     bool
	}{
		{`a{su} 1 "/org/freedesktop/NetworkManager/Devices/4" 0`, true},
		{`a{su} 1 "/org/freedesktop/NetworkManager/Devices/4" 3`, false},
		{`a{su} 1 "/org/freedesktop/NetworkManager/Devices/7" 0`, false},
		{`a{su} 0`, false},
	} {
		nmBusctl = func(...string) (string, error) { return tc.output, nil }
		if err := rollbackCheckpoint(p); (err == nil) != tc.ok {
			t.Errorf("rollback %q: %v, want success %t", tc.output, err, tc.ok)
		}
	}
}

func TestReplacingSavedWiFiPasswordClonesThenRetiresOldProfile(t *testing.T) {
	oldNM, oldWorker, oldBus, oldFile, oldState := nmCommand, nmContextCommand, nmBusctl, networkPendingFile, networkState.pending
	t.Cleanup(func() {
		nmCommand, nmContextCommand, nmBusctl, networkPendingFile, networkState.pending = oldNM, oldWorker, oldBus, oldFile, oldState
	})
	networkPendingFile = filepath.Join(t.TempDir(), "pending.json")
	networkState.pending = map[string]networkPending{}
	const previous = "12345678-1234-4234-8234-123456789abc"
	const candidate = "screen-terminal-test"
	var writes []string
	nmCommand = func(args ...string) ([]byte, error) {
		cmd := strings.Join(args, " ")
		switch cmd {
		case "-g GENERAL.CONNECTION device show wlan0":
			return []byte(candidate), nil
		case "-g GENERAL.STATE device show wlan0":
			return []byte("100 (connected)"), nil
		case "-g IP4.ADDRESS device show wlan0":
			return []byte("192.0.2.8/24"), nil
		}
		writes = append(writes, cmd)
		return nil, nil
	}
	nmContextCommand = func(_ context.Context, args ...string) ([]byte, error) {
		return nmCommand(args...)
	}
	nmBusctl = func(args ...string) (string, error) {
		writes = append(writes, args[5])
		return "", nil
	}
	p := networkPending{Token: strings.Repeat("9", 32), Device: "wlan0", Profile: candidate, Replaces: previous,
		Checkpoint: "/org/freedesktop/NetworkManager/Checkpoint/5", WiFi: true, AutoConfirm: true,
		OriginalAutoconnect: "yes", ExpiresAt: time.Now().Add(time.Minute)}
	if err := activateNetworkRequest(context.Background(), networkApplyRequest{Password: "new-test-password"}, p, 60); err != nil {
		t.Fatal(err)
	}
	if err := commitNetwork(p); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"connection clone uuid " + previous + " " + candidate,
		"connection modify " + candidate + " connection.autoconnect no ipv4.may-fail no wifi-sec.psk new-test-password wifi-sec.psk-flags 0",
		"--wait 60 connection up " + candidate + " ifname wlan0",
		"connection modify uuid " + previous + " connection.autoconnect no",
		"connection modify " + candidate + " connection.autoconnect yes",
		"CheckpointDestroy",
		"connection delete uuid " + previous,
	}
	if !reflect.DeepEqual(writes, want) {
		t.Fatalf("credential replacement did not preserve the old profile until commit: %v", writes)
	}
}

func TestKnownWiFiListExcludesAccessPointsAndSecrets(t *testing.T) {
	oldNM := nmCommand
	defer func() { nmCommand = oldNM }()
	station, ap, adhoc := "12345678-1234-4234-8234-123456789abc", "22345678-1234-4234-8234-123456789abc", "32345678-1234-4234-8234-123456789abc"
	open, wep := "42345678-1234-4234-8234-123456789abc", "52345678-1234-4234-8234-123456789abc"
	nmCommand = func(args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "connection show --active"):
			return []byte(station + ":wlan0"), nil
		case strings.Contains(joined, "GENERAL.CON-UUID"):
			return []byte(station), nil
		case strings.Contains(joined, "GENERAL.STATE"):
			return []byte("100 (connected)"), nil
		case strings.Contains(joined, "IP4.ADDRESS"):
			return []byte("192.0.2.8/24"), nil
		case strings.Contains(joined, "wifi-security.key-mgmt"), strings.Contains(joined, "802-11-wireless-security.key-mgmt"):
			switch args[len(args)-1] {
			case open:
				return []byte("--\n"), nil
			case wep:
				return []byte("none\n"), nil
			}
			return []byte("wpa-psk"), nil
		case strings.Contains(joined, "connection show") && args[0] == "-t":
			return []byte(strings.Join([]string{station, ap, adhoc, open, wep}, ":802-11-wireless\n") + ":802-11-wireless"), nil
		case args[0] == "-g" && args[1] == "802-11-wireless.mode":
			if args[len(args)-1] == ap {
				return []byte("ap"), nil
			}
			if args[len(args)-1] == adhoc {
				return []byte("adhoc"), nil
			}
			return []byte("infrastructure"), nil
		case strings.Contains(joined, "802-11-wireless.ssid"):
			return []byte("Office"), nil
		case args[0] == "-g" && args[1] == "connection.autoconnect":
			return []byte("yes"), nil
		default:
			return nil, fmt.Errorf("unexpected nmcli command: %v", args)
		}
	}
	w := httptest.NewRecorder()
	(&service{}).networkKnownWiFi(w, httptest.NewRequest(http.MethodGet, "/api/v1/terminal/network/known-wifi", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		Networks []knownWiFiNetwork `json:"networks"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Networks) != 3 || body.Networks[0].UUID != station || body.Networks[0].SSID != "Office" || !body.Networks[0].Active || !body.Networks[0].Autoconnect || !body.Networks[0].CanReplacePassword || body.Networks[0].Open {
		t.Fatalf("unexpected known Wi-Fi list: %#v", body.Networks)
	}
	if profile := body.Networks[1]; profile.UUID != open || !profile.Open || profile.CanReplacePassword {
		t.Fatalf("open Wi-Fi misclassified: %#v", profile)
	}
	if profile := body.Networks[2]; profile.UUID != wep || profile.Open || profile.CanReplacePassword {
		t.Fatalf("WEP Wi-Fi misclassified: %#v", profile)
	}
	if strings.Contains(w.Body.String(), "psk") || strings.Contains(w.Body.String(), "password") {
		t.Fatalf("response exposed a secret: %s", w.Body.String())
	}
}

func TestKnownWiFiForgetBlockedWhileNetworkPending(t *testing.T) {
	oldNM, oldFile, oldState := nmCommand, networkPendingFile, networkState.pending
	defer func() {
		nmCommand, networkPendingFile = oldNM, oldFile
		networkState.Lock()
		networkState.pending = oldState
		networkState.Unlock()
	}()
	networkPendingFile = filepath.Join(t.TempDir(), "pending.json")
	deleted := false
	nmCommand = func(args ...string) ([]byte, error) {
		if args[0] == "-g" && args[1] == "connection.type" {
			return []byte("802-11-wireless"), nil
		}
		if args[0] == "-g" && args[1] == "802-11-wireless.mode" {
			return []byte("infrastructure"), nil
		}
		if strings.Contains(strings.Join(args, " "), "802-11-wireless.ssid") {
			return []byte("Office"), nil
		}
		if args[0] == "connection" && args[1] == "delete" {
			deleted = true
		}
		return nil, nil
	}
	p := networkPending{Token: strings.Repeat("a", 32), Checkpoint: "/org/freedesktop/NetworkManager/Checkpoint/1", ExpiresAt: time.Now().Add(time.Minute)}
	networkState.Lock()
	networkState.pending = map[string]networkPending{p.Token: p}
	networkState.Unlock()
	w := httptest.NewRecorder()
	(&service{}).networkKnownWiFi(w, httptest.NewRequest(http.MethodPost, "/api/v1/terminal/network/known-wifi", strings.NewReader(`{"action":"forget","uuid":"12345678-1234-4234-8234-123456789abc"}`)))
	if w.Code != http.StatusConflict || deleted {
		t.Fatalf("forget status %d, deleted=%v body=%s", w.Code, deleted, w.Body.String())
	}
}

func TestKnownWiFiConnectActivatesSavedProfileUnderDeviceCheckpoint(t *testing.T) {
	oldNM, oldWorker, oldBus, oldFile, oldResult, oldFailed := nmCommand, nmContextCommand, nmBusctl, networkPendingFile, networkResultFile, networkWiFiFailedFile
	oldState := networkState.pending
	defer func() {
		networkState.Lock()
		nmCommand, nmContextCommand, nmBusctl, networkPendingFile, networkResultFile, networkWiFiFailedFile = oldNM, oldWorker, oldBus, oldFile, oldResult, oldFailed
		networkState.pending = oldState
		networkState.Unlock()
	}()
	networkState.Lock()
	networkState.pending = map[string]networkPending{}
	networkState.Unlock()
	temp := t.TempDir()
	networkPendingFile = filepath.Join(temp, "pending.json")
	networkResultFile = filepath.Join(temp, "result.json")
	networkWiFiFailedFile = filepath.Join(temp, "wifi-failed")
	uuid := "12345678-1234-4234-8234-123456789abc"
	var callsMu sync.Mutex
	var workerCalls [][]string
	var autoconnectArgs []string
	started, release := make(chan struct{}, 1), make(chan struct{})
	var releaseOnce sync.Once
	releaseWorker := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseWorker()
	checkpointScoped := false
	nmCommand = func(args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "connection.type"):
			return []byte("802-11-wireless"), nil
		case strings.Contains(joined, "802-11-wireless.mode"):
			return []byte("infrastructure"), nil
		case strings.Contains(joined, "802-11-wireless.ssid"):
			return []byte("Office"), nil
		case strings.Contains(joined, "device status"):
			return []byte("wlan0:wifi:connected:Office"), nil
		case strings.Contains(joined, "connection.interface-name"):
			return nil, nil
		case strings.Contains(joined, "GENERAL.DBUS-PATH"):
			return []byte("/org/freedesktop/NetworkManager/Devices/4"), nil
		case strings.Contains(joined, "GENERAL.TYPE"):
			return []byte("wifi"), nil
		case strings.Contains(joined, "GENERAL.CON-UUID"):
			return []byte(uuid), nil
		case strings.Contains(joined, "IP4.ADDRESS"):
			return []byte("192.0.2.8/24"), nil
		case strings.Contains(joined, "GENERAL.STATE"):
			return []byte("100 (connected)"), nil
		case args[0] == "-g" && args[1] == "connection.autoconnect":
			return []byte("no"), nil
		case len(args) >= 2 && args[0] == "connection" && args[1] == "modify":
			autoconnectArgs = append([]string(nil), args...)
			return nil, nil
		default:
			return nil, fmt.Errorf("unexpected nmcli command: %v", args)
		}
	}
	nmContextCommand = func(_ context.Context, args ...string) ([]byte, error) {
		callsMu.Lock()
		workerCalls = append(workerCalls, append([]string(nil), args...))
		callsMu.Unlock()
		if len(args) >= 4 && args[0] == "--wait" && args[2] == "connection" && args[3] == "up" {
			started <- struct{}{}
			<-release
		}
		return nil, nil
	}
	var busMu sync.Mutex
	destroyCount, rollbackCount := 0, 0
	nmBusctl = func(args ...string) (string, error) {
		joined := strings.Join(args, " ")
		busMu.Lock()
		defer busMu.Unlock()
		if strings.Contains(joined, "CheckpointCreate") {
			checkpointScoped = strings.Contains(joined, "aouu 1 /org/freedesktop/NetworkManager/Devices/4")
			return `o "/org/freedesktop/NetworkManager/Checkpoint/81"`, nil
		}
		if strings.Contains(joined, "CheckpointDestroy") {
			destroyCount++
		}
		if strings.Contains(joined, "CheckpointRollback") {
			rollbackCount++
		}
		return "", nil
	}
	body := `{"action":"connect","uuid":"` + uuid + `"}`
	w := httptest.NewRecorder()
	(&service{}).networkKnownWiFi(w, httptest.NewRequest(http.MethodPost, "/api/v1/terminal/network/known-wifi", strings.NewReader(body)))
	if w.Code != http.StatusAccepted {
		t.Fatalf("connect status %d: %s", w.Code, w.Body.String())
	}
	var accepted struct {
		Token                string `json:"token"`
		ConfirmationRequired bool   `json:"confirmationRequired"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &accepted); err != nil {
		t.Fatal(err)
	}
	if accepted.Token == "" || accepted.ConfirmationRequired {
		t.Fatalf("saved Wi-Fi connect still requires manual confirmation: %s", w.Body.String())
	}
	pendingBytes, err := os.ReadFile(networkPendingFile)
	if err != nil {
		t.Fatalf("automatic operation was not persisted: %v", err)
	}
	var persisted networkPending
	if err := json.Unmarshal(pendingBytes, &persisted); err != nil || !persisted.AutoConfirm || !persisted.PreserveProfile || persisted.OriginalAutoconnect != "no" {
		t.Fatalf("persisted auto-confirm policy is incomplete: %#v, err=%v", persisted, err)
	}
	if !checkpointScoped {
		t.Fatal("saved profile connect did not scope checkpoint to selected Wi-Fi device")
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("saved profile activation did not start")
	}
	stateBeforeRelease := httptest.NewRecorder()
	(&service{}).networkConfirm(stateBeforeRelease, httptest.NewRequest(http.MethodGet, "/api/v1/terminal/network/confirm?token="+accepted.Token, nil))
	var inFlight struct {
		Pending              bool   `json:"pending"`
		ConfirmationRequired bool   `json:"confirmationRequired"`
		Result               string `json:"result"`
	}
	if err := json.Unmarshal(stateBeforeRelease.Body.Bytes(), &inFlight); err != nil {
		t.Fatal(err)
	}
	if !inFlight.Pending || inFlight.ConfirmationRequired || inFlight.Result != "" {
		t.Fatalf("unexpected automatic connect polling state: %#v", inFlight)
	}
	for _, confirmed := range []bool{true} {
		postBody, _ := json.Marshal(map[string]any{"token": accepted.Token, "confirmed": confirmed})
		post := httptest.NewRecorder()
		(&service{}).networkConfirm(post, httptest.NewRequest(http.MethodPost, "/api/v1/terminal/network/confirm", strings.NewReader(string(postBody))))
		if post.Code != http.StatusConflict {
			t.Fatalf("manual auto-confirm action status %d: %s", post.Code, post.Body.String())
		}
	}
	busMu.Lock()
	prematureDestroy, prematureRollback := destroyCount, rollbackCount
	busMu.Unlock()
	if prematureDestroy != 0 || prematureRollback != 0 {
		t.Fatalf("polling/manual action changed checkpoint while worker was active: destroy=%d rollback=%d", prematureDestroy, prematureRollback)
	}
	releaseWorker()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		networkState.Lock()
		result, done := loadNetworkResultLocked(accepted.Token)
		pending := networkState.pending[accepted.Token]
		networkState.Unlock()
		if done && result.Status == "connected" && pending.Token == "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	callsMu.Lock()
	if len(workerCalls) != 2 || strings.Join(workerCalls[0], " ") != "--wait 8 device disconnect wlan0" ||
		strings.Join(workerCalls[1], " ") != "--wait 60 connection up "+uuid+" ifname wlan0" {
		callsMu.Unlock()
		t.Fatalf("saved profile was not activated directly: %#v", workerCalls)
	}
	callsMu.Unlock()
	networkState.Lock()
	result, done := loadNetworkResultLocked(accepted.Token)
	pending := networkState.pending[accepted.Token]
	networkState.Unlock()
	if !done || result.Status != "connected" || pending.Token != "" {
		t.Fatalf("automatic success was not persisted: result=%#v pending=%#v", result, pending)
	}
	finalState := httptest.NewRecorder()
	(&service{}).networkConfirm(finalState, httptest.NewRequest(http.MethodGet, "/api/v1/terminal/network/confirm?token="+accepted.Token, nil))
	var finalStatus struct {
		Pending              bool   `json:"pending"`
		ConfirmationRequired bool   `json:"confirmationRequired"`
		OperationStatus      string `json:"operationStatus"`
		Result               string `json:"result"`
	}
	if err := json.Unmarshal(finalState.Body.Bytes(), &finalStatus); err != nil {
		t.Fatal(err)
	}
	if finalStatus.Pending || finalStatus.ConfirmationRequired || finalStatus.Result != "connected" || finalStatus.OperationStatus != "connected" {
		t.Fatalf("completed connect result was not pollable: %#v", finalStatus)
	}
	busMu.Lock()
	destroys, rollbacks := destroyCount, rollbackCount
	busMu.Unlock()
	if destroys != 1 || rollbacks != 0 {
		t.Fatalf("checkpoint completion counts destroy=%d rollback=%d", destroys, rollbacks)
	}
	if !reflect.DeepEqual(autoconnectArgs, []string{"connection", "modify", uuid, "connection.autoconnect", "yes"}) {
		t.Fatalf("known Wi-Fi auto-save changed other profile fields: %#v", autoconnectArgs)
	}
}

func TestWiFiSSIDDHCPAutoConfirmCommitsWithoutManualConfirmation(t *testing.T) {
	hiddenConfigured := false
	oldNM, oldWorker, oldBus, oldPending, oldResult, oldFailed := nmCommand, nmContextCommand, nmBusctl, networkPendingFile, networkResultFile, networkWiFiFailedFile
	oldState := networkState.pending
	defer func() {
		networkState.Lock()
		nmCommand, nmContextCommand, nmBusctl, networkPendingFile, networkResultFile, networkWiFiFailedFile = oldNM, oldWorker, oldBus, oldPending, oldResult, oldFailed
		networkState.pending = oldState
		networkState.Unlock()
	}()
	networkState.Lock()
	networkState.pending = map[string]networkPending{}
	networkState.Unlock()
	temp := t.TempDir()
	networkPendingFile, networkResultFile, networkWiFiFailedFile = filepath.Join(temp, "pending.json"), filepath.Join(temp, "result.json"), filepath.Join(temp, "wifi-failed")
	var mu sync.Mutex
	profile, active := "", ""
	var autoconnectArgs []string
	nmCommand = func(args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "GENERAL.TYPE"):
			return []byte("wifi"), nil
		case strings.Contains(joined, "GENERAL.DBUS-PATH"):
			return []byte("/org/freedesktop/NetworkManager/Devices/5"), nil
		case strings.Contains(joined, "GENERAL.CONNECTION"):
			mu.Lock()
			defer mu.Unlock()
			return []byte(active), nil
		case strings.Contains(joined, "IP4.ADDRESS"):
			return []byte("192.0.2.8/24"), nil
		case strings.Contains(joined, "GENERAL.STATE"):
			return []byte("100 (connected)"), nil
		case len(args) >= 2 && args[0] == "connection" && args[1] == "modify":
			mu.Lock()
			autoconnectArgs = append([]string(nil), args...)
			mu.Unlock()
			return nil, nil
		default:
			return nil, fmt.Errorf("unexpected nmcli command: %v", args)
		}
	}
	up := make(chan struct{}, 1)
	nmContextCommand = func(_ context.Context, args ...string) ([]byte, error) {
		if strings.Contains(strings.Join(args, " "), "802-11-wireless.hidden yes") {
			mu.Lock()
			hiddenConfigured = true
			mu.Unlock()
		}
		if len(args) >= 2 && args[0] == "connection" && args[1] == "add" {
			for i := range args {
				if args[i] == "con-name" {
					profile = args[i+1]
				}
			}
		}
		if len(args) >= 4 && args[0] == "--wait" && args[2] == "connection" && args[3] == "up" {
			mu.Lock()
			active = profile
			mu.Unlock()
			up <- struct{}{}
		}
		return nil, nil
	}
	destroy := make(chan struct{}, 1)
	nmBusctl = func(args ...string) (string, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "CheckpointCreate") {
			return `o "/org/freedesktop/NetworkManager/Checkpoint/94"`, nil
		}
		if strings.Contains(joined, "CheckpointDestroy") {
			destroy <- struct{}{}
		}
		return "", nil
	}
	body := `{"device":"wlan0","type":"wifi","mode":"dhcp","ssid":"Office","autoConfirm":true,"hidden":true}`
	w := httptest.NewRecorder()
	(&service{}).networkApply(w, httptest.NewRequest(http.MethodPost, "/api/v1/terminal/network/apply", strings.NewReader(body)))
	if w.Code != http.StatusAccepted {
		t.Fatalf("Wi-Fi connect status %d: %s", w.Code, w.Body.String())
	}
	var accepted struct {
		Token                string `json:"token"`
		ConfirmationRequired bool   `json:"confirmationRequired"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &accepted); err != nil {
		t.Fatal(err)
	}
	if accepted.Token == "" || accepted.ConfirmationRequired {
		t.Fatalf("Wi-Fi connect asked for manual confirmation: %s", w.Body.String())
	}
	select {
	case <-up:
	case <-time.After(2 * time.Second):
		t.Fatal("Wi-Fi activation did not run")
	}
	select {
	case <-destroy:
	case <-time.After(2 * time.Second):
		t.Fatal("successful Wi-Fi connect did not commit checkpoint")
	}
	networkState.Lock()
	result, done := loadNetworkResultLocked(accepted.Token)
	networkState.Unlock()
	if !done || result.Status != "connected" {
		t.Fatalf("auto-connect result=%#v present=%v", result, done)
	}
	mu.Lock()
	args := append([]string(nil), autoconnectArgs...)
	hidden := hiddenConfigured
	mu.Unlock()
	if !hidden {
		t.Fatal("manual hidden network was not configured for directed scanning")
	}
	if !reflect.DeepEqual(args, []string{"connection", "modify", profile, "connection.autoconnect", "yes", "connection.autoconnect-priority", "100"}) {
		t.Fatalf("new Wi-Fi profile was not saved for reconnect: %#v", args)
	}
}

func TestKnownWiFiAutoConfirmFailureRestoresSavedProfileAndMarksAPFallback(t *testing.T) {
	oldNM, oldWorker, oldBus, oldPending, oldResult, oldFailed := nmCommand, nmContextCommand, nmBusctl, networkPendingFile, networkResultFile, networkWiFiFailedFile
	oldState := networkState.pending
	defer func() {
		networkState.Lock()
		nmCommand, nmContextCommand, nmBusctl, networkPendingFile, networkResultFile, networkWiFiFailedFile = oldNM, oldWorker, oldBus, oldPending, oldResult, oldFailed
		networkState.pending = oldState
		networkState.Unlock()
	}()
	networkState.Lock()
	networkState.pending = map[string]networkPending{}
	networkState.Unlock()
	temp := t.TempDir()
	previousRecovery := verifyNetworkRecovery
	verifyNetworkRecovery = func(networkPending) (string, string) { return "hotspot", "" }
	t.Cleanup(func() { verifyNetworkRecovery = previousRecovery })
	networkPendingFile, networkResultFile, networkWiFiFailedFile = filepath.Join(temp, "pending.json"), filepath.Join(temp, "result.json"), filepath.Join(temp, "wifi-failed")
	uuid := "12345678-1234-4234-8234-123456789abc"
	var restoredAutoconnect bool
	nmCommand = func(args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "connection.type"):
			return []byte("802-11-wireless"), nil
		case strings.Contains(joined, "802-11-wireless.mode"):
			return []byte("infrastructure"), nil
		case strings.Contains(joined, "802-11-wireless.ssid"):
			return []byte("Office"), nil
		case strings.Contains(joined, "device status"):
			return []byte("wlan0:wifi:disconnected:"), nil
		case strings.Contains(joined, "connection.interface-name"):
			return nil, nil
		case args[0] == "-g" && args[1] == "connection.autoconnect":
			return []byte("no"), nil
		case strings.Contains(joined, "GENERAL.TYPE"):
			return []byte("wifi"), nil
		case strings.Contains(joined, "GENERAL.DBUS-PATH"):
			return []byte("/org/freedesktop/NetworkManager/Devices/4"), nil
		case args[0] == "connection" && args[1] == "modify":
			restoredAutoconnect = strings.Join(args, " ") == "connection modify uuid "+uuid+" connection.autoconnect no"
			return nil, nil
		default:
			return nil, fmt.Errorf("unexpected nmcli command: %v", args)
		}
	}
	var callsMu sync.Mutex
	var workerCalls [][]string
	upFailed, rollback := make(chan struct{}, 1), make(chan struct{}, 1)
	nmContextCommand = func(_ context.Context, args ...string) ([]byte, error) {
		callsMu.Lock()
		workerCalls = append(workerCalls, append([]string(nil), args...))
		callsMu.Unlock()
		if len(args) >= 4 && args[0] == "--wait" && args[2] == "connection" && args[3] == "up" {
			upFailed <- struct{}{}
			return nil, fmt.Errorf("fixture activation failure")
		}
		return nil, nil
	}
	nmBusctl = func(args ...string) (string, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "CheckpointCreate") {
			return `o "/org/freedesktop/NetworkManager/Checkpoint/95"`, nil
		}
		if strings.Contains(joined, "CheckpointRollback") {
			rollback <- struct{}{}
		}
		return "", nil
	}
	body := `{"action":"connect","uuid":"` + uuid + `"}`
	w := httptest.NewRecorder()
	(&service{}).networkKnownWiFi(w, httptest.NewRequest(http.MethodPost, "/api/v1/terminal/network/known-wifi", strings.NewReader(body)))
	if w.Code != http.StatusAccepted {
		t.Fatalf("connect status %d: %s", w.Code, w.Body.String())
	}
	var accepted struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &accepted); err != nil || accepted.Token == "" {
		t.Fatalf("missing operation token: %v %s", err, w.Body.String())
	}
	for label, ch := range map[string]<-chan struct{}{"activation failure": upFailed, "checkpoint rollback": rollback} {
		select {
		case <-ch:
		case <-time.After(3 * time.Second):
			t.Fatalf("missing %s", label)
		}
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		networkState.Lock()
		result, done := loadNetworkResultLocked(accepted.Token)
		networkState.Unlock()
		if done && result.Status == "failed" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	get := httptest.NewRecorder()
	(&service{}).networkConfirm(get, httptest.NewRequest(http.MethodGet, "/api/v1/terminal/network/confirm?token="+accepted.Token, nil))
	var status struct {
		Pending bool   `json:"pending"`
		Result  string `json:"result"`
	}
	if err := json.Unmarshal(get.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if get.Code != http.StatusOK || status.Pending || status.Result != "failed" {
		t.Fatalf("unexpected failure status %d %#v %s", get.Code, status, get.Body.String())
	}
	if !strings.Contains(get.Body.String(), `"recovery":"hotspot"`) {
		t.Fatalf("verified hotspot recovery missing: %s", get.Body.String())
	}
	callsMu.Lock()
	defer callsMu.Unlock()
	for _, call := range workerCalls {
		if len(call) > 1 && call[0] == "connection" && call[1] == "delete" {
			t.Fatalf("failed known connect deleted saved profile: %v", call)
		}
		joined := strings.Join(call, " ")
		if joined == "connection modify "+uuid+" connection.autoconnect no" {
			restoredAutoconnect = true
		}
		if joined == "connection modify "+uuid+" connection.autoconnect yes" {
			t.Fatal("failed known connect enabled autoconnect on the saved profile")
		}
	}
	if !restoredAutoconnect {
		t.Fatalf("failed connect did not restore original autoconnect setting: %#v", workerCalls)
	}
}

func TestNetworkApplyRejectsAutoConfirmForEthernetAndStaticWiFi(t *testing.T) {
	oldNM := nmCommand
	defer func() { nmCommand = oldNM }()
	nmCommand = func(args ...string) ([]byte, error) {
		return nil, fmt.Errorf("must reject before NetworkManager: %v", args)
	}
	cases := []string{
		`{"device":"eth0","type":"ethernet","mode":"dhcp","autoConfirm":true}`,
		`{"device":"wlan0","type":"wifi","mode":"static","address":"192.168.1.20","prefix":24,"gateway":"192.168.1.1","ssid":"Office","autoConfirm":true}`,
	}
	for _, body := range cases {
		w := httptest.NewRecorder()
		(&service{}).networkApply(w, httptest.NewRequest(http.MethodPost, "/api/v1/terminal/network/apply", strings.NewReader(body)))
		if w.Code != http.StatusBadRequest {
			t.Errorf("auto-confirm request status %d for %s", w.Code, body)
		}
	}
}

func TestEthernetApplyStillRequiresManualConfirmation(t *testing.T) {
	oldNM, oldWorker, oldBus, oldPending := nmCommand, nmContextCommand, nmBusctl, networkPendingFile
	oldState := networkState.pending
	defer func() {
		networkState.Lock()
		nmCommand, nmContextCommand, nmBusctl, networkPendingFile = oldNM, oldWorker, oldBus, oldPending
		networkState.pending = oldState
		networkState.Unlock()
	}()
	networkState.Lock()
	networkState.pending = map[string]networkPending{}
	networkState.Unlock()
	networkPendingFile = filepath.Join(t.TempDir(), "pending.json")
	nmCommand = func(args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "GENERAL.TYPE") {
			return []byte("ethernet"), nil
		}
		if strings.Contains(joined, "GENERAL.DBUS-PATH") {
			return []byte("/org/freedesktop/NetworkManager/Devices/8"), nil
		}
		return nil, nil
	}
	rollback := make(chan struct{}, 1)
	nmContextCommand = func(_ context.Context, args ...string) ([]byte, error) {
		if len(args) >= 2 && args[0] == "-g" && args[1] == "GENERAL.CON-UUID" {
			return nil, fmt.Errorf("no active profile")
		}
		if len(args) >= 2 && args[0] == "connection" && args[1] == "add" {
			return nil, fmt.Errorf("fixture stops worker after accepted response")
		}
		return nil, nil
	}
	nmBusctl = func(args ...string) (string, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "CheckpointCreate") {
			if args[len(args)-2] != "90" {
				t.Errorf("Ethernet rollback checkpoint was not created for 90 seconds: %v", args)
			}
			return `o "/org/freedesktop/NetworkManager/Checkpoint/96"`, nil
		}
		if strings.Contains(joined, "CheckpointRollback") {
			rollback <- struct{}{}
		}
		return "", nil
	}
	body := `{"device":"eth0","type":"ethernet","mode":"dhcp"}`
	w := httptest.NewRecorder()
	(&service{}).networkApply(w, httptest.NewRequest(http.MethodPost, "/api/v1/terminal/network/apply", strings.NewReader(body)))
	if w.Code != http.StatusAccepted {
		t.Fatalf("Ethernet apply status %d: %s", w.Code, w.Body.String())
	}
	var result struct {
		ConfirmationRequired bool `json:"confirmationRequired"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !result.ConfirmationRequired {
		t.Fatalf("Ethernet config change skipped manual confirmation: %s", w.Body.String())
	}
	select {
	case <-rollback:
	case <-time.After(3 * time.Second):
		t.Fatal("fixture worker did not roll back")
	}
}

func TestNetworkInputValidation(t *testing.T) {
	valid := networkApplyRequest{Device: "enp1s0", Type: "ethernet", Mode: "static", Address: "192.168.1.20", Prefix: 24, Gateway: "192.168.1.1", DNS: []string{"1.1.1.1"}}
	if !validDeviceName(valid.Device) || !validStaticConfig(valid) {
		t.Fatal("valid static configuration rejected")
	}
	bad := valid
	bad.Address = "192.168.1.20;reboot"
	if validStaticConfig(bad) {
		t.Fatal("command-like address accepted")
	}
	bad = valid
	bad.Prefix = 33
	if validStaticConfig(bad) {
		t.Fatal("invalid prefix accepted")
	}
	if validDeviceName("eth0;reboot") || validDeviceName("") {
		t.Fatal("invalid interface name accepted")
	}
}

func TestNetworkApplyRejectsNonInfrastructureProfile(t *testing.T) {
	oldNM := nmCommand
	defer func() { nmCommand = oldNM }()
	nmCommand = func(args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "connection.type") {
			return []byte("802-11-wireless"), nil
		}
		if strings.Contains(joined, "802-11-wireless.mode") {
			return []byte("ap"), nil
		}
		return nil, nil
	}
	for _, body := range []string{
		`{"device":"wlan0","type":"wifi","profile":"12345678-1234-4234-8234-123456789abc"}`,
		`{"device":"wlan0","type":"wifi","profile":"12345678-1234-4234-8234-123456789abc","mode":"dhcp"}`,
	} {
		w := httptest.NewRecorder()
		(&service{}).networkApply(w, httptest.NewRequest(http.MethodPost, "/api/v1/terminal/network/apply", strings.NewReader(body)))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("AP profile status %d: %s", w.Code, w.Body.String())
		}
	}
}

func TestSaveWiFiProfilesWithoutSwitchingHotspot(t *testing.T) {
	const saved = "11111111-1111-4111-8111-111111111111"
	const hotspot = "22222222-2222-4222-8222-222222222222"
	oldNM, oldBus, oldPending := nmCommand, nmBusctl, networkPendingFile
	networkPendingFile = filepath.Join(t.TempDir(), "pending.json")
	t.Cleanup(func() { nmCommand, nmBusctl, networkPendingFile = oldNM, oldBus, oldPending })
	var writes [][]string
	nmBusctl = func(args ...string) (string, error) {
		t.Errorf("offline save used a checkpoint: %v", args)
		return "", fmt.Errorf("unexpected checkpoint")
	}
	nmCommand = func(args ...string) ([]byte, error) {
		switch strings.Join(args, " ") {
		case "-g GENERAL.TYPE device show wlan0":
			return []byte("wifi\n"), nil
		case "-g connection.type connection show " + saved:
			return []byte("802-11-wireless\n"), nil
		case "-g 802-11-wireless.mode connection show " + saved:
			return []byte("infrastructure\n"), nil
		case "-g 802-11-wireless.mode connection show " + hotspot:
			return []byte("ap\n"), nil
		case "-t --escape yes -f UUID,DEVICE connection show --active":
			return []byte(hotspot + ":wlan0\n"), nil
		case "-t --escape yes -f UUID,TYPE connection show":
			return []byte(hotspot + ":802-11-wireless\n"), nil
		case "-t --escape yes -f UUID connection show --active":
			return []byte(hotspot + "\n"), nil
		}
		if len(args) > 1 && args[0] == "connection" && (args[1] == "modify" || args[1] == "add") {
			writes = append(writes, append([]string{}, args...))
			return nil, nil
		}
		return nil, fmt.Errorf("unexpected network command: %v", args)
	}
	for _, tc := range []struct {
		body string
		args []string
	}{
		{
			`{"device":"wlan0","type":"wifi","profile":"` + saved + `","mode":"dhcp"}`,
			[]string{"connection", "modify", "uuid", saved, "ipv4.method", "auto", "ipv4.addresses", "", "ipv4.gateway", "", "ipv4.dns", ""},
		},
		{
			`{"device":"wlan0","type":"wifi","saveOnly":true,"ssid":"Office","password":"test-password","hidden":true,"mode":"static","address":"192.0.2.25","prefix":24}`,
			[]string{"connection", "add", "type", "wifi", "ifname", "wlan0", "con-name", "Office", "ssid", "Office", "connection.autoconnect", "no",
				"wifi-sec.key-mgmt", "wpa-psk", "wifi-sec.psk", "test-password", "802-11-wireless.hidden", "yes",
				"ipv4.method", "manual", "ipv4.addresses", "192.0.2.25/24", "ipv4.gateway", "", "ipv4.dns", ""},
		},
	} {
		writes = nil
		w := httptest.NewRecorder()
		(&service{}).networkApply(w, httptest.NewRequest(http.MethodPost, "/api/v1/terminal/network/apply", strings.NewReader(tc.body)))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"saved":true`) || !reflect.DeepEqual(writes, [][]string{tc.args}) {
			t.Fatalf("offline save: status %d, body %s, writes %v", w.Code, w.Body.String(), writes)
		}
	}
}

func TestNetworkOutputParsing(t *testing.T) {
	if got, want := splitNMCLI(`yes:Office\:Guest:aa\:bb\:cc\:dd\:ee\:ff:72:WPA2`), []string{"yes", "Office:Guest", "aa:bb:cc:dd:ee:ff", "72", "WPA2"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("splitNMCLI=%#v, want %#v", got, want)
	}
	if got := parseObjectPath(`o "/org/freedesktop/NetworkManager/Checkpoint/7"`); got != "/org/freedesktop/NetworkManager/Checkpoint/7" {
		t.Fatalf("unexpected checkpoint path %q", got)
	}
	if got := parseObjectPath("invalid"); got != "" {
		t.Fatalf("accepted invalid checkpoint output %q", got)
	}
}

func TestNetworkHandlerAuthAndStatusFixture(t *testing.T) {
	oldNM, oldContextCommand := nmCommand, nmContextCommand
	t.Cleanup(func() { nmCommand, nmContextCommand = oldNM, oldContextCommand })
	nmContextCommand = func(_ context.Context, args ...string) ([]byte, error) { return nmCommand(args...) }
	nmCommand = func(args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "device status"):
			return []byte(`eth0:ethernet:connected:Office\: wired`), nil
		case strings.Contains(joined, "GENERAL.CON-UUID"):
			return []byte("12345678-1234-4234-8234-123456789abc"), nil
		case strings.Contains(joined, "connection show"):
			field := args[1]
			values := map[string]string{"ipv4.method": "manual", "ipv4.addresses": "192.168.10.8/24", "ipv4.gateway": "192.168.10.1", "ipv4.dns": "1.1.1.1\n8.8.8.8"}
			return []byte(values[field]), nil
		case strings.Contains(joined, "device show"):
			field := args[1]
			values := map[string]string{"GENERAL.TYPE": "ethernet", "GENERAL.STATE": "100 (connected)", "GENERAL.CONNECTION": "Office: wired", "IP4.ADDRESS": "192.168.10.8/24", "IP4.GATEWAY": "192.168.10.1", "IP4.DNS": "1.1.1.1\n8.8.8.8"}
			return []byte(values[field]), nil
		default:
			return nil, fmt.Errorf("unexpected nmcli command: %v", args)
		}
	}
	mux := http.NewServeMux()
	installNetworkHandlers(mux, true)
	unauthorized := httptest.NewRecorder()
	mux.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodGet, "/api/v1/terminal/network", nil))
	if unauthorized.Code != http.StatusForbidden {
		t.Fatalf("unauthorized route status %d", unauthorized.Code)
	}
	r := httptest.NewRequest(http.MethodGet, "/api/v1/terminal/network", nil)
	r.Header.Set("X-Terminal-Expires", time.Now().Add(time.Minute).Format(time.RFC3339))
	r.Header.Set("X-Terminal-User", "screen")
	r.Header.Set("X-Terminal-Gateway", "gateway")
	r.Header.Set("X-Terminal-Request-ID", "request")
	r.Header.Set("X-Terminal-Action", "terminal.read")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status route returned %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		Devices []map[string]string `json:"devices"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Devices) != 1 || body.Devices[0]["connection"] != "Office: wired" || body.Devices[0]["ipv4Method"] != "manual" || body.Devices[0]["configuredIPv4"] != "192.168.10.8/24" || body.Devices[0]["configuredDNS"] != "1.1.1.1,8.8.8.8" {
		t.Fatalf("unexpected device config: %#v", body.Devices)
	}
}

func TestNetworkApplyReturnsBeforeActivationAndRequiresActiveConfirmation(t *testing.T) {
	t.Run("manual DHCP", func(t *testing.T) { testNetworkConfirmation(t, false, true) })
	t.Run("confirm pre-saved static IP", func(t *testing.T) { testNetworkConfirmation(t, true, true) })
	t.Run("roll back pre-saved static IP", func(t *testing.T) { testNetworkConfirmation(t, true, false) })
}

func testNetworkConfirmation(t *testing.T, useDraft, confirm bool) {
	stubWiFiRecovery(t)
	t.Helper()
	oldNM, oldWorker, oldBus, oldFile := nmCommand, nmContextCommand, nmBusctl, networkPendingFile
	oldDraftDir := networkWiFiIPDraftDir
	oldState := networkState.pending
	defer func() {
		networkState.Lock()
		nmCommand = oldNM
		nmContextCommand = oldWorker
		nmBusctl = oldBus
		networkPendingFile = oldFile
		networkWiFiIPDraftDir = oldDraftDir
		networkState.pending = oldState
		networkState.Unlock()
	}()
	networkState.Lock()
	networkState.pending = map[string]networkPending{}
	networkState.Unlock()
	networkWiFiIPDraftDir = t.TempDir()
	networkPendingFile = filepath.Join(networkWiFiIPDraftDir, "pending.json")
	var mu sync.Mutex
	active := ""
	profile := ""
	modified := ""
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	savingDraft := false
	nmCommand = func(args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "GENERAL.TYPE") {
			return []byte("wifi"), nil
		}
		if savingDraft {
			t.Errorf("saving only an IP draft touched NetworkManager: %v", args)
		}
		if strings.Contains(joined, "GENERAL.DBUS-PATH") {
			return []byte("/org/freedesktop/NetworkManager/Devices/4"), nil
		}
		if strings.Contains(joined, "GENERAL.CON-UUID") {
			return nil, fmt.Errorf("no active connection")
		}
		if args[0] == "connection" && args[1] == "add" {
			for i := range args {
				if args[i] == "con-name" {
					profile = args[i+1]
				}
			}
			started <- struct{}{}
			<-release
			return nil, nil
		}
		if args[0] == "--wait" && args[2] == "connection" && args[3] == "up" {
			mu.Lock()
			active = profile
			mu.Unlock()
			return nil, nil
		}
		if strings.Contains(joined, " ipv4.method ") {
			mu.Lock()
			modified = joined
			mu.Unlock()
		}
		if strings.Contains(joined, "IP4.ADDRESS") {
			return []byte("192.0.2.25/24"), nil
		}
		if strings.Contains(joined, "GENERAL.STATE") {
			return []byte("100 (connected)"), nil
		}
		if strings.Contains(joined, "GENERAL.CONNECTION") {
			mu.Lock()
			defer mu.Unlock()
			return []byte(active), nil
		}
		return nil, nil
	}
	nmContextCommand = func(_ context.Context, args ...string) ([]byte, error) { return nmCommand(args...) }
	nmBusctl = func(args ...string) (string, error) {
		if savingDraft {
			t.Errorf("saving only an IP draft used a checkpoint: %v", args)
		}
		if strings.Contains(strings.Join(args, " "), "CheckpointCreate") {
			return `o "/org/freedesktop/NetworkManager/Checkpoint/44"`, nil
		}
		return "", nil
	}
	s := &service{}
	body := `{"device":"wlan0","type":"wifi","mode":"dhcp","ssid":"Office"}`
	if useDraft {
		savingDraft = true
		saveBody := `{"device":"wlan0","type":"wifi","mode":"static","address":"192.0.2.25","prefix":24,"gateway":"192.0.2.1","dns":["1.1.1.1"],"saveOnly":true}`
		saved := httptest.NewRecorder()
		s.networkApply(saved, httptest.NewRequest(http.MethodPost, "/api/v1/terminal/network/apply", strings.NewReader(saveBody)))
		savingDraft = false
		if saved.Code != http.StatusOK || !strings.Contains(saved.Body.String(), `"saved":true`) {
			t.Fatalf("save without an SSID: %d %s", saved.Code, saved.Body.String())
		}
		list := httptest.NewRecorder()
		s.networkKnownWiFi(list, httptest.NewRequest(http.MethodGet, "/api/v1/terminal/network/known-wifi?device=wlan0", nil))
		if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"address":"192.0.2.25"`) ||
			!strings.Contains(list.Body.String(), `"networks":[]`) {
			t.Fatalf("read back saved address with no known Wi-Fi: %d %s", list.Code, list.Body.String())
		}
		body = `{"device":"wlan0","type":"wifi","mode":"dhcp","ssid":"Office","autoConfirm":true}`
	}
	w := httptest.NewRecorder()
	s.networkApply(w, httptest.NewRequest(http.MethodPost, "/api/v1/terminal/network/apply", strings.NewReader(body)))
	if w.Code != http.StatusAccepted {
		t.Fatalf("apply status %d: %s", w.Code, w.Body.String())
	}
	var accepted struct {
		Token                string `json:"token"`
		ExpiresInSeconds     int    `json:"expiresInSeconds"`
		ConfirmationRequired bool   `json:"confirmationRequired"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &accepted); err != nil || accepted.Token == "" {
		t.Fatalf("missing token: %v %s", err, w.Body.String())
	}
	if accepted.ExpiresInSeconds <= 90 || accepted.ExpiresInSeconds > 160 {
		t.Fatalf("unexpected relative confirmation window %d seconds", accepted.ExpiresInSeconds)
	}
	if !accepted.ConfirmationRequired {
		t.Fatal("Wi-Fi operation incorrectly skipped manual confirmation")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("activation did not start asynchronously")
	}
	post := func(confirmed bool) *httptest.ResponseRecorder {
		b, _ := json.Marshal(map[string]any{"token": accepted.Token, "confirmed": confirmed})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/terminal/network/confirm", strings.NewReader(string(b)))
		rec := httptest.NewRecorder()
		s.networkConfirm(rec, req)
		return rec
	}
	if got := post(true); got.Code != http.StatusConflict {
		t.Fatalf("premature confirm status %d", got.Code)
	}
	close(release)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		networkState.Lock()
		p := networkState.pending[accepted.Token]
		networkState.Unlock()
		if !p.Applying {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	expected := http.StatusOK
	if !confirm {
		expected = http.StatusAccepted
	}
	if got := post(confirm); got.Code != expected {
		t.Fatalf("active confirmation status %d: %s", got.Code, got.Body.String())
	}
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		if _, err := os.Stat(networkPendingFile); os.IsNotExist(err) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if useDraft {
		mu.Lock()
		settings := modified
		mu.Unlock()
		if !strings.Contains(settings, "ipv4.method manual ipv4.addresses 192.0.2.25/24 ipv4.gateway 192.0.2.1 ipv4.dns 1.1.1.1") {
			t.Fatalf("activation used the wrong IPv4 parameters: %s", settings)
		}
		draft, err := readWiFiIPDraft("wlan0")
		if err != nil || (draft == nil) != confirm {
			t.Fatalf("draft after confirmation choice %t: %+v, %v", confirm, draft, err)
		}
	}
	if _, err := os.Stat(networkPendingFile); !os.IsNotExist(err) {
		t.Fatalf("pending marker remained: %v", err)
	}
}

func TestLoadNetworkPendingDropsExpiredMarker(t *testing.T) {
	oldFile, oldBus := networkPendingFile, nmBusctl
	oldState := networkState.pending
	defer func() {
		networkState.Lock()
		networkPendingFile, nmBusctl = oldFile, oldBus
		networkState.pending = oldState
		networkState.Unlock()
	}()
	networkPendingFile = filepath.Join(t.TempDir(), "pending.json")
	nmBusctl = func(...string) (string, error) { return `a{su} 1 "/org/freedesktop/NetworkManager/Devices/4" 0`, nil }
	p := networkPending{Token: strings.Repeat("a", 32), Checkpoint: "/org/freedesktop/NetworkManager/Checkpoint/9", ExpiresAt: time.Now().Add(-time.Second)}
	b, _ := json.Marshal(p)
	if err := os.WriteFile(networkPendingFile, b, 0600); err != nil {
		t.Fatal(err)
	}
	networkState.Lock()
	networkState.pending = map[string]networkPending{}
	loadNetworkPendingLocked()
	networkState.Unlock()
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		if _, err := os.Stat(networkPendingFile); os.IsNotExist(err) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(networkPendingFile); !os.IsNotExist(err) {
		t.Fatalf("expired marker was not removed: %v", err)
	}
}

func TestClearOldPendingDoesNotRemoveNewMarker(t *testing.T) {
	oldFile, oldState := networkPendingFile, networkState.pending
	defer func() {
		networkPendingFile = oldFile
		networkState.Lock()
		networkState.pending = oldState
		networkState.Unlock()
	}()
	networkPendingFile = filepath.Join(t.TempDir(), "pending.json")
	newer := networkPending{Token: strings.Repeat("b", 32), Checkpoint: "/org/freedesktop/NetworkManager/Checkpoint/99", Profile: "screen-terminal-new", Device: "wlan0", Applying: true, ExpiresAt: time.Now().Add(time.Minute)}
	networkState.Lock()
	networkState.pending = map[string]networkPending{newer.Token: newer}
	if err := saveNetworkPendingLocked(newer); err != nil {
		networkState.Unlock()
		t.Fatal(err)
	}
	clearNetworkPendingLocked(strings.Repeat("a", 32))
	networkState.Unlock()
	b, err := os.ReadFile(networkPendingFile)
	if err != nil {
		t.Fatalf("new marker was removed: %v", err)
	}
	var got networkPending
	if err := json.Unmarshal(b, &got); err != nil || got.Token != newer.Token {
		t.Fatalf("new marker changed: %#v, %v", got, err)
	}
}

func TestNetworkDeviceReadyRequiresConnectedState(t *testing.T) {
	oldNM := nmCommand
	defer func() { nmCommand = oldNM }()
	state := "40 (connecting)"
	nmCommand = func(args ...string) ([]byte, error) {
		if args[1] == "GENERAL.CONNECTION" {
			return []byte("screen-terminal-test"), nil
		}
		if args[1] == "GENERAL.STATE" {
			return []byte(state), nil
		}
		return nil, fmt.Errorf("unexpected field %v", args)
	}
	if networkDeviceReady("wlan0", "screen-terminal-test") {
		t.Fatal("connecting profile was accepted as ready")
	}
	state = "100 (connected)"
	if !networkDeviceReady("wlan0", "screen-terminal-test") {
		t.Fatal("connected profile was rejected")
	}
}

func TestNetworkConfirmGetDiscoversPendingWithoutToken(t *testing.T) {
	oldFile, oldState := networkPendingFile, networkState.pending
	defer func() {
		networkPendingFile = oldFile
		networkState.Lock()
		networkState.pending = oldState
		networkState.Unlock()
	}()
	networkPendingFile = filepath.Join(t.TempDir(), "pending.json")
	p := networkPending{Token: strings.Repeat("c", 32), Checkpoint: "/org/freedesktop/NetworkManager/Checkpoint/91", Profile: "Office", Device: "wlan0", Applying: false, ExpiresAt: time.Now().Add(time.Minute)}
	networkState.Lock()
	networkState.pending = map[string]networkPending{p.Token: p}
	networkState.Unlock()
	w := httptest.NewRecorder()
	(&service{}).networkConfirm(w, httptest.NewRequest(http.MethodGet, "/api/v1/terminal/network/confirm", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var got struct {
		Pending          bool   `json:"pending"`
		Applying         bool   `json:"applying"`
		Token            string `json:"token"`
		ExpiresInSeconds int    `json:"expiresInSeconds"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Pending || got.Applying || got.Token != p.Token || got.ExpiresInSeconds <= 0 || got.ExpiresInSeconds > 60 {
		t.Fatalf("pending checkpoint was not discoverable: %#v", got)
	}
}

func TestNetworkConfirmKnownProfileEnablesAutoconnectWithoutChangingOtherSettings(t *testing.T) {
	oldNM, oldBus, oldFile, oldState := nmCommand, nmBusctl, networkPendingFile, networkState.pending
	defer func() {
		nmCommand, nmBusctl, networkPendingFile = oldNM, oldBus, oldFile
		networkState.Lock()
		networkState.pending = oldState
		networkState.Unlock()
	}()
	networkPendingFile = filepath.Join(t.TempDir(), "pending.json")
	uuid, token := "12345678-1234-4234-8234-123456789abc", strings.Repeat("d", 32)
	p := networkPending{Token: token, Checkpoint: "/org/freedesktop/NetworkManager/Checkpoint/92", Profile: uuid, Device: "wlan0", PreserveProfile: true, ExpiresAt: time.Now().Add(time.Minute)}
	networkState.Lock()
	networkState.pending = map[string]networkPending{token: p}
	networkState.Unlock()
	var modifyArgs []string
	nmCommand = func(args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "GENERAL.CON-UUID"):
			return []byte(uuid), nil
		case strings.Contains(joined, "GENERAL.STATE"):
			return []byte("100 (connected)"), nil
		case len(args) >= 2 && args[0] == "connection" && args[1] == "modify":
			modifyArgs = append([]string(nil), args...)
			return nil, nil
		default:
			return nil, fmt.Errorf("unexpected nmcli command: %v", args)
		}
	}
	destroyed := false
	nmBusctl = func(args ...string) (string, error) {
		if strings.Contains(strings.Join(args, " "), "CheckpointDestroy") {
			destroyed = true
		}
		return "", nil
	}
	body := `{"token":"` + token + `","confirmed":true}`
	w := httptest.NewRecorder()
	(&service{}).networkConfirm(w, httptest.NewRequest(http.MethodPost, "/api/v1/terminal/network/confirm", strings.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("confirm status %d: %s", w.Code, w.Body.String())
	}
	if !reflect.DeepEqual(modifyArgs, []string{"connection", "modify", uuid, "connection.autoconnect", "yes"}) {
		t.Fatalf("known profile confirmation changed settings beyond autoconnect: %#v", modifyArgs)
	}
	if !destroyed {
		t.Fatal("successful confirmation did not destroy checkpoint")
	}
}

func TestNetworkApplyFailureRollsBackCheckpoint(t *testing.T) {
	stubWiFiRecovery(t)
	oldNM, oldWorker, oldBus, oldFile := nmCommand, nmContextCommand, nmBusctl, networkPendingFile
	oldState := networkState.pending
	defer func() {
		networkState.Lock()
		nmCommand = oldNM
		nmContextCommand = oldWorker
		nmBusctl = oldBus
		networkPendingFile = oldFile
		networkState.pending = oldState
		networkState.Unlock()
	}()
	networkState.Lock()
	networkState.pending = map[string]networkPending{}
	networkState.Unlock()
	networkPendingFile = filepath.Join(t.TempDir(), "pending.json")
	rolledBack := make(chan struct{}, 1)
	deleted := make(chan struct{}, 1)
	nmCommand = func(args ...string) ([]byte, error) {
		if len(args) > 1 && args[0] == "-g" && args[1] == "GENERAL.DBUS-PATH" {
			return []byte("/org/freedesktop/NetworkManager/Devices/4"), nil
		}
		if len(args) > 1 && args[0] == "-g" && args[1] == "GENERAL.TYPE" {
			return []byte("wifi"), nil
		}
		if len(args) > 1 && args[0] == "-g" && args[1] == "GENERAL.CON-UUID" {
			return nil, fmt.Errorf("no active connection")
		}
		if len(args) > 1 && args[0] == "connection" && args[1] == "add" {
			return nil, fmt.Errorf("fixture add failure")
		}
		if len(args) > 1 && args[0] == "connection" && args[1] == "delete" {
			deleted <- struct{}{}
		}
		return nil, nil
	}
	nmContextCommand = func(_ context.Context, args ...string) ([]byte, error) { return nmCommand(args...) }
	nmBusctl = func(args ...string) (string, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "CheckpointCreate") {
			return `o "/org/freedesktop/NetworkManager/Checkpoint/45"`, nil
		}
		if strings.Contains(joined, "CheckpointRollback") {
			rolledBack <- struct{}{}
		}
		return "", nil
	}
	body := `{"device":"wlan0","type":"wifi","mode":"dhcp","ssid":"Office"}`
	w := httptest.NewRecorder()
	(&service{}).networkApply(w, httptest.NewRequest(http.MethodPost, "/api/v1/terminal/network/apply", strings.NewReader(body)))
	if w.Code != http.StatusAccepted {
		t.Fatalf("apply status %d: %s", w.Code, w.Body.String())
	}
	select {
	case <-rolledBack:
	case <-time.After(3 * time.Second):
		t.Fatal("failed apply did not request checkpoint rollback")
	}
	select {
	case <-deleted:
	case <-time.After(time.Second):
		t.Fatal("failed apply did not clean its uniquely named profile")
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(networkPendingFile); os.IsNotExist(err) {
			return
		}
		time.Sleep(time.Millisecond * 10)
	}
	t.Fatal("failed apply left pending marker")
}

func TestNetworkWorkerDeadlineCleansProfile(t *testing.T) {
	stubWiFiRecovery(t)
	oldNM, oldWorker, oldBus, oldFile := nmCommand, nmContextCommand, nmBusctl, networkPendingFile
	oldLifetime, oldSafety := networkCheckpointLifetime, networkCheckpointSafety
	oldState := networkState.pending
	defer func() {
		networkState.Lock()
		nmCommand, nmContextCommand, nmBusctl, networkPendingFile = oldNM, oldWorker, oldBus, oldFile
		networkCheckpointLifetime, networkCheckpointSafety = oldLifetime, oldSafety
		networkState.pending = oldState
		networkState.Unlock()
	}()
	networkState.Lock()
	networkState.pending = map[string]networkPending{}
	networkState.Unlock()
	networkPendingFile = filepath.Join(t.TempDir(), "pending.json")
	networkCheckpointLifetime, networkCheckpointSafety = 3*time.Second, 70500*time.Millisecond
	started, deleted, rolledBack := make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{}, 1)
	nmCommand = func(args ...string) ([]byte, error) {
		if len(args) > 1 && args[0] == "connection" && args[1] == "delete" {
			deleted <- struct{}{}
		}
		if len(args) > 1 && args[0] == "-g" && args[1] == "GENERAL.DBUS-PATH" {
			return []byte("/org/freedesktop/NetworkManager/Devices/4"), nil
		}
		if len(args) > 1 && args[0] == "-g" && args[1] == "GENERAL.TYPE" {
			return []byte("wifi"), nil
		}
		return nil, nil
	}
	nmContextCommand = func(ctx context.Context, args ...string) ([]byte, error) {
		if len(args) > 1 && args[0] == "-g" && args[1] == "GENERAL.CON-UUID" {
			return nil, fmt.Errorf("no active connection")
		}
		if len(args) > 1 && args[0] == "connection" && args[1] == "add" {
			started <- struct{}{}
			<-ctx.Done()
			return nil, ctx.Err()
		}
		if len(args) > 1 && args[0] == "connection" && args[1] == "delete" {
			deleted <- struct{}{}
		}
		return nil, nil
	}
	nmBusctl = func(args ...string) (string, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "CheckpointCreate") {
			return `o "/org/freedesktop/NetworkManager/Checkpoint/46"`, nil
		}
		if strings.Contains(joined, "CheckpointRollback") {
			rolledBack <- struct{}{}
		}
		return "", nil
	}
	body := `{"device":"wlan0","type":"wifi","mode":"dhcp","ssid":"Office"}`
	w := httptest.NewRecorder()
	(&service{}).networkApply(w, httptest.NewRequest(http.MethodPost, "/api/v1/terminal/network/apply", strings.NewReader(body)))
	if w.Code != http.StatusAccepted {
		t.Fatalf("apply status %d: %s", w.Code, w.Body.String())
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("bounded worker did not start")
	}
	for label, ch := range map[string]<-chan struct{}{"delete": deleted, "rollback": rolledBack} {
		select {
		case <-ch:
		case <-time.After(4 * time.Second):
			t.Fatalf("worker deadline did not trigger %s", label)
		}
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(networkPendingFile); os.IsNotExist(err) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("expired worker left its pending marker")
}

func stubWiFiRecovery(t *testing.T) {
	t.Helper()
	old := verifyNetworkRecovery
	verifyNetworkRecovery = func(networkPending) (string, string) { return "hotspot", "" }
	t.Cleanup(func() { verifyNetworkRecovery = old })
}
