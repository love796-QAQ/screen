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

// TestTenantSessionActionsPostgres covers the HTTP entry point rather than
// merely the SQL migration: the operator has no legacy users.role grant and
// is authorized only by a new role/action/scope row in its own organization.
func TestTenantSessionActionsPostgres(t *testing.T) {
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
		t.Fatal(err)
	}
	suffix := fmt.Sprintf("session-action-%d", time.Now().UnixNano())
	var orgA, orgB, deptA, deptAOther, deptB, user, role, gatewayA, gatewayB, deviceA, deviceB string
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES($1) RETURNING id::text`, suffix+"-a").Scan(&orgA))
	must(db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES($1) RETURNING id::text`, suffix+"-b").Scan(&orgB))
	defer func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM audit_logs WHERE user_id::text=$1`, user)
		_, _ = db.ExecContext(ctx, `DELETE FROM remote_sessions WHERE user_id::text=$1`, user)
		_, _ = db.ExecContext(ctx, `DELETE FROM devices WHERE id::text IN ($1,$2)`, deviceA, deviceB)
		_, _ = db.ExecContext(ctx, `DELETE FROM gateways WHERE id::text IN ($1,$2)`, gatewayA, gatewayB)
		_, _ = db.ExecContext(ctx, `DELETE FROM canteens WHERE id::text IN ($1,$2,$3)`, deptA, deptAOther, deptB)
		_, _ = db.ExecContext(ctx, `DELETE FROM schools WHERE id::text IN ($1,$2)`, orgA, orgB)
		_, _ = db.ExecContext(ctx, `DELETE FROM users WHERE id::text=$1`, user)
	}()
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,$2) RETURNING id::text`, orgA, suffix+"-dept-a").Scan(&deptA))
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,$2) RETURNING id::text`, orgA, suffix+"-dept-a-other").Scan(&deptAOther))
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,$2) RETURNING id::text`, orgB, suffix+"-dept-b").Scan(&deptB))
	must(db.QueryRowContext(ctx, `INSERT INTO users(username,password_hash,role) VALUES($1,'x','operator') RETURNING id::text`, suffix+"-operator").Scan(&user))
	must(db.QueryRowContext(ctx, `INSERT INTO organization_roles(school_id,name) VALUES($1::uuid,$2) RETURNING id::text`, orgA, suffix+"-role").Scan(&role))
	must(func() error {
		_, e := db.ExecContext(ctx, `INSERT INTO organization_role_permissions(role_id,action,scope) VALUES($1::uuid,'web_request','self_department'),($1::uuid,'ssh_terminal','self_department'),($1::uuid,'audit.read','self_department'),($1::uuid,'device.settings.manage','self_department'),($1::uuid,'gateway.settings.manage','self_department')`, role)
		return e
	}())
	var membership string
	must(db.QueryRowContext(ctx, `INSERT INTO organization_memberships(user_id,school_id,department_id) VALUES($1::uuid,$2::uuid,$3::uuid) RETURNING id::text`, user, orgA, deptA).Scan(&membership))
	must(func() error {
		_, e := db.ExecContext(ctx, `INSERT INTO organization_membership_roles(membership_id,role_id) VALUES($1::uuid,$2::uuid)`, membership, role)
		return e
	}())
	must(db.QueryRowContext(ctx, `INSERT INTO gateways(gateway_id,canteen_id,public_key,status) VALUES($1,$2::uuid,'key-a','online') RETURNING id::text`, suffix+"-ga", deptA).Scan(&gatewayA))
	must(db.QueryRowContext(ctx, `INSERT INTO gateways(gateway_id,canteen_id,public_key,status) VALUES($1,$2::uuid,'key-b','online') RETURNING id::text`, suffix+"-gb", deptB).Scan(&gatewayB))
	must(db.QueryRowContext(ctx, `INSERT INTO devices(gateway_id,name,current_ip,web_port,status,is_fixed,web_enabled,ssh_enabled) VALUES($1::uuid,'a','192.0.2.10',80,'online',true,true,true) RETURNING id::text`, gatewayA).Scan(&deviceA))
	must(db.QueryRowContext(ctx, `INSERT INTO devices(gateway_id,name,current_ip,web_port,status,is_fixed,web_enabled,ssh_enabled) VALUES($1::uuid,'b','192.0.2.11',80,'online',true,true,true) RETURNING id::text`, gatewayB).Scan(&deviceB))

	a := &app{db: db, operatorTokens: map[string]loginSession{credentialHash("tenant-session"): {UserID: user, Role: "operator", Version: 1, ExpiresAt: time.Now().Add(time.Hour)}}}
	t.Run("SSH identity list accepts manage within organization only", func(t *testing.T) {
		a.sshCipher = &sshCredentialCipher{}
		defer func() { a.sshCipher = nil }()
		check := func(org string, want int) {
			t.Helper()
			r := httptest.NewRequest(http.MethodGet, "/api/v1/ssh-identities?organizationId="+org, nil)
			r.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "tenant-session"})
			w := httptest.NewRecorder()
			a.sshIdentities(w, r)
			if w.Code != want {
				t.Fatalf("identity list: got %d, want %d", w.Code, want)
			}
		}
		check(orgA, http.StatusForbidden)
		_, err := db.ExecContext(ctx, `INSERT INTO organization_role_permissions(role_id,action,scope) VALUES($1,'ssh.identity.manage','organization')`, role)
		must(err)
		defer db.ExecContext(ctx, `DELETE FROM organization_role_permissions WHERE role_id=$1 AND action='ssh.identity.manage'`, role)
		check(orgA, http.StatusOK)
		check(orgB, http.StatusForbidden)
	})
	call := func(method, target string, body any) *httptest.ResponseRecorder {
		payload, _ := json.Marshal(body)
		r := httptest.NewRequest(method, "/", bytes.NewReader(payload))
		r.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "tenant-session"})
		w := httptest.NewRecorder()
		if method == http.MethodPost {
			a.sessions(w, r)
		} else {
			a.deviceSSHSettings(w, r, target)
		}
		return w
	}
	created := call(http.MethodPost, "", map[string]any{"deviceId": deviceA, "type": "web"})
	if got := created; got.Code != http.StatusOK {
		t.Fatalf("new-role same-org session=%d %s", got.Code, got.Body.String())
	}
	var createdSession struct {
		ID string `json:"id"`
	}
	must(json.Unmarshal(created.Body.Bytes(), &createdSession))
	// More than one full page of newer, owned but cross-organization sessions
	// must not hide the older authorized session behind LIMIT-before-filter.
	must(func() error {
		_, e := db.ExecContext(ctx, `INSERT INTO remote_sessions(user_id,gateway_id,session_type,target_host,target_port,status,expires_at,access_action,created_at)
			SELECT $1::uuid,$2::uuid,'web','192.0.2.20'::inet,80,'closed',now()+interval '1 hour','web_request',now()+make_interval(secs=>n)
			FROM generate_series(1,105) n`, user, gatewayB)
		return e
	}())
	summaryReq := httptest.NewRequest(http.MethodGet, "/", nil)
	summaryReq.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "tenant-session"})
	summaryRec := httptest.NewRecorder()
	a.tenantMyRoleSummary(summaryRec, summaryReq, orgA)
	var summary struct {
		PermissionGrants []tenantRolePermission
		DepartmentID     string
	}
	must(json.Unmarshal(summaryRec.Body.Bytes(), &summary))
	if summary.DepartmentID != deptA || len(summary.PermissionGrants) != 5 || summary.PermissionGrants[0].Action != "audit.read" || summary.PermissionGrants[0].Scope != tenantScopeSelfDepartment {
		t.Fatalf("role summary: %s", summaryRec.Body)
	}
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/sessions", nil)
	listReq.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "tenant-session"})
	listResp := httptest.NewRecorder()
	a.sessions(listResp, listReq)
	if listResp.Code != http.StatusOK {
		t.Fatalf("list authorized sessions=%d %s", listResp.Code, listResp.Body.String())
	}
	var listed []struct {
		ID string `json:"id"`
	}
	must(json.Unmarshal(listResp.Body.Bytes(), &listed))
	if len(listed) != 1 || listed[0].ID != createdSession.ID {
		t.Fatalf("authorized session list=%+v want only %q", listed, createdSession.ID)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO audit_logs(user_id,school_id,canteen_id,session_type,target_host,target_port,result)
		VALUES($1::uuid,$2::uuid,$3::uuid,'web','192.0.2.10'::inet,80,'allowed'),($1::uuid,$4::uuid,$5::uuid,'web','192.0.2.11'::inet,80,'denied')`, user, orgA, deptA, orgB, deptB); err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO audit_logs(user_id,school_id,canteen_id,session_type,target_host,target_port,result,created_at)
 SELECT $1::uuid,$2::uuid,$3::uuid,'web','192.0.2.11'::inet,80,'denied',now()+interval '1 minute' FROM generate_series(1,201)`, user, orgB, deptB)
	must(err)
	auditReq := httptest.NewRequest(http.MethodGet, "/api/v1/audits", nil)
	auditReq.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "tenant-session"})
	auditResp := httptest.NewRecorder()
	a.audits(auditResp, auditReq)
	if auditResp.Code != http.StatusOK {
		t.Fatalf("list authorized audits=%d %s", auditResp.Code, auditResp.Body.String())
	}
	var listedAudits []struct {
		SchoolID string `json:"schoolId"`
	}
	must(json.Unmarshal(auditResp.Body.Bytes(), &listedAudits))
	if len(listedAudits) == 0 {
		t.Fatal("authorized audit list unexpectedly empty")
	}
	for _, item := range listedAudits {
		if item.SchoolID != orgA {
			t.Fatalf("unauthorized organization audit leaked: %+v", item)
		}
	}
	// A pending session use is registered before the DB validation/write. Hold
	// this row so beginSessionWithAction blocks in SQL, then prove it does not
	// retain the global session mutex while waiting on PostgreSQL.
	lockTx, e := db.BeginTx(ctx, nil)
	must(e)
	_, e = lockTx.ExecContext(ctx, `UPDATE remote_sessions SET last_active_at=last_active_at WHERE id::text=$1`, createdSession.ID)
	must(e)
	requestCtx, cancelPending := context.WithCancel(context.Background())
	p := loginSession{token: credentialHash("tenant-session"), UserID: user, Role: "operator", ExpiresAt: time.Now().Add(time.Hour)}
	req := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(context.WithValue(requestCtx, principalKey{}, p))
	pendingDone := make(chan struct{})
	go func() {
		defer close(pendingDone)
		_, _, release, ok := a.beginSessionWithAction(httptest.NewRecorder(), req, createdSession.ID, "web", "web_request")
		if ok {
			release()
		}
	}()
	pendingDeadline := time.Now().Add(3 * time.Second)
	pendingSeen := false
	for time.Now().Before(pendingDeadline) {
		a.sessionMu.Lock()
		pendingSeen = len(a.sessionUses[createdSession.ID]) > 0
		a.sessionMu.Unlock()
		if pendingSeen {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !pendingSeen {
		cancelPending()
		_ = lockTx.Commit()
		t.Fatal("beginSessionWithAction did not register its pending use")
	}
	if !a.sessionMu.TryLock() {
		cancelPending()
		_ = lockTx.Commit()
		t.Fatal("sessionMu remained held during pending DB work")
	}
	a.sessionMu.Unlock()
	cancelPending()
	must(lockTx.Commit())
	select {
	case <-pendingDone:
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled pending session start did not return")
	}
	if got := call(http.MethodGet, deviceA, nil); got.Code != http.StatusOK {
		t.Fatalf("new-role same-org SSH settings=%d %s", got.Code, got.Body.String())
	}
	if got := call(http.MethodGet, deviceB, nil); got.Code != http.StatusNotFound {
		t.Fatalf("cross-org SSH settings=%d %s", got.Code, got.Body.String())
	}
	activeCtx, cancel := context.WithCancel(context.Background())
	a.sessionUses = map[string]map[*sessionUse]struct{}{createdSession.ID: {&sessionUse{cancel: cancel, action: "web_request"}: {}}}
	must(func() error {
		_, e := db.ExecContext(ctx, `DELETE FROM organization_role_permissions WHERE role_id=$1::uuid AND action='web_request'`, role)
		return e
	}())
	must(a.revokeUnauthorizedOrganizationSessions(ctx, orgA))
	select {
	case <-activeCtx.Done():
	default:
		t.Fatal("role reduction did not cancel active use")
	}
	var closed int
	must(db.QueryRowContext(ctx, `SELECT count(*) FROM remote_sessions WHERE id::text=$1 AND status='closed'`, createdSession.ID).Scan(&closed))
	if closed != 1 {
		t.Fatal("role reduction did not close session")
	}
	// Removing only a concrete operation must cancel that operation's open use
	// even while the generic session.use grant remains present.
	must(func() error {
		_, e := db.ExecContext(ctx, `INSERT INTO organization_role_permissions(role_id,action,scope) VALUES($1::uuid,'web_request','self_department')`, role)
		return e
	}())
	newActive := func(action string) (string, context.Context) {
		var sessionID string
		must(db.QueryRowContext(ctx, `INSERT INTO remote_sessions(user_id,gateway_id,session_type,target_host,target_port,status,expires_at,access_action) VALUES($1::uuid,$2::uuid,'ssh','192.0.2.10',22,'active',now()+interval '1 hour','ssh_terminal') RETURNING id::text`, user, gatewayA).Scan(&sessionID))
		useCtx, useCancel := context.WithCancel(context.Background())
		a.sessionUses = map[string]map[*sessionUse]struct{}{sessionID: {&sessionUse{cancel: useCancel, action: action}: {}}}
		return sessionID, useCtx
	}
	sshID, sshCtx := newActive("ssh_terminal")
	// Exercise a still-open session without relying on the suspension handler
	// to have already closed it.
	_, err = db.ExecContext(ctx, `UPDATE canteens SET parent_id=$2 WHERE id=$1`, deptA, deptAOther)
	must(err)
	_, err = db.ExecContext(ctx, `UPDATE canteens SET state='suspended' WHERE id=$1`, deptAOther)
	must(err)
	allowed, err := a.tenantSessionBusinessAllowed(ctx, user, sshID, "ssh_terminal")
	must(err)
	_, trustErr := a.sshTrustTarget(ctx, &remoteSession{GatewayID: suffix + "-ga", Port: 22, TargetType: "gateway_self"})
	tx, err := db.BeginTx(ctx, nil)
	must(err)
	revoked, err := revokeSessions(ctx, tx, user, user, false, "")
	must(tx.Rollback())
	must(err)
	if allowed || trustErr != sql.ErrNoRows || len(revoked) != 1 || revoked[0] != sshID {
		t.Fatalf("suspended parent: allowed=%v SSH target=%v revoked=%v", allowed, trustErr, revoked)
	}
	_, err = db.ExecContext(ctx, `UPDATE canteens SET state='active',parent_id=NULL WHERE id IN ($1,$2)`, deptA, deptAOther)
	must(err)
	must(func() error {
		_, e := db.ExecContext(ctx, `DELETE FROM organization_role_permissions WHERE role_id=$1::uuid AND action='ssh_terminal'`, role)
		return e
	}())
	a.revalidateActiveSessions(ctx)
	select {
	case <-sshCtx.Done():
	default:
		t.Fatal("removing ssh_terminal did not cancel its active use")
	}
	var stillActive int
	must(db.QueryRowContext(ctx, `SELECT count(*) FROM remote_sessions WHERE id::text=$1 AND status='active'`, sshID).Scan(&stillActive))
	if stillActive != 1 {
		t.Fatal("action-only revocation should cancel use without wrongly closing a session still allowed by session.use")
	}
	// A gateway-self SFTP connection may be created with its own purpose, without
	// granting terminal access.  Its gateway.ssh entry gate remains required for
	// the lifetime of the connection.
	must(func() error {
		_, e := db.ExecContext(ctx, `DELETE FROM organization_role_permissions WHERE role_id=$1::uuid`, role)
		if e != nil {
			return e
		}
		_, e = db.ExecContext(ctx, `INSERT INTO organization_role_permissions(role_id,action,scope) VALUES($1::uuid,'gateway.ssh','self_department'),($1::uuid,'sftp_list','self_department')`, role)
		return e
	}())
	must(func() error {
		_, e := db.ExecContext(ctx, `INSERT INTO ssh_connection_settings(gateway_id,port,direct_username,direct_auth_type,direct_secret_ciphertext) VALUES($1::uuid,22,'root','password','test-secret')`, gatewayA)
		return e
	}())
	selfCall := func(purpose string) *httptest.ResponseRecorder {
		payload, _ := json.Marshal(map[string]string{"purpose": purpose})
		r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(payload))
		r.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "tenant-session"})
		w := httptest.NewRecorder()
		a.gatewaySelfSSH(w, r, suffix+"-ga")
		return w
	}
	if got := selfCall("ssh_terminal"); got.Code != http.StatusNotFound {
		t.Fatalf("gateway-self terminal without ssh_terminal=%d %s", got.Code, got.Body.String())
	}
	createdSelf := selfCall("sftp_list")
	if createdSelf.Code != http.StatusOK {
		t.Fatalf("gateway-self sftp_list=%d %s", createdSelf.Code, createdSelf.Body.String())
	}
	var selfSession struct {
		ID string `json:"id"`
	}
	must(json.Unmarshal(createdSelf.Body.Bytes(), &selfSession))
	var selfAction string
	must(db.QueryRowContext(ctx, `SELECT access_action FROM remote_sessions WHERE id::text=$1`, selfSession.ID).Scan(&selfAction))
	if selfAction != "sftp_list" {
		t.Fatalf("gateway-self SFTP access_action=%q, want sftp_list", selfAction)
	}
	selfCtx, selfCancel := context.WithCancel(context.Background())
	a.sessionUses = map[string]map[*sessionUse]struct{}{selfSession.ID: {&sessionUse{cancel: selfCancel, action: "sftp_list"}: {}}}
	must(func() error {
		_, e := db.ExecContext(ctx, `DELETE FROM organization_role_permissions WHERE role_id=$1::uuid AND action='gateway.ssh'`, role)
		return e
	}())
	a.revalidateActiveSessions(ctx)
	select {
	case <-selfCtx.Done():
	default:
		t.Fatal("removing gateway.ssh did not cancel gateway-self SFTP")
	}

	// SFTP list is the connection purpose; removing it must stop an upload even
	// when the upload verb remains granted.
	must(func() error {
		_, e := db.ExecContext(ctx, `INSERT INTO organization_role_permissions(role_id,action,scope) VALUES($1::uuid,'sftp_upload','self_department')`, role)
		return e
	}())
	var fileID string
	must(db.QueryRowContext(ctx, `INSERT INTO remote_sessions(user_id,gateway_id,session_type,target_host,target_port,status,expires_at,access_action) VALUES($1::uuid,$2::uuid,'ssh','192.0.2.12',22,'active',now()+interval '1 hour','sftp_list') RETURNING id::text`, user, gatewayA).Scan(&fileID))
	fileCtx, fileCancel := context.WithCancel(context.Background())
	a.sessionUses = map[string]map[*sessionUse]struct{}{fileID: {&sessionUse{cancel: fileCancel, action: "sftp_upload"}: {}}}
	must(func() error {
		_, e := db.ExecContext(ctx, `DELETE FROM organization_role_permissions WHERE role_id=$1::uuid AND action='sftp_list'`, role)
		return e
	}())
	a.revalidateActiveSessions(ctx)
	select {
	case <-fileCtx.Done():
	default:
		t.Fatal("removing sftp_list did not cancel active upload")
	}
	// Move the member away from the self-department scope and verify immediate
	// persisted-session closure, then restore it for the suspension assertion.
	deptSession, deptCtx := newActive("ssh_terminal")
	must(func() error {
		_, e := db.ExecContext(ctx, `UPDATE organization_memberships SET department_id=$2::uuid WHERE id::text=$1`, membership, deptAOther)
		return e
	}())
	must(a.revokeUnauthorizedOrganizationSessions(ctx, orgA))
	select {
	case <-deptCtx.Done():
	default:
		t.Fatal("department move outside self scope did not cancel active use")
	}
	must(db.QueryRowContext(ctx, `SELECT count(*) FROM remote_sessions WHERE id::text=$1 AND status='closed'`, deptSession).Scan(&closed))
	if closed != 1 {
		t.Fatal("department move did not close persisted session")
	}
	must(func() error {
		_, e := db.ExecContext(ctx, `UPDATE organization_memberships SET department_id=$2::uuid WHERE id::text=$1`, membership, deptA)
		return e
	}())
	suspendSession, suspendCtx := newActive("ssh_terminal")
	must(func() error {
		_, e := db.ExecContext(ctx, `UPDATE schools SET suspended_at=now() WHERE id::text=$1`, orgA)
		return e
	}())
	must(a.revokeUnauthorizedOrganizationSessions(ctx, orgA))
	select {
	case <-suspendCtx.Done():
	default:
		t.Fatal("organization suspension did not cancel active use")
	}
	must(db.QueryRowContext(ctx, `SELECT count(*) FROM remote_sessions WHERE id::text=$1 AND status='closed'`, suspendSession).Scan(&closed))
	if closed != 1 {
		t.Fatal("organization suspension did not close persisted session")
	}
	if got := call(http.MethodPost, "", map[string]any{"deviceId": deviceB, "type": "web"}); got.Code != http.StatusNotFound {
		t.Fatalf("cross-org session=%d body=%s", got.Code, got.Body.String())
	}
}
