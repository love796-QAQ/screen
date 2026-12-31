package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"

	"net/netip"
	"os"
	"sort"
	"time"
)

type headscaleLocalTCPForward struct {
	ManagementIP netip.Addr   `json:"managementIp,omitempty"`
	Port         int          `json:"port"`
	Sources      []netip.Addr `json:"sources,omitempty"`
}

func headscaleOption(name string, fallback bool) bool {
	if value := os.Getenv(name); value != "" {
		return value == "true"
	}
	return fallback
}

func headscaleUserspaceEnabled() bool {
	return headscaleOption("HEADSCALE_USERSPACE_EXPERIMENTAL", headscaleEnrollmentEnabled() && headscaleClientPolicyEnabled())
}

// Protected by app.mu. A replacement connection starts with no ready ports.
type headscaleLANPreparation struct {
	userspace    bool
	id           string
	localPending []headscaleLocalTCPForward
	localReady   map[int]bool
	readyUntil   map[int]time.Time
	address      netip.Addr
}

// Only ports included in an actually delivered, verified access lease may
// survive a WebSocket interruption. This deadline never moves on disconnect.
type headscaleGatewayLease struct {
	targetID, targetKey string
	address             netip.Addr
	ports               map[int]bool
	sources             map[int]map[headscaleGatewaySource]bool
	sentAt, until       time.Time
}

func (a *app) recordHeadscaleGatewayLease(gatewayID string, conn *agentConn, result headscaleEnrollment) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.conns[gatewayID] != conn {
		return
	}
	if result.Type == "HEADSCALE_ACCESS_REVOKED" {
		delete(a.headscaleGatewayLeases, gatewayID)
		return
	}
	access := result.access
	if result.Type != "HEADSCALE_ACCESS" || access == nil || a.headscaleAccessSnapshot == nil ||
		a.headscaleAccessSnapshot.gateways[gatewayID] != access {
		return
	}
	if len(result.LocalTCPForwards) == 0 {
		delete(a.headscaleGatewayLeases, gatewayID)
		return
	}
	now := time.Now()
	lease := headscaleGatewayLease{sentAt: now, targetID: access.targetID, targetKey: access.targetKey,
		address: access.targetIP, ports: make(map[int]bool), sources: make(map[int]map[headscaleGatewaySource]bool), until: now.Add(90 * time.Second)}
	for _, forward := range result.LocalTCPForwards {
		lease.ports[forward.Port] = true
		lease.sources[forward.Port] = make(map[headscaleGatewaySource]bool)
		for source := range access.sources[forward.Port] {
			lease.sources[forward.Port][source] = true
		}
		if conn.headscaleLAN.readyUntil != nil {
			conn.headscaleLAN.readyUntil[forward.Port] = lease.until
		}
	}
	if a.headscaleGatewayLeases == nil {
		a.headscaleGatewayLeases = make(map[string]headscaleGatewayLease)
	}
	a.headscaleGatewayLeases[gatewayID] = lease
}

func headscaleLANEnabled() bool {
	return headscaleUserspaceEnabled() && headscaleClientPolicyEnabled() && headscaleOption("HEADSCALE_LAN_EXPERIMENTAL", headscaleEnrollmentEnabled())
}

func (a *app) headscaleLocalReadyAddress(grant headscalePolicyGrant) netip.Addr {
	a.mu.RLock()
	defer a.mu.RUnlock()
	conn := a.conns[grant.GatewayID]
	if conn != nil && conn.headscaleLAN.userspace && conn.headscaleLAN.localReady[grant.Port] &&
		time.Now().Before(conn.headscaleLAN.readyUntil[grant.Port]) {
		return conn.headscaleLAN.address
	}
	lease, ok := a.headscaleGatewayLeases[grant.GatewayID]
	if ok && time.Now().Before(lease.until) && lease.ports[grant.Port] &&
		lease.sources[grant.Port][headscaleGatewaySource{grant.SourceID, grant.SourceKey}] &&
		grant.TargetID == lease.targetID && grant.TargetKey == lease.targetKey {
		return lease.address
	}
	return netip.Addr{}
}

