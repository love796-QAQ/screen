package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"testing"
	"time"
)

// This is intentionally a red regression test until pending-list reads
// registry presence for a deleted physical row after an authenticated heartbeat.
func TestGatewayHeartbeatMakesTrashedRegistryPending(t *testing.T) {
	dsn, err := tenantTestDatabaseURL(os.Getenv("TEST_TENANT_DATABASE_URL"), os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Skip(err)
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	var id, user string
	if err = db.QueryRowContext(ctx, `INSERT INTO gateways(gateway_id,public_key,status,deleted_at) VALUES('gateway-lifecycle-red','lifecycle-key','pending',now()) RETURNING id::text`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRowContext(ctx, `INSERT INTO users(username,password_hash,role,platform_admin) VALUES('gateway-lifecycle-admin','x','admin',true) RETURNING id::text`).Scan(&user); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM gateways WHERE id::text=$1`, id)
		_, _ = db.ExecContext(ctx, `DELETE FROM users WHERE id::text=$1`, user)
	}()
	a := &app{db: db, memory: map[string]*Gateway{}, operatorTokens: map[string]loginSession{credentialHash("lifecycle"): {UserID: user, Role: "admin", Version: 1, ExpiresAt: time.Now().Add(time.Hour)}}}
	list := func() []Gateway {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/gateways/pending", nil)
		r.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "lifecycle"})
		w := httptest.NewRecorder()
		a.list(w, r)
		if w.Code != 200 {
			t.Fatalf("pending list status=%d body=%s", w.Code, w.Body.String())
		}
		var out []Gateway
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	for _, g := range list() {
		if g.GatewayID == "gateway-lifecycle-red" {
			t.Fatal("trashed gateway appeared before heartbeat")
		}
	}
	if _, err = a.heartbeat(ctx, "gateway-lifecycle-red", heartbeatMessage{}); err != nil {
		t.Fatal(err)
	}
	present := 0
	for _, g := range list() {
		if g.GatewayID == "gateway-lifecycle-red" {
			present++
		}
	}
	if present != 1 {
		t.Fatalf("heartbeat-reappeared gateway pending count=%d", present)
	}
	var deleted int
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM gateways WHERE gateway_id='gateway-lifecycle-red' AND deleted_at IS NOT NULL`).Scan(&deleted); err != nil {
		t.Fatal(err)
	}
	if deleted != 1 {
		t.Fatal("heartbeat restored trashed business row")
	}
}

func TestCrossOrganizationBindKeepsOldGatewayBusinessIsolated(t *testing.T) {
	dsn, err := tenantTestDatabaseURL(os.Getenv("TEST_TENANT_DATABASE_URL"), os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Skip(err)
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	var aID, bID, aDept, bDept, gID, oldDevice, admin string
	must := func(e error) {
		if e != nil {
			t.Fatal(e)
		}
	}
	must(migrate(ctx, db))
	must(db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES('rebind-a') RETURNING id::text`).Scan(&aID))
	must(db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES('rebind-b') RETURNING id::text`).Scan(&bID))
	defer func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM gateway_assignment_history WHERE gateway_id IN (SELECT id FROM gateways WHERE id::text=$1 OR canteen_id::text=$2)`, gID, bDept)
		_, _ = db.ExecContext(ctx, `DELETE FROM users WHERE id::text=$1`, admin)
		_, _ = db.ExecContext(ctx, `DELETE FROM devices WHERE id::text=$1`, oldDevice)
		_, _ = db.ExecContext(ctx, `DELETE FROM gateways WHERE id::text=$1 OR canteen_id::text=$2`, gID, bDept)
		_, _ = db.ExecContext(ctx, `DELETE FROM canteens WHERE school_id::text IN ($1,$2)`, aID, bID)
		_, _ = db.ExecContext(ctx, `DELETE FROM schools WHERE id::text IN ($1,$2)`, aID, bID)
	}()
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,'a') RETURNING id::text`, aID).Scan(&aDept))
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,'b') RETURNING id::text`, bID).Scan(&bDept))
	physicalID := "rebind-" + aID
	must(db.QueryRowContext(ctx, `INSERT INTO gateways(gateway_id,canteen_id,public_key,status) VALUES($2,$1::uuid,'key','online') RETURNING id::text`, aDept, physicalID).Scan(&gID))
	must(db.QueryRowContext(ctx, `INSERT INTO devices(gateway_id,name) VALUES($1::uuid,'old-device') RETURNING id::text`, gID).Scan(&oldDevice))
	var approvals []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/api/v1/node/72/approve_routes" {
			var in struct{ Routes []string }
			if json.NewDecoder(r.Body).Decode(&in) != nil {
				t.Error("invalid routes")
			}
			approvals = in.Routes
			jsonOut(w, struct{}{})
			return
		}
		if r.URL.Path != "/api/v1/node" || r.Method != "GET" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		w.Write([]byte(`{"nodes":[{"id":"72","machineKey":"bound"}]}`))
	}))
	defer srv.Close()
	old := headscaleHTTPClient
	headscaleHTTPClient = srv.Client()
	defer func() { headscaleHTTPClient = old }()
	t.Setenv("HEADSCALE_URL", srv.URL)
	t.Setenv("HEADSCALE_API_KEY", "test")
	var oldSite int
	must(db.QueryRowContext(ctx, `INSERT INTO gateway_headscale_nodes(gateway_db_id,origin,node_id,machine_key,preauth_key_id,preauth_expires_at) VALUES($1,$2,'72','bound','used',now()) RETURNING via_site`, gID, srv.URL).Scan(&oldSite))
	app := &app{db: db, memory: map[string]*Gateway{}, operatorTokens: map[string]loginSession{}}
	must(db.QueryRowContext(ctx, `INSERT INTO users(username,password_hash,role,platform_admin) VALUES($1,'x','admin',true) RETURNING id::text`, physicalID).Scan(&admin))
	actor := context.WithValue(ctx, principalKey{}, loginSession{UserID: admin})
	var blocked string
	must(db.QueryRowContext(ctx, `WITH parent AS (
		INSERT INTO canteens(school_id,name,state) VALUES($1,'paused','suspended') RETURNING id)
		INSERT INTO canteens(school_id,name,parent_id) SELECT $1,'child',id FROM parent RETURNING id::text`, aID).Scan(&blocked))
	if _, err = app.updateGatewaySettings(actor, physicalID, gatewaySettingsRequest{CanteenID: blocked, AllowedNetworks: []string{}}); err != gatewayInputError("target department is unavailable") {
		t.Fatalf("move to child of suspended department: %v", err)
	}
	if _, err = app.bind(actor, physicalID, bindRequest{CanteenID: blocked}); err != gatewayInputError("target department is unavailable") {
		t.Fatalf("bind to child of suspended department: %v", err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO device_shares(id,gateway,department,gateway_key,owner_id,owner_version,target,web_port,web_tls,ssh_port,secret_hash,web_hash)
	VALUES($1,$1,$2,'key',$3,1,'gateway',0,false,22,'x','x')`, physicalID, aDept, admin)
	must(err)
	if _, err = app.bind(actor, physicalID, bindRequest{CanteenID: bDept, Name: "new"}); err != nil {
		t.Fatal(err)
	}
	current, err := app.loadGateway(ctx, physicalID)
	must(err)
	if current.OrganizationID != bID || current.CanteenID == nil || *current.CanteenID != bDept {
		t.Fatal("gateway settings returned the wrong organization or department")
	}
	var newID string
	must(db.QueryRowContext(ctx, `SELECT id::text FROM gateways WHERE gateway_id=$1`, physicalID).Scan(&newID))
	var newSite int
	must(db.QueryRowContext(ctx, `SELECT via_site FROM gateway_headscale_nodes WHERE gateway_db_id=$1 AND node_id='72' AND machine_key='bound'`, newID).Scan(&newSite))
	if newSite == oldSite {
		t.Fatal("old school site reused")
	}
	settings := gatewaySettingsRequest{OrganizationID: aID, CanteenID: bDept, Name: "new", AllowedNetworks: []string{"172.31.24.0/21"}}
	if _, err = app.updateGatewaySettings(ctx, physicalID, settings); err == nil {
		t.Fatal("accepted stale organization")
	}
	settings.OrganizationID = bID
	_, err = app.updateGatewaySettings(ctx, physicalID, settings)
	must(err)
	via := viaPrefix(newSite, netip.MustParsePrefix("172.31.24.0/21"))
	node := headscaleNodeDetails{headscaleNode: headscaleNode{ID: "72"}, MachineKey: "bound", AvailableRoutes: []string{via.String()}, ApprovedRoutes: []string{"10.10.0.0/16"}}
	routes, err := app.gatewayViaRoutes(ctx, srv.URL, "test", newID, node)
	must(err)
	if len(routes) != 1 || routes[0] != via || len(approvals) != 2 {
		t.Fatal("missing /21 advertisement or approvals", routes, approvals)
	}
	node.ApprovedRoutes = approvals
	settings.AllowedNetworks = []string{}
	_, err = app.updateGatewaySettings(ctx, physicalID, settings)
	must(err)
	routes, err = app.gatewayViaRoutes(ctx, srv.URL, "test", newID, node)
	must(err)
	if len(routes) != 0 || len(approvals) != 1 || approvals[0] != "10.10.0.0/16" {
		t.Fatal("clearing subnets affected unrelated routes", routes, approvals)
	}
	var newDevices, oldDevices int
	must(db.QueryRowContext(ctx, `SELECT count(*) FROM devices WHERE gateway_id::text=$1`, newID).Scan(&newDevices))
	must(db.QueryRowContext(ctx, `SELECT count(*) FROM devices WHERE gateway_id::text=$1`, gID).Scan(&oldDevices))
	if newDevices != 0 || oldDevices != 1 {
		t.Fatalf("cross-org device leak new=%d old=%d", newDevices, oldDevices)
	}
	var archived bool
	must(db.QueryRowContext(ctx, `SELECT revoked_at IS NOT NULL AND gateway<>$1 FROM device_shares WHERE id=$1`, physicalID).Scan(&archived))
	if !archived {
		t.Fatal("previous share remained active or followed the physical identity")
	}
	// The current physical row is bound to B, so restore by its physical ID must not reclaim it.
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	app.tenantGatewayRestore(w, r, physicalID)
	if w.Code == http.StatusOK {
		t.Fatal("restore reclaimed cross-org rebind")
	}
	_, err = app.unbind(actor, physicalID)
	must(err)
	if _, err = app.bind(ctx, physicalID, bindRequest{CanteenID: aDept}); err != errGatewayTransferDenied {
		t.Fatalf("unbound gateway could skip platform transfer check: %v", err)
	}
	_, err = app.bind(actor, physicalID, bindRequest{CanteenID: aDept})
	must(err)
	var moved bool
	must(db.QueryRowContext(ctx, `SELECT id<>$2 AND canteen_id=$3 FROM gateways WHERE gateway_id=$1`, physicalID, newID, aDept).Scan(&moved))
	if !moved {
		t.Fatal("explicit unbind let old business row follow gateway")
	}
	_, _ = db.ExecContext(ctx, `DELETE FROM gateways WHERE gateway_id=$1`, physicalID)
	_, _ = db.ExecContext(ctx, `DELETE FROM gateway_assignment_history WHERE gateway_id=$1`, newID)
	_, _ = db.ExecContext(ctx, `DELETE FROM gateways WHERE id=$1`, newID)
}
