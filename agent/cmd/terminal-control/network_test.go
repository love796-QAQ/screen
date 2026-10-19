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
	oldNM := nmCommand
	t.Cleanup(func() { nmCommand = oldNM })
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
	var mu sync.Mutex
	active := ""
	profile := ""
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	nmCommand = func(args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "GENERAL.TYPE") {
			return []byte("wifi"), nil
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
		if strings.Contains(strings.Join(args, " "), "CheckpointCreate") {
			return `o "/org/freedesktop/NetworkManager/Checkpoint/44"`, nil
		}
		return "", nil
	}
	s := &service{}
	body := `{"device":"wlan0","type":"wifi","mode":"dhcp","ssid":"Office"}`
	w := httptest.NewRecorder()
	s.networkApply(w, httptest.NewRequest(http.MethodPost, "/api/v1/terminal/network/apply", strings.NewReader(body)))
	if w.Code != http.StatusAccepted {
		t.Fatalf("apply status %d: %s", w.Code, w.Body.String())
	}
	var accepted struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &accepted); err != nil || accepted.Token == "" {
		t.Fatalf("missing token: %v %s", err, w.Body.String())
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
	if got := post(true); got.Code != http.StatusOK {
		t.Fatalf("active confirmation status %d: %s", got.Code, got.Body.String())
	}
	if _, err := os.Stat(networkPendingFile); !os.IsNotExist(err) {
		t.Fatalf("pending marker remained: %v", err)
	}
}

func TestLoadNetworkPendingDropsExpiredMarker(t *testing.T) {
	oldFile := networkPendingFile
	oldState := networkState.pending
	defer func() {
		networkPendingFile = oldFile
		networkState.Lock()
		networkState.pending = oldState
		networkState.Unlock()
	}()
	networkPendingFile = filepath.Join(t.TempDir(), "pending.json")
	p := networkPending{Token: strings.Repeat("a", 32), Checkpoint: "/org/freedesktop/NetworkManager/Checkpoint/9", ExpiresAt: time.Now().Add(-time.Second)}
	b, _ := json.Marshal(p)
	if err := os.WriteFile(networkPendingFile, b, 0600); err != nil {
		t.Fatal(err)
	}
	networkState.Lock()
	networkState.pending = map[string]networkPending{}
	loadNetworkPendingLocked()
	count := len(networkState.pending)
	networkState.Unlock()
	if count != 0 {
		t.Fatalf("expired checkpoint still pending: %d", count)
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

func TestNetworkApplyFailureRollsBackCheckpoint(t *testing.T) {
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
	networkCheckpointLifetime, networkCheckpointSafety = 3*time.Second, 500*time.Millisecond
	started, deleted, rolledBack := make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{}, 1)
	nmCommand = func(args ...string) ([]byte, error) {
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
