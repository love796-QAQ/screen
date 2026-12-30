package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync"

	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/ipn/store"
	"tailscale.com/tsnet"
	"tailscale.com/types/key"
)

type headscaleLocalTCPForward struct {
	ManagementIP netip.Addr   `json:"managementIp,omitempty"`
	Port         uint16       `json:"port"`
	Sources      []netip.Addr `json:"sources"`
}

type embeddedHeadscale struct {
	via         viaAccess
	webIPv6Path string
	node        tsnet.Server
	mu          sync.Mutex
	closed      bool
	started     bool
}

func newEmbeddedHeadscale(stateDir, origin string) *embeddedHeadscale {
	hash := sha256.Sum256([]byte(origin))
	return &embeddedHeadscale{webIPv6Path: filepath.Join(stateDir, "web-ipv6"), node: tsnet.Server{
		Dir:        filepath.Join(stateDir, fmt.Sprintf("headscale-tsnet-%x", hash[:12])),
		ControlURL: origin,
		UserLogf:   func(string, ...any) {},
	}}
}

func (e *embeddedHeadscale) client() (*local.Client, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, net.ErrClosed
	}
	if err := os.MkdirAll(e.node.Dir, 0700); err != nil {
		return nil, err
	}
	if e.node.Store == nil {
		state, err := store.New(e.node.UserLogf, filepath.Join(e.node.Dir, "tailscaled.state"))
		if err != nil {
			return nil, err
		}
		if _, err := state.ReadState(ipn.MachineKeyStateKey); err == ipn.ErrStateNotExist {
			machine, err := key.NewMachine().MarshalText()
			if err != nil {
				return nil, err
			}
			if err := ipn.WriteState(state, ipn.MachineKeyStateKey, machine); err != nil {
				return nil, err
			}
		} else if err != nil {
			return nil, err
		}
		e.node.Store = state
	}
	client, err := e.node.LocalClient()
	if err == nil && !e.started {
		e.installFlowHandlers()
		e.started = true
	}
	return client, err
}

func (e *embeddedHeadscale) close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.closed = true
	if e.started {
		_ = e.node.Close()
	}
}

func (e *embeddedHeadscale) status(ctx context.Context) headscaleLocalStatus {
	client, err := e.client()
	if err != nil {
		return headscaleLocalStatus{}
	}
	st, err := client.StatusWithoutPeers(ctx)
	if err != nil {
		return headscaleLocalStatus{}
	}
	result := headscaleLocalStatus{BackendState: st.BackendState, HaveNodeKey: st.HaveNodeKey}
	if st.Self != nil {
		result.Self = &struct {
			PublicKey    string
			TailscaleIPs []netip.Addr
			ID           string
		}{TailscaleIPs: st.TailscaleIPs, ID: string(st.Self.ID)}
		if !st.Self.PublicKey.IsZero() {
			result.Self.PublicKey = st.Self.PublicKey.String()
		}
	}
	return result
}

func (e *embeddedHeadscale) enroll(ctx context.Context, key string) {
	client, err := e.client()
	if err != nil {
		return
	}
	st := e.status(ctx)
	if st.BackendState != "NeedsLogin" || st.HaveNodeKey || (st.Self != nil && (st.Self.ID != "" || st.Self.PublicKey != "")) {
		return
	}
	if err := client.Start(ctx, ipn.Options{AuthKey: key}); err != nil {
		log.Print("headscale enrollment: embedded node login could not start")
		return
	}
	if err := client.StartLoginInteractive(ctx); err != nil {
		log.Print("headscale enrollment: embedded node login failed")
	}
}

func (e *embeddedHeadscale) listen(_ context.Context, addr netip.Addr, port uint16) (net.Listener, func() bool, error) {
	ln, err := e.node.Listen("tcp4", netip.AddrPortFrom(addr, port).String())
	return ln, func() bool { v4, _ := e.node.TailscaleIPs(); return v4 == addr }, err
}

var headscaleLoopback = netip.MustParseAddr("127.0.0.1")

func (e *embeddedHeadscale) machinePublicKey() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.node.Store == nil {
		return ""
	}
	value, err := e.node.Store.ReadState(ipn.MachineKeyStateKey)
	var machine key.MachinePrivate
	if err != nil || machine.UnmarshalText(value) != nil || machine.IsZero() {
		return ""
	}
	return machine.Public().String()
}
