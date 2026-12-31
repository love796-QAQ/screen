package main

// The Agent WebSocket carries control messages only. Remote sessions use Tailscale.
import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"example.edu/canteen-agent/internal/updates"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"example.edu/canteen-agent/internal/httpaddress"
	"github.com/gorilla/websocket"
	"golang.org/x/net/html"
	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
)

//go:embed AGENT_VERSION
var embeddedAgentVersion string

var agentVersion string

func init() {
	if agentVersion == "" {
		agentVersion = strings.TrimSpace(embeddedAgentVersion)
	}
}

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
	UpdateArch       string  `json:"updateArch,omitempty"`
	UpdateResult     string  `json:"updateResult,omitempty"`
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
	PackageID             string                     `json:"packageId,omitempty"`
	UpdateResult          string                     `json:"updateResult,omitempty"`
	Type                  string                     `json:"type"`
	GatewayID             string                     `json:"gatewayId,omitempty"`
	Host                  string                     `json:"host,omitempty"`
	Port                  int                        `json:"port,omitempty"`
	DiagnosticType        string                     `json:"diagnosticType,omitempty"`
	Bound                 bool                       `json:"bound,omitempty"`
	AllowedNetworks       []string                   `json:"allowedNetworks,omitempty"`
	Error                 string                     `json:"error,omitempty"`
	TaskID                string                     `json:"taskId,omitempty"`
	Scope                 string                     `json:"scope,omitempty"`
	Ports                 []int                      `json:"ports,omitempty"`
	Nonce                 string                     `json:"nonce,omitempty"`
	Signature             string                     `json:"signature,omitempty"`
	Results               []ScanResult               `json:"results,omitempty"`
	Open                  bool                       `json:"open,omitempty"`
	DurationMS            int64                      `json:"durationMs,omitempty"`
	UptimeSeconds         int64                      `json:"uptimeSeconds,omitempty"`
	CPUPercent            float64                    `json:"cpuPercent,omitempty"`
	MemoryTotalBytes      int64                      `json:"memoryTotalBytes,omitempty"`
	MemoryUsedBytes       int64                      `json:"memoryUsedBytes,omitempty"`
	ReportedLANCIDR       string                     `json:"reportedLanCidr,omitempty"`
	HeadscaleURL          string                     `json:"headscaleUrl,omitempty"`
	HeadscaleAuthKey      string                     `json:"headscaleAuthKey,omitempty"`
	HeadscaleNodeKey      string                     `json:"headscaleNodeKey,omitempty"`
	HeadscaleLANPrepareID string                     `json:"headscaleLanPrepareId,omitempty"`
	HeadscaleLANLocalIPv4 string                     `json:"headscaleLanLocalIPv4,omitempty"`
	LocalTCPForwards      []headscaleLocalTCPForward `json:"localTcpForwards,omitempty"`
	MeshSources           []netip.Addr               `json:"meshSources,omitempty"`
	ViaUDP                []netip.AddrPort           `json:"viaUdp,omitempty"`
	ViaRoutes             []netip.Prefix             `json:"viaRoutes"`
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
	return httpaddress.Server(raw)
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
	for _, name := range []string{"connected", "bound", "update-ready"} {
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
	recoverAgent := flag.Bool("recover-agent", false, "finish an interrupted gateway update")
	packageID := flag.String("install-agent", "", "install a published signed gateway update")
	versionFlag := flag.Bool("version", false, "print Agent version and exit")
	cfgPath := flag.String("config", "/etc/canteen-agent/config.json", "config path")
	stateDirFlag := flag.String("state-dir", "/var/lib/canteen-agent", "state directory")
	serverURLFileFlag := flag.String("server-url-file", "/home/screen/.config/canteen-agent/server-url", "optional server URL file")
	normalizeFlag := flag.String("normalize-server-url", "", "validate and print a server HTTP(S) URL, then exit")
	restoreHeadscale := flag.Bool("restore-headscale-shields", false, "close any managed Headscale access lease and exit")
	flag.Parse()
	if *recoverAgent {
		if err := updates.RecoverAgent(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *packageID != "" {
		if err := updates.UpdateAgent(agentVersion, *packageID); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *restoreHeadscale {
		if !restoreHeadscaleShields(*stateDirFlag) {
			os.Exit(1)
		}
		return
	}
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
	if !restoreHeadscaleShields(stateDir) {
		go retryHeadscaleRestore(stateDir)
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
	var network gatewayNetwork
	defer network.reset()
	// A stalled handshake should not consume most of the forwarding lease.
	dialer := *websocket.DefaultDialer
	dialer.HandshakeTimeout = 10 * time.Second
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
		if u != network.endpoint {
			network.reset()
			network.endpoint = u
		}
		if err != nil {
			_ = clearStateMarkers(stateDir)
			time.Sleep(reconnectDelay(failures))
			failures++
			continue
		}
		conn, _, x := dialer.Dial(u, nil)
		if x != nil {
			_ = clearStateMarkers(stateDir)
			time.Sleep(reconnectDelay(failures))
			failures++
			continue
		}
		failures = 0
		run(conn, id, pub, priv, stateDir, &network)
		conn.Close()
		_ = clearStateMarkers(stateDir)
		time.Sleep(time.Second)
	}
}

// Each binding has a separate request clock. Starting the IPN watcher does
// not mean tsnet has a usable identity or that an enrollment was sent.
type enrollmentClock struct{ sent atomic.Pointer[time.Time] }

func (c *enrollmentClock) sinceRequest() time.Duration {
	if t := c.sent.Load(); t != nil {
		return time.Since(*t)
	}
	return time.Duration(1<<63 - 1)
}

func (c *enrollmentClock) sender(ctx context.Context, send func(any) error) func(any) error {
	return func(v any) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		now := time.Now()
		c.sent.Store(&now)
		err := send(v)
		if err != nil {
			c.sent.CompareAndSwap(&now, nil)
		}
		return err
	}
}

func run(ws *websocket.Conn, id, pub string, priv ed25519.PrivateKey, stateDir string, network *gatewayNetwork) {
	// A previous process may have been killed before cleaning its markers.
	// Never expose that stale state while this connection is being established.
	_ = clearStateMarkers(stateDir)
	ws.SetReadLimit(4 << 20)
	_ = ws.SetReadDeadline(time.Now().Add(60 * time.Second))
	var writeMu sync.Mutex
	var headscaleOrigin string
	send := func(v any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
		err := ws.WriteJSON(v)
		_ = ws.SetWriteDeadline(time.Time{})
		return err
	}
	var stopWatch context.CancelFunc
	defer func() {
		if stopWatch != nil {
			stopWatch()
		}
		network.attach(nil)
	}()
	collector := &metricsCollector{}
	initialMetrics := collector.snapshot()
	lanIP, reportedLANCIDR := lanNetwork()
	_ = send(Register{Type: "REGISTER", UpdateArch: runtime.GOARCH, UpdateResult: agentUpdateResult(), GatewayID: id, PublicKey: pub, Hostname: hostname(), AgentVersion: agentVersion, KernelVersion: kernelVersion(), LANIP: lanIP, ReportedLANCIDR: reportedLANCIDR, UptimeSeconds: initialMetrics.UptimeSeconds, CPUPercent: initialMetrics.CPUPercent, MemoryTotalBytes: initialMetrics.MemoryTotalBytes, MemoryUsedBytes: initialMetrics.MemoryUsedBytes})
	bound := false
	var enrollment = new(enrollmentClock)
	var sendEnrollment func(any) error
	networks := []string{}
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		ready := &updateReadiness{path: filepath.Join(stateDir, "update-ready")}
		defer func() { ready.disconnect() }()
		for {
			kind, payload, e := ws.ReadMessage()
			if e != nil {
				return
			}
			if kind != websocket.TextMessage {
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
				if !bound {
					ready = ready.invalidate()
				}
				// With no enrollment configured the bound management ACK is
				// the final handshake. A malformed URL must not bypass enrollment.
				if _, secure := ws.UnderlyingConn().(*tls.Conn); secure && m.GatewayID == id && standaloneUpdateReady(bound, m.HeadscaleURL) {
					ready.mark()
				}
				origin := ""
				if bound {
					origin = configuredHeadscaleOrigin(ws, m.HeadscaleURL)
				}
				bindingChanged := !bound || origin != headscaleOrigin || network.origin != origin
				if bindingChanged {
					if stopWatch != nil {
						stopWatch()
						stopWatch = nil
					}
					network.bind(stateDir, origin, send)
					headscaleOrigin = origin
					enrollment = new(enrollmentClock)
					if origin != "" {
						ctx, cancel := context.WithCancel(context.Background())
						stopWatch = cancel
						sendEnrollment = enrollment.sender(ctx, send)
						go watchNodeReady(ctx, network.node, origin, sendEnrollment)
					}
				}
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
				if !bindingChanged && bound && headscaleOrigin != "" && enrollment.sinceRequest() >= 30*time.Second {
					go requestHeadscaleEnrollment(headscaleOrigin, sendEnrollment, network.node)
				}
			case "HEADSCALE_REFRESH":
				if bound && headscaleOrigin != "" && enrollment.sinceRequest() >= 2*time.Second {
					go requestHeadscaleEnrollment(headscaleOrigin, sendEnrollment, network.node)
				}
			case "HEADSCALE_ACCESS", "HEADSCALE_ACCESS_REVOKED", "HEADSCALE_LAN_PREPARE":
				if bound && network.grants != nil && (m.Type == "HEADSCALE_ACCESS_REVOKED" || enrollment.sinceRequest() < 30*time.Second) &&
					m.HeadscaleURL == headscaleOrigin && m.HeadscaleNodeKey != "" {
					if m.Type == "HEADSCALE_LAN_PREPARE" && m.HeadscaleLANPrepareID == "" {
						continue
					}
					if m.Type == "HEADSCALE_ACCESS_REVOKED" {
						ready = ready.invalidate()
					}
					select {
					case network.grants <- headscaleAccessLease{
						ready:   ready,
						NodeKey: m.HeadscaleNodeKey, Revoked: m.Type == "HEADSCALE_ACCESS_REVOKED",
						ViaRoutes: m.ViaRoutes, ViaUDP: m.ViaUDP, MeshSources: m.MeshSources, LocalTCPForwards: m.LocalTCPForwards, PrepareID: m.HeadscaleLANPrepareID,
					}:
					default:
						ready = ready.invalidate()
						fmt.Println("headscale enrollment: access lease queue is full")
						select {
						case network.failures <- struct{}{}:
						default:
						}
					}
				}
			case "HEADSCALE_REGISTERED":
				// Enrollment-only servers verify ownership but never issue access leases.
				if _, secure := ws.UnderlyingConn().(*tls.Conn); secure && bound && enrollment.sinceRequest() < 30*time.Second && headscaleOrigin != "" && m.HeadscaleURL == headscaleOrigin && m.HeadscaleNodeKey != "" && agentUpdateResult() == "running" {
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
					st := network.node.status(ctx)
					cancel()
					if st.BackendState == "Running" && st.Self != nil && st.Self.PublicKey == m.HeadscaleNodeKey {
						ready.mark()
					}
				}
			case "HEADSCALE_ENROLLMENT":
				if bound && enrollment.sinceRequest() < 30*time.Second && m.HeadscaleURL == headscaleOrigin && m.HeadscaleAuthKey != "" {
					go applyHeadscaleEnrollment(m.HeadscaleAuthKey, network.node)
				}
			case "AGENT_UPDATE":
				if _, ok := ws.UnderlyingConn().(*tls.Conn); !bound || !ok || runtime.GOOS != "linux" || len(m.PackageID) != 64 {
					continue
				}
				if _, err := hex.DecodeString(m.PackageID); err != nil {
					continue
				}
				err := exec.Command("systemd-run", "--quiet", "--no-block", "--collect", "--unit=canteen-agent-update", "--property=ExecStopPost=/usr/local/bin/canteen-agent.previous --recover-agent", "/usr/local/bin/canteen-agent", "--install-agent", m.PackageID).Run()
				if err != nil {
					_ = send(envelope{Type: "AGENT_UPDATE_STATUS", UpdateResult: "failed"})
				}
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
			_ = send(envelope{Type: "HEARTBEAT", UpdateResult: agentUpdateResult(), GatewayID: id, ReportedLANCIDR: reportedLANCIDR, UptimeSeconds: metrics.UptimeSeconds, CPUPercent: metrics.CPUPercent, MemoryTotalBytes: metrics.MemoryTotalBytes, MemoryUsedBytes: metrics.MemoryUsedBytes})
		case <-readerDone:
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

func agentUpdateResult() string {
	data, _ := os.ReadFile(updates.AgentResult)
	return string(data)
}

func standaloneUpdateReady(bound bool, advertised string) bool {
	return bound && strings.TrimSpace(advertised) == "" && strings.TrimSpace(os.Getenv("SCREEN_HEADSCALE_ENROLL_URL")) == ""
}

// A delayed lease from a closed connection must not certify a newer session.
type updateReadiness struct {
	mu     sync.Mutex
	path   string
	closed bool
}

// Invalidate before enqueueing a revocation. Older grants may still be in
// flight, so only a later grant can certify readiness again.
func (r *updateReadiness) invalidate() *updateReadiness {
	r.disconnect()
	return &updateReadiness{path: r.path}
}

func (r *updateReadiness) disconnect() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	_ = os.Remove(r.path)
}
func (r *updateReadiness) clear() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.closed {
		_ = os.Remove(r.path)
	}
}
func (r *updateReadiness) mark() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	result, _ := os.ReadFile(filepath.Join(filepath.Dir(r.path), "update-result"))
	if !r.closed && string(result) == "running" {
		_ = writeFileAtomic(r.path, []byte(agentVersion+" "+strconv.Itoa(os.Getpid())), 0600)
	}
}
