package main

// canteen-agent is the small, single-binary Gateway process. Control messages
// are JSON; all TCP DATA uses binary WebSocket frames.
import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/net/html"
	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
)

var agentVersion = "1.1.3"

type Config struct {
	Server struct {
		URL string `json:"url"`
	} `json:"server"`
	Gateway struct {
		ID           string `json:"id"`
		IdentityFile string `json:"identity_file"`
	} `json:"gateway"`
}
type Register struct {
	Type             string  `json:"type"`
	GatewayID        string  `json:"gatewayId"`
	PublicKey        string  `json:"publicKey"`
	Hostname         string  `json:"hostname"`
	AgentVersion     string  `json:"agentVersion"`
	KernelVersion    string  `json:"kernelVersion"`
	LANIP            string  `json:"lanIp"`
	ReportedLANCIDR  string  `json:"reportedLanCidr,omitempty"`
	UptimeSeconds    int64   `json:"uptimeSeconds,omitempty"`
	CPUPercent       float64 `json:"cpuPercent,omitempty"`
	MemoryTotalBytes int64   `json:"memoryTotalBytes,omitempty"`
	MemoryUsedBytes  int64   `json:"memoryUsedBytes,omitempty"`
}
type envelope struct {
	Type             string       `json:"type"`
	GatewayID        string       `json:"gatewayId,omitempty"`
	StreamID         string       `json:"streamId,omitempty"`
	Host             string       `json:"host,omitempty"`
	Target           string       `json:"target,omitempty"`
	TargetType       string       `json:"targetType,omitempty"`
	Port             int          `json:"port,omitempty"`
	DiagnosticType   string       `json:"diagnosticType,omitempty"`
	Data             string       `json:"data,omitempty"`
	Bound            bool         `json:"bound,omitempty"`
	AllowedNetworks  []string     `json:"allowedNetworks,omitempty"`
	Error            string       `json:"error,omitempty"`
	TaskID           string       `json:"taskId,omitempty"`
	Scope            string       `json:"scope,omitempty"`
	Ports            []int        `json:"ports,omitempty"`
	Nonce            string       `json:"nonce,omitempty"`
	Signature        string       `json:"signature,omitempty"`
	Results          []ScanResult `json:"results,omitempty"`
	Open             bool         `json:"open,omitempty"`
	DurationMS       int64        `json:"durationMs,omitempty"`
	UptimeSeconds    int64        `json:"uptimeSeconds,omitempty"`
	CPUPercent       float64      `json:"cpuPercent,omitempty"`
	MemoryTotalBytes int64        `json:"memoryTotalBytes,omitempty"`
	MemoryUsedBytes  int64        `json:"memoryUsedBytes,omitempty"`
	ReportedLANCIDR  string       `json:"reportedLanCidr,omitempty"`
}
type ScanResult struct {
	IP               string `json:"ip"`
	MAC              string `json:"mac,omitempty"`
	Port             int    `json:"port"`
	Open             bool   `json:"open"`
	Reachable        bool   `json:"reachable,omitempty"`
	Protocol         string `json:"protocol,omitempty"`
	Status           string `json:"status,omitempty"`
	HTTPTitle        string `json:"httpTitle,omitempty"`
	HTTPServer       string `json:"httpServer,omitempty"`
	RedirectLocation string `json:"redirectLocation,omitempty"`
	SSHBanner        string `json:"sshBanner,omitempty"`
	HTTPSCertSubject string `json:"httpsCertSubject,omitempty"`
}

var icmpSequence atomic.Uint32

const (
	streamWriteQueueSize  = 256
	streamWriteQueueBytes = 8 << 20
	streamWriteDeadline   = 5 * time.Second
)

type stream struct {
	conn        net.Conn
	outbound    chan []byte
	done        chan struct{}
	closeOnce   sync.Once
	queueMu     sync.Mutex
	queuedBytes int
}

func newStream(conn net.Conn) *stream {
	return &stream{conn: conn, outbound: make(chan []byte, streamWriteQueueSize), done: make(chan struct{})}
}

func (s *stream) close() {
	s.closeOnce.Do(func() {
		close(s.done)
		_ = s.conn.Close()
	})
}

func (s *stream) enqueue(data []byte) bool {
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	if len(data) > streamWriteQueueBytes || s.queuedBytes+len(data) > streamWriteQueueBytes {
		return false
	}
	copyOfData := append([]byte(nil), data...)
	select {
	case <-s.done:
		return false
	case s.outbound <- copyOfData:
		s.queuedBytes += len(copyOfData)
		return true
	default:
		return false
	}
}

func (s *stream) dequeue(data []byte) {
	s.queueMu.Lock()
	s.queuedBytes -= len(data)
	s.queueMu.Unlock()
}

