package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestTenantPendingGatewaysArePlatformOnlyAndRegularListRemainsTenantScoped(t *testing.T) {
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
	if err := db.PingContext(ctx); err != nil {
		t.Fatal(err)
	}

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	var orgA, orgB, deptA, deptB, platformUser, orgAdminUser, regularUser string
	must(db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES($1) RETURNING id::text`, "pending-a-"+suffix).Scan(&orgA))
	must(db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES($1) RETURNING id::text`, "pending-b-"+suffix).Scan(&orgB))
	defer func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM gateways WHERE gateway_id LIKE $1`, "pending-"+suffix+"-%")
		_, _ = db.ExecContext(ctx, `DELETE FROM users WHERE id::text IN ($1,$2,$3)`, platformUser, orgAdminUser, regularUser)
		_, _ = db.ExecContext(ctx, `DELETE FROM schools WHERE id::text IN ($1,$2)`, orgA, orgB)
	}()
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,'a') RETURNING id::text`, orgA).Scan(&deptA))
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,'b') RETURNING id::text`, orgB).Scan(&deptB))
	must(db.QueryRowContext(ctx, `INSERT INTO users(username,password_hash,role,platform_admin) VALUES($1,'x','admin',true) RETURNING id::text`, "pending-platform-"+suffix).Scan(&platformUser))
	must(db.QueryRowContext(ctx, `INSERT INTO users(username,password_hash,role) VALUES($1,'x','operator') RETURNING id::text`, "pending-org-admin-"+suffix).Scan(&orgAdminUser))
	must(db.QueryRowContext(ctx, `INSERT INTO users(username,password_hash,role) VALUES($1,'x','operator') RETURNING id::text`, "pending-regular-"+suffix).Scan(&regularUser))

	var orgAdminRole, readerRole, membership string
	must(db.QueryRowContext(ctx, `INSERT INTO organization_roles(school_id,name,system_key) VALUES($1::uuid,$2,'org_admin') RETURNING id::text`, orgA, "pending-admin-"+suffix).Scan(&orgAdminRole))
	must(db.QueryRowContext(ctx, `INSERT INTO organization_memberships(user_id,school_id,department_id) VALUES($1::uuid,$2::uuid,$3::uuid) RETURNING id::text`, orgAdminUser, orgA, deptA).Scan(&membership))
	must(func() error {
		_, err := db.ExecContext(ctx, `INSERT INTO organization_membership_roles(membership_id,role_id) VALUES($1::uuid,$2::uuid)`, membership, orgAdminRole)
		return err
	}())
	must(db.QueryRowContext(ctx, `INSERT INTO organization_roles(school_id,name) VALUES($1::uuid,$2) RETURNING id::text`, orgA, "pending-reader-"+suffix).Scan(&readerRole))
	must(func() error {
		_, err := db.ExecContext(ctx, `INSERT INTO organization_role_permissions(role_id,action,scope) VALUES($1::uuid,'gateway.read','self_department')`, readerRole)
		return err
	}())
	must(db.QueryRowContext(ctx, `INSERT INTO organization_memberships(user_id,school_id,department_id) VALUES($1::uuid,$2::uuid,$3::uuid) RETURNING id::text`, regularUser, orgA, deptA).Scan(&membership))
	must(func() error {
		_, err := db.ExecContext(ctx, `INSERT INTO organization_membership_roles(membership_id,role_id) VALUES($1::uuid,$2::uuid)`, membership, readerRole)
		return err
	}())

	unboundID := "pending-" + suffix + "-unbound"
	deletedID := "pending-" + suffix + "-deleted"
	boundAID := "pending-" + suffix + "-bound-a"
	boundBID := "pending-" + suffix + "-bound-b"
	must(func() error {
		_, err := db.ExecContext(ctx, `INSERT INTO gateways(gateway_id,public_key,status) VALUES($1,'pending-key-unbound','pending')`, unboundID)
		return err
	}())
	must(func() error {
		_, err := db.ExecContext(ctx, `INSERT INTO gateways(gateway_id,public_key,status,deleted_at) VALUES($1,'pending-key-deleted','pending',now())`, deletedID)
		return err
	}())
	must(func() error {
		_, err := db.ExecContext(ctx, `INSERT INTO gateways(gateway_id,canteen_id,public_key,status) VALUES($1,$2::uuid,'pending-key-a','online')`, boundAID, deptA)
		return err
	}())
	must(func() error {
		_, err := db.ExecContext(ctx, `INSERT INTO gateways(gateway_id,canteen_id,public_key,status) VALUES($1,$2::uuid,'pending-key-b','online')`, boundBID, deptB)
		return err
	}())

	a := &app{db: db, memory: map[string]*Gateway{}, operatorTokens: map[string]loginSession{
		credentialHash("pending-platform"):  {UserID: platformUser, Role: "admin", Version: 1, ExpiresAt: time.Now().Add(time.Hour)},
		credentialHash("pending-org-admin"): {UserID: orgAdminUser, Role: "operator", Version: 1, ExpiresAt: time.Now().Add(time.Hour)},
		credentialHash("pending-regular"):   {UserID: regularUser, Role: "operator", Version: 1, ExpiresAt: time.Now().Add(time.Hour)},
	}}
	// A heartbeat after deletion is the reappearance signal; it must remain a
	// deleted business row while becoming visible to the platform pending list.
	must(func() error { _, err := a.heartbeat(ctx, deletedID, heartbeatMessage{}); return err }())
	request := func(path, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: token})
		w := httptest.NewRecorder()
		a.list(w, r)
		return w
	}
	platformPending := request("/api/v1/gateways/pending", "pending-platform")
	if platformPending.Code != http.StatusOK {
		t.Fatalf("platform pending=%d %s", platformPending.Code, platformPending.Body.String())
	}
	var pending []Gateway
	must(json.Unmarshal(platformPending.Body.Bytes(), &pending))
	seen := map[string]bool{}
	for _, gateway := range pending {
		seen[gateway.GatewayID] = true
	}
	if !seen[unboundID] || !seen[deletedID] {
		t.Fatalf("platform pending missing unbound=%v reappearedDeleted=%v", seen[unboundID], seen[deletedID])
	}
	if got := request("/api/v1/gateways/pending", "pending-org-admin"); got.Code != http.StatusForbidden {
		t.Fatalf("organization admin pending=%d %s", got.Code, got.Body.String())
	}
	if got := request("/api/v1/gateways/pending", "pending-regular"); got.Code != http.StatusForbidden {
		t.Fatalf("regular user pending=%d %s", got.Code, got.Body.String())
	}

	regularList := request("/api/v1/gateways", "pending-regular")
	if regularList.Code != http.StatusOK {
		t.Fatalf("regular list=%d %s", regularList.Code, regularList.Body.String())
	}
	var regularGateways []Gateway
	must(json.Unmarshal(regularList.Body.Bytes(), &regularGateways))
	seen = map[string]bool{}
	for _, gateway := range regularGateways {
		seen[gateway.GatewayID] = true
	}
	if !seen[boundAID] || seen[boundBID] || seen[unboundID] || seen[deletedID] {
		t.Fatalf("regular list crossed tenant scope: a=%v b=%v unbound=%v deleted=%v", seen[boundAID], seen[boundBID], seen[unboundID], seen[deletedID])
	}
}
