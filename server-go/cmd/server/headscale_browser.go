package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"reflect"
	"slices"
	"time"
)

// Only publish destinations included in the verified management node ACL.
type browserTarget struct {
	gateway, device, kind, host string
	port                        int
}
type browserRoute struct {
	source      netip.Addr
	destination netip.AddrPort
	grant       headscalePolicyGrant
}
type browserRoutes map[browserTarget]browserRoute

func (routes browserRoutes) add(g headscalePolicyGrant, source, target netip.Addr) {
	key := browserTarget{gateway: g.GatewayID}
	switch {
	case g.Site != 0 && g.Port == 0:
		key.kind = "subnet"
		key.host = g.Network.String()
	case g.Site != 0:
		if g.Permission == "web_request" {
			key.kind = "web"
		} else if g.Permission == "ssh_terminal" {
			key.kind = "ssh"
		} else {
			return
		}
		key.device, key.host, key.port = g.DeviceID, g.TargetIP, g.Port
	case g.Port == 80 && g.ListenerIP == target:
		key.kind = "terminal_config"
	case g.Port == 22:
		key.kind = "gateway_self"
	default:
		return
	}
	route := browserRoute{source, netip.AddrPortFrom(target, uint16(g.Port)), g}
	routes[key] = route
	if g.DeviceID != "" {
		key.device = ""
		routes[key] = route
	}
}

func (routes browserRoutes) lookup(s *remoteSession) (browserRoute, bool) {
	key := browserTarget{s.GatewayID, s.DeviceID, s.Type, s.Host, s.Port}
	if s.TargetType == "terminal_config" || s.TargetType == "gateway_self" && s.Host == "127.0.0.1" && s.Port == 22 {
		r, ok := routes[browserTarget{gateway: s.GatewayID, kind: s.TargetType}]
		return r, ok
	}
	ip, err := netip.ParseAddr(s.Host)
	if err != nil || !ip.Is4() || !ip.IsPrivate() || s.Port < 1 || s.Port > 65535 || s.Type != "web" && s.Type != "ssh" {
		return browserRoute{}, false
	}
	r, ok := routes[key]
	if !ok {
		// Bound the lookup to 33 prefixes, regardless of the number of schools.
		for bits := 32; bits >= 0; bits-- {
			r, ok = routes[browserTarget{gateway: s.GatewayID, kind: "subnet", host: netip.PrefixFrom(ip, bits).Masked().String()}]
			if ok {
				break
			}
		}
	}
	if !ok {
		return browserRoute{}, false
	}
	r.destination = netip.AddrPortFrom(viaPrefix(r.grant.Site, netip.PrefixFrom(ip, 32)).Addr(), uint16(s.Port))
	return r, true
}

func (a *app) dialSessionTarget(ctx context.Context, s *remoteSession) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a.mu.RLock()
	r, ok := a.browserRoutes.lookup(s)
	a.mu.RUnlock()
	if !ok {
		return nil, errors.New("no authorized Headscale browser route")
	}
	if r.grant.Site != 0 && !a.viaRouteReady(s.GatewayID, r.destination.String()) {
		return nil, errViaPending
	}
	if r.grant.Site == 0 && headscaleUserspaceEnabled() && a.headscaleLocalReadyAddress(r.grant) != r.destination.Addr() {
		return nil, errors.New("Headscale listener unavailable")
	}
	dialer := net.Dialer{Timeout: 15 * time.Second, LocalAddr: &net.TCPAddr{IP: r.source.AsSlice()}}
	return dialer.DialContext(ctx, "tcp", r.destination.String())
}

// The dedicated browser node is configured once. Never persist derived permissions
// as client grants: revoking its enrollment or switching the feature off must suffice.
func browserAutoNode() string {
	if !headscaleUserspaceEnabled() || !headscaleOption("HEADSCALE_BROWSER_AUTO_GRANTS", headscaleEnrollmentEnabled() && headscaleClientPolicyEnabled()) {
		return ""
	}
	return os.Getenv("HEADSCALE_BROWSER_NODE_ID")
}

const browserClientSQL = `WITH fleet AS (
 SELECT c.id,c.gateway_scope,c.node_id,c.machine_key FROM headscale_client_enrollments c JOIN users u ON u.id=c.user_id
 WHERE c.origin=$1 AND c.node_id<>$2 AND c.revoked_at IS NULL AND c.application_state='registered'
 AND c.gateway_scope<>'' AND NOT u.disabled AND u.deleted_at IS NULL
), browser AS (
 SELECT c.id,c.node_id,c.machine_key FROM headscale_client_enrollments c JOIN users u ON u.id=c.user_id
 WHERE c.origin=$1 AND c.node_id=$2 AND $2<>'' AND c.revoked_at IS NULL
 AND u.platform_admin AND NOT u.disabled AND u.deleted_at IS NULL
) `

var errViaPending = errors.New("4via6 route pending")

// Published ACLs can precede route advertisement and approval.
func verifiedViaRoutes(grants []headscalePolicyGrant, nodes []headscaleNodeDetails) map[string][]netip.Prefix {
	byID := make(map[string]headscaleNodeDetails)
	for _, n := range nodes {
		if n.Online {
			byID[n.ID] = n
		}
	}
	ready := make(map[string][]netip.Prefix)
	for _, g := range grants {
		if g.Site == 0 {
			continue
		}
		if _, seen := ready[g.GatewayID]; seen {
			continue
		}
		n, ok := byID[g.TargetID]
		if !ok || n.MachineKey != g.TargetKey {
			continue
		}
		ready[g.GatewayID] = nil
		for _, raw := range n.ApprovedRoutes {
			if p, e := netip.ParsePrefix(raw); e == nil && slices.Contains(n.AvailableRoutes, raw) && p.Bits() >= 104 && p.Addr().Is6() {
				ready[g.GatewayID] = append(ready[g.GatewayID], p)
			}
		}
	}
	return ready
}
func (a *app) viaRouteReady(gateway, addr string) bool {
	dst, err := netip.ParseAddrPort(addr)
	if err != nil {
		return false
	}
	a.mu.RLock()
	snap := a.headscaleAccessSnapshot
	a.mu.RUnlock()
	return snap != nil && time.Since(snap.verifiedAt) < 45*time.Second && slices.ContainsFunc(snap.readyRoutes[gateway], func(p netip.Prefix) bool { return p.Contains(dst.Addr()) })
}

// Coalesce changes and allow the current enrollment exchange to finish.
func (a *app) scheduleHeadscaleRefresh(id string) {
	a.mu.Lock()
	c := a.conns[id]
	if c == nil || c.ws == nil || c.refreshPending {
		a.mu.Unlock()
		return
	}
	c.refreshPending = true
	a.mu.Unlock()
	time.AfterFunc(2500*time.Millisecond, func() {
		a.mu.Lock()
		c.refreshPending = false
		active := a.conns[id] == c
		a.mu.Unlock()
		if active {
			_ = writeJSONAgent(c, map[string]string{"type": "HEADSCALE_REFRESH"})
		}
	})
}
func (a *app) refreshHeadscaleGateways(old, next *headscaleAccessSnapshot) {
	var prev map[string]*headscaleGatewayAccess
	if old != nil {
		prev = old.gateways
	}
	for id, g := range next.gateways {
		if !reflect.DeepEqual(prev[id], g) {
			a.scheduleHeadscaleRefresh(id)
		}
	}
	for id := range prev {
		if next.gateways[id] == nil {
			a.scheduleHeadscaleRefresh(id)
		}
	}
}