type gatewayMetrics struct {
	UptimeSeconds    int64
	CPUPercent       float64
	MemoryTotalBytes int64
	MemoryUsedBytes  int64
}

type metricsCollector struct {
	previousTotal uint64
	previousIdle  uint64
}

func parseMemInfo(raw string) (total, used int64) {
	values := map[string]int64{}
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			if value, err := strconv.ParseInt(fields[1], 10, 64); err == nil && value >= 0 {
				values[strings.TrimSuffix(fields[0], ":")] = value * 1024
			}
		}
	}
	total = values["MemTotal"]
	available := values["MemAvailable"]
	if available == 0 {
		available = values["MemFree"] + values["Buffers"] + values["Cached"]
	}
	if total > available {
		used = total - available
	}
	return total, used
}

func parseCPUStat(raw string) (total, idle uint64, ok bool) {
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || fields[0] != "cpu" {
			continue
		}
		for index, field := range fields[1:] {
			value, err := strconv.ParseUint(field, 10, 64)
			if err != nil {
				continue
			}
			total += value
			if index == 3 || index == 4 {
				idle += value
			}
		}
		return total, idle, total > 0
	}
	return 0, 0, false
}

func (c *metricsCollector) snapshot() gatewayMetrics {
	metrics := gatewayMetrics{}
	if raw, err := os.ReadFile("/proc/uptime"); err == nil {
		if fields := strings.Fields(string(raw)); len(fields) > 0 {
			if value, err := strconv.ParseFloat(fields[0], 64); err == nil && value >= 0 {
				metrics.UptimeSeconds = int64(value)
			}
		}
	}
	if raw, err := os.ReadFile("/proc/meminfo"); err == nil {
		metrics.MemoryTotalBytes, metrics.MemoryUsedBytes = parseMemInfo(string(raw))
	}
	if raw, err := os.ReadFile("/proc/stat"); err == nil {
		if total, idle, ok := parseCPUStat(string(raw)); ok {
			if c.previousTotal > 0 && total > c.previousTotal {
				deltaTotal, deltaIdle := total-c.previousTotal, idle-c.previousIdle
				if deltaTotal > 0 && deltaIdle <= deltaTotal {
					metrics.CPUPercent = float64(deltaTotal-deltaIdle) * 100 / float64(deltaTotal)
				}
			}
			c.previousTotal, c.previousIdle = total, idle
		}
	}
	return metrics
}

func readConfig(p string) (Config, error) {
	var c Config
	b, e := os.ReadFile(p)
	if e != nil {
		return c, e
	}
	if e = json.Unmarshal(b, &c); e != nil {
		return c, fmt.Errorf("config must be JSON: %w", e)
	}
	return c, nil
}
func readServerURL(c Config, files ...string) string {
	file := "/home/screen/.config/canteen-agent/server-url"
	if len(files) > 0 && files[0] != "" {
		file = files[0]
	}
	if b, e := os.ReadFile(file); e == nil {
		// An existing file is authoritative, including an empty value.  This
		// lets the settings screen clear the address without falling back to an
		// older value in config.json.
		return strings.TrimSpace(string(b))
	}
	return strings.TrimSpace(c.Server.URL)
}

func kernelVersion() string {
	if raw, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		return strings.TrimSpace(string(raw))
	}
	return ""
}
func identityKey(path string) (string, ed25519.PrivateKey, error) {
	if path == "" {
		path = "/var/lib/canteen-agent/agent.key"
	}
	b, e := os.ReadFile(path)
	if e == nil {
		if len(b) != ed25519.PrivateKeySize {
			return "", nil, fmt.Errorf("invalid identity key")
		}
		priv := ed25519.PrivateKey(b)
		return base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey)), priv, nil
	}
	if !errors.Is(e, os.ErrNotExist) {
		// Never replace a key that could not be read because of permissions,
		// I/O, or another persistent error.
		return "", nil, fmt.Errorf("read identity key: %w", e)
	}
	pub, priv, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		return "", nil, e
	}
	if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return "", nil, e
	}
	if e = writeFileAtomic(path, priv, 0600); e != nil {
		return "", nil, e
	}
	return base64.StdEncoding.EncodeToString(pub), priv, nil
}

func identity(path string) (string, error) {
	pub, _, err := identityKey(path)
	return pub, err
}

func proofPayload(gatewayID, nonce string) []byte {
	return []byte("canteen-agent-auth-v1\n" + gatewayID + "\n" + nonce)
}

// writeFileAtomic avoids leaving a partially-written state or identity file
// when the process is interrupted during persistence.
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".canteen-agent-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err = tmp.Chmod(mode); err == nil {
		_, err = tmp.Write(data)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// normalizeServerURL validates the user-facing HTTP(S) address. A bare
