package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/gorilla/websocket"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/redis/go-redis/v9"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

type Gateway struct {
	OrganizationID   string     `json:"organizationId,omitempty"`
	CanScan          bool       `json:"canScan"`
	GatewayID        string     `json:"gatewayId"`
	PublicKey        string     `json:"publicKey"`
	Hostname         string     `json:"hostname"`
	AgentVersion     string     `json:"agentVersion"`
	KernelVersion    string     `json:"kernelVersion,omitempty"`
	LANIP            string     `json:"lanIp"`
	ReportedLANCIDR  string     `json:"reportedLanCidr,omitempty"`
	Status           string     `json:"status"`
	Name             string     `json:"name,omitempty"`
	CanteenID        *string    `json:"canteenId,omitempty"`
	LastHeartbeat    *time.Time `json:"lastHeartbeat,omitempty"`
	LastSeen         *time.Time `json:"lastSeen,omitempty"`
	Connected        bool       `json:"connected"`
	MeshPending      bool       `json:"meshPending,omitempty"`
	UptimeSeconds    int64      `json:"uptimeSeconds,omitempty"`
	CPUPercent       float64    `json:"cpuPercent,omitempty"`
	MemoryTotalBytes int64      `json:"memoryTotalBytes,omitempty"`
	MemoryUsedBytes  int64      `json:"memoryUsedBytes,omitempty"`
	AllowedNetworks  []string   `json:"allowedNetworks"`
}
type registerMessage struct {
	UpdateArch       string  `json:"updateArch"`
	UpdateResult     string  `json:"updateResult"`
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

func gatewayConnected(last *time.Time, now time.Time) bool {
	return last != nil && now.Sub(*last) <= 60*time.Second
}

type gatewayAuthMessage struct {
	Type      string `json:"type"`
	GatewayID string `json:"gatewayId,omitempty"`
	Nonce     string `json:"nonce,omitempty"`
	Signature string `json:"signature,omitempty"`
	Error     string `json:"error,omitempty"`
}
type heartbeatMessage struct {
	Type             string    `json:"type"`
	GatewayID        string    `json:"gatewayId"`
	Timestamp        time.Time `json:"timestamp"`
	UptimeSeconds    int64     `json:"uptimeSeconds,omitempty"`
	CPUPercent       float64   `json:"cpuPercent,omitempty"`
	MemoryTotalBytes int64     `json:"memoryTotalBytes,omitempty"`
	MemoryUsedBytes  int64     `json:"memoryUsedBytes,omitempty"`
	ReportedLANCIDR  string    `json:"reportedLanCidr,omitempty"`
}
type scanResultMessageResult struct {
	IP               string `json:"ip"`
	MAC              string `json:"mac"`
	Port             int    `json:"port"`
	Open             bool   `json:"open"`
	Reachable        bool   `json:"reachable"`
	Protocol         string `json:"protocol"`
	Status           string `json:"status"`
	HTTPTitle        string `json:"httpTitle"`
	HTTPServer       string `json:"httpServer"`
	RedirectLocation string `json:"redirectLocation"`
	SSHBanner        string `json:"sshBanner"`
	HTTPSCertSubject string `json:"httpsCertSubject"`
}

type scanResultMessage struct {
	Type    string                    `json:"type"`
	TaskID  string                    `json:"taskId"`
	Results []scanResultMessageResult `json:"results"`
}

// expireScans prevents a lost Agent connection or dropped SCAN_RESULT from
// leaving the management UI with an apparently running task forever. The
// budget scales with the requested scope and port count because a /16 sweep
// with timeouts legitimately runs far longer than two minutes; a fixed short
// limit used to mark long scans failed and made saveScanResult discard them.
func (a *app) expireScans(ctx context.Context) {
	if a.db == nil {
		return
	}
	_, _ = a.db.ExecContext(ctx, `UPDATE network_scan_tasks SET status='failed',finished_at=now() WHERE status='running' AND started_at < now() - make_interval(secs => GREATEST(300, LEAST(21600, CASE WHEN scope IS NULL THEN 1800 ELSE 2.0 * power(2.0, 32 - masklen(scope)) * (0.2 + GREATEST(1, COALESCE(array_length(scan_ports,1), 9)) * 0.25) / 128.0 END)))`)
}
func (a *app) expireGateways(ctx context.Context) {
	if a.db == nil {
		return
	}
	_, _ = a.db.ExecContext(ctx, `UPDATE gateways SET status='offline' WHERE status='online' AND last_heartbeat < now()-interval '60 seconds'`)
}

type agentConn struct {
	registeredAt                            time.Time
	updateArch, updateVersion, updateResult string
	ws                                      *websocket.Conn
	writeMu                                 sync.Mutex
	headscaleLAN                            headscaleLANPreparation
	lastViaRoutes                           string
	refreshPending                          bool // guarded by app.mu
}
type app struct {
	logins         loginGuard
	startedAt      time.Time
	db             *sql.DB
	redis          *redis.Client
	sshCipher      *sshCredentialCipher
	mu             sync.RWMutex
	securityMu     sync.RWMutex
	securityConfig securitySettings
	memory         map[string]*Gateway
	conns          map[string]*agentConn

	operatorTokens          map[string]loginSession
	proxyConfig             webProxyConfig
	sessionMu               sync.Mutex
	sessionUses             map[string]map[*sessionUse]struct{}
	terminalInputUses       map[*terminalInputUse]struct{}
	webLeases               map[string]*webLease
	diagnostics             map[string]diagnosticWaiter
	headscalePolicyWake     chan struct{}
	headscalePolicyMu       sync.Mutex
	browserDial             func(context.Context, browserRoute) (net.Conn, error)
	browserRoutes           browserRoutes
	headscaleAccessSnapshot *headscaleAccessSnapshot
	headscaleGatewayLeases  map[string]headscaleGatewayLease
	shareGraceUntil         time.Time
}

type agentMessage struct {
	Type      string `json:"type"`
	GatewayID string `json:"gatewayId,omitempty"`

	Host string `json:"host,omitempty"`

	TaskID         string `json:"taskId,omitempty"`
	Scope          string `json:"scope,omitempty"`
	Port           int    `json:"port,omitempty"`
	DiagnosticType string `json:"diagnosticType,omitempty"`

	Bound           bool     `json:"bound,omitempty"`
	AllowedNetworks []string `json:"allowedNetworks,omitempty"`
	Error           string   `json:"error,omitempty"`
	Open            bool     `json:"open,omitempty"`
	DurationMS      int64    `json:"durationMs,omitempty"`
	Ports           []int    `json:"ports,omitempty"`
}

func newRequestID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func writeJSONAgent(c *agentConn, v any) error {
	if c == nil || c.ws == nil {
		return errors.New("agent connection is unavailable")
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
	err := c.ws.WriteJSON(v)
	if err != nil {
		_ = c.ws.Close()
	}
	return err
}

func env(k, f string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return f
}
func jsonOut(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
func main() {
	check := len(os.Args) == 2 && os.Args[1] == "--check-headscale"
	if check || os.Getenv("SCREEN_REQUIRE_MESH") == "true" {
		if err := checkMeshDeployment(check); err != nil {
			log.Fatal(err)
		}
		if check {
			return
		}
	}
	ctx := context.Background()
	a := &app{startedAt: time.Now(), memory: map[string]*Gateway{}, conns: map[string]*agentConn{}, operatorTokens: map[string]loginSession{}, diagnostics: map[string]diagnosticWaiter{}}
	var cipherErr error
	a.sshCipher, cipherErr = newSSHCredentialCipher()
	if cipherErr != nil {
		log.Fatal(cipherErr)
	}
	var err error
	a.proxyConfig, err = readWebProxyConfig()
	if err != nil {
		log.Fatal(err)
	}
	if d := strings.TrimSpace(os.Getenv("DATABASE_URL")); d != "" {
		db, e := sql.Open("pgx", d)
		if e == nil {
			db.SetMaxOpenConns(20)
			db.SetMaxIdleConns(5)
			for attempt := 0; attempt < 15; attempt++ {
				if e = db.PingContext(ctx); e == nil {
					break
				}
				log.Printf("postgres not ready (attempt %d/15): %v", attempt+1, e)
				time.Sleep(2 * time.Second)
			}
			if e == nil {
				a.db = db
				if err := migrate(ctx, db); err != nil {
					log.Fatalf("database migration failed: %v", err)
				}
				for _, q := range []string{`CREATE INDEX IF NOT EXISTS idx_gateways_status ON gateways(status)`, `CREATE INDEX IF NOT EXISTS idx_devices_gateway_ip ON devices(gateway_id,current_ip,web_port)`, `CREATE INDEX IF NOT EXISTS idx_scan_tasks_gateway_created ON network_scan_tasks(gateway_id,created_at DESC)`, `CREATE INDEX IF NOT EXISTS idx_sessions_status_expiry ON remote_sessions(status,expires_at)`, `CREATE INDEX IF NOT EXISTS idx_audit_created ON audit_logs(created_at DESC)`} {
					if _, x := db.ExecContext(ctx, q); x != nil {
						log.Printf("index migration: %v", x)
					}
				}
				log.Println("postgres connected")
			} else {
				db.Close()
				log.Fatalf("configured postgres unavailable: %v", e)
			}
		} else {
			log.Fatalf("invalid database configuration: %v", e)
		}
	}
	a.bootstrapAdmin(ctx)
	if err := a.loadSecuritySettings(ctx); err != nil {
		log.Fatalf("load platform security settings: %v", err)
	}
	if a.db != nil {
		go a.refreshSecuritySettings(ctx, 5*time.Second)
	}
	if u := os.Getenv("REDIS_URL"); u != "" {
		if o, e := redis.ParseURL(u); e == nil {
			a.redis = redis.NewClient(o)
			if e = a.redis.Ping(ctx).Err(); e != nil {
				log.Printf("redis unavailable: %v", e)
			}
		}
	}
	mux := a.managementRoutes()
	if a.db != nil {
		a.headscalePolicyWake = make(chan struct{}, 1)
		go a.runHeadscaleClientPolicySync(context.Background())
		go func() {
			t := time.NewTicker(time.Second)
			defer t.Stop()
			for range t.C {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				a.revalidateTerminalInputs(ctx)
				a.expireSessions(ctx)
				a.revalidateActiveSessions(ctx)
				cancel()
			}
		}()
		go func() {
			t := time.NewTicker(time.Minute)
			defer t.Stop()
			for range t.C {
				a.pruneLoginTokens()
				a.expireScans(context.Background())
				a.expireGateways(context.Background())
				if _, err := a.purgeTenantTrash(context.Background()); err != nil {
					log.Printf("tenant trash purge: %v", err)
				}
			}
		}()
	}
	log.Printf("listening on %s", env("LISTEN_ADDR", ":18080"))
	cert, key := os.Getenv("TLS_CERT_FILE"), os.Getenv("TLS_KEY_FILE")
	if (cert == "") != (key == "") {
		log.Fatal("TLS_CERT_FILE and TLS_KEY_FILE must be configured together")
	}
	server := &http.Server{Addr: env("LISTEN_ADDR", ":18080"), Handler: a.routeWebProxy(managementWriteOriginGuard(mux)), ReadHeaderTimeout: 10 * time.Second, MaxHeaderBytes: 1 << 20}
	if cert != "" {
		log.Fatal(server.ListenAndServeTLS(cert, key))
	}
	log.Fatal(server.ListenAndServe())
}
