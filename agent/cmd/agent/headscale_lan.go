package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

const terminalSocket = "/run/screen-terminal-control/agent.sock"

type headscaleAccessLease struct {
	NodeKey          string
	Revoked          bool
	PrepareID        string
	MeshSources      []netip.Addr     `json:"meshSources,omitempty"`
	ViaUDP           []netip.AddrPort `json:"viaUdp,omitempty"`
	ViaRoutes        []netip.Prefix
	LocalTCPForwards []headscaleLocalTCPForward
}

var tailscaleIPv4Range = netip.MustParsePrefix("100.64.0.0/10")

type headscaleLANRelay struct {
	forward      headscaleLocalTCPForward
	local        netip.Addr
	listener     net.Listener
	current      func() bool
	mu           sync.Mutex
	managementIP netip.Addr
	sources      []netip.Addr
	grants       context.Context
	revoke       context.CancelFunc
	clients      sync.WaitGroup
	done         chan struct{}
	closing      atomic.Bool
}

type headscaleLANRelays map[uint16]*headscaleLANRelay

func (relay *headscaleLANRelay) authorize(ctx context.Context, sources []netip.Addr, management netip.Addr) {
	relay.mu.Lock()
	defer relay.mu.Unlock()
	if relay.managementIP == management && slices.Equal(relay.sources, sources) {
		return
	}
	if relay.revoke != nil {
		relay.revoke()
		relay.clients.Wait()
		relay.grants = nil
		relay.revoke = nil
	}
	relay.managementIP = management
	relay.sources = sources
	if len(sources) != 0 {
		relay.grants, relay.revoke = context.WithCancel(ctx)
	}
}

func (relays headscaleLANRelays) close() {
	relays.deny()
	for port, relay := range relays {
		relay.closing.Store(true)
		_ = relay.listener.Close()
		<-relay.done
		delete(relays, port)
	}
}

func (relay *headscaleLANRelay) matches(f headscaleLocalTCPForward) bool {
	return relay.forward.Port == f.Port
}

func (relays headscaleLANRelays) prune(forwards []headscaleLocalTCPForward) {
	for port, relay := range relays {
		if slices.ContainsFunc(forwards, relay.matches) {
			continue
		}
		headscaleLANRelays{port: relay}.close()
		delete(relays, port)
	}
}

func (relays headscaleLANRelays) deny() {
	for _, relay := range relays {
		relay.authorize(context.Background(), nil, netip.Addr{})
	}
}

type headscaleListenFunc func(context.Context, netip.Addr, uint16) (net.Listener, func() bool, error)

func (relays headscaleLANRelays) prepareWithListener(ctx context.Context, local netip.Addr, forwards []headscaleLocalTCPForward, listenerFailed func(), listen headscaleListenFunc) []headscaleLocalTCPForward {
	ready := make([]headscaleLocalTCPForward, 0, len(forwards))
	if !tailscaleIPv4Range.Contains(local) {
		return ready
	}
	for _, f := range forwards {
		if f.Port == 0 {
			continue
		}
		if relay := relays[f.Port]; relay != nil {
			if relay.current() && relay.local == local && relay.matches(f) {
				ready = append(ready, relay.forward)
			}
			continue
		}
		listener, current, err := listen(ctx, local, f.Port)
		if err != nil {
			continue
		}
		f.Sources = nil
		relay := &headscaleLANRelay{forward: f, local: local, listener: listener, current: current, done: make(chan struct{})}
		relays[f.Port] = relay
		ready = append(ready, f)
		go relay.serve(listenerFailed)
	}
	return ready
}

func (relays headscaleLANRelays) interfacesCurrent() bool {
	for _, relay := range relays {
		if !relay.current() {
			return false
		}
	}
	return true
}

func (relays headscaleLANRelays) renew(ctx context.Context, local netip.Addr, forwards []headscaleLocalTCPForward) {
	var management netip.Addr
	sourcesByPort := make(map[uint16][]netip.Addr)
	for _, f := range forwards {
		relay := relays[f.Port]
		if relay == nil || relay.local != local || !relay.matches(f) {
			continue
		}
		slices.SortFunc(f.Sources, netip.Addr.Compare)
		sources := slices.Compact(f.Sources)
		for _, source := range sources {
			if !tailscaleIPv4Range.Contains(source) || source == local {
				sources = nil
				break
			}
		}
		if f.Port == 80 && slices.Contains(sources, f.ManagementIP) {
			management = f.ManagementIP
		}
		sourcesByPort[f.Port] = sources
	}
	for port, relay := range relays {
		var trusted netip.Addr
		if port == 80 {
			trusted = management
		}
		relay.authorize(ctx, sourcesByPort[port], trusted)
	}
}

func (relay *headscaleLANRelay) serve(listenerFailed func()) {
	defer close(relay.done)
	connections := make(chan struct{}, 64)
	for {
		conn, err := relay.listener.Accept()
		if err != nil {
			if !relay.closing.Load() && listenerFailed != nil {
				listenerFailed()
			}
			return
		}
		remote, ok := conn.RemoteAddr().(*net.TCPAddr)
		relay.mu.Lock()
		if !ok || relay.grants == nil || !slices.Contains(relay.sources, remote.AddrPort().Addr().Unmap()) ||
			relay.grants.Err() != nil {
			relay.mu.Unlock()
			_ = conn.Close()
			continue
		}
		if !relay.current() {
			relay.mu.Unlock()
			_ = conn.Close()
			if !relay.closing.Load() && listenerFailed != nil {
				listenerFailed()
			}
			return
		}
		select {
		case connections <- struct{}{}:
		default:
			relay.mu.Unlock()
			_ = conn.Close()
			continue
		}
		relay.clients.Add(1)
		// Only the dedicated management node can supply internal authorization headers.
		internal := relay.managementIP.IsValid() && relay.managementIP == remote.AddrPort().Addr().Unmap()
		ctx := relay.grants
		relay.mu.Unlock()
		go func() {
			defer relay.clients.Done()
			defer func() { <-connections }()
			defer conn.Close()
			stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
			defer stop()
			dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			network, address := "tcp4", netip.AddrPortFrom(headscaleLoopback, relay.forward.Port).String()
			if internal {
				network, address = "unix", terminalSocket
			}
			out, err := (&net.Dialer{}).DialContext(dialCtx, network, address)
			cancel()
			if err != nil {
				return
			}
			defer out.Close()
			stopOut := context.AfterFunc(ctx, func() { _ = out.Close() })
			defer stopOut()
			copyHeadscaleLAN(conn, out)
		}()
	}
}

func copyHeadscaleLAN(client, target net.Conn) {
	done := make(chan struct{})
	copyHalf := func(dst, src net.Conn) {
		if _, err := io.Copy(dst, src); err != nil {
			_ = dst.Close()
			_ = src.Close()
			return
		}
		if tcp, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = tcp.CloseWrite()
		}
	}
	go func() {
		defer close(done)
		copyHalf(target, client)
	}()
	copyHalf(client, target)
	<-done
}

var errHeadscaleLANInterface = errors.New("school LAN or Tailscale interface is unavailable")
