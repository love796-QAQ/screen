package main

import (
	"context"
	"log"
	"net"
	"net/netip"
	"os"
	"slices"
	"sync"
	"time"

	"tailscale.com/ipn"
	"tailscale.com/net/tsaddr"
	"tailscale.com/types/nettype"
	"tailscale.com/wgengine/netstack"
)

// ACLs filter the caller and destination. The gateway also checks its leased site and direct LAN route.
type viaAccess struct {
	mu     sync.RWMutex
	routes []netip.Prefix

	ctx            context.Context
	cancel         context.CancelFunc
	mesh           []netip.Addr
	local4, local6 netip.Addr
	flows          map[*viaFlow]context.CancelFunc
	slots          chan struct{}
	// Only maintainHeadscaleAccess owns listeners. It serializes setVia and
	// stopVia. Flow goroutines signal failures through the channel and never
	// touch this map. Keep tsnet Listen/Close outside mu to avoid lock inversion.
	listeners map[netip.AddrPort]func()
}

func (v *viaAccess) active() bool {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.ctx != nil && v.ctx.Err() == nil
}
func (v *viaAccess) stop() {
	v.mu.Lock()
	if v.cancel != nil {
		v.cancel()
	}
	v.ctx = nil
	listeners := v.listeners
	v.listeners = nil
	v.routes = nil
	v.mesh = nil
	v.flows = nil
	v.mu.Unlock()
	// Closing tsnet listeners acquires the same lock as TCP flow dispatch.
	for _, closeListener := range listeners {
		closeListener()
	}
}

// Called by the lease owner on revocation, failure and shutdown.
func (e *embeddedHeadscale) stopVia() {
	e.via.stop()
	_ = os.Remove(e.webIPv6Path)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	lc, err := e.client()
	if err != nil {
		return
	}
	if _, err = lc.EditPrefs(ctx, &ipn.MaskedPrefs{AdvertiseRoutesSet: true, Prefs: ipn.Prefs{AdvertiseRoutes: nil}}); err != nil {
		log.Print("4via6: failed to withdraw advertised routes")
	}
}

func (e *embeddedHeadscale) setVia(parent, ctx context.Context, routes []netip.Prefix, udp []netip.AddrPort, mesh []netip.Addr, failed func()) bool {
	v := &e.via
	if !validHeadscaleViaGrant(routes, udp) {
		return false
	}
	v.mu.RLock()
	changed := v.ctx == nil || v.ctx.Err() != nil || !slices.Equal(v.routes, routes)
	v.mu.RUnlock()
	if changed {
		lc, err := e.client()
		if err != nil {
			return false
		}
		if _, err = lc.EditPrefs(ctx, &ipn.MaskedPrefs{AdvertiseRoutesSet: true, Prefs: ipn.Prefs{AdvertiseRoutes: routes}}); err != nil {
			return false
		}
	}
	local4, local6 := e.node.TailscaleIPs()
	// The public settings handler accepts this exact Host only over loopback.
	if local6.Is6() {
		if b, err := os.ReadFile(e.webIPv6Path); err != nil || string(b) != local6.String() {
			if err := writeFileAtomic(e.webIPv6Path, []byte(local6.String()), 0644); err != nil {
				log.Printf("cannot publish gateway IPv6 for Web settings: %v", err)
			}
		}
	} else {
		_ = os.Remove(e.webIPv6Path)
	}
	v.updateAccess(parent, routes, mesh, local4, local6)
	// Updating one UDP grant must not interrupt TCP sessions or other UDP endpoints.
	for dst, stop := range v.listeners {
		if !slices.Contains(udp, dst) {
			stop()
			delete(v.listeners, dst)
		}
	}
	for _, dst := range udp {
		if v.listeners[dst] != nil {
			continue
		}
		ln, err := e.node.Listen("udp6", dst.String())
		if err != nil {
			return false
		}
		flowCtx, cancel := context.WithCancel(v.ctx)
		v.listeners[dst] = func() { cancel(); ln.Close() }
		go v.serveUDP(flowCtx, ln, dst, failed)
	}
	return true
}

