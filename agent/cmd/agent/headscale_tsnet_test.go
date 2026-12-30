package main

import (
	"context"
	"io"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"
)

func TestEmbeddedHeadscaleEnrollmentMachineIdentityPersists(t *testing.T) {
	dir := t.TempDir()
	origin := "https://headscale.example.invalid"
	first := newEmbeddedHeadscale(dir, origin)
	if _, err := first.client(); err != nil {
		t.Fatal(err)
	}
	firstKey := first.machinePublicKey()
	first.close()
	if firstKey == "" {
		t.Fatal("machine key is unavailable before enrollment")
	}
	second := newEmbeddedHeadscale(dir, origin)
	defer second.close()
	if _, err := second.client(); err != nil {
		t.Fatal(err)
	}
	if second.machinePublicKey() != firstKey {
		t.Fatal("machine identity changed across restart")
	}
}

type embeddedTestListener struct {
	net.Listener
	source netip.Addr
}

type embeddedTestConn struct {
	net.Conn
	source netip.Addr
}

func (l embeddedTestListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return embeddedTestConn{conn, l.source}, nil
}

func (c embeddedTestConn) RemoteAddr() net.Addr {
	return net.TCPAddrFromAddrPort(netip.AddrPortFrom(c.source, 5000))
}

func TestEmbeddedHeadscaleLocalTCPLease(t *testing.T) {
	target, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	go func() {
		conn, err := target.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte("allowed"))
		_, _ = conn.Read(make([]byte, 1))
	}()
	ctx := context.Background()
	local := netip.MustParseAddr("100.64.0.1")
	source := netip.MustParseAddr("100.64.0.2")
	relays := make(headscaleLANRelays)
	defer relays.close()
	var relayAddr string
	listen := func(_ context.Context, _ netip.Addr, _ uint16) (net.Listener, func() bool, error) {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return nil, nil, err
		}
		relayAddr = ln.Addr().String()
		return embeddedTestListener{ln, source}, func() bool { return true }, nil
	}
	dial := func() net.Conn {
		t.Helper()
		conn, err := net.DialTimeout("tcp4", relayAddr, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		return conn
	}
	grant := headscaleAccessLease{LocalTCPForwards: []headscaleLocalTCPForward{{
		Port: uint16(target.Addr().(*net.TCPAddr).Port), Sources: []netip.Addr{source},
	}}}
	forwards := grant.LocalTCPForwards
	if len(relays.prepareWithListener(ctx, local, forwards, nil, listen)) != 1 {
		t.Fatal("local port failed preparation")
	}
	if n, err := dial().Read(make([]byte, 7)); n != 0 || err == nil || os.IsTimeout(err) {
		t.Fatal("received bytes before authorizing the listener")
	}
	relays.renew(ctx, local, forwards)
	conn := dial()
	buf := make([]byte, 7)
	if n, err := io.ReadFull(conn, buf); err != nil || string(buf[:n]) != "allowed" {
		t.Fatalf("received %q, %v", buf[:n], err)
	}
	relays.prune(nil)
	if n, err := conn.Read(buf); n != 0 || err == nil || os.IsTimeout(err) {
		t.Fatalf("removed grant still forwarded data, received %q, %v", buf[:n], err)
	}
	if conn, err := net.DialTimeout("tcp4", relayAddr, time.Second); err == nil {
		_ = conn.Close()
		t.Fatal("removed grant still accepted connections")
	}
}

func TestTerminalManagementSource(t *testing.T) {
	local := netip.MustParseAddr("100.64.0.1")
	trusted := netip.MustParseAddr("100.64.0.2")
	direct := netip.MustParseAddr("100.64.0.3")
	grant := headscaleAccessLease{LocalTCPForwards: []headscaleLocalTCPForward{{Port: 80, ManagementIP: trusted, Sources: []netip.Addr{trusted, direct}}}}
	f := grant.LocalTCPForwards
	relay := &headscaleLANRelay{local: local, forward: f[0]}
	relays := headscaleLANRelays{80: relay}
	defer relays.deny()
	relays.renew(context.Background(), local, f)
	if relay.managementIP != trusted {
		t.Fatal("missing management node")
	}
	old := relay.grants[trusted]
	unchanged := relay.grants[direct]
	f[0].Sources = []netip.Addr{direct}
	relays.renew(context.Background(), local, f)
	if unchanged.Err() != nil {
		t.Fatal("unrelated client disconnected")
	}
	if relay.managementIP.IsValid() || old.Err() == nil {
		t.Fatal("stale management access")
	}
}

func TestGatewayNetworkReconnect(t *testing.T) {
	dir := t.TempDir()
	n := new(gatewayNetwork)
	defer n.reset()
	const origin = "https://headscale.example.invalid"
	n.bind(dir, origin, func(any) error { t.Fatal("stale writer"); return nil })
	first, leases := n.node, n.grants
	n.attach(nil)
	n.notify(envelope{})
	sent := false
	n.bind(dir, origin, func(any) error { sent = true; return nil })
	n.notify(envelope{})
	if first != n.node || leases != n.grants || !sent {
		t.Fatal("reconnect lost network or control writer")
	}
	n.bind(dir, "", nil)
	if n.node != nil || !first.closed {
		t.Fatal("unbind did not stop network")
	}
}
