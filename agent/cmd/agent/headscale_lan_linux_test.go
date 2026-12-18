//go:build linux

package main

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestHeadscaleLANRelayInvalidInterface(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	relay := &headscaleLANRelay{
		listener: listener,
		current:  func() bool { return false },
		done:     make(chan struct{}),
	}
	relay.authorize(context.Background(), []netip.Addr{netip.MustParseAddr("127.0.0.1")}, netip.Addr{})
	defer relay.authorize(context.Background(), nil, netip.Addr{})
	failed := make(chan struct{})
	go relay.serve(func() { close(failed) })
	conn, err := net.DialTimeout("tcp4", listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	select {
	case <-failed:
	case <-time.After(time.Second):
		t.Fatal("accepted client did not trigger invalid interface recovery")
	}
	<-relay.done
}

func TestViaScope(t *testing.T) {
	v := viaAccess{ctx: context.Background(), routes: []netip.Prefix{netip.MustParsePrefix("fd7a:115c:a1e0:b1a:0:1:c0a8:100/120")}}
	dst := netip.MustParseAddrPort("[fd7a:115c:a1e0:b1a:0:1:c0a8:114]:8123")
	if _, ok := v.handle(netip.AddrPort{}, dst); !ok {
		t.Fatal("authorized target rejected")
	}
	if _, ok := v.handle(netip.AddrPort{}, netip.MustParseAddrPort("[fd7a:115c:a1e0:b1a:0:2:c0a8:114]:8123")); ok {
		t.Fatal("wrong site")
	}
	v.stop()
	if _, ok := v.handle(netip.AddrPort{}, dst); ok {
		t.Fatal("expired lease")
	}
}
