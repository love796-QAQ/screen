package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/netip"
	"os"
	"testing"
	"time"
)

func TestViaPrefixKnownAddress(t *testing.T) {
	if got := viaPrefix(1, netip.MustParsePrefix("192.168.77.0/24")); got != netip.MustParsePrefix("fd7a:115c:a1e0:b1a:0:1:c0a8:4d00/120") {
		t.Fatal(got)
	}
}

func TestHeadscaleLANGrantScopePostgres(t *testing.T) {
	dsn, err := tenantTestDatabaseURL(os.Getenv("TEST_TENANT_DATABASE_URL"), os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Skip(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	suffix := fmt.Sprintf("hs-lan-%d", time.Now().UnixNano())
	insert := func(q string, args ...any) string {
		t.Helper()
		var id string
		if err := db.QueryRowContext(ctx, q+" RETURNING id::text", args...).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	school := insert(`INSERT INTO schools(name) VALUES($1)`, suffix)
	defer exec(`DELETE FROM schools WHERE id::text=$1`, school)
	dept := insert(`INSERT INTO canteens(school_id,name) VALUES($1::uuid,'test')`, school)
	defer exec(`DELETE FROM canteens WHERE id::text=$1`, dept)
	user := insert(`INSERT INTO users(username,password_hash,role) VALUES($1,'unused','operator')`, suffix)
	defer exec(`DELETE FROM users WHERE id::text=$1`, user)
	role := insert(`INSERT INTO organization_roles(school_id,name) VALUES($1::uuid,'test')`, school)
	defer exec(`DELETE FROM organization_roles WHERE id::text=$1`, role)
	member := insert(`INSERT INTO organization_memberships(user_id,school_id,department_id) VALUES($1::uuid,$2::uuid,$3::uuid)`, user, school, dept)
	defer exec(`DELETE FROM organization_memberships WHERE id::text=$1`, member)
	exec(`INSERT INTO organization_membership_roles(membership_id,role_id) VALUES($1::uuid,$2::uuid)`, member, role)
	exec(`INSERT INTO organization_role_permissions(role_id,action,scope) VALUES($1::uuid,'web_request','organization')`, role)
	gateway := insert(`INSERT INTO gateways(gateway_id,canteen_id,public_key,status) VALUES($1,$2::uuid,'test','online')`, suffix, dept)
	defer exec(`DELETE FROM gateways WHERE id::text=$1`, gateway)
	exec(`INSERT INTO gateway_allowed_networks(gateway_id,cidr) VALUES($1::uuid,'192.168.1.0/24')`, gateway)
	device := insert(`INSERT INTO devices(gateway_id,current_ip,web_port,web_enabled) VALUES($1::uuid,'192.168.1.10',8080,true)`, gateway)
	defer exec(`DELETE FROM devices WHERE id::text=$1`, device)
	t.Setenv("HEADSCALE_LAN_EXPERIMENTAL", "true")
	t.Setenv("HEADSCALE_MANAGE_CLIENT_POLICY", "true")
	t.Setenv("HEADSCALE_USERSPACE_EXPERIMENTAL", "true")
	origin := "https://" + suffix
	client := insert("INSERT INTO headscale_client_enrollments(origin,user_id,node_id,machine_key) VALUES($1,$2,'1','client')", origin, user)
	defer exec("DELETE FROM headscale_client_enrollments WHERE id=$1", client)
	add := func(gw, dev, node, kind string, port int) {
		exec("INSERT INTO gateway_headscale_nodes(gateway_db_id,origin,preauth_key_id,preauth_expires_at,node_id,machine_key) VALUES($1,$2,$3,now(),$3,$3) ON CONFLICT DO NOTHING", gw, origin, node)
		exec("INSERT INTO headscale_device_grants(client_id,device_id,gateway_db_id,service_kind,target_ip,target_port) VALUES($1,$2,$3,$4,'192.168.1.10',$5)", client, dev, gw, kind, port)
	}
	add(gateway, device, "2", "web", 8080)
	a := &app{db: db}
	target, port := device, 8080
	check := func(want bool) {
		t.Helper()
		grants, err := a.authorizedHeadscalePolicyGrants(ctx, origin)
		got := false
		for _, g := range grants {
			if g.DeviceID == target && g.Port == port && g.Site > 0 {
				got = true
			}
		}
		if err != nil || got != want {
			t.Fatalf("allowed=%v want=%v err=%v", got, want, err)
		}
	}
	check(true)
	exec(`UPDATE devices SET current_ip='192.168.1.11' WHERE id::text=$1`, device)
	check(false)
	exec(`UPDATE devices SET current_ip='192.168.1.10' WHERE id::text=$1`, device)
	exec(`DELETE FROM organization_role_permissions WHERE role_id::text=$1 AND action='web_request'`, role)
	check(false)
	add(gateway, device, "2", "tcp", 9000)
	port = 9000
	check(false)
	exec(`INSERT INTO organization_role_permissions(role_id,action,scope) VALUES($1::uuid,'device.headscale_tcp','organization')`, role)
	check(true)
	// A second school uses exactly the same private IP and service port. The
	// gateway identity and membership still decide which copy can be reached.
	schoolB := insert(`INSERT INTO schools(name) VALUES($1)`, suffix+"-b")
	defer exec(`DELETE FROM schools WHERE id::text=$1`, schoolB)
	deptB := insert(`INSERT INTO canteens(school_id,name) VALUES($1::uuid,'test')`, schoolB)
	defer exec(`DELETE FROM canteens WHERE id::text=$1`, deptB)
	gatewayB := insert(`INSERT INTO gateways(gateway_id,canteen_id,public_key,status) VALUES($1,$2::uuid,'test','online')`, suffix+"-b", deptB)
	defer exec(`DELETE FROM gateways WHERE id::text=$1`, gatewayB)
	exec(`INSERT INTO gateway_allowed_networks(gateway_id,cidr) VALUES($1::uuid,'192.168.1.0/24')`, gatewayB)
	deviceB := insert(`INSERT INTO devices(gateway_id,current_ip,web_port,web_enabled) VALUES($1::uuid,'192.168.1.10',8080,true)`, gatewayB)
	defer exec(`DELETE FROM devices WHERE id::text=$1`, deviceB)
	add(gatewayB, deviceB, "3", "web", 8080)
	target, port = deviceB, 8080
	check(false)
	roleB := insert(`INSERT INTO organization_roles(school_id,name) VALUES($1::uuid,'test')`, schoolB)
	defer exec(`DELETE FROM organization_roles WHERE id::text=$1`, roleB)
	memberB := insert(`INSERT INTO organization_memberships(user_id,school_id,department_id) VALUES($1::uuid,$2::uuid,$3::uuid)`, user, schoolB, deptB)
	defer exec(`DELETE FROM organization_memberships WHERE id::text=$1`, memberB)
	exec(`INSERT INTO organization_membership_roles(membership_id,role_id) VALUES($1::uuid,$2::uuid)`, memberB, roleB)
	exec(`INSERT INTO organization_role_permissions(role_id,action,scope) VALUES($1::uuid,'web_request','organization')`, roleB)
	check(true)
	// Moving an unchanged device must retire its grant on the old gateway.
	exec(`UPDATE devices SET gateway_id=$2::uuid WHERE id::text=$1`, deviceB, gateway)
	check(false)
}
