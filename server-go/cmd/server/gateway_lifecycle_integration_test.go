package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	var aID, bID, aDept, bDept, gID, oldDevice string
	must := func(e error) {
		if e != nil {
			t.Fatal(e)
		}
	}
	must(db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES('rebind-a') RETURNING id::text`).Scan(&aID))
	must(db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES('rebind-b') RETURNING id::text`).Scan(&bID))
	defer func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM devices WHERE id::text=$1`, oldDevice)
		_, _ = db.ExecContext(ctx, `DELETE FROM gateways WHERE id::text=$1 OR canteen_id::text=$2`, gID, bDept)
		_, _ = db.ExecContext(ctx, `DELETE FROM canteens WHERE id::text IN ($1,$2)`, aDept, bDept)
		_, _ = db.ExecContext(ctx, `DELETE FROM schools WHERE id::text IN ($1,$2)`, aID, bID)
	}()
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,'a') RETURNING id::text`, aID).Scan(&aDept))
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,'b') RETURNING id::text`, bID).Scan(&bDept))
	physicalID := "rebind-" + aID
	must(db.QueryRowContext(ctx, `INSERT INTO gateways(gateway_id,canteen_id,public_key,status) VALUES($2,$1::uuid,'key','online') RETURNING id::text`, aDept, physicalID).Scan(&gID))
	must(db.QueryRowContext(ctx, `INSERT INTO devices(gateway_id,name) VALUES($1::uuid,'old-device') RETURNING id::text`, gID).Scan(&oldDevice))
	app := &app{db: db, memory: map[string]*Gateway{}, operatorTokens: map[string]loginSession{}}
	if _, err = app.bind(context.WithValue(ctx, principalKey{}, loginSession{}), physicalID, bindRequest{CanteenID: bDept, Name: "new"}); err != nil {
		t.Fatal(err)
	}
	var newID string
	must(db.QueryRowContext(ctx, `SELECT id::text FROM gateways WHERE gateway_id=$1`, physicalID).Scan(&newID))
	var newDevices, oldDevices int
	must(db.QueryRowContext(ctx, `SELECT count(*) FROM devices WHERE gateway_id::text=$1`, newID).Scan(&newDevices))
	must(db.QueryRowContext(ctx, `SELECT count(*) FROM devices WHERE gateway_id::text=$1`, gID).Scan(&oldDevices))
	if newDevices != 0 || oldDevices != 1 {
		t.Fatalf("cross-org device leak new=%d old=%d", newDevices, oldDevices)
	}
	// The current physical row is bound to B, so restore by its physical ID must not reclaim it.
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	app.tenantGatewayRestore(w, r, physicalID)
	if w.Code == http.StatusOK {
		t.Fatal("restore reclaimed cross-org rebind")
	}
}
