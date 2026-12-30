package main

import (
	"context"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReadinessDisconnectAndRevoke(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "update-ready")
	if err := os.WriteFile(filepath.Join(dir, "update-result"), []byte("running"), 0600); err != nil {
		t.Fatal(err)
	}
	first := &updateReadiness{path: path}
	check := func(want bool) {
		t.Helper()
		_, err := os.Stat(path)
		if (err == nil) != want {
			t.Fatalf("ready=%v, stat=%v", want, err)
		}
	}
	first.mark()
	check(true)
	first.clear()
	check(false)
	first.mark()
	queued := headscaleAccessLease{ready: first}
	next := first.invalidate()
	check(false)
	queued.ready.mark()
	check(false)
	next.mark()
	first.clear()
	check(true)
	next.disconnect()
	next.mark()
	check(false)
}

func TestViaSelectiveRevocation(t *testing.T) {
	var v viaAccess
	defer v.stop()
	a := netip.MustParsePrefix("fd7a:115c:a1e0:b1a:0:1:c0a8:100/120")
	b := netip.MustParsePrefix("fd7a:115c:a1e0:b1a:0:1:c0a8:200/120")
	local := netip.MustParseAddr("100.64.0.1")
	peer := netip.MustParseAddr("100.64.0.2")
	other := netip.MustParseAddr("100.64.0.3")
	renew := func(routes []netip.Prefix, peers ...netip.Addr) {
		v.updateAccess(context.Background(), routes, peers, local, netip.Addr{})
	}
	renew([]netip.Prefix{a}, peer)
	parent := v.ctx
	lan := &viaFlow{dest: a.Addr().Next()}
	c, end := v.startFlow(parent, lan)
	defer end()
	m, closeMesh := v.startFlow(parent, &viaFlow{source: peer, dest: local, local: true, mesh: true})
	defer closeMesh()
	renew([]netip.Prefix{a, b}, peer, other)
	renew([]netip.Prefix{netip.PrefixFrom(lan.dest, 128), b}, peer)
	if c.Err() != nil || m.Err() != nil {
		t.Fatal("retained connections closed")
	}
	renew([]netip.Prefix{b}, peer)
	if c.Err() == nil || m.Err() != nil {
		t.Fatal("wrong connections revoked")
	}
	if stale, _ := v.startFlow(parent, lan); stale != nil {
		t.Fatal("stale dispatch accepted")
	}
	renew([]netip.Prefix{b}, other)
	if m.Err() == nil {
		t.Fatal("removed peer still active")
	}
}

func TestOneWayDatagramsStayActiveUntilIdle(t *testing.T) {
	src, in := net.Pipe()
	out, dst := net.Pipe()
	defer src.Close()
	defer dst.Close()
	done := make(chan struct{})
	const idle = 250 * time.Millisecond
	go func() { defer close(done); relayDatagrams(in, out, idle) }()
	src.SetDeadline(time.Now().Add(3 * time.Second))
	dst.SetDeadline(time.Now().Add(3 * time.Second))
	for i := 0; i < 12; i++ {
		if _, err := src.Write([]byte{1}); err != nil {
			t.Fatal(err)
		}
		if _, err := dst.Read(make([]byte, 1)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(idle / 5)
	}
	select {
	case <-done:
	case <-time.After(4 * idle):
		t.Fatal("idle flow not closed")
	}
}
