package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"example.edu/canteen-agent/internal/updates"
	"github.com/gorilla/websocket"
)

func TestNormalizeServerURL(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
		bad  bool
	}{
		{"bare host", "192.168.1.218:18080", "http://192.168.1.218:18080", false},
		{"http", "http://example.test:8080/ops/", "http://example.test:8080/ops", false},
		{"websocket scheme", "wss://example.test:443", "", true},
		{"websocket scheme insecure", "ws://example.test:80", "", true},
		{"empty", "  ", "", true},
		{"unsupported scheme", "ftp://example.test:21", "", true},
		{"missing host", "http:///agent", "", true},
		{"query", "http://example.test:80/?x=1", "", true},
		{"bad port", "http://example.test:70000", "", true},
		{"empty port", "http://example.test:", "", true},
		{"newline", "http://example.test:80\nX", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := normalizeServerURL(tt.in)
			if tt.bad {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("normalizeServerURL() = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
	for _, tt := range []struct{ in, want string }{
		{"192.168.1.218:18080", "ws://192.168.1.218:18080/agent/connect"},
		{"https://example.test/ops", "wss://example.test/ops/agent/connect"},
	} {
		got, err := websocketEndpoint(tt.in)
		if err != nil || got != tt.want {
			t.Errorf("websocketEndpoint(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
		}
	}
}

func TestAgentReleaseVersion(t *testing.T) {
	want := strings.TrimSpace(embeddedAgentVersion)
	if _, err := updates.Compare(agentVersion, want); err != nil || agentVersion != want {
		t.Fatalf("agent version %q, embedded %q, error %v", agentVersion, want, err)
	}
}

func TestStandaloneUpdateReady(t *testing.T) {
	t.Setenv("SCREEN_HEADSCALE_ENROLL_URL", "")
	if !standaloneUpdateReady(true, "") || standaloneUpdateReady(false, "") || standaloneUpdateReady(true, "https://control.example") || standaloneUpdateReady(true, "invalid") {
		t.Fatal("incorrect ACK health decision")
	}
	t.Setenv("SCREEN_HEADSCALE_ENROLL_URL", "https://control.example")
	if standaloneUpdateReady(true, "") {
		t.Fatal("local enrollment setting bypassed")
	}
}

func TestScanWorkerPoolBoundsConcurrencyAndProcessesEveryHost(t *testing.T) {
	const workers, count = 128, 1000
	hosts := make(chan string, count)
	for i := 0; i < count; i++ {
		hosts <- strconv.Itoa(i)
	}
	close(hosts)
	var mu sync.Mutex
	active, maximum, processed := 0, 0, 0
	wait := startScanWorkers(hosts, workers, func(string) {
		mu.Lock()
		active++
		processed++
		if active > maximum {
			maximum = active
		}
		mu.Unlock()
		time.Sleep(time.Millisecond)
		mu.Lock()
		active--
		mu.Unlock()
	})
	wait()
	mu.Lock()
	defer mu.Unlock()
	if processed != count {
		t.Fatalf("processed %d of %d hosts", processed, count)
	}
	if maximum > workers {
		t.Fatalf("peak worker concurrency %d exceeds %d", maximum, workers)
	}
}

func TestReadServerURLFileEmptyIsAuthoritative(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "server-url")
	if err := os.WriteFile(file, []byte("\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var c Config
	c.Server.URL = "http://old.example:80"
	if got := readServerURL(c, file); got != "" {
		t.Fatalf("readServerURL() = %q, want empty", got)
	}
	if got := readServerURL(c, filepath.Join(dir, "missing")); got != c.Server.URL {
		t.Fatalf("missing URL file fallback = %q, want %q", got, c.Server.URL)
	}
}

func TestGatewayMetricParsers(t *testing.T) {
	total, used := parseMemInfo("MemTotal:       4096 kB\nMemFree:        512 kB\nBuffers:        256 kB\nCached:         768 kB\n")
	if total != 4096*1024 || used != (4096-512-256-768)*1024 {
		t.Fatalf("fallback memory parse = total=%d used=%d", total, used)
	}
	total, used = parseMemInfo("MemTotal:       4096 kB\nMemAvailable:   2048 kB\nMemFree:        512 kB\n")
	if total != 4096*1024 || used != 2048*1024 {
		t.Fatalf("available memory parse = total=%d used=%d", total, used)
	}
	all, idle, ok := parseCPUStat("cpu  100 20 30 200 50 0 0 0 0 0\ncpu0 1 2 3 4\n")
	if !ok || all != 400 || idle != 250 {
		t.Fatalf("cpu parse = total=%d idle=%d ok=%v", all, idle, ok)
	}
	collector := &metricsCollector{previousTotal: 400, previousIdle: 250}
	if raw := "cpu  120 20 40 210 60 0 0 0 0 0\n"; raw == "" {
		t.Fatal("unreachable")
	} else if total, idle, ok := parseCPUStat(raw); !ok || total != 450 || idle != 270 {
		t.Fatalf("second cpu parse = total=%d idle=%d ok=%v", total, idle, ok)
	} else {
		deltaTotal, deltaIdle := total-collector.previousTotal, idle-collector.previousIdle
		if got := float64(deltaTotal-deltaIdle) * 100 / float64(deltaTotal); got != 60 {
			t.Fatalf("cpu utilization = %v, want 60", got)
		}
	}
}

func TestExcludedLANInterface(t *testing.T) {
	for _, name := range []string{"lo", "docker0", "br-a", "veth123", "tailscale0", "wg0", "tun0"} {
		if !excludedLANInterface(name) {
			t.Errorf("%q must be excluded", name)
		}
	}
	for _, name := range []string{"enp1s0", "eth0", "wlan0"} {
		if excludedLANInterface(name) {
			t.Errorf("%q unexpectedly excluded", name)
		}
	}
}

func TestReconnectDelayExponentialAndCapped(t *testing.T) {
	for failures, want := range map[int]time.Duration{0: time.Second, 1: 2 * time.Second, 2: 4 * time.Second, 3: 8 * time.Second, 4: 16 * time.Second, 5: 32 * time.Second, 20: 32 * time.Second} {
		if got := reconnectDelay(failures); got != want {
			t.Errorf("reconnectDelay(%d) = %s, want %s", failures, got, want)
		}
	}
}

func TestAllowedScanScopeCannotExpandApprovedNetwork(t *testing.T) {
	allowed := []string{"192.168.1.0/24"}
	for _, tc := range []struct {
		scope string
		want  bool
	}{
		{"192.168.1.0/24", true},
		{"192.168.1.104/32", true},
		{"192.168.1.0/25", true},
		{"192.168.1.0/23", false},
		{"192.168.2.1/32", false},
		{"not-a-cidr", false},
	} {
		if got := allowedScanScope(tc.scope, allowed); got != tc.want {
			t.Errorf("allowedScanScope(%q) = %v, want %v", tc.scope, got, tc.want)
		}
	}
}

func TestIdentityAndGatewayIDPersistence(t *testing.T) {
	dir1, dir2 := t.TempDir(), t.TempDir()
	pub1, err := identity(filepath.Join(dir1, "agent.key"))
	if err != nil {
		t.Fatal(err)
	}
	pub1Again, err := identity(filepath.Join(dir1, "agent.key"))
	if err != nil || pub1Again != pub1 {
		t.Fatalf("identity restart = %q, %v; want %q", pub1Again, err, pub1)
	}
	pub2, err := identity(filepath.Join(dir2, "agent.key"))
	if err != nil || pub2 == pub1 {
		t.Fatalf("two fresh identities = %q and %q, want unique", pub1, pub2)
	}
	badKey := filepath.Join(t.TempDir(), "agent.key")
	if err := os.Mkdir(badKey, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := identity(badKey); err == nil {
		t.Fatal("identity should fail on unreadable/non-file existing path")
	}

	id1, err := loadGatewayID(dir1, "auto")
	if err != nil {
		t.Fatal(err)
	}
	id1Again, err := loadGatewayID(dir1, "different")
	if err != nil || id1Again != id1 {
		t.Fatalf("gateway restart = %q, %v; want %q", id1Again, err, id1)
	}
	id2, err := loadGatewayID(dir2, "auto")
	if err != nil || id2 == id1 {
		t.Fatalf("two fresh gateway IDs = %q and %q, want unique", id1, id2)
	}
}

func TestRunMarksConnectedOnlyAfterACKAndClearsOnDisconnect(t *testing.T) {
	stateDir := t.TempDir()
	registered := make(chan struct{})
	sendTrueACK := make(chan struct{})
	sendFalseACK := make(chan struct{})
	closeConnection := make(chan struct{})
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	encodedPub := base64.StdEncoding.EncodeToString(pub)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		var register map[string]any
		if err := ws.ReadJSON(&register); err != nil {
			return
		}
		nonce := base64.RawURLEncoding.EncodeToString([]byte("test-challenge-nonce"))
		_ = ws.WriteJSON(envelope{Type: "CHALLENGE", Nonce: nonce})
		var proof envelope
		if err := ws.ReadJSON(&proof); err != nil || proof.Type != "PROOF" || proof.GatewayID != "gw-test" || proof.Nonce != nonce {
			return
		}
		signature, err := base64.StdEncoding.DecodeString(proof.Signature)
		if err != nil || !ed25519.Verify(pub, proofPayload("gw-test", nonce), signature) {
			return
		}
		close(registered)
		// Keep the connection open before ACK so the client cannot claim
		// connected merely because the WebSocket handshake succeeded.
		<-sendTrueACK
		_ = ws.WriteJSON(envelope{Type: "ACK", Bound: true, AllowedNetworks: []string{"192.168.1.0/24"}})
		<-sendFalseACK
		_ = ws.WriteJSON(envelope{Type: "ACK", Bound: false})
		<-closeConnection
	}))
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		run(ws, "gw-test", encodedPub, priv, stateDir, &gatewayNetwork{})
		close(done)
	}()
	select {
	case <-registered:
	case <-time.After(2 * time.Second):
		t.Fatal("server did not receive REGISTER")
	}
	if _, err := os.Stat(filepath.Join(stateDir, "connected")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("connected marker before ACK: stat err = %v", err)
	}
	close(sendTrueACK)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(stateDir, "connected")); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "connected")); err != nil {
		t.Fatalf("connected marker after ACK: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "bound")); err != nil {
		t.Fatalf("bound marker after ACK: %v", err)
	}
	close(sendFalseACK)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(stateDir, "bound")); errors.Is(err, os.ErrNotExist) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "bound")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("bound marker after unbound ACK: stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "connected")); err != nil {
		t.Fatalf("connected marker after unbound ACK: %v", err)
	}
	close(closeConnection)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("run did not return after WebSocket disconnect")
	}
	for _, name := range []string{"connected", "bound"} {
		if _, err := os.Stat(filepath.Join(stateDir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s marker after disconnect: stat err = %v", name, err)
		}
	}
}
func TestWebAndSSHDiscoveryProbes(t *testing.T) {
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server", "canteen-device-test")
		w.Header().Set("Location", "/login")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusFound)
		_, _ = w.Write([]byte("<!doctype html><title> Canteen Device </title>"))
	}))
	defer web.Close()
	parsed, err := url.Parse(web.URL)
	if err != nil {
		t.Fatal(err)
	}
	portNumber, err := strconv.Atoi(parsed.Port())
	if err != nil {
		t.Fatal(err)
	}
	got := probeWeb(parsed.Hostname(), portNumber)
	if got.Protocol != "http" || got.Status != "302" || got.HTTPTitle != "Canteen Device" || got.HTTPServer != "canteen-device-test" || got.RedirectLocation != "/login" {
		t.Fatalf("HTTP discovery = %+v", got)
	}

	tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<title>Secure Device</title>"))
	}))
	defer tlsServer.Close()
	parsed, err = url.Parse(tlsServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	portNumber, err = strconv.Atoi(parsed.Port())
	if err != nil {
		t.Fatal(err)
	}
	got = probeWebWithScheme(parsed.Hostname(), portNumber, "https")
	if got.Protocol != "https" || got.Status != "200" || got.HTTPTitle != "Secure Device" || got.HTTPSCertSubject == "" {
		t.Fatalf("HTTPS discovery = %+v", got)
	}

	client, server := net.Pipe()
	go func() {
		_, _ = server.Write([]byte("SSH-2.0-CanteenTest\r\n"))
		_ = server.Close()
	}()
	if banner := probeSSHBanner(client); banner != "SSH-2.0-CanteenTest" {
		t.Fatalf("SSH banner = %q", banner)
	}
}

func TestICMPLoopbackProbeOnLinuxRoot(t *testing.T) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		t.Skip("raw ICMP verification requires the installed Linux root Agent context")
	}
	if !probeICMP("127.0.0.1", time.Second) {
		t.Fatal("ICMP echo to loopback did not receive an echo reply")
	}
}

func TestEnrollmentClockTracksOnlySentRequests(t *testing.T) {
	var clock enrollmentClock
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	send := clock.sender(ctx, func(any) error { return nil })
	if clock.sinceRequest() < 30*time.Second {
		t.Fatal("watcher created a fictitious request")
	}
	if err := clock.sender(ctx, func(any) error { return errors.New("not connected") })(nil); err == nil || clock.sinceRequest() < 30*time.Second {
		t.Fatal("failed write accepted")
	}
	if send(nil) != nil || clock.sinceRequest() >= 30*time.Second {
		t.Fatal("request window did not start at send")
	}
	cancel()
	if send(nil) == nil {
		t.Fatal("stale watcher sent after rebind")
	}
}