// Via routes are limited to private IPv4 subnets no wider than /8. Broader
// ranges can cross into non-private address space.
func validHeadscaleViaGrant(routes []netip.Prefix, udp []netip.AddrPort) bool {
	for _, p := range routes {
		if !privateViaPrefix(p) {
			return false
		}
	}
	for _, dst := range udp {
		if !dst.IsValid() || dst.Port() == 0 || !slices.ContainsFunc(routes, func(p netip.Prefix) bool { return p.Contains(dst.Addr()) }) {
			return false
		}
	}
	return true
}

func privateViaPrefix(p netip.Prefix) bool {
	if !p.IsValid() || !tsaddr.IsViaPrefix(p) || p.Bits() < 104 {
		return false
	}
	ipv4 := netip.PrefixFrom(tsaddr.UnmapVia(p.Addr()), p.Bits()-96).Masked()
	for _, private := range [...]netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"),
	} {
		if private.Contains(ipv4.Addr()) && private.Bits() <= ipv4.Bits() {
			return true
		}
	}
	return false
}

// tsnet v1.106 exposes a TCP fallback, but only a netstack flow hook for UDP.
// Install it once at startup, before registration and access leases. Keep tsnet's
// own listeners for explicitly granted UDP destinations and non-mesh traffic.
func (e *embeddedHeadscale) installFlowHandlers() {
	v := &e.via
	v.slots = make(chan struct{}, 128)
	e.node.RegisterFallbackTCPHandler(v.handle)
	ns := e.node.Sys().Netstack.Get().(*netstack.Impl)
	original := ns.GetUDPHandlerForFlow
	ns.GetUDPHandlerForFlow = func(src, dst netip.AddrPort) (func(nettype.ConnPacketConn), bool) {
		if h, ok := v.flow(src, dst, true); ok {
			return func(c nettype.ConnPacketConn) { h(c) }, true
		}
		return original(src, dst)
	}
}

func (v *viaAccess) handle(src, dst netip.AddrPort) (func(net.Conn), bool) {
	return v.flow(src, dst, false)
}

type viaFlow struct {
	source, dest netip.Addr
	local, mesh  bool
}

func (f *viaFlow) allowed(v *viaAccess) bool {
	if f.mesh && !slices.Contains(v.mesh, f.source) {
		return false
	}
	if f.local {
		return f.mesh && (f.dest == v.local4 || f.dest == v.local6)
	}
	return slices.ContainsFunc(v.routes, func(p netip.Prefix) bool { return p.Contains(f.dest) })
}

// Preserve sessions covered by the new lease, even if a prefix was split or merged.
func (v *viaAccess) updateAccess(parent context.Context, routes []netip.Prefix, mesh []netip.Addr, local4, local6 netip.Addr) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.ctx == nil {
		v.ctx, v.cancel = context.WithCancel(parent)
		v.listeners = make(map[netip.AddrPort]func())
		v.flows = make(map[*viaFlow]context.CancelFunc)
	}
	v.routes, v.mesh = slices.Clone(routes), slices.Clone(mesh)
	v.local4, v.local6 = local4, local6
	for f, cancel := range v.flows {
		if !f.allowed(v) {
			cancel()
		}
	}
}

// The lease may have changed between tsnet dispatch and accepting the connection.
func (v *viaAccess) startFlow(parent context.Context, f *viaFlow) (context.Context, func()) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.ctx != parent || parent.Err() != nil || !f.allowed(v) {
		return nil, nil
	}
	ctx, cancel := context.WithCancel(parent)
	v.flows[f] = cancel
	return ctx, func() {
		cancel()
		v.mu.Lock()
		delete(v.flows, f)
		v.mu.Unlock()
	}
}