// host:port is treated as HTTP. The persistent Gateway configuration is an
// HTTP(S) service address; WebSocket URLs are an internal transport detail and
// are intentionally not accepted as another configuration format.
func normalizeServerURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("server URL is empty")
	}
	if strings.ContainsAny(raw, "\r\n\t") {
		return "", fmt.Errorf("server URL contains control characters")
	}
	candidate := raw
	if !strings.Contains(candidate, "://") {
		candidate = "http://" + candidate
	}
	u, err := url.Parse(candidate)
	if err != nil {
		return "", fmt.Errorf("invalid server URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https":
	default:
		return "", fmt.Errorf("unsupported server URL scheme %q", u.Scheme)
	}
	if u.Host == "" || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("server URL must contain only a host and optional path")
	}
	if p := u.Port(); p != "" {
		n, e := strconv.Atoi(p)
		if e != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("invalid server URL port")
		}
	}
	if strings.ContainsAny(u.Host, " \"'<>") {
		return "", fmt.Errorf("invalid server URL host")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return strings.TrimRight(u.String(), "/"), nil
}

func websocketEndpoint(raw string) (string, error) {
	base, err := normalizeServerURL(raw)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	if u.Scheme == "http" {
		u.Scheme = "ws"
	} else {
		u.Scheme = "wss"
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/agent/connect"
	return u.String(), nil
}
func hostname() string { h, _ := os.Hostname(); return h }

// lanNetwork returns one address and its actual prefix from the same suitable
// LAN interface. It is reporting-only: the server never treats it as authority
// to expand a gateway's allowlist.
func lanNetwork() (string, string) {
	ifaces, _ := net.Interfaces()
	type candidate struct {
		ip, cidr string
		score    int
	}
	var best *candidate
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || excludedLANInterface(iface.Name) {
			continue
		}
		physical := isPhysicalInterface(iface.Name)
		addrs, _ := iface.Addrs()
		for _, addr := range addrs {
			ip, network, err := net.ParseCIDR(addr.String())
			if err != nil || ip == nil || ip.To4() == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				continue
			}
			v4 := ip.To4()
			ones, bits := network.Mask.Size()
			if !v4.IsPrivate() || bits != 32 || ones >= 31 {
				continue
			}
			score := 10
			if physical {
				score += 100
			}
			if strings.HasPrefix(iface.Name, "en") || strings.HasPrefix(iface.Name, "eth") || strings.HasPrefix(iface.Name, "wl") {
				score += 10
			}
			c := candidate{ip: v4.String(), cidr: (&net.IPNet{IP: v4.Mask(network.Mask), Mask: network.Mask}).String(), score: score}
			if best == nil || c.score > best.score || (c.score == best.score && c.cidr < best.cidr) {
				best = &c
			}
		}
	}
	if best == nil {
		return "", ""
	}
	return best.ip, best.cidr
}

func excludedLANInterface(name string) bool {
	n := strings.ToLower(name)
	for _, prefix := range []string{"lo", "docker", "br-", "virbr", "veth", "cni", "flannel", "cali", "tun", "tap", "wg", "tailscale", "zt"} {
		if n == prefix || strings.HasPrefix(n, prefix) {
			return true
		}
	}
	return false
}

func isPhysicalInterface(name string) bool {
	// Linux exposes a device symlink for hardware NICs. Other supported OSes
	// simply lack this hint, so interface-name filtering still applies.
	_, err := os.Stat(filepath.Join("/sys/class/net", name, "device"))
	return err == nil
}

func lanIP() string { ip, _ := lanNetwork(); return ip }
func allowedIP(ip string, networks []string) bool {
	p := net.ParseIP(ip)
	if p == nil {
		return false
	}
	for _, s := range networks {
		_, n, e := net.ParseCIDR(strings.TrimSpace(s))
		if e == nil && n.Contains(p) {
			return true
		}
	}
	return false
}

// allowedScanScope permits an equal or narrower CIDR only. A requested
// single host (/32) inside an approved LAN is therefore safe, whereas a
// supernet or an adjacent LAN is not. Check both endpoints because checking
// only the base IP would incorrectly accept a range crossing the boundary.
func allowedScanScope(scope string, networks []string) bool {
	_, requested, err := net.ParseCIDR(strings.TrimSpace(scope))
	if err != nil {
		return false
	}
	first := requested.IP
	last := append(net.IP(nil), requested.IP...)
	for i := range last {
		last[i] |= ^requested.Mask[i]
	}
	for _, raw := range networks {
		_, allowed, err := net.ParseCIDR(strings.TrimSpace(raw))
		if err == nil && allowed.Contains(first) && allowed.Contains(last) {
			return true
		}
	}
	return false
}

func clearStateMarkers(stateDir string) error {
	var first error
	for _, name := range []string{"connected", "bound"} {
		if err := os.Remove(filepath.Join(stateDir, name)); err != nil && !errors.Is(err, os.ErrNotExist) && first == nil {
			first = err
		}
	}
	return first
}

