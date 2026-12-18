package main

import (
	"context"
	"database/sql"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"
)

func TestBrowserHeadscaleSession(t *testing.T) {
	routes := make(browserRoutes)
	for i, gw := range []string{"a", "b"} {
		routes.add(headscalePolicyGrant{GatewayID: gw, Site: i + 1, Network: netip.MustParsePrefix("192.168.1.0/24")}, netip.MustParseAddr("fd7a:115c:a1e0::1"), netip.Addr{})
	}
	s := remoteSession{GatewayID: "a", Type: "web", Host: "192.168.1.20", Port: 8123}
	a, ok := routes.lookup(&s)
	if !ok || a.destination.String() != "[fd7a:115c:a1e0:b1a:0:1:c0a8:114]:8123" {
		t.Fatal(a)
	}
	s.GatewayID = "b"
	b, ok := routes.lookup(&s)
	if !ok || a.destination == b.destination {
		t.Fatal(b)
	}
	s.Host = "192.168.2.20"
	if _, ok = routes.lookup(&s); ok {
		t.Fatal("outside authorized network")
	}
}

func TestBrowserTerminalRoute(t *testing.T) {
	t.Setenv("HEADSCALE_BROWSER_NODE_ID", "1")
	nodes := []headscaleNodeDetails{
		{headscaleNode: headscaleNode{ID: "1", IPAddresses: []string{"100.64.0.1"}}, MachineKey: "s"},
		{headscaleNode: headscaleNode{ID: "2", IPAddresses: []string{"100.64.0.2"}}, MachineKey: "g"}}
	grant := headscalePolicyGrant{GatewayID: "gw", Port: 80, Permission: headscaleLocalTCPAction, SourceID: "1", SourceKey: "s", TargetID: "2", TargetKey: "g", ListenerIP: netip.MustParseAddr("100.64.0.2")}
	routes := browserRoutes{}
	_, _, err := compileHeadscalePolicy([]headscalePolicyGrant{grant}, nodes, routes)
	if err != nil || routes[browserTarget{gateway: "gw", kind: "terminal_config"}].destination.String() != "100.64.0.2:80" {
		t.Fatal(err, routes)
	}
}

func TestBrowserAutoGrants(t *testing.T) {
	dsn, err := tenantTestDatabaseURL(os.Getenv("TEST_HEADSCALE_DATABASE_URL"), os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Skip("requires isolated PostgreSQL")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err = migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"HEADSCALE_USERSPACE_EXPERIMENTAL", "HEADSCALE_MANAGE_CLIENT_POLICY", "HEADSCALE_LAN_EXPERIMENTAL", "HEADSCALE_BROWSER_AUTO_GRANTS"} {
		t.Setenv(name, "true")
	}
	t.Setenv("HEADSCALE_BROWSER_NODE_ID", "1")
	a := app{db: db}
	origin := "https://browser-" + time.Now().Format("150405.000000000")
	run := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	id := func(q string, args ...any) string {
		t.Helper()
		var v string
		if err := db.QueryRow(q+" RETURNING id::text", args...).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	u := id("INSERT INTO users(username,password_hash,role,platform_admin) VALUES($1,'unused','admin',true)", origin)
	defer run("DELETE FROM users WHERE id=$1", u)
	run("INSERT INTO headscale_client_enrollments(origin,user_id,node_id,machine_key) VALUES($1,$2,'1','manager'),($1,$2,'2','ordinary')", origin, u)
	defer run("DELETE FROM headscale_client_enrollments WHERE origin=$1", origin)
	run("UPDATE headscale_client_enrollments SET gateway_scope='mesh',application_state='registered' WHERE origin=$1 AND node_id='2'", origin)
	for i, name := range []string{"a", "b"} {
		key := origin + name
		school := id("INSERT INTO schools(name) VALUES($1)", key)
		defer run("DELETE FROM schools WHERE id=$1", school)
		dept := id("INSERT INTO canteens(school_id,name) VALUES($1,'test')", school)
		defer run("DELETE FROM canteens WHERE id=$1", dept)
		gw := id("INSERT INTO gateways(gateway_id,canteen_id,public_key,status) VALUES($1,$2,$1,'online')", key, dept)
		defer run("DELETE FROM gateways WHERE id=$1", gw)
		run("INSERT INTO gateway_headscale_nodes(gateway_db_id,origin,preauth_key_id,preauth_expires_at,node_id,machine_key) VALUES($1,$2,$3,now(),$3,$3)", gw, origin, name)
		run("INSERT INTO gateway_allowed_networks(gateway_id,cidr) VALUES($1,'192.168.1.0/24')", gw)
		defer run("DELETE FROM gateway_allowed_networks WHERE gateway_id=$1", gw)
		run("INSERT INTO devices(gateway_id,current_ip,web_enabled,web_port,ssh_enabled) VALUES($1,'192.168.1.20',true,80,false),($1,'192.168.2.20',true,80,false)", gw)
		defer run("DELETE FROM devices WHERE gateway_id=$1", gw)
		local, err := a.headscalePolicyGrants(ctx, origin, browserAutoNode())
		if err != nil || len(local) != 4*(i+1) {
			t.Fatalf("gateway expansion %v %v", local, err)
		}
		lan, err := a.headscaleLANPolicyGrants(ctx, origin)
		if err != nil || len(lan) != 2*(i+1) {
			t.Fatalf("LAN expansion %v %v", lan, err)
		}
		for _, g := range lan {
			if !g.validPort() {
				t.Fatalf("invalid scoped route %+v", g)
			}
		}

	}
	run("UPDATE headscale_client_enrollments SET gateway_scope='all' WHERE origin=$1 AND node_id='2'", origin)
	lan, err := a.headscaleLANPolicyGrants(ctx, origin)
	if err != nil || len(lan) != 2 {
		t.Fatalf("scope reduction %v %v", lan, err)
	}
	run("UPDATE headscale_client_enrollments SET gateway_scope='' WHERE origin=$1 AND node_id='2'", origin)
	check := func(want int) {
		t.Helper()
		local, err := a.headscalePolicyGrants(ctx, origin, browserAutoNode())
		if err != nil {
			t.Fatal(err)
		}
		lan, err := a.headscaleLANPolicyGrants(ctx, origin)
		if err != nil {
			t.Fatal(err)
		}
		if len(local) != 2*want || len(lan) != want {
			t.Fatalf("local=%d lan=%d", len(local), len(lan))
		}
		for _, g := range append(local, lan...) {
			if g.SourceID != "1" {
				t.Fatal("ordinary client granted")
			}
		}
		if want > 0 && (lan[0].GatewayID == lan[1].GatewayID || lan[0].Site == lan[1].Site || lan[0].Network != lan[1].Network) {
			t.Fatal("wrong overlapping targets")
		}
	}
	check(2)
	run("UPDATE headscale_client_enrollments SET revoked_at=now() WHERE origin=$1 AND node_id='1'", origin)
	check(0)
}

func TestBrowserRefusesNonTunnelSource(t *testing.T) {
	t.Setenv("HEADSCALE_USERSPACE_EXPERIMENTAL", "false")
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	dst := listener.Addr().(*net.TCPAddr).AddrPort()
	a := &app{browserRoutes: browserRoutes{
		{gateway: "gw", kind: "terminal_config"}: {source: dst.Addr(), destination: dst},
	}}
	conn, err := a.dialSessionTarget(context.Background(), &remoteSession{GatewayID: "gw", TargetType: "terminal_config"})
	if err == nil {
		conn.Close()
		t.Fatal("browser dial escaped the mesh interface")
	}
}
