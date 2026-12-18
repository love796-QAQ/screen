package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

type headscaleEnrollmentRequest struct {
	Type                          string `json:"type"`
	HeadscaleURL                  string `json:"headscaleUrl"`
	HeadscaleUserspace            bool   `json:"headscaleUserspace,omitempty"`
	MayIssue                      bool   `json:"mayIssue"`
	HeadscaleMachineKey           string `json:"headscaleMachineKey,omitempty"`
	HeadscaleLocalNodeKey         string `json:"headscaleLocalNodeKey,omitempty"`
	HeadscaleLocalIdentityChecked bool   `json:"headscaleLocalIdentityChecked,omitempty"`
	HeadscaleNodeKey              string `json:"headscaleNodeKey,omitempty"`
}

var headscaleConfigWarning sync.Once

func configuredHeadscaleOrigin(ws *websocket.Conn, advertised string) string {
	if runtime.GOOS != "linux" {
		return ""
	}
	if _, ok := ws.UnderlyingConn().(*tls.Conn); !ok {
		return ""
	}
	origin := strings.TrimSpace(os.Getenv("SCREEN_HEADSCALE_ENROLL_URL"))
	if origin == "" {
		origin = strings.TrimSpace(advertised)
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.ForceQuery || u.RawQuery != "" || strings.Contains(origin, "#") ||
		u.RawPath != "" || (u.Path != "" && u.Path != "/") {
		return ""
	}
	return strings.TrimSuffix(origin, "/")
}

type headscaleLocalStatus struct {
	BackendState string
	HaveNodeKey  bool
	Self         *struct {
		PublicKey    string
		TailscaleIPs []netip.Addr
		ID           string
	}
}

func requestHeadscaleEnrollment(origin string, send func(any) error, e *embeddedHeadscale) {
	if len(headscaleLogin) != 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st := e.status(ctx)
	request := headscaleEnrollmentRequest{Type: "HEADSCALE_ENROLL", HeadscaleURL: origin, HeadscaleUserspace: true}
	switch {
	case st.BackendState == "NeedsLogin" && (st.Self == nil || st.Self.ID == ""):
		if st.Self != nil {
			request.HeadscaleLocalNodeKey = st.Self.PublicKey
		}
		request.HeadscaleLocalIdentityChecked = true
		request.MayIssue = !st.HaveNodeKey && request.HeadscaleLocalNodeKey == ""
		request.HeadscaleMachineKey = e.machinePublicKey()
		if request.HeadscaleMachineKey == "" {
			return
		}
	case st.BackendState == "Running" && st.Self != nil && st.Self.PublicKey != "":
		request.HeadscaleNodeKey = st.Self.PublicKey
	default:
		return
	}
	if len(headscaleLogin) == 0 {
		_ = send(request)
	}
}

var headscaleLogin = make(chan struct{}, 1)

func applyHeadscaleEnrollment(key string, e *embeddedHeadscale) {
	select {
	case headscaleLogin <- struct{}{}:
		defer func() { <-headscaleLogin }()
	default:
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	e.enroll(ctx, key)
}

func maintainHeadscaleAccess(ctx context.Context, userspace *embeddedHeadscale, grants <-chan headscaleAccessLease, failures chan struct{}, acknowledge func(string, string, string), notifyFailure func()) {
	lease := time.NewTimer(0)
	defer lease.Stop()
	relays := make(headscaleLANRelays)
	interfaceCheck := time.NewTicker(5 * time.Second)
	defer interfaceCheck.Stop()
	invalidate := func() {
		select {
		case failures <- struct{}{}:
		default:
		}
	}
	stop := func() { userspace.stopVia(); relays.close(); lease.Stop() }
	defer stop()
	failAccess := func() {
		stop()
		for range len(grants) {
			<-grants
		}
		notifyFailure()
	}
	lease.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-failures:
			failAccess()
		case <-interfaceCheck.C:
			if !relays.interfacesCurrent() {
				failAccess()
			}
		case <-lease.C:
			failAccess()
		case grant := <-grants:
			select {
			case <-failures:
				failAccess()
				continue
			default:
			}
			if grant.Revoked {
				stop()
				continue
			}
			prefCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			forwards := grant.LocalTCPForwards
			local := headscaleStatusIPv4(userspace.status(prefCtx), grant.NodeKey)
			if grant.PrepareID != "" {
				if local.IsValid() &&
					len(relays.prepareWithListener(prefCtx, local, forwards, invalidate, userspace.listen)) == len(forwards) {
					acknowledge(grant.PrepareID, grant.NodeKey, local.String())
					if !userspace.via.active() {
						lease.Reset(90 * time.Second)
					}
				} else {
					failAccess()
				}
				cancel()
				continue
			}
			enabled := local.IsValid() && relays.interfacesCurrent()
			if enabled {
				enabled = userspace.setVia(ctx, prefCtx, grant.ViaRoutes, grant.ViaUDP, grant.MeshSources, invalidate)
				relays.prune(forwards)
				enabled = enabled && len(relays.prepareWithListener(prefCtx, local, forwards, invalidate, userspace.listen)) == len(forwards)
			}
			if enabled {

				relays.renew(ctx, local, forwards)
				if agentUpdateResult() == "running" {
					_ = writeFileAtomic("/var/lib/canteen-agent/update-ready", []byte(agentVersion+" "+strconv.Itoa(os.Getpid())), 0600)
				}
				lease.Reset(90 * time.Second)
			} else {
				failAccess()
			}
			cancel()
		}
	}
}

func headscaleStatusIPv4(status headscaleLocalStatus, key string) netip.Addr {
	if status.BackendState == "Running" && status.Self != nil && status.Self.PublicKey == key {
		for _, addr := range status.Self.TailscaleIPs {
			if tailscaleIPv4Range.Contains(addr) {
				return addr
			}
		}
	}
	return netip.Addr{}
}

var headscalePrefsMu sync.Mutex

func headscaleAccessMarker(stateDir string) string {
	return filepath.Join(stateDir, "headscale-access-origin")
}

// Upgrade cleanup only: restore the old daemon if an earlier build left it open.
func restoreHeadscaleShields(stateDir string) bool {
	headscalePrefsMu.Lock()
	defer headscalePrefsMu.Unlock()
	marker := headscaleAccessMarker(stateDir)
	origin, err := os.ReadFile(marker)
	if os.IsNotExist(err) {
		return true
	}
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	prefs, ok := readHeadscalePrefs(ctx)
	if !ok {
		return false
	}
	if strings.TrimSuffix(prefs.ControlURL, "/") == string(origin) && !prefs.ShieldsUp && exec.CommandContext(ctx, "tailscale", "set", "--shields-up=true").Run() != nil {
		return false
	}
	err = os.Remove(marker)
	return err == nil || os.IsNotExist(err)
}

func retryHeadscaleRestore(stateDir string) {
	for !restoreHeadscaleShields(stateDir) {
		time.Sleep(5 * time.Second)
	}
}

type headscalePrefs struct {
	ControlURL string
	ShieldsUp  bool
}

func readHeadscalePrefs(ctx context.Context) (headscalePrefs, bool) {
	out, err := exec.CommandContext(ctx, "tailscale", "debug", "prefs").Output()
	var prefs headscalePrefs
	if err != nil || json.Unmarshal(out, &prefs) != nil {
		return headscalePrefs{}, false
	}
	return prefs, true
}