func loadGatewayID(stateDir, configured string) (string, error) {
	path := filepath.Join(stateDir, "gateway-id")
	if b, err := os.ReadFile(path); err == nil {
		if id := strings.TrimSpace(string(b)); id != "" {
			return id, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read gateway id: %w", err)
	}
	id := strings.TrimSpace(configured)
	if id == "" || id == "auto" {
		raw := make([]byte, 6)
		if _, err := rand.Read(raw); err != nil {
			return "", err
		}
		id = "gw-" + hex.EncodeToString(raw)
	}
	if err := writeFileAtomic(path, []byte(id+"\n"), 0600); err != nil {
		return "", err
	}
	return id, nil
}

// reconnectDelay limits repeated failed dials without delaying a Gateway that
// has just regained its Server connection. It is intentionally pure so the
// retry policy remains testable and cannot grow without bound.
func reconnectDelay(failures int) time.Duration {
	if failures <= 0 {
		return time.Second
	}
	if failures > 5 {
		failures = 5
	}
	return time.Second * time.Duration(1<<failures)
}

func main() {
	versionFlag := flag.Bool("version", false, "print Agent version and exit")
	cfgPath := flag.String("config", "/etc/canteen-agent/config.json", "config path")
	stateDirFlag := flag.String("state-dir", "/var/lib/canteen-agent", "state directory")
	serverURLFileFlag := flag.String("server-url-file", "/home/screen/.config/canteen-agent/server-url", "optional server URL file")
	normalizeFlag := flag.String("normalize-server-url", "", "validate and print a server HTTP(S) URL, then exit")
	flag.Parse()
	if *versionFlag {
		fmt.Println(agentVersion)
		return
	}
	normalizeRequested := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "normalize-server-url" {
			normalizeRequested = true
		}
	})
	if normalizeRequested {
		normalized, err := normalizeServerURL(*normalizeFlag)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		fmt.Println(normalized)
		return
	}
	c, e := readConfig(*cfgPath)
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
	stateDir := strings.TrimSpace(*stateDirFlag)
	if stateDir == "" {
		fmt.Fprintln(os.Stderr, "state directory is empty")
		os.Exit(1)
	}
	if e = os.MkdirAll(stateDir, 0700); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
	if e = clearStateMarkers(stateDir); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
	identityPath := strings.TrimSpace(c.Gateway.IdentityFile)
	if identityPath == "" {
		identityPath = filepath.Join(stateDir, "agent.key")
	}
	pub, priv, e := identityKey(identityPath)
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
	id, e := loadGatewayID(stateDir, c.Gateway.ID)
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
	failures := 0
	for {
		// Re-read config and the settings-screen URL file every cycle so an
		// initially unconfigured installation can connect after setup.
		if next, err := readConfig(*cfgPath); err == nil {
			c = next
			if strings.TrimSpace(c.Gateway.IdentityFile) != "" && c.Gateway.IdentityFile != identityPath {
				// Identity path is intentionally fixed for this process lifetime.
				// A changed config is picked up on the next service restart.
				c.Gateway.IdentityFile = identityPath
			}
		}
		u, err := websocketEndpoint(readServerURL(c, *serverURLFileFlag))
		if err != nil {
			_ = clearStateMarkers(stateDir)
			time.Sleep(reconnectDelay(failures))
			failures++
			continue
		}
		conn, _, x := websocket.DefaultDialer.Dial(u, nil)
		if x != nil {
			_ = clearStateMarkers(stateDir)
			time.Sleep(reconnectDelay(failures))
			failures++
			continue
		}
		failures = 0
		run(conn, id, pub, priv, stateDir)
		conn.Close()
		_ = clearStateMarkers(stateDir)
		time.Sleep(time.Second)
	}
}

