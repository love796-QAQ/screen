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

	_ "github.com/jackc/pgx/v5/stdlib"
)

// Deliberately uses a separately named DSN: this test never falls back to a
// developer or production DATABASE_URL.
func TestDeviceServiceMigrationPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DEVICE_SERVICE_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DEVICE_SERVICE_DATABASE_URL is not set")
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
	var version string
	if err = db.QueryRowContext(ctx, `SELECT version FROM schema_migrations WHERE version='035_device_service_enablement.sql'`).Scan(&version); err != nil || version == "" {
		t.Fatalf("035 not recorded: %v", err)
	}
	for _, column := range []string{"web_enabled", "ssh_enabled", "ssh_settings_manual"} {
		var nullable string
		if err = db.QueryRowContext(ctx, `SELECT is_nullable FROM information_schema.columns WHERE table_name='devices' AND column_name=$1`, column).Scan(&nullable); err != nil || nullable != "NO" {
			t.Fatalf("devices.%s is not non-null: %q %v", column, nullable, err)
		}
	}
}

// This uses the public handlers against PostgreSQL.  It catches transaction
// leaks which unit-testing the request decoder cannot see.
func TestDeviceServiceSettingsBehaviorPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DEVICE_SERVICE_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DEVICE_SERVICE_DATABASE_URL is not set")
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
	suffix := fmt.Sprintf("service-it-%d", time.Now().UnixNano())
	var orgA, orgB, deptA, deptB, user, role, gatewayA, gatewayB, device, crossIdentity string
	must := func(e error) {
		if e != nil {
			t.Fatal(e)
		}
	}
	must(db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES($1) RETURNING id::text`, suffix+"-a").Scan(&orgA))
	must(db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES($1) RETURNING id::text`, suffix+"-b").Scan(&orgB))
	defer func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM remote_sessions WHERE user_id::text=$1`, user)
		_, _ = db.ExecContext(ctx, `DELETE FROM devices WHERE id::text=$1`, device)
		_, _ = db.ExecContext(ctx, `DELETE FROM gateways WHERE id::text IN ($1,$2)`, gatewayA, gatewayB)
		_, _ = db.ExecContext(ctx, `DELETE FROM canteens WHERE id::text IN ($1,$2)`, deptA, deptB)
		_, _ = db.ExecContext(ctx, `DELETE FROM schools WHERE id::text IN ($1,$2)`, orgA, orgB)
		_, _ = db.ExecContext(ctx, `DELETE FROM users WHERE id::text=$1`, user)
	}()
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,$2) RETURNING id::text`, orgA, suffix+"-da").Scan(&deptA))
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,$2) RETURNING id::text`, orgB, suffix+"-db").Scan(&deptB))
	must(db.QueryRowContext(ctx, `INSERT INTO users(username,password_hash,role) VALUES($1,'x','operator') RETURNING id::text`, suffix+"-u").Scan(&user))
	must(db.QueryRowContext(ctx, `INSERT INTO organization_roles(school_id,name) VALUES($1::uuid,$2) RETURNING id::text`, orgA, suffix+"-r").Scan(&role))
	must(func() error {
		_, e := db.ExecContext(ctx, `INSERT INTO organization_role_permissions(role_id,action,scope) VALUES($1::uuid,'device.settings.manage','self_department'),($1::uuid,'device.read','self_department'),($1::uuid,'ssh_terminal','self_department')`, role)
		return e
	}())
	var membership string
	must(db.QueryRowContext(ctx, `INSERT INTO organization_memberships(user_id,school_id,department_id) VALUES($1::uuid,$2::uuid,$3::uuid) RETURNING id::text`, user, orgA, deptA).Scan(&membership))
	must(func() error {
		_, e := db.ExecContext(ctx, `INSERT INTO organization_membership_roles(membership_id,role_id) VALUES($1::uuid,$2::uuid)`, membership, role)
		return e
	}())
	must(db.QueryRowContext(ctx, `INSERT INTO gateways(gateway_id,canteen_id,public_key,status) VALUES($1,$2::uuid,'key','online') RETURNING id::text`, suffix+"-ga", deptA).Scan(&gatewayA))
	must(db.QueryRowContext(ctx, `INSERT INTO gateways(gateway_id,canteen_id,public_key,status) VALUES($1,$2::uuid,'key','online') RETURNING id::text`, suffix+"-gb", deptB).Scan(&gatewayB))
	must(db.QueryRowContext(ctx, `INSERT INTO devices(gateway_id,name,current_ip,status,is_fixed,web_enabled,ssh_enabled) VALUES($1::uuid,'ssh-only','192.0.2.40','online',true,false,true) RETURNING id::text`, gatewayA).Scan(&device))
	// A cross-organization saved identity must reject the entire request: the
	// Web change in that same PUT cannot escape its transaction.
	must(db.QueryRowContext(ctx, `INSERT INTO ssh_identities(school_id,name,username,auth_type,secret_ciphertext) VALUES($1::uuid,$2,'x','password','x') RETURNING id::text`, orgB, suffix+"-cross").Scan(&crossIdentity))
	os.Setenv("SSH_SECRET_KEY", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	cipher, e := newSSHCredentialCipher()
	must(e)
	a := &app{db: db, sshCipher: cipher, operatorTokens: map[string]loginSession{credentialHash("service-token"): {UserID: user, Role: "operator", Version: 1, ExpiresAt: time.Now().Add(time.Hour)}}}
	call := func(body any) *httptest.ResponseRecorder {
		b, _ := json.Marshal(body)
		r := httptest.NewRequest(http.MethodPut, "/", bytes.NewReader(b))
		r.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "service-token"})
		w := httptest.NewRecorder()
		a.deviceServiceSettings(w, r, device)
		return w
	}
	bad := call(map[string]any{"web": map[string]any{"enabled": true, "protocol": "https", "port": 8443}, "ssh": map[string]any{"identityId": crossIdentity}})
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("cross-org identity status=%d body=%s", bad.Code, bad.Body.String())
	}
	var webEnabled bool
	var webPort int
	var webProtocol string
	must(db.QueryRowContext(ctx, `SELECT web_enabled,COALESCE(web_port,0) FROM devices WHERE id::text=$1`, device).Scan(&webEnabled, &webPort))
	if webEnabled || webPort != 0 {
		t.Fatalf("cross-org identity partially committed web=%v port=%d", webEnabled, webPort)
	}
	good := call(map[string]any{"web": map[string]any{"enabled": true, "protocol": "https", "port": 8443}, "ssh": map[string]any{"enabled": true, "port": 22, "username": "root", "authType": "password", "password": "Valid1!pass"}})
	if good.Code != http.StatusOK {
		t.Fatalf("ssh-only https settings status=%d %s", good.Code, good.Body.String())
	}
	// A later discovery report is evidence only; a fixed/manual endpoint must
	// retain the operator's HTTPS:8443 decision.
	var task string
	must(db.QueryRowContext(ctx, `INSERT INTO network_scan_tasks(user_id,gateway_id,status,started_at) VALUES($1::uuid,$2::uuid,'running',now()) RETURNING id::text`, user, gatewayA).Scan(&task))
	var scan scanResultMessage
	must(json.Unmarshal([]byte(`{"taskId":"`+task+`","results":[{"ip":"192.0.2.40","port":80,"open":true,"protocol":"http"}]}`), &scan))
	a.saveScanResult(ctx, suffix+"-ga", scan)
	must(db.QueryRowContext(ctx, `SELECT web_protocol,web_port FROM devices WHERE id::text=$1`, device).Scan(&webProtocol, &webPort))
	if webProtocol != "https" || webPort != 8443 {
		t.Fatalf("rescan overwrote manual fixed Web settings: %s:%d", webProtocol, webPort)
	}
	read := httptest.NewRequest(http.MethodGet, "/api/v1/devices/"+device, nil)
	read.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "service-token"})
	readW := httptest.NewRecorder()
	a.deviceDetail(readW, read)
	if readW.Code != http.StatusOK || !bytes.Contains(readW.Body.Bytes(), []byte(`"webProtocol":"https"`)) {
		t.Fatalf("https fixed device not readable: %d %s", readW.Code, readW.Body.String())
	}
	// Create both service types, then turning off SSH must close SSH only and
	// retain the encrypted setting for a later re-enable.
	sshReq := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(`{"deviceId":"`+device+`","type":"ssh"}`))
	sshReq.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "service-token"})
	sshW := httptest.NewRecorder()
	a.sessions(sshW, sshReq)
	if sshW.Code != http.StatusOK {
		t.Fatalf("ssh session create=%d %s", sshW.Code, sshW.Body.String())
	}
	var sshSession struct {
		ID string `json:"id"`
	}
	must(json.Unmarshal(sshW.Body.Bytes(), &sshSession))
	var webSession string
	must(db.QueryRowContext(ctx, `INSERT INTO remote_sessions(user_id,gateway_id,device_id,session_type,target_host,target_port,status,expires_at,access_action) VALUES($1::uuid,$2::uuid,$3::uuid,'web','192.0.2.40',8443,'active',now()+interval '1 hour','web_request') RETURNING id::text`, user, gatewayA, device).Scan(&webSession))
	off := call(map[string]any{"ssh": map[string]any{"enabled": false}})
	if off.Code != http.StatusOK {
		t.Fatalf("disable ssh=%d %s", off.Code, off.Body.String())
	}
	var closed, active, secret int
	must(db.QueryRowContext(ctx, `SELECT count(*) FROM remote_sessions WHERE id::text=$1 AND status='closed'`, sshSession.ID).Scan(&closed))
	must(db.QueryRowContext(ctx, `SELECT count(*) FROM remote_sessions WHERE id::text=$1 AND status='active'`, webSession).Scan(&active))
	must(db.QueryRowContext(ctx, `SELECT count(*) FROM ssh_connection_settings WHERE device_id::text=$1 AND direct_secret_ciphertext IS NOT NULL`, device).Scan(&secret))
	if closed != 1 || active != 1 || secret != 1 {
		t.Fatalf("disable ssh effects closed=%d activeWeb=%d savedSecret=%d", closed, active, secret)
	}
	sshAgain := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(`{"deviceId":"`+device+`","type":"ssh"}`))
	sshAgain.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "service-token"})
	sshAgainW := httptest.NewRecorder()
	a.sessions(sshAgainW, sshAgain)
	if sshAgainW.Code == http.StatusOK {
		t.Fatalf("disabled SSH still created session: %s", sshAgainW.Body.String())
	}
}
