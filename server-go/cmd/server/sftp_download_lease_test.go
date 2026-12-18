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

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestSFTPDownloadLeaseDetachAndRacePostgres(t *testing.T) {
	dsn, err := tenantTestDatabaseURL(os.Getenv("TEST_SESSION_LIFECYCLE_DATABASE_URL"), os.Getenv("DATABASE_URL"))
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
	suffix := time.Now().Format("20060102150405.000000000")
	var user, school, department, gateway string
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.QueryRowContext(ctx, `INSERT INTO users(username,password_hash,role,platform_admin) VALUES($1,'x','admin',true) RETURNING id::text`, "lease-test-"+suffix).Scan(&user))
	must(db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES($1) RETURNING id::text`, "lease-school-"+suffix).Scan(&school))
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,$2) RETURNING id::text`, school, "lease-dept-"+suffix).Scan(&department))
	must(db.QueryRowContext(ctx, `INSERT INTO gateways(gateway_id,canteen_id,name,status,public_key) VALUES($1,$2::uuid,'lease test','online','test') RETURNING id::text`, "lease-gw-"+suffix, department).Scan(&gateway))
	defer func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM remote_sessions WHERE user_id=$1::uuid`, user)
		_, _ = db.ExecContext(ctx, `DELETE FROM gateways WHERE id=$1::uuid`, gateway)
		_, _ = db.ExecContext(ctx, `DELETE FROM canteens WHERE id=$1::uuid`, department)
		_, _ = db.ExecContext(ctx, `DELETE FROM schools WHERE id=$1::uuid`, school)
		_, _ = db.ExecContext(ctx, `DELETE FROM users WHERE id=$1::uuid`, user)
	}()
	token := credentialHash("sftp-lifecycle-cookie")
	newSession := func(status string) string {
		var id string
		must(db.QueryRowContext(ctx, `INSERT INTO remote_sessions(user_id,gateway_id,session_type,target_host,target_port,status,expires_at,access_action,login_token_hash) VALUES($1::uuid,$2::uuid,'ssh','192.0.2.22',22,$3,now()+interval '1 hour','sftp_list',$4) RETURNING id::text`, user, gateway, status, token).Scan(&id))
		return id
	}
	p := loginSession{token: token, UserID: user, Username: "lease-test", Role: "admin", Version: 1, ExpiresAt: time.Now().Add(time.Hour)}
	a := &app{db: db, operatorTokens: map[string]loginSession{token: p}, sessionUses: map[string]map[*sessionUse]struct{}{}}
	id := newSession("active")
	attachment, err := a.attachSession(ctx, id, p)
	must(err)
	detach := func(id, attachment string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/"+id+"/detach", strings.NewReader(`{"attachmentId":"`+attachment+`"}`))
		req.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "sftp-lifecycle-cookie"})
		resp := httptest.NewRecorder()
		a.detachSession(resp, req, id)
		if resp.Code != http.StatusOK {
			t.Fatalf("detach: %d %s", resp.Code, resp.Body.String())
		}
	}
	useCtx, useCancel := context.WithCancel(context.Background())
	defer useCancel()
	use := &sessionUse{cancel: useCancel, token: token, action: "sftp_download"}
	a.sessionMu.Lock()
	a.sessionUses[id] = map[*sessionUse]struct{}{use: {}}
	a.sessionMu.Unlock()
	useCtx = context.WithValue(useCtx, sessionUseContextKey{}, use)
	release, err := a.acquireSFTPDownloadLease(useCtx, id)
	must(err)
	detach(id, attachment)
	var status string
	must(db.QueryRowContext(ctx, `SELECT status FROM remote_sessions WHERE id::text=$1`, id).Scan(&status))
	if status != "active" {
		t.Fatalf("leased transfer session status=%q, want active", status)
	}
	denied := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(context.WithValue(context.Background(), principalKey{}, p))
	if _, _, _, ok := a.beginSessionWithAction(denied, req, id, "ssh", "sftp_download"); ok || denied.Code != http.StatusNotFound {
		t.Fatalf("new use after detach accepted: ok=%v status=%d", ok, denied.Code)
	}
	a.revalidateActiveSessions(ctx)
	select {
	case <-useCtx.Done():
		t.Fatal("revalidation cancelled a live per-use download lease")
	default:
	}
	release()
	must(db.QueryRowContext(ctx, `SELECT status FROM remote_sessions WHERE id::text=$1`, id).Scan(&status))
	if status != "active" {
		t.Fatalf("last lease release skipped grace: status=%q", status)
	}
	_, err = db.ExecContext(ctx, `UPDATE remote_sessions SET detached_at=now()-interval '1 hour' WHERE id::text=$1`, id)
	must(err)
	a.expireSessions(ctx)
	must(db.QueryRowContext(ctx, `SELECT status FROM remote_sessions WHERE id::text=$1`, id).Scan(&status))
	if status != "closed" {
		t.Fatalf("detached session after grace: status=%q", status)
	}

	createdID := newSession("created")
	oldAttachment, err := a.attachSession(ctx, createdID, p)
	must(err)
	detach(createdID, oldAttachment)
	newAttachment, err := a.attachSession(ctx, createdID, p)
	must(err)
	if newAttachment == oldAttachment {
		t.Fatal("reattach reused the old generation")
	}
	stale, err := a.detachAttachment(ctx, createdID, p, oldAttachment)
	must(err)
	if stale {
		t.Fatal("stale detach disconnected the new attachment")
	}
	var attached bool
	must(db.QueryRowContext(ctx, `SELECT detached_at IS NULL AND attachment_id::text=$2 FROM remote_sessions WHERE id::text=$1`, createdID, newAttachment).Scan(&attached))
	if !attached {
		t.Fatal("reattachment was not retained")
	}
	forceID := newSession("active")
	forceCtx, forceCancel := context.WithCancel(context.Background())
	defer forceCancel()
	forceUse := &sessionUse{cancel: forceCancel, action: "sftp_download"}
	a.sessionMu.Lock()
	a.sessionUses[forceID] = map[*sessionUse]struct{}{forceUse: {}}
	a.sessionMu.Unlock()
	forceCtx = context.WithValue(forceCtx, sessionUseContextKey{}, forceUse)
	forceRelease, err := a.acquireSFTPDownloadLease(forceCtx, forceID)
	must(err)
	_, err = db.ExecContext(ctx, `UPDATE remote_sessions SET status='closed',ended_at=now() WHERE id::text=$1`, forceID)
	must(err)
	a.revalidateActiveSessions(ctx)
	select {
	case <-forceCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("force close did not cancel a leased download")
	}
	forceRelease()

	// Detach commits while a competing lease transaction waits on the session
	// row; that transaction must observe detached_at and fail rather than create
	// a post-detach download lease.
	raceID := newSession("active")
	lockTx, err := db.BeginTx(ctx, nil)
	must(err)
	_, err = lockTx.ExecContext(ctx, `UPDATE remote_sessions SET detached_at=now() WHERE id::text=$1`, raceID)
	must(err)
	raceCtx := context.WithValue(context.Background(), sessionUseContextKey{}, &sessionUse{cancel: func() {}, action: "sftp_download"})
	raceDone := make(chan error, 1)
	go func() { _, e := a.acquireSFTPDownloadLease(raceCtx, raceID); raceDone <- e }()
	time.Sleep(80 * time.Millisecond)
	must(lockTx.Commit())
	select {
	case err = <-raceDone:
		if err == nil {
			t.Fatal("lease acquired after detach won the row lock")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("lease race did not finish")
	}
	var leases int
	must(db.QueryRowContext(ctx, `SELECT count(*) FROM sftp_download_leases WHERE session_id=$1::uuid`, raceID).Scan(&leases))
	if leases != 0 {
		t.Fatalf("race left %d download leases", leases)
	}
}