func run(ws *websocket.Conn, id, pub string, priv ed25519.PrivateKey, stateDir string) {
	// A previous process may have been killed before cleaning its markers.
	// Never expose that stale state while this connection is being established.
	_ = clearStateMarkers(stateDir)
	ws.SetReadLimit(4 << 20)
	_ = ws.SetReadDeadline(time.Now().Add(60 * time.Second))
	var writeMu sync.Mutex
	send := func(v any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
		err := ws.WriteJSON(v)
		_ = ws.SetWriteDeadline(time.Time{})
		return err
	}
	collector := &metricsCollector{}
	initialMetrics := collector.snapshot()
	lanIP, reportedLANCIDR := lanNetwork()
	_ = send(Register{Type: "REGISTER", GatewayID: id, PublicKey: pub, Hostname: hostname(), AgentVersion: agentVersion, KernelVersion: kernelVersion(), LANIP: lanIP, ReportedLANCIDR: reportedLANCIDR, UptimeSeconds: initialMetrics.UptimeSeconds, CPUPercent: initialMetrics.CPUPercent, MemoryTotalBytes: initialMetrics.MemoryTotalBytes, MemoryUsedBytes: initialMetrics.MemoryUsedBytes})
	streams := map[string]*stream{}
	var smu sync.Mutex
	closeStream := func(sid string, s *stream) bool {
		smu.Lock()
		current := streams[sid]
		if current == s {
			delete(streams, sid)
		}
		smu.Unlock()
		s.close()
		return current == s
	}
	bound := false
	networks := []string{}
	sendData := func(streamID string, data []byte) error {
		frame, err := encodeTunnelBinary(streamID, data)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
		err = ws.WriteMessage(websocket.BinaryMessage, frame)
		_ = ws.SetWriteDeadline(time.Time{})
		return err
	}
	readErr := make(chan error, 1)
	go func() {
		for {
			kind, payload, e := ws.ReadMessage()
			if e != nil {
				readErr <- e
				return
			}
			if kind == websocket.BinaryMessage {
				streamID, data, frameErr := decodeTunnelBinary(payload)
				if frameErr != nil {
					readErr <- frameErr
					return
				}
				smu.Lock()
				s := streams[streamID]
				smu.Unlock()
				if s != nil {
					if !s.enqueue(data) && closeStream(streamID, s) {
						_ = send(envelope{Type: "CLOSE", StreamID: streamID})
					}
				}
				continue
			}
			if kind != websocket.TextMessage {
				readErr <- errors.New("unexpected gateway control frame")
				return
			}
			var m envelope
			if json.Unmarshal(payload, &m) != nil {
				continue
			}
			switch m.Type {
			case "CHALLENGE":
				if m.Nonce == "" || len(priv) != ed25519.PrivateKeySize {
					continue
				}
				signature := ed25519.Sign(priv, proofPayload(id, m.Nonce))
				_ = send(envelope{Type: "PROOF", GatewayID: id, Nonce: m.Nonce,
					Signature: base64.StdEncoding.EncodeToString(signature)})
			case "ACK":
				bound = m.Bound
				networks = append([]string(nil), m.AllowedNetworks...)
				if bound {
					_ = writeFileAtomic(filepath.Join(stateDir, "bound"), []byte("bound\n"), 0644)
					_ = os.Chmod(filepath.Join(stateDir, "bound"), 0644)
				} else {
					_ = os.Remove(filepath.Join(stateDir, "bound"))
				}
				// A successful REGISTER/ACK exchange is the connection contract;
				// the TCP handshake alone is not sufficient for the UI to report
				// "connected".  Write this last so it never accompanies stale
				// binding state.
				_ = writeFileAtomic(filepath.Join(stateDir, "connected"), []byte("connected\n"), 0644)
				_ = ws.SetReadDeadline(time.Now().Add(60 * time.Second))
			case "PING":
				_ = send(envelope{Type: "PONG", GatewayID: id})
			case "SCAN":
				if !bound {
					_ = send(envelope{Type: "SCAN_ERROR", TaskID: m.TaskID, Error: "gateway is not bound"})
					continue
				}
				targets := networks
				if strings.TrimSpace(m.Scope) != "" {
					// The server may narrow a scan only to a network that has already
					// been approved for this bound gateway.  It cannot expand scope.
					allowed := allowedScanScope(m.Scope, networks)
					if !allowed {
						_ = send(envelope{Type: "SCAN_ERROR", TaskID: m.TaskID, Error: "scan scope is not an allowed network"})
						continue
					}
					targets = []string{m.Scope}
				}
				go scanNetwork(m.TaskID, targets, m.Ports, send)
			case "DIAG":
				if !bound {
					_ = send(envelope{Type: "DIAG_RESULT", TaskID: m.TaskID, Error: "gateway is not bound"})
					continue
				}
				host := m.Host
				ip := net.ParseIP(host)
				diagnosticType := strings.ToLower(strings.TrimSpace(m.DiagnosticType))
				if diagnosticType == "" {
					diagnosticType = "tcp" // compatibility with pre-ICMP servers
				}
				validType := diagnosticType == "tcp" || diagnosticType == "icmp"
				validPort := diagnosticType == "icmp" || (m.Port >= 1 && m.Port <= 65535)
				// ICMP currently supports IPv4 only. Rejecting IPv6 here prevents a
				// misleading TCP fallback or a false-negative "offline" result.
				if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || !allowedIP(host, networks) || !validType || !validPort || (diagnosticType == "icmp" && ip.To4() == nil) {
					_ = send(envelope{Type: "DIAG_RESULT", TaskID: m.TaskID, Host: host, Port: m.Port, Error: "target outside allowed networks"})
					continue
				}
				go func(task, target string, port int, kind string) {
					started := time.Now()
					if kind == "icmp" {
						open, diagnosticError := probeICMPDiagnostic(target, 3*time.Second)
						_ = send(envelope{Type: "DIAG_RESULT", TaskID: task, Host: target, DiagnosticType: kind, Open: open, DurationMS: time.Since(started).Milliseconds(), Error: diagnosticError})
						return
					}
					conn, err := net.DialTimeout("tcp", net.JoinHostPort(target, strconv.Itoa(port)), 3*time.Second)
					result := envelope{Type: "DIAG_RESULT", TaskID: task, Host: target, Port: port, DiagnosticType: kind, Open: err == nil, DurationMS: time.Since(started).Milliseconds()}
					if err != nil {
						result.Error = err.Error()
					} else {
						_ = conn.Close()
					}
					_ = send(result)
				}(m.TaskID, ip.String(), m.Port, diagnosticType)
			case "OPEN":
				host := m.Host
				if host == "" {
					host = m.Target
				}
				if !bound {
					_ = send(envelope{Type: "OPEN_ERROR", StreamID: m.StreamID, Error: "gateway is not bound"})
					continue
				}
				// gateway_self is a server-created, narrowly scoped operation.
				// It must never make loopback available to ordinary tunnel opens.
				terminalConfig := m.TargetType == "terminal_config"
				if terminalConfig && (m.Host != "" || m.Target != "" || m.Port != 0) {
					_ = send(envelope{Type: "OPEN_ERROR", StreamID: m.StreamID, Error: "terminal config target must not specify host or port"})
					continue
				}
				gatewaySelf := m.TargetType == "gateway_self"
				if gatewaySelf && (host != "127.0.0.1" || m.Port != 22) {
					_ = send(envelope{Type: "OPEN_ERROR", StreamID: m.StreamID, Error: "invalid gateway self target"})
					continue
				}
				var cc net.Conn
				var e error
				if terminalConfig {
					cc, e = net.DialTimeout("unix", "/run/screen-terminal-control/agent.sock", 10*time.Second)
				} else {
					ip := net.ParseIP(host)
					if ip == nil {
						ips, _ := net.LookupIP(host)
						if len(ips) > 0 {
							ip = ips[0]
							host = ip.String()
						}
					}
					if ip == nil || (!gatewaySelf && (ip.IsLoopback() || !allowedIP(host, networks))) {
						_ = send(envelope{Type: "OPEN_ERROR", StreamID: m.StreamID, Error: "target outside allowed networks"})
						continue
					}
					if m.Port < 1 || m.Port > 65535 {
						_ = send(envelope{Type: "OPEN_ERROR", StreamID: m.StreamID, Error: "invalid port"})
						continue
					}
					cc, e = net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(m.Port)), 10*time.Second)
				}
				if e != nil {
					_ = send(envelope{Type: "OPEN_ERROR", StreamID: m.StreamID, Error: e.Error()})
					continue
				}
				smu.Lock()
				s := newStream(cc)
				previous := streams[m.StreamID]
				streams[m.StreamID] = s
				smu.Unlock()
				if previous != nil {
					previous.close()
				}
				_ = send(envelope{Type: "OPEN_OK", StreamID: m.StreamID})
				go func(sid string, s *stream) {
					for {
						select {
						case <-s.done:
							return
						case data := <-s.outbound:
							s.dequeue(data)
							_ = s.conn.SetWriteDeadline(time.Now().Add(streamWriteDeadline))
							n, err := s.conn.Write(data)
							if err != nil || n != len(data) {
								if closeStream(sid, s) {
									_ = send(envelope{Type: "CLOSE", StreamID: sid})
								}
								return
							}
							_ = s.conn.SetWriteDeadline(time.Time{})
						}
					}
				}(m.StreamID, s)
				go func(sid string, s *stream) {
					buf := make([]byte, 32*1024)
					for {
						n, e := s.conn.Read(buf)
						if n > 0 {
							_ = sendData(sid, buf[:n])
						}
						if e != nil {
							if closeStream(sid, s) {
								_ = send(envelope{Type: "CLOSE", StreamID: sid})
							}
							return
						}
					}
				}(m.StreamID, s)
			case "DATA":
				readErr <- errors.New("JSON tunnel data frames are not supported")
				return
			case "CLOSE":
				smu.Lock()
				s := streams[m.StreamID]
				if s != nil {
					delete(streams, m.StreamID)
				}
				smu.Unlock()
				if s != nil {
					s.close()
				}
			}
		}
	}()
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			metrics := collector.snapshot()
			_, reportedLANCIDR := lanNetwork()
			_ = send(envelope{Type: "HEARTBEAT", GatewayID: id, ReportedLANCIDR: reportedLANCIDR, UptimeSeconds: metrics.UptimeSeconds, CPUPercent: metrics.CPUPercent, MemoryTotalBytes: metrics.MemoryTotalBytes, MemoryUsedBytes: metrics.MemoryUsedBytes})
		case <-readErr:
			smu.Lock()
			remaining := streams
			streams = map[string]*stream{}
			smu.Unlock()
			for _, s := range remaining {
				s.close()
			}
			_ = clearStateMarkers(stateDir)
			return
		}
	}
}

