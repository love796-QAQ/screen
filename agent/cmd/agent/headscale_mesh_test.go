package main

import (
	"context"
	"io"
	"net"
	"net/netip"
	"os"
	"tailscale.com/ipn"
	"testing"
	"time"
)

// Run in isolated network namespaces with a disposable control server.
// The peer also serves as a LAN echo target on the other end of the link.
func TestMeshFlows(t *testing.T) {
	role := os.Getenv("SCREEN_MESH_TEST_ROLE")
	if role == "" {
		t.Skip("requires isolated Headscale and test LAN")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	e := newEmbeddedHeadscale(t.TempDir(), os.Getenv("SCREEN_MESH_TEST_URL"))
	e.node.Hostname = role

	e.node.AuthKey = os.Getenv("SCREEN_MESH_TEST_KEY")
	lc, err := e.client()
	if err != nil {
		t.Fatal(err)
	}
	defer e.close()
	if _, err = e.node.Up(ctx); err != nil {
		t.Fatal(err)
	}
	tcp, err := net.Listen("tcp4", ":39171")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	go func() {
		for {
			c, err := tcp.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	udp, err := net.ListenPacket("udp4", ":49281")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	go func() {
		buf := make([]byte, 65535)
		for {
			n, a, err := udp.ReadFrom(buf)
			if err != nil {
				return
			}
			udp.WriteTo(buf[:n], a)
		}
	}()
	if role == "gateway" {
		routes := []netip.Prefix{netip.MustParsePrefix("fd7a:115c:a1e0:b1a:0:1:c0a8:4d00/120")}
		sources := []netip.Addr{netip.MustParseAddr("100.64.0.2"), netip.MustParseAddr("fd7a:115c:a1e0::2")}
		if !e.setVia(ctx, ctx, routes, nil, sources, nil) {
			t.Fatal("lease")
		}
		t.Log("gateway ready")
		for ctx.Err() == nil {
			if _, err := os.Stat("peer.done"); err == nil {
				lease, release := e.via.startFlow(e.via.ctx, &viaFlow{source: sources[0], dest: e.via.local4, local: true, mesh: true})
				if lease == nil {
					t.Fatal("mesh lease unavailable")
				}
				defer release()
				if !e.setVia(ctx, ctx, routes, nil, nil, nil) || lease.Err() == nil {
					t.Fatal("mesh revocation failed")
				}
				for _, udp := range []bool{false, true} {
					if _, ok := e.via.flow(netip.MustParseAddrPort("100.64.0.2:3000"), netip.MustParseAddrPort("100.64.0.1:39171"), udp); ok {
						t.Fatal("revoked peer still accepted")
					}
				}
				t.Log("mesh revocation OK")
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal(ctx.Err())
	}
	if _, err = lc.EditPrefs(ctx, &ipn.MaskedPrefs{RouteAllSet: true, Prefs: ipn.Prefs{RouteAll: true}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second)
	for _, host := range []string{"100.64.0.1", "fd7a:115c:a1e0::1", "fd7a:115c:a1e0:b1a:0:1:c0a8:4d02"} {
		for _, proto := range []string{"tcp", "udp"} {
			port := "39171"
			if proto == "udp" {
				port = "49281"
			}
			dest := net.JoinHostPort(host, port)
			c, err := e.node.Dial(ctx, proto, dest)
			if err != nil {
				t.Fatal(dest, err)
			}
			c.SetDeadline(time.Now().Add(5 * time.Second))
			if _, err = c.Write([]byte("mesh")); err != nil {
				t.Fatal(dest, err)
			}
			b := make([]byte, 4)
			if _, err = io.ReadFull(c, b); err != nil || string(b) != "mesh" {
				t.Fatal(dest, err, string(b))
			}
			c.Close()
			t.Log(proto, dest, "OK")
		}
	}
}
