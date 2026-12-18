package main

import (
	"bytes"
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

func TestTenantMultiDepartmentScopePostgres(t *testing.T) {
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
	suffix := fmt.Sprintf("multi-dept-%d", time.Now().UnixNano())
	insert := func(query string, args ...any) string {
		t.Helper()
		var id string
		if err := db.QueryRowContext(ctx, query+" RETURNING id::text", args...).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	school := insert("INSERT INTO schools(name) VALUES($1)", suffix)
	foreignSchool := insert("INSERT INTO schools(name) VALUES($1)", suffix+"-other")
	defer exec("DELETE FROM schools WHERE id::text IN ($1,$2)", school, foreignSchool)
	createDepartment := func(org, name, parent string) string {
		return insert("INSERT INTO canteens(school_id,name,parent_id) VALUES($1::uuid,$2,NULLIF($3,'')::uuid)", org, name, parent)
	}
	defer exec("DELETE FROM canteens WHERE school_id::text IN ($1,$2)", school, foreignSchool)
	first := createDepartment(school, "First", "")
	second := createDepartment(school, "Second", "")
	descendant := createDepartment(school, "Descendant", second)
	defer exec("DELETE FROM canteens WHERE id::text=$1", descendant)
	unselected := createDepartment(school, "Unselected", "")
	foreign := createDepartment(foreignSchool, "Foreign", "")
	user := insert("INSERT INTO users(username,password_hash,role) VALUES($1,'x','operator')", suffix)
	admin := insert("INSERT INTO users(username,password_hash,role,platform_admin) VALUES($1,'x','admin',true)", suffix+"-admin")
	defer exec("DELETE FROM users WHERE id::text IN ($1,$2)", user, admin)
	role := insert("INSERT INTO organization_roles(school_id,name) VALUES($1::uuid,'Custom')", school)
	legacyAdminRole := insert("INSERT INTO organization_roles(school_id,name,system_key) VALUES($1::uuid,'Legacy admin','org_admin')", school)
	membership := insert("INSERT INTO organization_memberships(user_id,school_id,department_id) VALUES($1::uuid,$2::uuid,$3::uuid)", user, school, first)
	exec("INSERT INTO organization_membership_roles(membership_id,role_id) VALUES($1::uuid,$2::uuid)", membership, role)
	exec(`INSERT INTO organization_role_permissions(role_id,action,scope) VALUES
		($1::uuid,'department.read','organization'),($1::uuid,'device.read','subtree'),($1::uuid,'audit.read','self_department'),($1::uuid,'ssh_terminal','organization')`, role)

	a := &app{db: db, operatorTokens: map[string]loginSession{
		credentialHash("scope-admin"): {UserID: admin, Role: "admin", Version: 1, ExpiresAt: time.Now().Add(time.Hour)},
		credentialHash("scope-user"):  {UserID: user, Role: "operator", Version: 1, ExpiresAt: time.Now().Add(time.Hour)},
	}}
	check := func(action, target string, want bool) {
		t.Helper()
		got, err := a.tenantOperationAllowed(ctx, user, school, target, action)
		if err != nil || got != want {
			t.Fatalf("action %s target %s: allowed=%v, want %v, error=%v", action, target, got, want, err)
		}
	}
	request := func(method, token string, body any) (*http.Request, *httptest.ResponseRecorder) {
		t.Helper()
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "/", bytes.NewReader(encoded))
		req.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: token})
		return req, httptest.NewRecorder()
	}
	patch := func(body map[string]any, want int) {
		t.Helper()
		req, rec := request(http.MethodPatch, "scope-admin", body)
		a.tenantMemberDetail(rec, req, school, user)
		if rec.Code != want {
			t.Fatalf("patch returned %d, want %d: %s", rec.Code, want, rec.Body.String())
		}
	}

	check("department.read", unselected, true)
	check("device.read", second, false)
	patch(map[string]any{"accessDepartmentIds": []string{foreign}}, http.StatusBadRequest)
	patch(map[string]any{"accessDepartmentIds": []string{first, second}}, http.StatusOK)
	patch(map[string]any{"roleIds": []string{legacyAdminRole}}, http.StatusBadRequest)
	check("department.read", unselected, false)
	check("department.read", "", false)
	check("device.read", first, true)
	check("device.read", descendant, true)
	check("audit.read", second, true)
	check("audit.read", descendant, false)

	req, rec := request(http.MethodGet, "scope-user", nil)
	a.canteens(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("department list returned %d: %s", rec.Code, rec.Body.String())
	}
	var departments []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &departments); err != nil || len(departments) != 3 {
		t.Fatalf("expected both selected trees in department list: %s, error=%v", rec.Body.String(), err)
	}
	req, rec = request(http.MethodGet, "scope-admin", nil)
	a.tenantMembers(rec, req, school)
	var members []struct{ AccessDepartmentIDs []string }
	if err := json.Unmarshal(rec.Body.Bytes(), &members); rec.Code != http.StatusOK || err != nil || len(members) != 1 || len(members[0].AccessDepartmentIDs) != 2 {
		t.Fatalf("scope missing from member list: %d %s, error=%v", rec.Code, rec.Body.String(), err)
	}

	createGateway := func(name, department string) string {
		return insert("INSERT INTO gateways(gateway_id,canteen_id,public_key,status) VALUES($1,$2::uuid,'key','online')", suffix+name, department)
	}
	allowedGateway := createGateway("-allowed", descendant)
	deniedGateway := createGateway("-denied", unselected)
	defer exec("DELETE FROM gateways WHERE id::text IN ($1,$2)", allowedGateway, deniedGateway)
	createSession := func(gateway string) string {
		return insert(`INSERT INTO remote_sessions(user_id,gateway_id,session_type,target_host,target_port,status,expires_at,access_action)
			VALUES($1::uuid,$2::uuid,'ssh','192.0.2.10',22,'active',now()+interval '1 hour','ssh_terminal')`, user, gateway)
	}
	allowedSession, deniedSession := createSession(allowedGateway), createSession(deniedGateway)
	defer exec("DELETE FROM remote_sessions WHERE user_id::text=$1", user)
	defer exec("DELETE FROM audit_logs WHERE target_user_id::text=$1", user)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	revoked, err := revokeSessions(ctx, tx, user, admin, false, "")
	if err != nil || len(revoked) != 1 || revoked[0] != deniedSession {
		t.Fatalf("session revocation chose %v, want [%s], error=%v", revoked, deniedSession, err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	patch(map[string]any{"accessDepartmentIds": []string{first}}, http.StatusOK)
	var sessionState string
	if err := db.QueryRowContext(ctx, "SELECT status FROM remote_sessions WHERE id::text=$1", allowedSession).Scan(&sessionState); err != nil || sessionState != "closed" {
		t.Fatalf("session after membership scope reduction: %q, error=%v", sessionState, err)
	}
	patch(map[string]any{"accessDepartmentIds": []string{first, second}}, http.StatusOK)

	patch(map[string]any{"departmentId": unselected}, http.StatusOK)
	check("device.read", unselected, false)
	check("device.read", descendant, true)
	patch(map[string]any{"accessDepartmentIds": []string{}}, http.StatusOK)
	check("device.read", first, false)
	patch(map[string]any{"accessDepartmentIds": nil}, http.StatusOK)
	check("department.read", "", true)

	// Defense in depth for an inconsistent assignment written outside the API.
	exec("UPDATE organization_memberships SET access_department_ids=ARRAY[$2::uuid] WHERE id::text=$1", membership, first)
	exec("INSERT INTO organization_membership_roles(membership_id,role_id) VALUES($1::uuid,$2::uuid)", membership, legacyAdminRole)
	check("organization.manage", "", false)
}