var defaultScanPorts = []int{80, 443, 22, 8080, 8443, 8000, 8888, 554, 3389}

// normalizedScanPorts is defensive because the Agent must not trust a server
// frame to create an unbounded or invalid LAN scan. An empty list uses the
// standard device-service port set.
func normalizedScanPorts(input []int) []int {
	if len(input) == 0 {
		return append([]int(nil), defaultScanPorts...)
	}
	seen := map[int]bool{}
	ports := make([]int, 0, len(input))
	for _, port := range input {
		if port < 1 || port > 65535 || seen[port] {
			continue
		}
		seen[port] = true
		ports = append(ports, port)
		if len(ports) == 32 {
			break
		}
	}
	if len(ports) == 0 {
		return append([]int(nil), defaultScanPorts...)
	}
	return ports
}

func startScanWorkers(hosts <-chan string, workers int, scan func(string)) func() {
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for host := range hosts {
				scan(host)
			}
		}()
	}
	return wg.Wait
}

func scanNetwork(task string, networks []string, requestedPorts []int, send func(any) error) {
	ports := normalizedScanPorts(requestedPorts)
	results := []ScanResult{}
	var mu sync.Mutex
	const scanWorkers = 128
	hosts := make(chan string, scanWorkers)
	waitWorkers := startScanWorkers(hosts, scanWorkers, func(host string) {
		if probeICMP(host, 200*time.Millisecond) {
			mu.Lock()
			results = append(results, ScanResult{IP: host, Reachable: true, Protocol: "icmp"})
			mu.Unlock()
		}
		for _, p := range ports {
			c, e := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(p)), 250*time.Millisecond)
			if e != nil {
				continue
			}
			result := ScanResult{IP: host, Port: p, Open: true}
			if isWebProbePort(p) {
				_ = c.Close()
				result = probeWeb(host, p)
				result.IP, result.Port, result.Open = host, p, true
			} else if p == 22 {
				result.SSHBanner = probeSSHBanner(c)
			} else {
				_ = c.Close()
			}
			mu.Lock()
			results = append(results, result)
			mu.Unlock()
		}
	})
	for _, n := range networks {
		_, ipnet, e := net.ParseCIDR(strings.TrimSpace(n))
		if e != nil {
			continue
		}
		ones, bits := ipnet.Mask.Size()
		if bits != 32 || ones < 16 {
			continue
		}
		broadcast := make(net.IP, len(ipnet.IP))
		for i := range ipnet.IP {
			broadcast[i] = ipnet.IP[i] | ^ipnet.Mask[i]
		}
		ip := append(net.IP(nil), ipnet.IP...)
		for ; ipnet.Contains(ip); incIP(ip) {
			// /31 and /32 are explicit point-to-point or single-host scan
			// scopes, so both/all of their addresses are valid targets. For a
			// conventional IPv4 network, omit only its network and broadcast
			// addresses.
			if ones < 31 && (ip.Equal(ipnet.IP) || ip.Equal(broadcast)) {
				continue
			}
			host := ip.String()
			hosts <- host
		}
	}
	close(hosts)
	waitWorkers()
	arps := arpTable()
	for i := range results {
		results[i].MAC = arps[results[i].IP]
	}
	_ = send(envelope{Type: "SCAN_RESULT", TaskID: task, Results: results})
}