func (v *viaAccess) flow(src, dst netip.AddrPort, udp bool) (func(net.Conn), bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	parent := v.ctx
	if parent == nil || parent.Err() != nil || dst.Port() == 0 || !dst.IsValid() {
		return nil, false
	}
	local := dst.Addr() == v.local4 || dst.Addr() == v.local6
	f := viaFlow{src.Addr(), dst.Addr(), local, slices.Contains(v.mesh, src.Addr())}
	ip := tsaddr.UnmapVia(dst.Addr())
	if (udp && !f.mesh) || !f.allowed(v) || (!local && (!ip.Is4() || !ip.IsPrivate())) {
		return nil, false
	}
	return func(c net.Conn) {
		defer c.Close()
		select {
		case v.slots <- struct{}{}:
			defer func() { <-v.slots }()
		default:
			return
		}
		session := f
		ctx, release := v.startFlow(parent, &session)
		if ctx == nil {
			return
		}
		defer release()
		dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		network := "tcp4"
		if udp {
			network = "udp4"
		}
		var target net.Conn
		var err error
		if local && !udp && dst.Port() == 80 && dst.Addr().Is6() {
			// Same public settings listener as IPv4. Never use the management socket.
			target, err = (&net.Dialer{}).DialContext(dialCtx, network, "127.0.0.1:80")
		} else if local {
			// Other services must be LAN-facing.
			addr, parseErr := netip.ParseAddr(lanIP())
			if parseErr != nil || !addr.Is4() || addr.IsLoopback() || !addr.IsGlobalUnicast() {
				return
			}
			target, err = (&net.Dialer{}).DialContext(dialCtx, network, netip.AddrPortFrom(addr, dst.Port()).String())
		} else {
			target, err = dialHeadscaleLANNetwork(dialCtx, network, netip.AddrPortFrom(ip, dst.Port()))
		}
		cancel()
		if err != nil {
			return
		}
		defer target.Close()
		stop := context.AfterFunc(ctx, func() { c.Close(); target.Close() })
		defer stop()
		if udp {
			copyHeadscaleDatagrams(c, target)
		} else {
			copyHeadscaleLAN(c, target)
		}
	}, true
}

func (v *viaAccess) serveUDP(ctx context.Context, ln net.Listener, dst netip.AddrPort, failed func()) {
	ip := tsaddr.UnmapVia(dst.Addr())
	if !ip.Is4() || !ip.IsPrivate() {
		_ = ln.Close()
		return
	}
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() == nil && failed != nil {
				failed()
			}
			return
		}
		select {
		case v.slots <- struct{}{}:
		default:
			_ = c.Close()
			continue
		}
		go func() {
			defer func() { <-v.slots }()
			defer c.Close()
			dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			target, err := dialHeadscaleLANNetwork(dialCtx, "udp4", netip.AddrPortFrom(ip, dst.Port()))
			cancel()
			if err != nil {
				return
			}
			defer target.Close()
			stop := context.AfterFunc(ctx, func() { c.Close(); target.Close() })
			defer stop()
			copyHeadscaleDatagrams(c, target)
		}()
	}
}

func copyHeadscaleDatagrams(c, target net.Conn) {
	relayDatagrams(c, target, time.Minute)
}

func relayDatagrams(c, target net.Conn, idle time.Duration) {
	timer := time.AfterFunc(idle, func() { c.Close(); target.Close() })
	defer timer.Stop()
	done := make(chan struct{})
	copyPackets := func(to, from net.Conn) {
		buf := make([]byte, 65535)
		for {
			n, err := from.Read(buf)
			if err != nil {
				break
			}
			timer.Reset(idle)
			_ = to.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err = to.Write(buf[:n]); err != nil {
				break
			}
		}
		_ = to.Close()
		_ = from.Close()
	}
	go func() { defer close(done); copyPackets(target, c) }()
	copyPackets(c, target)
	<-done
}
