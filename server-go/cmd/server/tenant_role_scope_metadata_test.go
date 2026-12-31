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

// This opt-in test exercises the role HTTP handlers against the separately
// guarded test database.  Metadata is presentation state, but it must remain
// coupled to the persisted permission tuples so changing a default scope does
// not silently discard an explicit exception.
func TestTenantRoleScopeMetadataPostgres(t *testing.T) {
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
	suffix := fmt.Sprintf("role-meta-%d", time.Now().UnixNano())
	var org, dept, adminUser, adminRole string
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES($1) RETURNING id::text`, suffix).Scan(&org))
	defer func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM organization_memberships WHERE school_id::text=$1`, org)
		_, _ = db.ExecContext(ctx, `DELETE FROM organization_roles WHERE school_id::text=$1`, org)
		_, _ = db.ExecContext(ctx, `DELETE FROM canteens WHERE school_id::text=$1`, org)
		_, _ = db.ExecContext(ctx, `DELETE FROM schools WHERE id::text=$1`, org)
		_, _ = db.ExecContext(ctx, `DELETE FROM users WHERE id::text=$1`, adminUser)
	}()
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,$2) RETURNING id::text`, org, suffix).Scan(&dept))
	must(db.QueryRowContext(ctx, `INSERT INTO users(username,password_hash,role) VALUES($1,'x','operator') RETURNING id::text`, suffix).Scan(&adminUser))
	must(db.QueryRowContext(ctx, `INSERT INTO organization_roles(school_id,name,system_key) VALUES($1::uuid,$2,'org_admin') RETURNING id::text`, org, suffix).Scan(&adminRole))
	var membership string
	must(db.QueryRowContext(ctx, `INSERT INTO organization_memberships(user_id,school_id,department_id) VALUES($1::uuid,$2::uuid,$3::uuid) RETURNING id::text`, adminUser, org, dept).Scan(&membership))
	must(func() error {
		_, e := db.ExecContext(ctx, `INSERT INTO organization_membership_roles(membership_id,role_id) VALUES($1::uuid,$2::uuid)`, membership, adminRole)
		return e
	}())

	app := &app{db: db, operatorTokens: map[string]loginSession{
		credentialHash("role-admin"): {UserID: adminUser, Role: "operator", Version: 1, ExpiresAt: time.Now().Add(time.Hour)},
	}}
	call := func(method, path string, body any) *httptest.ResponseRecorder {
		var input *bytes.Reader
		if body == nil {
			input = bytes.NewReader(nil)
		} else {
			b, e := json.Marshal(body)
			must(e)
			input = bytes.NewReader(b)
		}
		req := httptest.NewRequest(method, "/", input)
		req.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "role-admin"})
		rr := httptest.NewRecorder()
		if method == http.MethodPatch || method == http.MethodDelete {
			app.tenantRoleDetail(rr, req, org, path)
		} else {
			app.tenantRoles(rr, req, org)
		}
		return rr
	}
	create := map[string]any{"name": suffix + "-custom", "defaultScope": "subtree", "scopeOverrides": []string{"gateway.scan", "legacy.unknown"}, "permissions": []map[string]string{{"action": "gateway.read", "scope": "subtree"}, {"action": "gateway.scan", "scope": "subtree"}, {"action": "legacy.unknown", "scope": "organization"}, {"action": "legacy.unknown", "scope": "subtree"}}}
	post := call(http.MethodPost, "", create)
	if post.Code != http.StatusOK {
		t.Fatalf("create role status=%d body=%s", post.Code, post.Body.String())
	}
	var created struct {
		ID string `json:"id"`
	}
	must(json.Unmarshal(post.Body.Bytes(), &created))
	if created.ID == "" {
		t.Fatal("create role returned no id")
	}
	get := call(http.MethodGet, "", nil)
	if get.Code != http.StatusOK {
		t.Fatalf("list roles status=%d body=%s", get.Code, get.Body.String())
	}
	var roles []struct {
		ID             string                 `json:"id"`
		DefaultScope   string                 `json:"defaultScope"`
		ScopeOverrides []string               `json:"scopeOverrides"`
		Permissions    []tenantRolePermission `json:"permissions"`
	}
	must(json.Unmarshal(get.Body.Bytes(), &roles))
	var got *struct {
		ID             string                 `json:"id"`
		DefaultScope   string                 `json:"defaultScope"`
		ScopeOverrides []string               `json:"scopeOverrides"`
		Permissions    []tenantRolePermission `json:"permissions"`
	}
	for i := range roles {
		if roles[i].ID == created.ID {
			got = &roles[i]
			break
		}
	}
	if got == nil || got.DefaultScope != "subtree" || len(got.ScopeOverrides) != 2 || got.ScopeOverrides[0] != "gateway.scan" || got.ScopeOverrides[1] != "legacy.unknown" {
		t.Fatalf("GET lost metadata: %#v", got)
	}
	// An override may equal the default and unknown legacy tuples are retained.
	if len(got.Permissions) != 4 {
		t.Fatalf("GET lost legacy multi-tuples: %#v", got.Permissions)
	}

	patch := map[string]any{"name": suffix + "-custom", "defaultScope": "organization", "scopeOverrides": []string{"gateway.scan", "legacy.unknown"}, "permissions": []map[string]string{{"action": "gateway.read", "scope": "organization"}, {"action": "gateway.scan", "scope": "subtree"}, {"action": "legacy.unknown", "scope": "organization"}, {"action": "legacy.unknown", "scope": "subtree"}}}
	updated := call(http.MethodPatch, created.ID, patch)
	if updated.Code != http.StatusOK {
		t.Fatalf("patch role status=%d body=%s", updated.Code, updated.Body.String())
	}
	var defaultScope sql.NullString
	var overrides string
	must(db.QueryRowContext(ctx, `SELECT default_scope,scope_overrides::text FROM organization_roles WHERE id::text=$1`, created.ID).Scan(&defaultScope, &overrides))
	if !defaultScope.Valid || defaultScope.String != "organization" || overrides != `["gateway.scan", "legacy.unknown"]` {
		t.Fatalf("patch metadata not persisted: default=%#v overrides=%s", defaultScope, overrides)
	}
	var followScope, overrideScope string
	must(db.QueryRowContext(ctx, `SELECT scope FROM organization_role_permissions WHERE role_id::text=$1 AND action='gateway.read'`, created.ID).Scan(&followScope))
	must(db.QueryRowContext(ctx, `SELECT scope FROM organization_role_permissions WHERE role_id::text=$1 AND action='gateway.scan'`, created.ID).Scan(&overrideScope))
	if followScope != "organization" || overrideScope != "subtree" {
		t.Fatalf("default/override tuples changed unexpectedly: %q %q", followScope, overrideScope)
	}

	// Empty permission roles still retain their default; legacy PATCH payloads
	// deliberately clear metadata rather than inventing a default.
	empty := call(http.MethodPost, "", map[string]any{"name": suffix + "-empty", "defaultScope": "self_department", "scopeOverrides": []string{}, "permissions": []any{}})
	if empty.Code != http.StatusOK {
		t.Fatalf("empty role status=%d body=%s", empty.Code, empty.Body.String())
	}
	var emptyRole struct {
		ID string `json:"id"`
	}
	must(json.Unmarshal(empty.Body.Bytes(), &emptyRole))
	must(db.QueryRowContext(ctx, `SELECT default_scope FROM organization_roles WHERE id::text=$1`, emptyRole.ID).Scan(&defaultScope))
	if !defaultScope.Valid || defaultScope.String != "self_department" {
		t.Fatalf("empty role default missing: %#v", defaultScope)
	}
	legacy := call(http.MethodPatch, emptyRole.ID, map[string]any{"name": suffix + "-empty", "permissions": []any{}})
	if legacy.Code != http.StatusOK {
		t.Fatalf("legacy patch status=%d body=%s", legacy.Code, legacy.Body.String())
	}
	must(db.QueryRowContext(ctx, `SELECT default_scope,scope_overrides::text FROM organization_roles WHERE id::text=$1`, emptyRole.ID).Scan(&defaultScope, &overrides))
	if defaultScope.Valid || overrides != "[]" {
		t.Fatalf("legacy patch did not clear metadata: default=%#v overrides=%s", defaultScope, overrides)
	}

	bad := call(http.MethodPost, "", map[string]any{"name": suffix + "-bad", "defaultScope": "subtree", "scopeOverrides": []string{}, "permissions": []map[string]string{{"action": "gateway.read", "scope": "organization"}}})
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("non-override differing scope status=%d body=%s", bad.Code, bad.Body.String())
	}
	protected := call(http.MethodPatch, adminRole, map[string]any{"name": "nope", "permissions": []any{}})
	if protected.Code != http.StatusConflict {
		t.Fatalf("org_admin protection status=%d body=%s", protected.Code, protected.Body.String())
	}
	noAuth := httptest.NewRecorder()
	app.tenantRoles(noAuth, httptest.NewRequest(http.MethodGet, "/", nil), org)
	if noAuth.Code != http.StatusUnauthorized {
		t.Fatalf("role gate status=%d", noAuth.Code)
	}
}

func TestRoleScopeMetadataDefaultScopeWithoutOverrides(t *testing.T) {
	defaultScope := "subtree"
	scope := tenantScope("subtree")
	body := tenantRoleRequest{
		DefaultScope: &defaultScope,
		Permissions:  []tenantRolePermission{{Action: "gateway.read", Scope: scope}},
	}
	got, ok := roleScopeMetadata(body)
	if !ok || got != "[]" {
		t.Fatalf("defaultScope without scopeOverrides must be accepted as no overrides, got %q ok=%v", got, ok)
	}
	body.Permissions = []tenantRolePermission{{Action: "gateway.read", Scope: tenantScope("organization")}}
	if _, ok := roleScopeMetadata(body); ok {
		t.Fatal("permission scope differing from defaultScope without an override must be rejected")
	}
	empty := []string{}
	body.ScopeOverrides = &empty
	body.Permissions = []tenantRolePermission{{Action: "gateway.read", Scope: scope}}
	if got, ok := roleScopeMetadata(body); !ok || got != "[]" {
		t.Fatalf("explicit empty scopeOverrides must be accepted, got %q ok=%v", got, ok)
	}
}