// probeICMP attempts one ICMP echo request without relying on an external
// ping executable. Some devices deliberately block ICMP, therefore failure is
// advisory and callers must still perform TCP service probes. Linux grants the
// installed root-owned Agent CAP_NET_RAW by default; if a deployment removes
// that capability this function simply returns false rather than failing a
// scan.
func probeICMP(host string, timeout time.Duration) bool {
	ok, _ := probeICMPDiagnostic(host, timeout)
	return ok
}

// probeICMPDiagnostic sends one IPv4 echo request and accepts only the echo
// reply from the requested address with this process' ID and sequence. A
// timeout means ICMP was not answered; it does not establish device state.
func probeICMPDiagnostic(host string, timeout time.Duration) (bool, string) {
	ip := net.ParseIP(host)
	if ip == nil || ip.To4() == nil {
		return false, "ICMP 仅支持 IPv4 地址"
	}
	conn, err := icmp.ListenPacket("ip4:icmp", "0.0.0.0")
	if err != nil {
		return false, "ICMP 原始套接字不可用：" + err.Error()
	}
	defer conn.Close()
	sequence := int(icmpSequence.Add(1) & 0xffff)
	id := os.Getpid() & 0xffff
	message := icmp.Message{Type: ipv4.ICMPTypeEcho, Body: &icmp.Echo{ID: id, Seq: sequence, Data: []byte("canteen-agent")}}
	payload, err := message.Marshal(nil)
	if err != nil {
		return false, "ICMP 请求编码失败"
	}
	if _, err = conn.WriteTo(payload, &net.IPAddr{IP: ip}); err != nil {
		return false, "ICMP 请求发送失败：" + err.Error()
	}
	if err = conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return false, "ICMP 超时设置失败"
	}
	buffer := make([]byte, 1500)
	for {
		n, source, err := conn.ReadFrom(buffer)
		if err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) {
				return false, "ICMP 未收到响应（设备可能禁用 Ping，并不代表设备离线）"
			}
			return false, "ICMP 接收失败：" + err.Error()
		}
		sourceIP, ok := source.(*net.IPAddr)
		if !ok || !sourceIP.IP.Equal(ip) {
			continue
		}
		reply, err := icmp.ParseMessage(1, buffer[:n])
		if err != nil || reply.Type != ipv4.ICMPTypeEchoReply {
			continue
		}
		echo, ok := reply.Body.(*icmp.Echo)
		if ok && echo.ID == id && echo.Seq == sequence {
			return true, ""
		}
	}
}

