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
	var orgA, orgB, deptA, deptB, user, role, gatewayA, gatewayB, device, autoDevice, crossIdentity string
	must := func(e error) {
		if e != nil {
			t.Fatal(e)
		}
	}
	must(db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES($1) RETURNING id::text`, suffix+"-a").Scan(&orgA))
	must(db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES($1) RETURNING id::text`, suffix+"-b").Scan(&orgB))
	defer func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM remote_sessions WHERE user_id::text=$1`, user)
		_, _ = db.ExecContext(ctx, `DELETE FROM devices WHERE id::text IN ($1,$2)`, device, autoDevice)
		_, _ = db.ExecContext(ctx, `DELETE FROM gateways WHERE id::text IN ($1,$2)`, gatewayA, gatewayB)
		_, _ = db.ExecContext(ctx, `DELETE FROM canteens WHERE id::text IN ($1,$2)`, deptA, deptB)
		_, _ = db.ExecContext(ctx, `DELETE FROM schools WHERE id::text IN ($1,$2)`, orgA, orgB)
		_, _ = db.ExecContext(ctx, `DELETE FROM users WHERE id::text=$1`, user)
	}()
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,$2) RETURNING id::text`, orgA, suffix+"-da").Scan(&deptA))
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,$2) RETURNING id::text`, orgB, suffix+"-db").Scan(&deptB))
	must(db.QueryRowContext(ctx, `INSERT INTO users(username,password_hash,role) VALUES($1,'x','operator') RETURNING id::text`, suffix+"-u").Scan(&user))
	must(func() error {
		_, e := db.ExecContext(ctx, `UPDATE users SET platform_admin=true WHERE id::text=$1`, user)
		return e
	}())
	must(db.QueryRowContext(ctx, `INSERT INTO organization_roles(school_id,name) VALUES($1::uuid,$2) RETURNING id::text`, orgA, suffix+"-r").Scan(&role))
	must(func() error {
		_, e := db.ExecContext(ctx, `INSERT INTO organization_role_permissions(role_id,action,scope) VALUES($1::uuid,'device.settings.manage','self_department'),($1::uuid,'device.read','self_department'),($1::uuid,'ssh_terminal','self_department'),($1::uuid,'gateway.scan','self_department')`, role)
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
	// Malformed or concatenated JSON must not be interpreted as a default scan.
	for _, body := range []string{"", `null`, `{"ports":`, `{"ports":[80]} {"scope":"192.0.2.0/24"}`} {
		var before, after int
		must(db.QueryRowContext(ctx, `SELECT count(*) FROM network_scan_tasks t JOIN gateways g ON g.id=t.gateway_id WHERE g.gateway_id=$1`, suffix+"-ga").Scan(&before))
		r := httptest.NewRequest(http.MethodPost, "/api/v1/scans?gatewayId="+suffix+"-ga", bytes.NewBufferString(body))
		r.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "service-token"})
		w := httptest.NewRecorder()
		a.scans(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("invalid scan JSON status=%d body=%q", w.Code, w.Body.String())
		}
		must(db.QueryRowContext(ctx, `SELECT count(*) FROM network_scan_tasks t JOIN gateways g ON g.id=t.gateway_id WHERE g.gateway_id=$1`, suffix+"-ga").Scan(&after))
		if after != before {
			t.Fatalf("invalid scan JSON created task: before=%d after=%d", before, after)
		}
	}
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

	// Promotion trusts only current, online service evidence belonging to the
	// exact device.  A stale 8000 endpoint must be disabled; a same-IP device
	// behind another gateway must not supply evidence.  Manual choices win.
	var stale, confirmed, manual, otherGateway string
	must(db.QueryRowContext(ctx, `INSERT INTO devices(gateway_id,name,current_ip,status,is_fixed,web_protocol,web_port,web_enabled,ssh_port,ssh_enabled) VALUES($1::uuid,'stale','192.0.2.70','online',false,'http',8000,true,22,true) RETURNING id::text`, gatewayA).Scan(&stale))
	must(db.QueryRowContext(ctx, `INSERT INTO devices(gateway_id,name,current_ip,status,is_fixed,web_protocol,web_port,web_enabled,ssh_port,ssh_enabled) VALUES($1::uuid,'confirmed','192.0.2.71','online',false,'http',8000,true,22,true) RETURNING id::text`, gatewayA).Scan(&confirmed))
	must(db.QueryRowContext(ctx, `INSERT INTO devices(gateway_id,name,current_ip,status,is_fixed,web_protocol,web_port,web_enabled,web_settings_manual,ssh_port,ssh_enabled,ssh_settings_manual) VALUES($1::uuid,'manual','192.0.2.72','online',false,'https',9443,false,true,2222,false,true) RETURNING id::text`, gatewayA).Scan(&manual))
	must(db.QueryRowContext(ctx, `INSERT INTO devices(gateway_id,name,current_ip,status,is_fixed,web_protocol,web_port,web_enabled) VALUES($1::uuid,'other','192.0.2.70','online',false,'https',8443,true) RETURNING id::text`, gatewayB).Scan(&otherGateway))
	must(func() error {
		_, e := db.ExecContext(ctx, `INSERT INTO device_discovered_services(device_id,service_kind,protocol,port,status) VALUES($1::uuid,'web','https',8443,'online'),($1::uuid,'ssh','ssh',2222,'online'),($2::uuid,'web','https',8443,'online')`, confirmed, otherGateway)
		return e
	}())
	fix := func(deviceID string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(`{"name":"fixed"}`))
		r.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "service-token"})
		w := httptest.NewRecorder()
		a.fixDevice(w, r, deviceID)
		return w
	}
	if w := fix(stale); w.Code != http.StatusOK {
		t.Fatalf("fix stale=%d %s", w.Code, w.Body.String())
	}
	var staleWeb, staleSSH bool
	must(db.QueryRowContext(ctx, `SELECT web_enabled,ssh_enabled FROM devices WHERE id::text=$1`, stale).Scan(&staleWeb, &staleSSH))
	if staleWeb || staleSSH {
		t.Fatalf("unconfirmed legacy ports remained enabled: web=%v ssh=%v", staleWeb, staleSSH)
	}
	if w := fix(confirmed); w.Code != http.StatusOK {
		t.Fatalf("fix confirmed=%d %s", w.Code, w.Body.String())
	}
	var confirmedWebPort, confirmedSSHPort int
	var confirmedProtocol string
	var confirmedWeb, confirmedSSH bool
	must(db.QueryRowContext(ctx, `SELECT web_protocol,web_port,web_enabled,ssh_port,ssh_enabled FROM devices WHERE id::text=$1`, confirmed).Scan(&confirmedProtocol, &confirmedWebPort, &confirmedWeb, &confirmedSSHPort, &confirmedSSH))
	if confirmedProtocol != "https" || confirmedWebPort != 8443 || !confirmedWeb || confirmedSSHPort != 2222 || !confirmedSSH {
		t.Fatalf("confirmed promotion wrong: %s:%d/%v ssh=%d/%v", confirmedProtocol, confirmedWebPort, confirmedWeb, confirmedSSHPort, confirmedSSH)
	}
	if w := fix(manual); w.Code != http.StatusOK {
		t.Fatalf("fix manual=%d %s", w.Code, w.Body.String())
	}
	var manualWeb, manualSSH bool
	var manualPort, manualSSHPort int
	var manualProtocol string
	must(db.QueryRowContext(ctx, `SELECT web_protocol,web_port,web_enabled,ssh_port,ssh_enabled FROM devices WHERE id::text=$1`, manual).Scan(&manualProtocol, &manualPort, &manualWeb, &manualSSHPort, &manualSSH))
	if manualProtocol != "https" || manualPort != 9443 || manualWeb || manualSSHPort != 2222 || manualSSH {
		t.Fatalf("manual settings changed on promotion")
	}
	var manualScan string
	must(db.QueryRowContext(ctx, `INSERT INTO network_scan_tasks(user_id,gateway_id,status,started_at,scan_ports) VALUES($1::uuid,$2::uuid,'running',now()-interval '1 second','{9443,2222}') RETURNING id::text`, user, gatewayA).Scan(&manualScan))
	a.saveScanResult(ctx, suffix+"-ga", scanResultMessage{TaskID: manualScan, Results: []scanResultMessageResult{{IP: "192.0.2.72", Port: 2222, Open: true}, {IP: "192.0.2.72", Port: 9443, Open: true}}})
	must(db.QueryRowContext(ctx, `SELECT web_protocol,web_port,web_enabled,ssh_port,ssh_enabled FROM devices WHERE id::text=$1`, manual).Scan(&manualProtocol, &manualPort, &manualWeb, &manualSSHPort, &manualSSH))
	if manualProtocol != "https" || manualPort != 9443 || manualWeb || manualSSHPort != 2222 || manualSSH {
		t.Fatalf("scan overwrote manually configured endpoints: web=%s:%d/%v ssh=%d/%v", manualProtocol, manualPort, manualWeb, manualSSHPort, manualSSH)
	}
	// A scan result is delivered from parallel Agent workers. Both discovered
	// services must survive either result ordering, and a later scan which
	// reaches the host but no longer finds Web must disable only Web.
	must(db.QueryRowContext(ctx, `INSERT INTO devices(gateway_id,name,current_ip,status,is_fixed,web_protocol,web_port,web_enabled,ssh_port,ssh_enabled) VALUES($1::uuid,'auto','192.0.2.80','online',false,'http',80,true,22,true) RETURNING id::text`, gatewayA).Scan(&autoDevice))
	saveAutoScan := func(results []scanResultMessageResult) {
		var task string
		must(db.QueryRowContext(ctx, `INSERT INTO network_scan_tasks(user_id,gateway_id,status,started_at,scan_ports) VALUES($1::uuid,$2::uuid,'running',now()-interval '1 second','{80,22}') RETURNING id::text`, user, gatewayA).Scan(&task))
		a.saveScanResult(ctx, suffix+"-ga", scanResultMessage{TaskID: task, Results: results})
	}
	web := scanResultMessageResult{IP: "192.0.2.80", Port: 80, Open: true, Protocol: "http"}
	ssh := scanResultMessageResult{IP: "192.0.2.80", Port: 22, Open: true, Protocol: "ssh"}
	saveAutoScan([]scanResultMessageResult{ssh, web})
	var autoWeb, autoSSH bool
	var autoName string
	must(db.QueryRowContext(ctx, `SELECT name,web_enabled,ssh_enabled FROM devices WHERE id::text=$1`, autoDevice).Scan(&autoName, &autoWeb, &autoSSH))
	if !autoWeb || !autoSSH || autoName != "auto" {
		t.Fatalf("out-of-order scan state/name incorrect: name=%q web=%v ssh=%v", autoName, autoWeb, autoSSH)
	}
	saveAutoScan([]scanResultMessageResult{web, ssh})
	must(db.QueryRowContext(ctx, `SELECT web_enabled,ssh_enabled FROM devices WHERE id::text=$1`, autoDevice).Scan(&autoWeb, &autoSSH))
	if !autoWeb || !autoSSH {
		t.Fatalf("reordered scan changed discovered service state: web=%v ssh=%v", autoWeb, autoSSH)
	}
	saveAutoScan([]scanResultMessageResult{ssh})
	must(db.QueryRowContext(ctx, `SELECT web_enabled,ssh_enabled FROM devices WHERE id::text=$1`, autoDevice).Scan(&autoWeb, &autoSSH))
	if autoWeb || !autoSSH {
		t.Fatalf("closed Web service was not reflected independently: web=%v ssh=%v", autoWeb, autoSSH)
	}
	if w := fix(confirmed); w.Code != http.StatusOK {
		t.Fatalf("repeat fix=%d", w.Code)
	}
}
