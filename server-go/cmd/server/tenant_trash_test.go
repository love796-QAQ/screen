package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

func TestDepartmentTrashRejectsBoundGatewayInOwnOrChildTreePostgres(t *testing.T) {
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
	suffix := fmt.Sprintf("trash-bound-tree-%d", time.Now().UnixNano())
	var org, root, child, gateway string
	if err = db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES($1) RETURNING id::text`, suffix).Scan(&org); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM gateways WHERE id::text=$1`, gateway)
		_, _ = db.ExecContext(ctx, `DELETE FROM schools WHERE id::text=$1`, org)
	}()
	if err = db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,$2) RETURNING id::text`, org, suffix+"-root").Scan(&root); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,parent_id,name) VALUES($1::uuid,$2::uuid,$3) RETURNING id::text`, org, root, suffix+"-child").Scan(&child); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRowContext(ctx, `INSERT INTO gateways(gateway_id,canteen_id,public_key,status) VALUES($1,$2::uuid,'key','online') RETURNING id::text`, suffix, child).Scan(&gateway); err != nil {
		t.Fatal(err)
	}
	a := &app{db: db}
	if err = a.tenantTrashDepartmentTree(ctx, org, root, ""); !errors.Is(err, errDepartmentTreeHasBoundGateway) {
		t.Fatalf("parent delete with child gateway err=%v", err)
	}
	if err = a.tenantTrashDepartmentTree(ctx, org, child, ""); !errors.Is(err, errDepartmentTreeHasBoundGateway) {
		t.Fatalf("child delete with own gateway err=%v", err)
	}
	if _, err = db.ExecContext(ctx, `DELETE FROM gateways WHERE id::text=$1`, gateway); err != nil {
		t.Fatal(err)
	}
	if err = a.tenantTrashDepartmentTree(ctx, org, root, ""); err != nil {
		t.Fatalf("unbound tree delete err=%v", err)
	}
	var trashed int
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM canteens WHERE id::text IN ($1,$2) AND deleted_at IS NOT NULL AND state='trashed'`, root, child).Scan(&trashed); err != nil {
		t.Fatal(err)
	}
	if trashed != 2 {
		t.Fatalf("unbound tree delete trashed=%d", trashed)
	}
}

func TestTenantTrashPurgePostgres(t *testing.T) {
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
	suffix := fmt.Sprintf("trash-it-%d", time.Now().UnixNano())
	var org, purgeID, heldID, orgPurge, identityID string
	if err = db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES($1) RETURNING id::text`, suffix).Scan(&org); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM audit_logs WHERE canteen_id::text=$1`, heldID)
		_, _ = db.ExecContext(ctx, `DELETE FROM canteens WHERE school_id::text=$1`, org)
		_, _ = db.ExecContext(ctx, `DELETE FROM schools WHERE id::text=$1`, org)
		_, _ = db.ExecContext(ctx, `DELETE FROM ssh_identities WHERE id::text=$1`, identityID)
		_, _ = db.ExecContext(ctx, `DELETE FROM schools WHERE id::text=$1`, orgPurge)
	}()
	if err = db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name,state,deleted_at) VALUES($1::uuid,$2,'trashed',now()-interval '31 days') RETURNING id::text`, org, suffix+"-purge").Scan(&purgeID); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name,state,deleted_at) VALUES($1::uuid,$2,'trashed',now()-interval '31 days') RETURNING id::text`, org, suffix+"-held").Scan(&heldID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO audit_logs(canteen_id,result,created_at) VALUES($1::uuid,'retained-audit',now())`, heldID); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRowContext(ctx, `INSERT INTO schools(name,deleted_at,suspended_at) VALUES($1,now()-interval '31 days',now()-interval '31 days') RETURNING id::text`, suffix+"-org-purge").Scan(&orgPurge); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRowContext(ctx, `INSERT INTO ssh_identities(school_id,name,username,auth_type,secret_ciphertext) VALUES($1::uuid,$2,'root','password','\x00') RETURNING id::text`, orgPurge, suffix+"-identity").Scan(&identityID); err != nil {
		t.Fatal(err)
	}
	n, err := (&app{db: db}).purgeTenantTrash(ctx)
	if err != nil || n < 1 {
		t.Fatalf("purge failed: n=%d err=%v", n, err)
	}
	var purged, held, audits, goneOrg, goneIdentity int
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM canteens WHERE id::text=$1`, purgeID).Scan(&purged); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM canteens WHERE id::text=$1`, heldID).Scan(&held); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM audit_logs WHERE canteen_id::text=$1`, heldID).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM schools WHERE id::text=$1`, orgPurge).Scan(&goneOrg); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM ssh_identities WHERE id::text=$1`, identityID).Scan(&goneIdentity); err != nil {
		t.Fatal(err)
	}
	if purged != 0 || held != 0 || audits != 1 || goneOrg != 0 || goneIdentity != 0 {
		t.Fatalf("purge/audit preservation failure: purged=%d held=%d audits=%d org=%d identity=%d", purged, held, audits, goneOrg, goneIdentity)
	}
}

func TestDepartmentTrashBatchPreservesPriorStatePostgres(t *testing.T) {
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
	var org, root, active, suspended, old string
	if err = db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES('tree-batch-it') RETURNING id::text`).Scan(&org); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = db.ExecContext(ctx, `DELETE FROM schools WHERE id::text=$1`, org) }()
	for _, v := range []struct {
		name, state, parent string
		out                 *string
	}{{"root", "active", "", &root}, {"active", "active", "", &active}, {"suspended", "suspended", "", &suspended}, {"old", "trashed", "", &old}} {
		if v.parent == "" {
			err = db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name,state,deleted_at) VALUES($1::uuid,$2,$3,CASE WHEN $3='trashed' THEN now()-interval '1 day' END) RETURNING id::text`, org, v.name, v.state).Scan(v.out)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.ExecContext(ctx, `UPDATE canteens SET parent_id=$1::uuid WHERE id::text IN ($2,$3,$4)`, root, active, suspended, old); err != nil {
		t.Fatal(err)
	}
	a := &app{db: db}
	if err = a.tenantTrashDepartmentTree(ctx, org, root, ""); err != nil {
		t.Fatal(err)
	}
	// This mirrors the two public list contracts after a delete: the normal
	// directory must drop exactly these IDs while the trash view owns them.
	var normalAfterDelete, trashAfterDelete int
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM canteens WHERE school_id::text=$1 AND deleted_at IS NULL AND state IN ('active','suspended') AND id::text IN ($2,$3,$4)`, org, root, active, suspended).Scan(&normalAfterDelete); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM canteens WHERE school_id::text=$1 AND deleted_at IS NOT NULL AND id::text IN ($2,$3,$4)`, org, root, active, suspended).Scan(&trashAfterDelete); err != nil {
		t.Fatal(err)
	}
	if normalAfterDelete != 0 || trashAfterDelete != 3 {
		t.Fatalf("delete list split normal=%d trash=%d", normalAfterDelete, trashAfterDelete)
	}
	var s1, s2, s3 string
	db.QueryRowContext(ctx, `SELECT state FROM canteens WHERE id::text=$1`, active).Scan(&s1)
	db.QueryRowContext(ctx, `SELECT state FROM canteens WHERE id::text=$1`, suspended).Scan(&s2)
	db.QueryRowContext(ctx, `SELECT state FROM canteens WHERE id::text=$1`, old).Scan(&s3)
	if s1 != "trashed" || s2 != "trashed" || s3 != "trashed" {
		t.Fatalf("trash states %q %q %q", s1, s2, s3)
	}
	if err = a.tenantRestoreDepartmentTree(ctx, org, root); err != nil {
		t.Fatal(err)
	}
	db.QueryRowContext(ctx, `SELECT state FROM canteens WHERE id::text=$1`, active).Scan(&s1)
	db.QueryRowContext(ctx, `SELECT state FROM canteens WHERE id::text=$1`, suspended).Scan(&s2)
	db.QueryRowContext(ctx, `SELECT state FROM canteens WHERE id::text=$1`, old).Scan(&s3)
	if s1 != "active" || s2 != "suspended" || s3 != "trashed" {
		t.Fatalf("restore states %q %q %q", s1, s2, s3)
	}
	var normalAfterRestore, trashAfterRestore int
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM canteens WHERE school_id::text=$1 AND deleted_at IS NULL AND state IN ('active','suspended') AND id::text IN ($2,$3,$4)`, org, root, active, suspended).Scan(&normalAfterRestore); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM canteens WHERE school_id::text=$1 AND deleted_at IS NOT NULL AND id::text IN ($2,$3,$4)`, org, root, active, suspended).Scan(&trashAfterRestore); err != nil {
		t.Fatal(err)
	}
	if normalAfterRestore != 3 || trashAfterRestore != 0 {
		t.Fatalf("restore list split normal=%d trash=%d", normalAfterRestore, trashAfterRestore)
	}
	// A later delete makes a fresh batch for the restored portion.  Age every
	// trashed node past the retention period and verify purge walks the whole
	// tree bottom-up, including the suspended child that had a prior state.
	if err = a.tenantTrashDepartmentTree(ctx, org, root, ""); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `UPDATE canteens SET deleted_at=now()-interval '31 days' WHERE id::text IN ($1,$2,$3,$4)`, root, active, suspended, old); err != nil {
		t.Fatal(err)
	}
	if _, err = a.purgeTenantTrash(ctx); err != nil {
		t.Fatal(err)
	}
	var remaining int
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM canteens WHERE id::text IN ($1,$2,$3,$4)`, root, active, suspended, old).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("expected all aged tree nodes purged, remaining=%d", remaining)
	}
}
