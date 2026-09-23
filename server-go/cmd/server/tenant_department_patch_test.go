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

func TestTenantDepartmentPatchPostgres(t *testing.T) {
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
	if err = db.PingContext(ctx); err != nil {
		t.Fatal(err)
	}
	if err = migrate(ctx, db); err != nil {
		t.Fatalf("apply test migrations: %v", err)
	}

	suffix := fmt.Sprintf("department-patch-%d", time.Now().UnixNano())
	var org, otherOrg, root, child, race, otherParent, user, outsider, role, membership string
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES($1) RETURNING id::text`, suffix).Scan(&org))
	must(db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES($1) RETURNING id::text`, suffix+"-other").Scan(&otherOrg))
	defer func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM organization_memberships WHERE id::text=$1`, membership)
		_, _ = db.ExecContext(ctx, `DELETE FROM organization_roles WHERE id::text=$1`, role)
		_, _ = db.ExecContext(ctx, `DELETE FROM canteens WHERE school_id::text IN ($1,$2)`, org, otherOrg)
		_, _ = db.ExecContext(ctx, `DELETE FROM schools WHERE id::text IN ($1,$2)`, org, otherOrg)
		_, _ = db.ExecContext(ctx, `DELETE FROM users WHERE id::text IN ($1,$2)`, user, outsider)
	}()
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,$2) RETURNING id::text`, org, suffix+"-root").Scan(&root))
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,$2) RETURNING id::text`, org, suffix+"-child").Scan(&child))
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name,sort_order) VALUES($1::uuid,$2,3) RETURNING id::text`, org, suffix+"-race").Scan(&race))
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,$2) RETURNING id::text`, otherOrg, suffix+"-other-parent").Scan(&otherParent))
	must(db.QueryRowContext(ctx, `INSERT INTO users(username,password_hash,role) VALUES($1,'x','operator') RETURNING id::text`, suffix+"-admin").Scan(&user))
	must(db.QueryRowContext(ctx, `INSERT INTO users(username,password_hash,role) VALUES($1,'x','operator') RETURNING id::text`, suffix+"-outsider").Scan(&outsider))
	must(db.QueryRowContext(ctx, `INSERT INTO organization_roles(school_id,name,system_key) VALUES($1::uuid,'admin','org_admin') RETURNING id::text`, org).Scan(&role))
	must(db.QueryRowContext(ctx, `INSERT INTO organization_memberships(user_id,school_id,department_id) VALUES($1::uuid,$2::uuid,$3::uuid) RETURNING id::text`, user, org, root).Scan(&membership))
	must(func() error {
		_, err := db.ExecContext(ctx, `INSERT INTO organization_membership_roles(membership_id,role_id) VALUES($1::uuid,$2::uuid)`, membership, role)
		return err
	}())

	a := &app{db: db, operatorTokens: map[string]loginSession{
		credentialHash("department-admin"):    {UserID: user, Role: "operator", Version: 1, ExpiresAt: time.Now().Add(time.Hour)},
		credentialHash("department-outsider"): {UserID: outsider, Role: "operator", Version: 1, ExpiresAt: time.Now().Add(time.Hour)},
	}}
	request := func(token, id string, body any) *http.Request {
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPatch, "/", bytes.NewReader(payload))
		if token != "" {
			r.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: token})
		}
		return r
	}

	// A normal edit may change active/suspended state and attach to an active
	// same-organization parent.
	normal := httptest.NewRecorder()
	a.tenantDepartmentDetail(normal, request("department-admin", child, map[string]any{"name": "edited", "parentId": root, "state": "suspended", "sortOrder": 7}), child, false)
	if normal.Code != http.StatusOK {
		t.Fatalf("normal patch=%d %q", normal.Code, normal.Body.String())
	}
	var name, state, parent string
	var sort int
	must(db.QueryRowContext(ctx, `SELECT name,state,COALESCE(parent_id::text,''),sort_order FROM canteens WHERE id::text=$1`, child).Scan(&name, &state, &parent, &sort))
	if name != "edited" || state != "suspended" || parent != root || sort != 7 {
		t.Fatalf("normal patch persisted name=%q state=%q parent=%q sort=%d", name, state, parent, sort)
	}

	// Cross-organization and cyclic parents remain rejected.
	cross := httptest.NewRecorder()
	a.tenantDepartmentDetail(cross, request("department-admin", child, map[string]any{"parentId": otherParent}), child, false)
	if cross.Code != http.StatusConflict {
		t.Fatalf("cross-org parent patch=%d %q", cross.Code, cross.Body.String())
	}
	active := "active"
	resume := httptest.NewRecorder()
	a.tenantDepartmentDetail(resume, request("department-admin", child, map[string]any{"state": active}), child, false)
	if resume.Code != http.StatusOK {
		t.Fatalf("resume patch=%d %q", resume.Code, resume.Body.String())
	}
	cycle := httptest.NewRecorder()
	a.tenantDepartmentDetail(cycle, request("department-admin", root, map[string]any{"parentId": child}), root, false)
	if cycle.Code != http.StatusConflict {
		t.Fatalf("cycle parent patch=%d %q", cycle.Code, cycle.Body.String())
	}

	// PATCH waits behind the same transaction-scoped structure lock used by a
	// delete. Once the delete commits, PATCH observes the trashed row and cannot
	// write metadata that a later restore would preserve.
	lockTx, err := db.BeginTx(ctx, nil)
	must(err)
	must(lockTenantStructure(ctx, lockTx))
	type patchResult struct {
		code int
		body string
	}
	patchDone := make(chan patchResult, 1)
	go func() {
		recorder := httptest.NewRecorder()
		a.tenantDepartmentDetail(recorder, request("department-admin", race, map[string]any{"name": "must-not-write", "sortOrder": 99}), race, false)
		patchDone <- patchResult{code: recorder.Code, body: recorder.Body.String()}
	}()
	blocked := false
	for attempt := 0; attempt < 50; attempt++ {
		var waiters int
		must(db.QueryRowContext(ctx, `SELECT count(*) FROM pg_locks WHERE locktype='advisory' AND granted=false`).Scan(&waiters))
		if waiters != 0 {
			blocked = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !blocked {
		t.Fatal("department patch did not wait for the tenant structure lock")
	}
	_, err = lockTx.ExecContext(ctx, `UPDATE canteens SET state='trashed',deleted_at=now() WHERE id::text=$1`, race)
	must(err)
	must(lockTx.Commit())
	var serialized patchResult
	select {
	case serialized = <-patchDone:
	case <-time.After(2 * time.Second):
		t.Fatal("department patch did not resume after trash commit")
	}
	if serialized.code != http.StatusNotFound {
		t.Fatalf("serialized trashed patch=%d %q", serialized.code, serialized.body)
	}
	must(db.QueryRowContext(ctx, `SELECT name,COALESCE(parent_id::text,''),sort_order FROM canteens WHERE id::text=$1`, race).Scan(&name, &parent, &sort))
	if name != suffix+"-race" || parent != "" || sort != 3 {
		t.Fatalf("serialized patch rewrote metadata name=%q parent=%q sort=%d", name, parent, sort)
	}

	// A normal delete takes the same path and keeps an already-trashed subtree
	// unavailable to PATCH.
	if err = a.tenantTrashDepartmentTree(ctx, org, root, user); err != nil {
		t.Fatal(err)
	}
	trashed := httptest.NewRecorder()
	a.tenantDepartmentDetail(trashed, request("department-admin", child, map[string]any{"name": "must-not-write", "parentId": "", "sortOrder": 99}), child, false)
	if trashed.Code != http.StatusNotFound {
		t.Fatalf("trashed patch=%d %q", trashed.Code, trashed.Body.String())
	}
	must(db.QueryRowContext(ctx, `SELECT name,COALESCE(parent_id::text,''),sort_order FROM canteens WHERE id::text=$1`, child).Scan(&name, &parent, &sort))
	if name != "edited" || parent != root || sort != 7 {
		t.Fatalf("trashed patch rewrote metadata name=%q parent=%q sort=%d", name, parent, sort)
	}

	unauthenticated := httptest.NewRecorder()
	a.tenantDepartmentDetail(unauthenticated, request("", child, map[string]any{"name": "no"}), child, false)
	if unauthenticated.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated patch=%d %q", unauthenticated.Code, unauthenticated.Body.String())
	}
	forbidden := httptest.NewRecorder()
	a.tenantDepartmentDetail(forbidden, request("department-outsider", child, map[string]any{"name": "no"}), child, false)
	if forbidden.Code != http.StatusForbidden {
		t.Fatalf("outsider patch=%d %q", forbidden.Code, forbidden.Body.String())
	}
}
