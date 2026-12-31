package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func cleanupTestDB(t *testing.T, handler http.HandlerFunc) (*sql.DB, string) {
	t.Helper()
	dsn, err := tenantTestDatabaseURL(os.Getenv("TEST_TENANT_DATABASE_URL"), os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Skip(err)
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := migrate(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	old := headscaleHTTPClient
	headscaleHTTPClient = srv.Client()
	t.Cleanup(func() { headscaleHTTPClient = old })
	t.Setenv("HEADSCALE_URL", srv.URL)
	t.Setenv("HEADSCALE_API_KEY", "test")
	t.Setenv("HEADSCALE_BROWSER_NODE_ID", "1")
	return db, srv.URL
}

func TestOrphanDeleteAuditFailurePostgres(t *testing.T) {
	t.Setenv("HEADSCALE_MANAGE_CLIENT_POLICY", "true")
	t.Setenv("HEADSCALE_CLIENT_USER_ID", "8")
	node := headscaleNodeDetails{headscaleNode: headscaleNode{ID: "55"}, MachineKey: "private-test-key",
		CreatedAt: time.Now().Add(-time.Hour).Format(time.RFC3339)}
	node.User.ID = "8"
	var online, deleted atomic.Bool
	db, origin := cleanupTestDB(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/node":
			nodes := []headscaleNodeDetails{}
			if !deleted.Load() {
				n := node
				n.Online = online.Load()
				nodes = append(nodes, n)
			}
			jsonOut(w, map[string]any{"nodes": nodes})
		case "DELETE /api/v1/node/55":
			if online.Load() || deleted.Swap(true) {
				t.Error("deleted a live node or repeated the delete")
			}
			jsonOut(w, struct{}{})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	})
	a := &app{db: db, headscalePolicyWake: make(chan struct{}, 1)}
	// Invalid UUID forces just the audit INSERT to fail.
	ctx := context.WithValue(context.Background(), principalKey{}, loginSession{UserID: "invalid-actor"})
	token := a.orphanTokens(ctx, origin, []headscaleNodeDetails{node})[node.ID]
	remove := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		body := fmt.Sprintf(`{"nodeId":"55","orphanToken":%q}`, token)
		a.deleteOrphanNode(w, httptest.NewRequest("DELETE", "/", strings.NewReader(body)).WithContext(ctx))
		return w
	}
	online.Store(true)
	if w := remove(); w.Code != 409 || deleted.Load() || len(a.headscalePolicyWake) != 0 {
		t.Fatalf("stale token accepted: %d %s", w.Code, w.Body.String())
	}
	online.Store(false)
	var logs strings.Builder
	defer log.SetOutput(log.Writer())
	log.SetOutput(&logs)
	w := remove()
	var out struct{ Deleted, AuditWarning bool }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || !out.Deleted || !out.AuditWarning ||
		!deleted.Load() || len(a.headscalePolicyWake) != 1 {
		t.Fatalf("lost confirmed deletion: %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(logs.String(), "node_id=55") || !strings.Contains(logs.String(), "actor_id=invalid-actor") ||
		strings.Contains(logs.String(), node.MachineKey) || strings.Contains(logs.String(), token) {
		t.Fatal("invalid audit fallback log")
	}
}

func TestRetireGatewayBatchPostgres(t *testing.T) {
	var reads, writes atomic.Int32
	db, origin := cleanupTestDB(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/node":
			reads.Add(1)
			fmt.Fprint(w, `{"nodes":[
				{"id":"72","machineKey":"m72","approvedRoutes":["fd7a:115c:a1e0:b1a::/64"]},
				{"id":"73","machineKey":"m73","approvedRoutes":["10.0.0.0/24"]}
			]}`)
		case "POST /api/v1/node/72/approve_routes":
			var in struct{ Routes []string }
			if json.NewDecoder(r.Body).Decode(&in) != nil || in.Routes == nil || len(in.Routes) != 0 {
				t.Error("expected an explicit empty route list")
			}
			writes.Add(1)
			jsonOut(w, struct{}{})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	})
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var school string
	err = tx.QueryRowContext(ctx, `WITH s AS (INSERT INTO schools(name) VALUES('cleanup') RETURNING id),
 c AS (INSERT INTO canteens(school_id,name) SELECT id,'test' FROM s RETURNING id),
 g AS (INSERT INTO gateways(gateway_id,canteen_id,public_key) SELECT gen_random_uuid()::text,id,'test' FROM c,generate_series(1,2) RETURNING id),
 n AS (SELECT id,(71+row_number() OVER (ORDER BY id))::text AS num FROM g),
 b AS (INSERT INTO gateway_headscale_nodes(gateway_db_id,origin,node_id,machine_key,preauth_key_id,preauth_expires_at)
 SELECT id,$1,num,'m'||num,num,now() FROM n)
 SELECT id::text FROM s`, origin).Scan(&school)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HEADSCALE_BROWSER_NODE_ID", "73")
	if err := retireGatewayBindings(ctx, tx, withdrawGatewayRoutes, schoolBindings, school); err == nil || writes.Load() != 0 {
		t.Fatal("protected second node must prevent the first withdrawal")
	}
	t.Setenv("HEADSCALE_BROWSER_NODE_ID", "1")
	reads.Store(0)
	if err := retireGatewayBindings(ctx, tx, withdrawGatewayRoutes, schoolBindings, school); err != nil {
		t.Fatal(err)
	}
	if reads.Load() != 1 || writes.Load() != 1 {
		t.Fatalf("got %d lists and %d route writes", reads.Load(), writes.Load())
	}
}

func TestSuspendGatewayRoutesPostgres(t *testing.T) {
	var writes atomic.Int32
	db, origin := cleanupTestDB(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/node":
			fmt.Fprint(w, `{"nodes":[{"id":"72","machineKey":"m72","approvedRoutes":["fd7a:115c:a1e0:b1a:0:1:c0a8:100/120","10.0.0.0/24"]}]}`)
		case "POST /api/v1/node/72/approve_routes":
			var in struct{ Routes []string }
			if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.Routes) != 1 || in.Routes[0] != "10.0.0.0/24" {
				t.Error("suspension should withdraw only 4via6 routes")
			}
			writes.Add(1)
			jsonOut(w, struct{}{})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	})
	t.Setenv("HEADSCALE_MANAGE_CLIENT_POLICY", "true")
	t.Setenv("HEADSCALE_USERSPACE_EXPERIMENTAL", "true")
	t.Setenv("HEADSCALE_LAN_EXPERIMENTAL", "true")
	var org, dept, other, actor, gateway, physicalID string
	err := db.QueryRow(`WITH s AS (INSERT INTO schools(name) VALUES(gen_random_uuid()::text) RETURNING id),
 c AS (INSERT INTO canteens(school_id,name) SELECT id,'parent' FROM s RETURNING id),
 leaf AS (INSERT INTO canteens(school_id,parent_id,name) SELECT s.id,c.id,'with gateway' FROM s,c RETURNING id),
 d AS (INSERT INTO canteens(school_id,name) SELECT id,'other' FROM s RETURNING id),
 u AS (INSERT INTO users(username,password_hash,role,platform_admin) VALUES(gen_random_uuid()::text,'x','admin',true) RETURNING id),
 g AS (INSERT INTO gateways(gateway_id,canteen_id,public_key,last_heartbeat) SELECT gen_random_uuid()::text,id,'test',now() FROM leaf RETURNING id,gateway_id),
 client AS (INSERT INTO headscale_client_enrollments(origin,user_id,node_id,machine_key,gateway_scope,application_state)
 SELECT $1,id,'73','m73','mesh','registered' FROM u RETURNING id),
 saved AS (INSERT INTO headscale_client_gateway_grants(client_id,gateway_db_id,port) SELECT client.id,g.id,22 FROM client,g),
 lan AS (INSERT INTO gateway_allowed_networks(gateway_id,cidr) SELECT id,'192.168.1.0/24' FROM g),
 b AS (INSERT INTO gateway_headscale_nodes(gateway_db_id,origin,node_id,machine_key,preauth_key_id,preauth_expires_at)
 SELECT id,$1,'72','m72','72',now() FROM g)
 SELECT s.id::text,c.id::text,d.id::text,u.id::text,g.id::text,g.gateway_id FROM s,c,d,u,g`, origin).Scan(&org, &dept, &other, &actor, &gateway, &physicalID)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DELETE FROM users WHERE id=$1", actor)
	defer db.Exec("DELETE FROM schools WHERE id=$1", org)
	defer db.Exec("DELETE FROM canteens WHERE school_id=$1", org)
	defer db.Exec("DELETE FROM gateways WHERE id=$1", gateway)
	defer db.Exec("DELETE FROM gateway_allowed_networks WHERE gateway_id=$1", gateway)
	defer db.Exec("DELETE FROM gateway_headscale_nodes WHERE gateway_db_id=$1", gateway)
	defer db.Exec("DELETE FROM headscale_client_enrollments WHERE origin=$1", origin)
	a := &app{db: db, headscalePolicyWake: make(chan struct{}, 1), operatorTokens: map[string]loginSession{
		credentialHash("suspend"): {UserID: actor, Role: "admin", Version: 1, ExpiresAt: time.Now().Add(time.Hour)},
	}}
	patch := func(id, state string, code int, wantWrites int32, wake bool) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPatch, "/", strings.NewReader(`{"state":"`+state+`"}`))
		r.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "suspend"})
		w := httptest.NewRecorder()
		if id == org {
			a.tenantOrganizationDetail(w, r, id)
		} else {
			a.tenantDepartmentDetail(w, r, id, false)
		}
		if w.Code != code || writes.Load() != wantWrites || (len(a.headscalePolicyWake) > 0) != wake {
			t.Fatalf("state %s: %d %s, writes=%d wake=%d", state, w.Code, w.Body, writes.Load(), len(a.headscalePolicyWake))
		}
		if code == http.StatusServiceUnavailable && !strings.Contains(w.Body.String(), "更改未保存") {
			t.Fatalf("route withdrawal failure must report unsaved changes: %s", w.Body)
		}
		if wake {
			<-a.headscalePolicyWake
		}
	}
	// Keep the listeners ready even during suspension to exercise the policy
	// checks independently of gateway disconnects and lease expiry.
	until := time.Now().Add(time.Minute)
	policy := &app{db: db, conns: map[string]*agentConn{physicalID: {headscaleLAN: headscaleLANPreparation{
		userspace: true, address: netip.MustParseAddr("100.64.0.72"),
		localReady: map[int]bool{22: true, 80: true}, readyUntil: map[int]time.Time{22: until, 80: until},
	}}}}
	checkAccess := func(want int) {
		t.Helper()
		ctx := context.Background()
		node := headscaleNodeDetails{headscaleNode: headscaleNode{ID: "72"}, MachineKey: "m72"}
		routes, err := a.gatewayViaRoutes(ctx, origin, "test", gateway, node)
		if err != nil || len(routes) != want {
			t.Fatalf("child routes=%v, want %d, err=%v", routes, want, err)
		}
		var recovering string
		if err := db.QueryRowContext(ctx, recoveringGatewaysSQL, origin).Scan(&recovering); err != nil || (recovering == physicalID) != (want == 1) {
			t.Fatalf("startup recovery gateway=%q, want %d, err=%v", recovering, want, err)
		}
		local, err := policy.headscalePolicyGrants(ctx, origin, browserAutoNode())
		if err != nil {
			t.Fatal(err)
		}
		lan, err := policy.headscaleLANPolicyGrants(ctx, origin)
		if err != nil {
			t.Fatal(err)
		}
		grants, err := policy.authorizedHeadscalePolicyGrants(ctx, origin)
		if err != nil {
			t.Fatal(err)
		}
		authorized := 0
		for _, grant := range grants {
			if grant.GatewayID == physicalID {
				authorized++
			}
		}
		if len(local) != 2*want || len(lan) != want || authorized != 3*want {
			t.Fatalf("child gateway: local=%d LAN=%d authorized=%d, want %d/%d/%d", len(local), len(lan), authorized, 2*want, want, 3*want)
		}
		saved, err := policy.gatewayGrantRows(ctx, origin, "", false)
		if err != nil || len(saved) != 1 || saved[0].GatewayID != physicalID || saved[0].Port != 22 {
			t.Fatalf("saved grant unavailable to admin: %v, err=%v", saved, err)
		}
	}
	patch(other, "suspended", 200, 0, true)
	checkAccess(1)
	patch(dept, "suspended", 200, 1, true)
	checkAccess(0)
	patch(dept, "active", 200, 1, true)
	checkAccess(1)
	t.Setenv("HEADSCALE_BROWSER_NODE_ID", "72")
	patch(dept, "suspended", 503, 1, false)
	patch(org, "suspended", 503, 1, false)
	checkAccess(1)
	t.Setenv("HEADSCALE_BROWSER_NODE_ID", "1")
	patch(org, "suspended", 200, 2, true)
	patch(org, "suspended", 200, 2, false)
	checkAccess(0)
	patch(org, "active", 200, 2, true)
	checkAccess(1)
}
