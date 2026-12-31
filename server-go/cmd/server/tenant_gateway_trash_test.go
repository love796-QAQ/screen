package main

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestTenantGatewayTrashPostgres(t *testing.T) {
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
	var org, dept, user, role, unbound, bound, device string
	must := func(e error) {
		if e != nil {
			t.Fatal(e)
		}
	}
	must(db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES('gateway-trash-it') RETURNING id::text`).Scan(&org))
	defer func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM devices WHERE id::text=$1`, device)
		_, _ = db.ExecContext(ctx, `DELETE FROM gateways WHERE gateway_id IN ($1,$2)`, unbound, bound)
		_, _ = db.ExecContext(ctx, `DELETE FROM canteens WHERE id::text=$1`, dept)
		_, _ = db.ExecContext(ctx, `DELETE FROM schools WHERE id::text=$1`, org)
		_, _ = db.ExecContext(ctx, `DELETE FROM users WHERE id::text=$1`, user)
	}()
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,'d') RETURNING id::text`, org).Scan(&dept))
	must(db.QueryRowContext(ctx, `INSERT INTO users(username,password_hash,role) VALUES('gateway-trash-user','x','operator') RETURNING id::text`).Scan(&user))
	must(db.QueryRowContext(ctx, `INSERT INTO organization_roles(school_id,name,system_key) VALUES($1::uuid,'admin','org_admin') RETURNING id::text`, org).Scan(&role))
	var membership string
	must(db.QueryRowContext(ctx, `INSERT INTO organization_memberships(user_id,school_id,department_id) VALUES($1::uuid,$2::uuid,$3::uuid) RETURNING id::text`, user, org, dept).Scan(&membership))
	must(func() error {
		_, e := db.ExecContext(ctx, `INSERT INTO organization_membership_roles(membership_id,role_id) VALUES($1::uuid,$2::uuid)`, membership, role)
		return e
	}())
	must(func() error {
		_, e := db.ExecContext(ctx, `INSERT INTO gateways(gateway_id,public_key,status) VALUES('gw-trash-unbound','k','pending')`)
		return e
	}())
	unbound = "gw-trash-unbound"
	must(func() error {
		_, e := db.ExecContext(ctx, `INSERT INTO gateway_assignment_history(gateway_id,school_id,canteen_id,generation,state) SELECT id,$1::uuid,$2::uuid,1,'unbound' FROM gateways WHERE gateway_id=$3`, org, dept, unbound)
		return e
	}())
	must(db.QueryRowContext(ctx, `INSERT INTO devices(gateway_id,name) SELECT id,'keep' FROM gateways WHERE gateway_id=$1 RETURNING id::text`, unbound).Scan(&device))
	must(func() error {
		_, e := db.ExecContext(ctx, `INSERT INTO gateways(gateway_id,canteen_id,public_key,status) VALUES('gw-trash-bound',$1::uuid,'k','online')`, dept)
		return e
	}())
	bound = "gw-trash-bound"
	app := &app{db: db, operatorTokens: map[string]loginSession{credentialHash("t"): {UserID: user, Role: "operator", Version: 1, ExpiresAt: time.Now().Add(time.Hour)}}}
	var debugOrg string
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(h.school_id::text,'') FROM gateways g LEFT JOIN LATERAL (SELECT school_id FROM gateway_assignment_history WHERE gateway_id=g.id ORDER BY occurred_at DESC LIMIT 1) h ON true WHERE g.gateway_id=$1 AND g.canteen_id IS NULL AND g.deleted_at IS NULL FOR UPDATE OF g`, unbound).Scan(&debugOrg); err != nil || debugOrg != org {
		t.Fatalf("trash ownership SQL failed org=%q want=%q err=%v", debugOrg, org, err)
	}
	if allowed, err := app.tenantOperationAllowed(ctx, user, org, "", "organization.manage"); err != nil || !allowed {
		t.Fatalf("org admin gate allowed=%v err=%v", allowed, err)
	}
	req := func(method, id string) *http.Request {
		r := httptest.NewRequest(method, "/", nil)
		r.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "t"})
		return r
	}
	// Ordinary department deletion must fail before it reaches the recycle bin,
	// including a bound gateway in a descendant.  The response is user-facing,
	// so preserve the Chinese guidance rather than the old late English purge
	// error.
	boundDepartment := httptest.NewRecorder()
	app.tenantDepartmentDetail(boundDepartment, req(http.MethodDelete, dept), dept, false)
	if boundDepartment.Code != http.StatusConflict || !strings.Contains(boundDepartment.Body.String(), "仍绑定网关") {
		t.Fatalf("bound department delete=%d %q", boundDepartment.Code, boundDepartment.Body.String())
	}
	boundRec := httptest.NewRecorder()
	app.tenantGatewayTrash(boundRec, req(http.MethodDelete, bound), bound)
	if boundRec.Code == http.StatusNoContent {
		t.Fatal("bound gateway was deleted")
	}
	// Even an unavailable Headscale must not be contacted before authorization.
	t.Setenv("HEADSCALE_URL", "")
	_, err = db.ExecContext(ctx, `INSERT INTO gateway_headscale_nodes(gateway_db_id,origin,preauth_key_id,preauth_expires_at) SELECT id,'https://invalid.example','guard',now() FROM gateways WHERE gateway_id=$1`, unbound)
	must(err)
	_, err = db.ExecContext(ctx, "DELETE FROM organization_membership_roles WHERE membership_id=$1", membership)
	must(err)
	denied := httptest.NewRecorder()
	app.tenantGatewayTrash(denied, req(http.MethodDelete, unbound), unbound)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("expected 403 before route withdrawal, got %d %s", denied.Code, denied.Body.String())
	}
	_, err = db.ExecContext(ctx, "INSERT INTO organization_membership_roles(membership_id,role_id) VALUES($1,$2)", membership, role)
	must(err)
	_, err = db.ExecContext(ctx, `DELETE FROM gateway_headscale_nodes WHERE gateway_db_id=(SELECT id FROM gateways WHERE gateway_id=$1)`, unbound)
	must(err)
	trashRec := httptest.NewRecorder()
	app.tenantGatewayTrash(trashRec, req(http.MethodDelete, unbound), unbound)
	if trashRec.Code != http.StatusNoContent {
		t.Fatalf("trash=%d %s", trashRec.Code, trashRec.Body.String())
	}
	var deleted, kept int
	must(db.QueryRowContext(ctx, `SELECT count(*) FROM gateways WHERE gateway_id=$1 AND deleted_at IS NOT NULL`, unbound).Scan(&deleted))
	must(db.QueryRowContext(ctx, `SELECT count(*) FROM devices WHERE id::text=$1`, device).Scan(&kept))
	if deleted != 1 || kept != 1 {
		t.Fatalf("trash lost business state deleted=%d device=%d", deleted, kept)
	}
	// Platform recovery returns the same physical row to pending without a bind.
	_, err = db.ExecContext(ctx, `UPDATE users SET platform_admin=true WHERE id::text=$1`, user)
	must(err)
	activePurge := httptest.NewRecorder()
	app.tenantGatewayPurge(activePurge, req(http.MethodDelete, bound), bound)
	if activePurge.Code == http.StatusNoContent {
		t.Fatal("active/bound gateway was permanently deleted")
	}
	// The other two manual endpoints reject active records even for a platform
	// administrator, then allow an already-trashed record to be removed early.
	activeDepartment := httptest.NewRecorder()
	app.tenantTrashPurge(activeDepartment, req(http.MethodDelete, ""), org, "department", dept)
	if activeDepartment.Code == http.StatusNoContent {
		t.Fatal("active department was permanently deleted")
	}
	var manualDepartment string
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name,state,deleted_at,trash_batch) VALUES($1::uuid,'manual purge','trashed',now(),gen_random_uuid()) RETURNING id::text`, org).Scan(&manualDepartment))
	if _, err := app.bind(ctx, unbound, bindRequest{CanteenID: manualDepartment, Name: "must-not-bind"}); err == nil || err.Error() != "target department is unavailable" {
		t.Fatalf("bind to trashed department err=%v", err)
	}
	purgeDepartment := httptest.NewRecorder()
	app.tenantTrashPurge(purgeDepartment, req(http.MethodDelete, ""), org, "department", manualDepartment)
	if purgeDepartment.Code != http.StatusNoContent {
		t.Fatalf("manual department purge=%d %s", purgeDepartment.Code, purgeDepartment.Body.String())
	}
	var linkedDepartment, linkedGateway string
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name,state,deleted_at,trash_batch) VALUES($1::uuid,'linked purge','trashed',now(),gen_random_uuid()) RETURNING id::text`, org).Scan(&linkedDepartment))
	must(db.QueryRowContext(ctx, `INSERT INTO gateways(gateway_id,canteen_id,public_key,status) VALUES('gw-trash-purge-linked',$1::uuid,'k','online') RETURNING id::text`, linkedDepartment).Scan(&linkedGateway))
	linkedPurge := httptest.NewRecorder()
	app.tenantTrashPurge(linkedPurge, req(http.MethodDelete, ""), org, "department", linkedDepartment)
	if linkedPurge.Code != http.StatusConflict || !strings.Contains(linkedPurge.Body.String(), "无法彻底删除") {
		t.Fatalf("linked department purge=%d %q", linkedPurge.Code, linkedPurge.Body.String())
	}
	must(func() error {
		_, e := db.ExecContext(ctx, `DELETE FROM gateways WHERE id::text=$1`, linkedGateway)
		return e
	}())
	must(func() error {
		_, e := db.ExecContext(ctx, `DELETE FROM canteens WHERE id::text=$1`, linkedDepartment)
		return e
	}())
	activeOrganization := httptest.NewRecorder()
	app.tenantTrashOrganizationPurge(activeOrganization, req(http.MethodDelete, ""), org)
	if activeOrganization.Code == http.StatusNoContent {
		t.Fatal("active organization was permanently deleted")
	}
	// An organization administrator is not a platform recovery authority, and
	// cannot operate on a different organization's deleted department.
	must(func() error {
		_, e := db.ExecContext(ctx, `UPDATE users SET platform_admin=false WHERE id::text=$1`, user)
		return e
	}())
	notPlatform := httptest.NewRecorder()
	app.tenantTrashOrganizationPurge(notPlatform, req(http.MethodDelete, ""), org)
	if notPlatform.Code == http.StatusNoContent {
		t.Fatal("non-platform user purged an organization")
	}
	var otherOrg, otherDepartment string
	must(db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES('other-org') RETURNING id::text`).Scan(&otherOrg))
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name,state,deleted_at,trash_batch) VALUES($1::uuid,'other trash','trashed',now(),gen_random_uuid()) RETURNING id::text`, otherOrg).Scan(&otherDepartment))
	crossOrg := httptest.NewRecorder()
	app.tenantTrashPurge(crossOrg, req(http.MethodDelete, ""), otherOrg, "department", otherDepartment)
	if crossOrg.Code == http.StatusNoContent {
		t.Fatal("organization administrator purged another organization department")
	}
	must(func() error {
		_, e := db.ExecContext(ctx, `UPDATE users SET platform_admin=true WHERE id::text=$1`, user)
		return e
	}())
	var manualOrganization string
	must(db.QueryRowContext(ctx, `INSERT INTO schools(name,deleted_at,trash_batch) VALUES('manual org purge',now(),gen_random_uuid()) RETURNING id::text`).Scan(&manualOrganization))
	purgeOrganization := httptest.NewRecorder()
	app.tenantTrashOrganizationPurge(purgeOrganization, req(http.MethodDelete, ""), manualOrganization)
	if purgeOrganization.Code != http.StatusNoContent {
		t.Fatalf("manual organization purge=%d %s", purgeOrganization.Code, purgeOrganization.Body.String())
	}
	restore := httptest.NewRecorder()
	app.tenantGatewayRestore(restore, req(http.MethodPost, unbound), unbound)
	if restore.Code != http.StatusOK {
		t.Fatalf("restore=%d %s", restore.Code, restore.Body.String())
	}
	// A platform administrator may permanently remove a still-trashed physical
	// record before the retention window ends. Its dependent SSH/device state is
	// removed, while the endpoint is guarded by the deleted/unbound predicate.
	again := httptest.NewRecorder()
	app.tenantGatewayTrash(again, req(http.MethodDelete, unbound), unbound)
	if again.Code != http.StatusNoContent {
		t.Fatalf("second trash=%d %s", again.Code, again.Body.String())
	}
	purge := httptest.NewRecorder()
	app.tenantGatewayPurge(purge, req(http.MethodDelete, unbound), unbound)
	if purge.Code != http.StatusNoContent {
		t.Fatalf("purge=%d %s", purge.Code, purge.Body.String())
	}
	must(db.QueryRowContext(ctx, `SELECT count(*) FROM gateways WHERE gateway_id=$1`, unbound).Scan(&deleted))
	must(db.QueryRowContext(ctx, `SELECT count(*) FROM devices WHERE id::text=$1`, device).Scan(&kept))
	if deleted != 0 || kept != 0 {
		t.Fatalf("purge left gateway=%d device=%d", deleted, kept)
	}
}