// arpTable reads the kernel neighbour table populated by the TCP probes above.
// It avoids invoking external tools and returns only validated Ethernet MACs.
func arpTable() map[string]string {
	out := map[string]string{}
	b, err := os.ReadFile("/proc/net/arp")
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(b), "\n")[1:] {
		f := strings.Fields(line)
		if len(f) < 4 || net.ParseIP(f[0]) == nil {
			continue
		}
		parts := strings.Split(f[3], ":")
		if len(parts) != 6 || f[3] == "00:00:00:00:00:00" {
			continue
		}
		out[f[0]] = strings.ToLower(f[3])
	}
	return out
}
func isWebProbePort(port int) bool {
	switch port {
	case 80, 443, 8080, 8443, 8000, 8888:
		return true
	}
	return false
}

func probeWeb(host string, port int) ScanResult {
	scheme := "http"
	if port == 443 || port == 8443 {
		scheme = "https"
	}
	return probeWebWithScheme(host, port, scheme)
}

func probeWebWithScheme(host string, port int, scheme string) ScanResult {
	result := ScanResult{Protocol: scheme}
	transport := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 250 * time.Millisecond}).DialContext,
		TLSClientConfig:     &tls.Config{InsecureSkipVerify: true}, // Discovery records certificate metadata; it does not authenticate a device.
		TLSHandshakeTimeout: 350 * time.Millisecond,
		DisableKeepAlives:   true,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 700 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, scheme+"://"+net.JoinHostPort(host, strconv.Itoa(port))+"/", nil)
	if err != nil {
		return result
	}
	request.Header.Set("Range", "bytes=0-65535")
	response, err := client.Do(request)
	if err != nil {
		return result
	}
	defer response.Body.Close()
	result.Status = strconv.Itoa(response.StatusCode)
	result.HTTPServer = truncateScanText(response.Header.Get("Server"), 256)
	result.RedirectLocation = truncateScanText(response.Header.Get("Location"), 1024)
	if response.TLS != nil && len(response.TLS.PeerCertificates) > 0 {
		result.HTTPSCertSubject = truncateScanText(response.TLS.PeerCertificates[0].Subject.String(), 1024)
	}
	if strings.Contains(strings.ToLower(response.Header.Get("Content-Type")), "html") {
		result.HTTPTitle = extractHTMLTitle(io.LimitReader(response.Body, 64<<10))
	}
	return result
}

func probeSSHBanner(c net.Conn) string {
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(350 * time.Millisecond))
	line, err := bufio.NewReader(io.LimitReader(c, 512)).ReadString('\n')
	if err != nil {
		return ""
	}
	return truncateScanText(strings.TrimSpace(line), 512)
}

func extractHTMLTitle(source io.Reader) string {
	z := html.NewTokenizer(source)
	for {
		typ := z.Next()
		if typ == html.ErrorToken {
			return ""
		}
		if typ == html.StartTagToken && strings.EqualFold(z.Token().Data, "title") {
			if z.Next() == html.TextToken {
				return truncateScanText(strings.Join(strings.Fields(z.Token().Data), " "), 512)
			}
			return ""
		}
	}
}

func truncateScanText(value string, max int) string {
	value = strings.TrimSpace(value)
	if len(value) > max {
		return value[:max]
	}
	return value
}
func incIP(ip net.IP) {
	for j := len(ip) - 1; j >= 0; j-- {
		ip[j]++
		if ip[j] > 0 {
			break
		}
	}
}
