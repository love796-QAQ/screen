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
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func TestTenantMemberPatchFieldsDistinguishOmittedAndNull(t *testing.T) {
	var omitted tenantMemberPatchRequest
	if value, set, ok := tenantOptionalPatchID(omitted.DepartmentID); !ok || set || value != "" {
		t.Fatalf("omitted department parsed as value=%q set=%v ok=%v", value, set, ok)
	}
	var cleared tenantMemberPatchRequest
	if err := json.Unmarshal([]byte(`{"departmentId":null,"roleIds":[]}`), &cleared); err != nil {
		t.Fatal(err)
	}
	if value, set, ok := tenantOptionalPatchID(cleared.DepartmentID); !ok || !set || value != "" {
		t.Fatalf("null department did not clear: value=%q set=%v ok=%v", value, set, ok)
	}
	if roles, set, ok := tenantPatchIDs(cleared.RoleIDs); !ok || !set || len(roles) != 0 {
		t.Fatalf("empty role list did not replace roles: roles=%v set=%v ok=%v", roles, set, ok)
	}
}

// This is an opt-in integration test.  It is deliberately inert unless the
// caller provides the separately guarded tenant-test DSN; it never discovers
// or falls back to DATABASE_URL.
func TestTenantMemberIsolationPostgres(t *testing.T) {
	dsn, err := tenantTestDatabaseURL(os.Getenv("TEST_TENANT_DATABASE_URL"), os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Skip(err)
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.PingContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	suffix := fmt.Sprintf("member-it-%d", time.Now().UnixNano())
	ctx := context.Background()
	var orgA, orgB, deptA, deptB, adminRole, userA, userB, userCross, platformUser, createdPlatformUser, initialAdmin, gatewayA, gatewayB string
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES($1) RETURNING id::text`, suffix+"-a").Scan(&orgA))
	must(db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES($1) RETURNING id::text`, suffix+"-b").Scan(&orgB))
	defer func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM remote_sessions WHERE user_id::text IN ($1,$2,$3)`, userA, userB, userCross)
		_, _ = db.ExecContext(ctx, `DELETE FROM gateways WHERE id::text IN ($1,$2)`, gatewayA, gatewayB)
		_, _ = db.ExecContext(ctx, `DELETE FROM canteens WHERE id::text IN ($1,$2)`, deptA, deptB)
		_, _ = db.ExecContext(ctx, `DELETE FROM schools WHERE id::text IN ($1,$2)`, orgA, orgB)
		_, _ = db.ExecContext(ctx, `DELETE FROM users WHERE id::text IN ($1,$2,$3,$4,$5,$6)`, userA, userB, userCross, platformUser, createdPlatformUser, initialAdmin)
		_, _ = db.ExecContext(ctx, `DELETE FROM users WHERE username=$1`, suffix+"-fresh")
	}()
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,$2) RETURNING id::text`, orgA, suffix+"-dept-a").Scan(&deptA))
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,$2) RETURNING id::text`, orgB, suffix+"-dept-b").Scan(&deptB))
	must(db.QueryRowContext(ctx, `INSERT INTO users(username,password_hash,role) VALUES($1,'x','operator') RETURNING id::text`, suffix+"-a").Scan(&userA))
	must(db.QueryRowContext(ctx, `INSERT INTO users(username,password_hash,role) VALUES($1,'x','operator') RETURNING id::text`, suffix+"-b").Scan(&userB))
	must(db.QueryRowContext(ctx, `INSERT INTO users(username,password_hash,role) VALUES($1,'x','operator') RETURNING id::text`, suffix+"-cross").Scan(&userCross))
	must(db.QueryRowContext(ctx, `INSERT INTO users(username,password_hash,role,platform_admin) VALUES($1,'x','admin',true) RETURNING id::text`, suffix+"-platform").Scan(&platformUser))
	must(db.QueryRowContext(ctx, `INSERT INTO users(username,password_hash,role,platform_admin) VALUES('admin','x','admin',true) RETURNING id::text`).Scan(&initialAdmin))
	must(db.QueryRowContext(ctx, `INSERT INTO organization_roles(school_id,name,system_key) VALUES($1::uuid,$2,'org_admin') RETURNING id::text`, orgA, suffix+"-admin").Scan(&adminRole))
	for _, userID := range []string{userA, userB} {
		var membership string
		must(db.QueryRowContext(ctx, `INSERT INTO organization_memberships(user_id,school_id,department_id) VALUES($1::uuid,$2::uuid,$3::uuid) RETURNING id::text`, userID, orgA, deptA).Scan(&membership))
		must(func() error {
			_, err := db.ExecContext(ctx, `INSERT INTO organization_membership_roles(membership_id,role_id) VALUES($1::uuid,$2::uuid)`, membership, adminRole)
			return err
		}())
	}
	// Platform administrators are global identities, not implicit members of
	// every organization.  The dedicated listing endpoint is likewise denied
	// to an organization administrator even when that administrator has the
	// org_admin system role.
	var implicitMemberships int
	must(db.QueryRowContext(ctx, `SELECT count(*) FROM organization_memberships WHERE user_id::text=$1`, platformUser).Scan(&implicitMemberships))
	if implicitMemberships != 0 {
		t.Fatalf("platform administrator was implicitly added to organizations: %d", implicitMemberships)
	}
	endpointApp := &app{db: db, operatorTokens: map[string]loginSession{
		credentialHash("platform-admin"): {UserID: platformUser, Role: "admin", Version: 1, ExpiresAt: time.Now().Add(time.Hour)},
		credentialHash("org-admin"):      {UserID: userB, Role: "operator", Version: 1, ExpiresAt: time.Now().Add(time.Hour)},
	}}
	t.Run("suspend and restore organization", func(t *testing.T) {
		for _, tc := range []struct {
			actor, body string
			want        int
			suspended   bool
		}{
			{"org-admin", `{"state":"suspended"}`, http.StatusForbidden, false},
			{"platform-admin", `{"state":"suspended"}`, http.StatusOK, true},
			{"org-admin", `{"name":"blocked"}`, http.StatusForbidden, true},
			{"platform-admin", `{"name":"` + suffix + `-renamed"}`, http.StatusOK, true},
			{"org-admin", `{"state":"active"}`, http.StatusForbidden, true},
			{"platform-admin", `{"state":"active"}`, http.StatusOK, false},
			{"org-admin", `{"name":"` + suffix + `-a"}`, http.StatusOK, false},
		} {
			req := httptest.NewRequest(http.MethodPatch, "/api/v1/organizations/"+orgA, strings.NewReader(tc.body))
			req.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: tc.actor})
			rec := httptest.NewRecorder()
			endpointApp.tenantOrganizationDetail(rec, req, orgA)
			if rec.Code != tc.want {
				t.Fatalf("%s setting %s: %d %s", tc.actor, tc.body, rec.Code, rec.Body)
			}
			var savedName string
			var suspended bool
			if err := db.QueryRowContext(ctx, "SELECT name,suspended_at IS NOT NULL FROM schools WHERE id=$1", orgA).Scan(&savedName, &suspended); err != nil || suspended != tc.suspended {
				t.Fatalf("suspended=%v after %s setting %s: %v", suspended, tc.actor, tc.body, err)
			}
			if tc.want == http.StatusOK {
				var got map[string]string
				if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got["name"] != savedName || got["state"] == "" || (got["state"] == "suspended") != suspended {
					t.Fatalf("PATCH did not return saved values: %s", rec.Body)
				}
				if strings.Contains(tc.body, "-renamed") && savedName != suffix+"-renamed" {
					t.Fatalf("suspended organization name=%s", savedName)
				}
			}
		}
	})
	t.Run("paused parent blocks new assignments but permits scope removal", func(t *testing.T) {
		var child string
		if err := db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,parent_id,name) VALUES($1,$2,'child') RETURNING id::text`, orgA, deptA).Scan(&child); err != nil {
			t.Fatal(err)
		}
		defer db.ExecContext(ctx, "DELETE FROM canteens WHERE id=$1", child)
		defer db.ExecContext(ctx, "UPDATE canteens SET state='active' WHERE id=$1", deptA)
		defer db.ExecContext(ctx, "DELETE FROM organization_memberships WHERE school_id=$1 AND user_id=$2", orgA, userCross)
		request := func(method, body string) *http.Request {
			r := httptest.NewRequest(method, "/", strings.NewReader(body))
			r.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "platform-admin"})
			return r
		}
		patch := func(body string, want int) {
			t.Helper()
			w := httptest.NewRecorder()
			endpointApp.tenantMemberDetail(w, request(http.MethodPatch, body), orgA, userCross)
			if w.Code != want {
				t.Fatalf("PATCH %s: %d %s", body, w.Code, w.Body)
			}
		}
		w := httptest.NewRecorder()
		if !endpointApp.tenantCreateMember(w, request(http.MethodPost, ""), orgA, userCross, child, nil, []string{child, deptA}) {
			t.Fatal(w.Body)
		}
		if _, err := db.ExecContext(ctx, "UPDATE canteens SET state='suspended' WHERE id=$1", deptA); err != nil {
			t.Fatal(err)
		}
		w = httptest.NewRecorder()
		endpointApp.tenantDepartments(w, request(http.MethodGet, ""), orgA)
		var departments []map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &departments); err != nil {
			t.Fatal(w.Body)
		}
		found := false
		for _, d := range departments {
			if d["id"] == child {
				found = d["state"] == "active" && d["effectiveActive"] == false
			}
		}
		if !found {
			t.Fatalf("child must stay active but unavailable: %s", w.Body)
		}
		patch(`{"state":"suspended","accessDepartmentIds":["`+child+`"]}`, 200)
		patch(`{"departmentId":null,"accessDepartmentIds":[]}`, 200)
		patch(`{"departmentId":"`+child+`"}`, 400)
		patch(`{"accessDepartmentIds":["`+child+`"]}`, 400)
		if _, err := db.ExecContext(ctx, "UPDATE canteens SET state='active' WHERE id=$1", deptA); err != nil {
			t.Fatal(err)
		}
		patch(`{"departmentId":"`+child+`","accessDepartmentIds":["`+child+`"]}`, 200)
	})
	platformRequest := httptest.NewRequest(http.MethodGet, "/api/v1/platform-administrators", nil)
	platformRequest.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "platform-admin"})
	platformResponse := httptest.NewRecorder()
	endpointApp.platformAdministrators(platformResponse, platformRequest)
	if platformResponse.Code != http.StatusOK {
		t.Fatalf("platform admin listing status=%d body=%s", platformResponse.Code, platformResponse.Body.String())
	}
	var platformRows []map[string]any
	must(json.Unmarshal(platformResponse.Body.Bytes(), &platformRows))
	var platformRow map[string]any
	for _, row := range platformRows {
		if row["username"] == suffix+"-platform" {
			platformRow = row
			break
		}
	}
	if platformRow == nil || platformRow["displayName"] != suffix+"-platform" || platformRow["state"] != "active" {
		t.Fatalf("platform administrator missing from listing: %#v", platformRows)
	}
	if _, leaked := platformRow["role"]; leaked {
		t.Fatalf("platform administrator listing leaked global role: %#v", platformRow)
	}
	orgAdminRequest := httptest.NewRequest(http.MethodGet, "/api/v1/platform-administrators", nil)
	orgAdminRequest.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "org-admin"})
	orgAdminResponse := httptest.NewRecorder()
	endpointApp.platformAdministrators(orgAdminResponse, orgAdminRequest)
	if orgAdminResponse.Code != http.StatusForbidden {
		t.Fatalf("organization admin read platform list: status=%d body=%s", orgAdminResponse.Code, orgAdminResponse.Body.String())
	}
	// Creation is platform-only, uses a real database transaction, and does not
	// leak the submitted password or attach the global identity to an org.
	createBody, _ := json.Marshal(map[string]string{"username": suffix + "-new-platform", "displayName": "New platform administrator", "password": "Valid1!pass"})
	createRequest := httptest.NewRequest(http.MethodPost, "/api/v1/platform-administrators", bytes.NewReader(createBody))
	createRequest.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "platform-admin"})
	createResponse := httptest.NewRecorder()
	endpointApp.platformAdministrators(createResponse, createRequest)
	if createResponse.Code != http.StatusOK || strings.Contains(createResponse.Body.String(), "Valid1!pass") {
		t.Fatalf("platform administrator creation status=%d body=%s", createResponse.Code, createResponse.Body.String())
	}
	var displayName string
	var platformGranted bool
	must(db.QueryRowContext(ctx, `SELECT id::text,display_name,platform_admin FROM users WHERE username=$1`, suffix+"-new-platform").Scan(&createdPlatformUser, &displayName, &platformGranted))
	if displayName != "New platform administrator" || !platformGranted {
		t.Fatalf("created platform user did not retain only requested global profile: name=%q platform=%v", displayName, platformGranted)
	}
	var createdMemberships int
	must(db.QueryRowContext(ctx, `SELECT count(*) FROM organization_memberships WHERE user_id::text=$1`, createdPlatformUser).Scan(&createdMemberships))
	if createdMemberships != 0 {
		t.Fatalf("created platform admin was assigned to an organization: %d", createdMemberships)
	}
	// Platform-admin changes authenticate the actor from the real
	// platform_admin grant, revoke the target's credentials, and preserve the
	// bootstrap account's editability while protecting it from disable/delete.
	editBody := bytes.NewBufferString(`{"displayName":"Edited platform","password":"Changed2!pass","disabled":true}`)
	editRequest := httptest.NewRequest(http.MethodPatch, "/api/v1/platform-administrators/"+createdPlatformUser, editBody)
	editRequest.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "platform-admin"})
	editResponse := httptest.NewRecorder()
	endpointApp.platformAdministratorDetail(editResponse, editRequest)
	if editResponse.Code != http.StatusOK || !strings.Contains(editResponse.Body.String(), `"displayName":"Edited platform"`) || !strings.Contains(editResponse.Body.String(), `"state":"disabled"`) {
		t.Fatalf("platform administrator update status=%d body=%s", editResponse.Code, editResponse.Body.String())
	}
	var changedName string
	var changedDisabled bool
	var changedVersion int
	must(db.QueryRowContext(ctx, `SELECT display_name,disabled,auth_version FROM users WHERE id::text=$1`, createdPlatformUser).Scan(&changedName, &changedDisabled, &changedVersion))
	if changedName != "Edited platform" || !changedDisabled || changedVersion != 2 {
		t.Fatalf("platform update was not persisted/revoked: name=%q disabled=%v version=%d", changedName, changedDisabled, changedVersion)
	}
	bootstrapEdit := httptest.NewRequest(http.MethodPatch, "/api/v1/platform-administrators/"+initialAdmin, bytes.NewBufferString(`{"displayName":"Bootstrap profile","password":"Changed2!pass"}`))
	bootstrapEdit.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "platform-admin"})
	bootstrapEditResponse := httptest.NewRecorder()
	endpointApp.platformAdministratorDetail(bootstrapEditResponse, bootstrapEdit)
	if bootstrapEditResponse.Code != http.StatusOK {
		t.Fatalf("bootstrap profile/password edit rejected: status=%d body=%s", bootstrapEditResponse.Code, bootstrapEditResponse.Body.String())
	}
	bootstrapDisable := httptest.NewRequest(http.MethodPatch, "/api/v1/platform-administrators/"+initialAdmin, bytes.NewBufferString(`{"disabled":true}`))
	bootstrapDisable.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "platform-admin"})
	bootstrapDisableResponse := httptest.NewRecorder()
	endpointApp.platformAdministratorDetail(bootstrapDisableResponse, bootstrapDisable)
	if bootstrapDisableResponse.Code != http.StatusConflict {
		t.Fatalf("bootstrap disable was allowed: status=%d", bootstrapDisableResponse.Code)
	}
	selfDisable := httptest.NewRequest(http.MethodPatch, "/api/v1/platform-administrators/"+platformUser, bytes.NewBufferString(`{"disabled":true}`))
	selfDisable.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "platform-admin"})
	selfDisableResponse := httptest.NewRecorder()
	endpointApp.platformAdministratorDetail(selfDisableResponse, selfDisable)
	if selfDisableResponse.Code != http.StatusConflict {
		t.Fatalf("platform administrator disabled itself: status=%d", selfDisableResponse.Code)
	}
	deleteRequest := httptest.NewRequest(http.MethodDelete, "/api/v1/platform-administrators/"+createdPlatformUser, nil)
	deleteRequest.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "platform-admin"})
	deleteResponse := httptest.NewRecorder()
	endpointApp.platformAdministratorDetail(deleteResponse, deleteRequest)
	if deleteResponse.Code != http.StatusNoContent {
		t.Fatalf("platform administrator deletion status=%d body=%s", deleteResponse.Code, deleteResponse.Body.String())
	}
	var deletedAt sql.NullTime
	must(db.QueryRowContext(ctx, `SELECT deleted_at FROM users WHERE id::text=$1`, createdPlatformUser).Scan(&deletedAt))
	if !deletedAt.Valid {
		t.Fatal("deleted platform administrator was not tombstoned")
	}
	legacyRevive := httptest.NewRequest(http.MethodPatch, "/api/v1/users/"+createdPlatformUser, bytes.NewBufferString(`{"disabled":false}`))
	legacyRevive.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "platform-admin"})
	legacyReviveResponse := httptest.NewRecorder()
	endpointApp.userDetail(legacyReviveResponse, legacyRevive)
	if legacyReviveResponse.Code != http.StatusNotFound {
		t.Fatalf("legacy user endpoint revived deleted account: status=%d body=%s", legacyReviveResponse.Code, legacyReviveResponse.Body.String())
	}
	platformDuplicateRequest := httptest.NewRequest(http.MethodPost, "/api/v1/platform-administrators", bytes.NewReader(createBody))
	platformDuplicateRequest.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "platform-admin"})
	platformDuplicateResponse := httptest.NewRecorder()
	endpointApp.platformAdministrators(platformDuplicateResponse, platformDuplicateRequest)
	if platformDuplicateResponse.Code != http.StatusConflict {
		t.Fatalf("duplicate platform username status=%d", platformDuplicateResponse.Code)
	}
	forbiddenRequest := httptest.NewRequest(http.MethodPost, "/api/v1/platform-administrators", bytes.NewReader(createBody))
	forbiddenRequest.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "org-admin"})
	forbiddenResponse := httptest.NewRecorder()
	endpointApp.platformAdministrators(forbiddenResponse, forbiddenRequest)
	if forbiddenResponse.Code != http.StatusForbidden {
		t.Fatalf("organization admin created platform account: status=%d", forbiddenResponse.Code)
	}
	deleteInitialRequest := httptest.NewRequest(http.MethodDelete, "/api/v1/users/"+initialAdmin, nil)
	deleteInitialRequest.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "platform-admin"})
	deleteInitialResponse := httptest.NewRecorder()
	endpointApp.userDetail(deleteInitialResponse, deleteInitialRequest)
	if deleteInitialResponse.Code != http.StatusConflict || !strings.Contains(deleteInitialResponse.Body.String(), "cannot be deleted") {
		t.Fatalf("initialized admin delete protection status=%d body=%s", deleteInitialResponse.Code, deleteInitialResponse.Body.String())
	}
	// An organization administrator may create a fresh operator only together
	// with this organization's membership and roles.
	newBody, _ := json.Marshal(map[string]any{"username": suffix + "-fresh", "password": "Valid1!pass", "departmentId": deptA, "roleIds": []string{}})
	newRequest := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(newBody)).WithContext(context.WithValue(ctx, principalKey{}, loginSession{UserID: userB}))
	newRequest.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "member-admin"})
	newResponse := httptest.NewRecorder()
	memberAdminApp := &app{db: db, operatorTokens: map[string]loginSession{credentialHash("member-admin"): {UserID: userB, Role: "operator", Version: 1, ExpiresAt: time.Now().Add(time.Hour)}}}
	memberAdminApp.tenantCreateMemberAccount(newResponse, newRequest, orgA)
	if newResponse.Code != http.StatusCreated {
		t.Fatalf("new account status=%d body=%s", newResponse.Code, newResponse.Body.String())
	}
	var freshUser, freshMembership int
	must(db.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE username=$1`, suffix+"-fresh").Scan(&freshUser))
	must(db.QueryRowContext(ctx, `SELECT count(*) FROM organization_memberships m JOIN users u ON u.id=m.user_id WHERE u.username=$1 AND m.school_id::text=$2 AND m.state='active'`, suffix+"-fresh", orgA).Scan(&freshMembership))
	if freshUser != 1 || freshMembership != 1 {
		t.Fatalf("atomic fresh account missing: users=%d memberships=%d", freshUser, freshMembership)
	}
	// A duplicate username fails before a membership write; no existing global
	// account can be adopted by an organization administrator.
	duplicateBody, _ := json.Marshal(map[string]any{"username": suffix + "-cross", "password": "Valid1!pass", "departmentId": deptA, "roleIds": []string{adminRole}})
	duplicateRequest := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(duplicateBody)).WithContext(context.WithValue(ctx, principalKey{}, loginSession{UserID: userB}))
	duplicateRequest.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "member-admin"})
	duplicateResponse := httptest.NewRecorder()
	memberAdminApp.tenantCreateMemberAccount(duplicateResponse, duplicateRequest, orgA)
	if duplicateResponse.Code != http.StatusConflict {
		t.Fatalf("duplicate account status=%d", duplicateResponse.Code)
	}
	var adopted int
	must(db.QueryRowContext(ctx, `SELECT count(*) FROM organization_memberships m WHERE m.user_id::text=$1 AND m.school_id::text=$2`, userCross, orgA).Scan(&adopted))
	if adopted != 0 {
		t.Fatal("existing cross-organization account was adopted")
	}
	// An active membership elsewhere is the condition that an org admin must
	// not be able to bypass by adding the global account to this organization.
	must(func() error {
		_, err := db.ExecContext(ctx, `INSERT INTO organization_memberships(user_id,school_id,department_id) VALUES($1::uuid,$2::uuid,$3::uuid)`, userCross, orgB, deptB)
		return err
	}())
	request := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(context.WithValue(ctx, principalKey{}, loginSession{UserID: userB}))
	response := httptest.NewRecorder()
	if (&app{db: db}).tenantMemberCreateAllowed(response, request, orgA, userCross) || response.Code != http.StatusForbidden {
		t.Fatalf("organization admin was allowed to add existing cross-organization user: status=%d", response.Code)
	}

	// Two simultaneous removals serialize on the organization advisory lock.
	// The second caller cannot inspect the count until the first has committed,
	// then observes that it would remove the last enabled org_admin.
	var membershipA, membershipB string
	must(db.QueryRowContext(ctx, `SELECT id::text FROM organization_memberships WHERE user_id::text=$1 AND school_id::text=$2`, userA, orgA).Scan(&membershipA))
	must(db.QueryRowContext(ctx, `SELECT id::text FROM organization_memberships WHERE user_id::text=$1 AND school_id::text=$2`, userB, orgA).Scan(&membershipB))
	firstLocked := make(chan struct{})
	releaseFirst := make(chan struct{})
	firstResult := make(chan error, 1)
	secondResult := make(chan bool, 1)
	go func() {
		tx, err := db.BeginTx(ctx, nil)
		if err == nil {
			_, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, orgA)
		}
		if err == nil && !tenantKeepsOrganizationAdmin(request, tx, orgA, membershipA, "trashed", nil) {
			err = fmt.Errorf("first administrator was rejected")
		}
		close(firstLocked)
		if err == nil {
			<-releaseFirst
			_, err = tx.ExecContext(ctx, `UPDATE organization_memberships SET state='trashed',deleted_at=now() WHERE id::text=$1`, membershipA)
		}
		if err == nil {
			err = tx.Commit()
		} else if tx != nil {
			_ = tx.Rollback()
		}
		firstResult <- err
	}()
	<-firstLocked
	go func() {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			secondResult <- true
			return
		}
		defer tx.Rollback()
		if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, orgA); err != nil {
			secondResult <- true
			return
		}
		secondResult <- tenantKeepsOrganizationAdmin(request, tx, orgA, membershipB, "trashed", nil)
	}()
	select {
	case <-secondResult:
		t.Fatal("second administrator removal did not wait for the organization lock")
	case <-time.After(100 * time.Millisecond):
	}
	close(releaseFirst)
	if err := <-firstResult; err != nil {
		t.Fatal(err)
	}
	select {
	case permitted := <-secondResult:
		if permitted {
			t.Fatal("last enabled organization administrator was removable")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("second administrator removal did not resume")
	}

	// Revocation is organization-scoped: a multi-organization user's other
	// active session survives a role/department membership change.
	must(db.QueryRowContext(ctx, `INSERT INTO gateways(gateway_id,canteen_id,public_key) VALUES($1,$2::uuid,'key') RETURNING id::text`, suffix+"-ga", deptA).Scan(&gatewayA))
	must(db.QueryRowContext(ctx, `INSERT INTO gateways(gateway_id,canteen_id,public_key) VALUES($1,$2::uuid,'key') RETURNING id::text`, suffix+"-gb", deptB).Scan(&gatewayB))
	must(func() error {
		_, err := db.ExecContext(ctx, `INSERT INTO remote_sessions(user_id,gateway_id,session_type,target_host,target_port,expires_at) VALUES($1::uuid,$2::uuid,'ssh','127.0.0.1',22,now()+interval '1 hour'),($1::uuid,$3::uuid,'ssh','127.0.0.1',22,now()+interval '1 hour')`, userB, gatewayA, gatewayB)
		return err
	}())
	tx, err := db.BeginTx(ctx, nil)
	must(err)
	closed, err := tenantRevokeMemberOrganizationSessions(request, tx, userB, orgA)
	must(err)
	if len(closed) != 1 {
		t.Fatalf("organization revocation closed %d sessions, want 1", len(closed))
	}
	must(tx.Commit())
	var closedA, activeB int
	must(db.QueryRowContext(ctx, `SELECT count(*) FROM remote_sessions WHERE user_id::text=$1 AND gateway_id::text=$2 AND status='closed'`, userB, gatewayA).Scan(&closedA))
	must(db.QueryRowContext(ctx, `SELECT count(*) FROM remote_sessions WHERE user_id::text=$1 AND gateway_id::text=$2 AND status='created'`, userB, gatewayB).Scan(&activeB))
	if closedA != 1 || activeB != 1 {
		t.Fatalf("cross-organization revocation leak: closedA=%d activeB=%d", closedA, activeB)
	}

	// A password reset is platform-only, cannot reach a user outside the
	// requested organization, and invalidates the target's global credentials
	// and every active remote session.
	endpointApp.operatorTokens[credentialHash("member-session")] = loginSession{UserID: userB, Role: "operator", Version: 1, ExpiresAt: time.Now().Add(time.Hour)}
	orgReset := httptest.NewRequest(http.MethodPost, "/api/v1/organizations/"+orgA+"/members/"+userB+"/password", bytes.NewBufferString(`{"password":"Valid1!reset"}`))
	orgReset.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "org-admin"})
	orgResetResponse := httptest.NewRecorder()
	endpointApp.tenantResetMemberPassword(orgResetResponse, orgReset, orgA, userB)
	if orgResetResponse.Code != http.StatusForbidden {
		t.Fatalf("organization administrator reset status=%d", orgResetResponse.Code)
	}
	crossReset := httptest.NewRequest(http.MethodPost, "/api/v1/organizations/"+orgA+"/members/"+userCross+"/password", bytes.NewBufferString(`{"password":"Valid1!reset"}`))
	crossReset.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "platform-admin"})
	crossResetResponse := httptest.NewRecorder()
	endpointApp.tenantResetMemberPassword(crossResetResponse, crossReset, orgA, userCross)
	if crossResetResponse.Code != http.StatusNotFound {
		t.Fatalf("cross-organization reset status=%d", crossResetResponse.Code)
	}
	reset := httptest.NewRequest(http.MethodPost, "/api/v1/organizations/"+orgA+"/members/"+userB+"/password", bytes.NewBufferString(`{"password":"Valid1!reset"}`))
	reset.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "platform-admin"})
	resetResponse := httptest.NewRecorder()
	endpointApp.tenantResetMemberPassword(resetResponse, reset, orgA, userB)
	if resetResponse.Code != http.StatusOK || strings.Contains(resetResponse.Body.String(), "Valid1!reset") {
		t.Fatalf("platform reset status=%d body=%s", resetResponse.Code, resetResponse.Body.String())
	}
	var resetHash string
	var resetVersion int
	must(db.QueryRowContext(ctx, `SELECT password_hash,auth_version FROM users WHERE id::text=$1`, userB).Scan(&resetHash, &resetVersion))
	if bcrypt.CompareHashAndPassword([]byte(resetHash), []byte("Valid1!reset")) != nil || resetVersion != 2 {
		t.Fatalf("password reset did not hash or bump auth version: version=%d", resetVersion)
	}
	if _, ok := endpointApp.operatorTokens[credentialHash("member-session")]; ok {
		t.Fatal("target login token survived password reset")
	}
	must(db.QueryRowContext(ctx, `SELECT count(*) FROM remote_sessions WHERE user_id::text=$1 AND status='created'`, userB).Scan(&activeB))
	if activeB != 0 {
		t.Fatalf("target sessions survived password reset: %d", activeB)
	}
}

func TestTenantMemberIDsRejectDuplicateAndBlankValues(t *testing.T) {
	for _, values := range [][]string{{"role-a", "role-a"}, {"role-a", ""}, {"role-a", "  "}} {
		if tenantUniqueIDs(values) {
			t.Fatalf("invalid role ids accepted: %#v", values)
		}
	}
	if !tenantUniqueIDs([]string{"role-a", "role-b"}) || !tenantUniqueIDs(nil) {
		t.Fatal("valid role id sets were rejected")
	}
}
