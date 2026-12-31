package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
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