func (a *app) prepareHeadscaleLAN(ctx context.Context, gatewayID string, conn *agentConn, result headscaleEnrollment, userspace bool) {
	userspaceMode := headscaleUserspaceEnabled()
	if userspaceMode && !userspace {
		return
	}
	var localForwards []headscaleLocalTCPForward
	if userspaceMode {
		localGrants, err := a.headscalePolicyGrants(ctx, result.HeadscaleURL, browserAutoNode())
		if err != nil {
			return
		}
		ports := make(map[int]bool)
		for _, grant := range localGrants {
			if grant.GatewayID != gatewayID || !grant.validPort() || ports[grant.Port] || a.headscaleLocalReadyAddress(grant).IsValid() {
				continue
			}
			allowed, err := a.tenantGatewayAllowed(ctx, grant.UserID, grant.GatewayID, grant.Permission)
			if err != nil {
				return
			}
			if allowed {
				ports[grant.Port] = true
				localForwards = append(localForwards, headscaleLocalTCPForward{Port: grant.Port})
			}
		}
		sort.Slice(localForwards, func(i, j int) bool { return localForwards[i].Port < localForwards[j].Port })
	}
	if len(localForwards) == 0 {
		return
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return
	}
	id := hex.EncodeToString(nonce[:])
	a.mu.Lock()
	if a.conns[gatewayID] != conn {
		a.mu.Unlock()
		return
	}
	if conn.headscaleLAN.userspace != userspaceMode {
		conn.headscaleLAN = headscaleLANPreparation{userspace: userspaceMode}
	}
	conn.headscaleLAN.id = id
	conn.headscaleLAN.localPending = localForwards
	a.mu.Unlock()
	_ = writeJSONAgent(conn, struct {
		Type          string                     `json:"type"`
		URL           string                     `json:"headscaleUrl"`
		NodeKey       string                     `json:"headscaleNodeKey"`
		ID            string                     `json:"headscaleLanPrepareId"`
		LocalForwards []headscaleLocalTCPForward `json:"localTcpForwards,omitempty"`
	}{"HEADSCALE_LAN_PREPARE", result.HeadscaleURL, result.HeadscaleNodeKey, id, localForwards})
}

func (a *app) confirmHeadscaleLAN(gatewayID string, conn *agentConn, id, localIPv4 string) bool {
	addr, err := netip.ParseAddr(localIPv4)
	if err != nil || !netip.MustParsePrefix("100.64.0.0/10").Contains(addr) {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if id == "" || a.conns[gatewayID] != conn || conn.headscaleLAN.id != id ||
		(headscaleUserspaceEnabled() && !conn.headscaleLAN.userspace) {
		return false
	}
	if conn.headscaleLAN.localReady == nil || conn.headscaleLAN.address != addr {
		conn.headscaleLAN.localReady = make(map[int]bool)
		conn.headscaleLAN.readyUntil = make(map[int]time.Time)
	}
	if conn.headscaleLAN.readyUntil == nil {
		conn.headscaleLAN.readyUntil = make(map[int]time.Time)
	}
	conn.headscaleLAN.address = addr
	for _, forward := range conn.headscaleLAN.localPending {
		conn.headscaleLAN.localReady[forward.Port] = true
		conn.headscaleLAN.readyUntil[forward.Port] = time.Now().Add(90 * time.Second)
	}
	conn.headscaleLAN.localPending = nil
	conn.headscaleLAN.id = ""
	return true
}

func (a *app) clearHeadscaleLAN(gatewayID string, conn *agentConn) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.conns[gatewayID] != conn {
		return false
	}
	hadReadyPorts := len(conn.headscaleLAN.localReady) != 0
	_, hadLease := a.headscaleGatewayLeases[gatewayID]
	delete(a.headscaleGatewayLeases, gatewayID)
	conn.headscaleLAN = headscaleLANPreparation{}
	return hadReadyPorts || hadLease
}
