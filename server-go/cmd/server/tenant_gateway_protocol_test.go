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

func TestTemporarySessionIdentityTenantAndScanErrorPostgres(t *testing.T) {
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
	if err = migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	suffix := fmt.Sprintf("gateway-protocol-%d", time.Now().UnixNano())
	var orgA, orgB, deptA, deptB, user, role, member, idA, idB, idTrash, gwA, gwB string
	must := func(e error) {
		if e != nil {
			t.Fatal(e)
		}
	}
	must(db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES($1) RETURNING id::text`, suffix+"-a").Scan(&orgA))
	must(db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES($1) RETURNING id::text`, suffix+"-b").Scan(&orgB))
	defer func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM organization_memberships WHERE id::text=$1`, member)
		_, _ = db.ExecContext(ctx, `DELETE FROM organization_roles WHERE id::text=$1`, role)
		_, _ = db.ExecContext(ctx, `DELETE FROM remote_sessions WHERE gateway_id IN (SELECT id FROM gateways WHERE gateway_id IN ($1,$2))`, gwA, gwB)
		_, _ = db.ExecContext(ctx, `DELETE FROM network_scan_tasks WHERE gateway_id IN (SELECT id FROM gateways WHERE gateway_id IN ($1,$2))`, gwA, gwB)
		_, _ = db.ExecContext(ctx, `DELETE FROM gateways WHERE gateway_id IN ($1,$2)`, gwA, gwB)
		_, _ = db.ExecContext(ctx, `DELETE FROM ssh_identities WHERE id::text IN ($1,$2,$3)`, idA, idB, idTrash)
		_, _ = db.ExecContext(ctx, `DELETE FROM canteens WHERE school_id::text IN ($1,$2)`, orgA, orgB)
		_, _ = db.ExecContext(ctx, `DELETE FROM schools WHERE id::text IN ($1,$2)`, orgA, orgB)
		_, _ = db.ExecContext(ctx, `DELETE FROM users WHERE id::text=$1`, user)
	}()
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,'a') RETURNING id::text`, orgA).Scan(&deptA))
	must(db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,'b') RETURNING id::text`, orgB).Scan(&deptB))
	gwA, gwB = suffix+"-gw-a", suffix+"-gw-b"
	must(func() error {
		_, e := db.ExecContext(ctx, `INSERT INTO gateways(gateway_id,canteen_id,public_key,status) VALUES($1,$2::uuid,'key-a','online'),($3,$4::uuid,'key-b','online')`, gwA, deptA, gwB, deptB)
		return e
	}())
	must(func() error {
		_, e := db.ExecContext(ctx, `INSERT INTO gateway_allowed_networks(gateway_id,cidr) SELECT id,'192.0.2.0/24'::cidr FROM gateways WHERE gateway_id=$1`, gwA)
		return e
	}())
	must(db.QueryRowContext(ctx, `INSERT INTO users(username,password_hash,role) VALUES($1,'x','operator') RETURNING id::text`, suffix+"-user").Scan(&user))
	must(db.QueryRowContext(ctx, `INSERT INTO organization_roles(school_id,name,system_key) VALUES($1::uuid,'admin','org_admin') RETURNING id::text`, orgA).Scan(&role))
	must(db.QueryRowContext(ctx, `INSERT INTO organization_memberships(user_id,school_id,department_id) VALUES($1::uuid,$2::uuid,$3::uuid) RETURNING id::text`, user, orgA, deptA).Scan(&member))
	must(func() error {
		_, e := db.ExecContext(ctx, `INSERT INTO organization_membership_roles(membership_id,role_id) VALUES($1::uuid,$2::uuid)`, member, role)
		return e
	}())
	cipher := &sshCredentialCipher{}
	sealed, err := cipher.seal("test-only")
	must(err)
	must(db.QueryRowContext(ctx, `INSERT INTO ssh_identities(school_id,name,username,auth_type,secret_ciphertext) VALUES($1::uuid,'a','root','password',$2) RETURNING id::text`, orgA, sealed).Scan(&idA))
	must(db.QueryRowContext(ctx, `INSERT INTO ssh_identities(school_id,name,username,auth_type,secret_ciphertext) VALUES($1::uuid,'b','root','password',$2) RETURNING id::text`, orgB, sealed).Scan(&idB))
	must(db.QueryRowContext(ctx, `INSERT INTO ssh_identities(school_id,name,username,auth_type,secret_ciphertext,trash_batch) VALUES($1::uuid,'old','root','password',$2,gen_random_uuid()) RETURNING id::text`, orgA, sealed).Scan(&idTrash))
	a := &app{db: db, sshCipher: cipher, operatorTokens: map[string]loginSession{credentialHash("protocol-user"): {UserID: user, Version: 1, ExpiresAt: time.Now().Add(time.Hour)}}}
	if allowed, gateErr := a.tenantGatewayAllowed(ctx, user, gwA, "ssh_terminal"); gateErr != nil || !allowed {
		t.Fatalf("temporary-session gateway permission allowed=%v err=%v", allowed, gateErr)
	}
	var insertEligible bool
	must(db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM gateways g WHERE g.gateway_id=$1 AND g.status='online' AND g.canteen_id IS NOT NULL AND EXISTS(SELECT 1 FROM gateway_allowed_networks n WHERE n.gateway_id=g.id AND '192.0.2.10'::inet <<= n.cidr) AND EXISTS(SELECT 1 FROM ssh_identities i JOIN canteens c ON c.id=g.canteen_id WHERE i.id=$2::uuid AND i.school_id=c.school_id AND i.trash_batch IS NULL))`, gwA, idA).Scan(&insertEligible))
	if !insertEligible {
		t.Fatal("same-organization temporary identity insert precondition is false")
	}
	request := func(identity string) *http.Request {
		b, _ := json.Marshal(map[string]any{"type": "ssh", "host": "192.0.2.10", "port": 22, "identityId": identity})
		r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(b))
		r.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "protocol-user"})
		return r
	}
	for _, tc := range []struct {
		identity string
		want     int
	}{{idA, http.StatusOK}, {idB, http.StatusBadRequest}, {idTrash, http.StatusBadRequest}} {
		rec := httptest.NewRecorder()
		a.temporarySession(rec, request(tc.identity), gwA)
		if rec.Code != tc.want {
			t.Fatalf("identity %q status=%d body=%q", tc.identity, rec.Code, rec.Body.String())
		}
	}
	if _, err = a.sshAuthForSession(ctx, &remoteSession{GatewayID: gwA, SSHIdentityID: idA}); err != nil {
		t.Fatalf("same-org runtime identity: %v", err)
	}
	if _, err = a.sshAuthForSession(ctx, &remoteSession{GatewayID: gwA, SSHIdentityID: idB}); err == nil {
		t.Fatal("cross-org runtime identity was accepted")
	}
	if _, err = a.sshAuthForSession(ctx, &remoteSession{GatewayID: gwA, SSHIdentityID: idTrash}); err == nil {
		t.Fatal("trashed runtime identity was accepted")
	}

	var ownRunning, otherRunning, finished string
	must(db.QueryRowContext(ctx, `INSERT INTO network_scan_tasks(gateway_id,status) SELECT id,'running' FROM gateways WHERE gateway_id=$1 RETURNING id::text`, gwA).Scan(&ownRunning))
	must(db.QueryRowContext(ctx, `INSERT INTO network_scan_tasks(gateway_id,status) SELECT id,'running' FROM gateways WHERE gateway_id=$1 RETURNING id::text`, gwB).Scan(&otherRunning))
	must(db.QueryRowContext(ctx, `INSERT INTO network_scan_tasks(gateway_id,status) SELECT id,'completed' FROM gateways WHERE gateway_id=$1 RETURNING id::text`, gwA).Scan(&finished))
	var hostID string
	must(db.QueryRowContext(ctx, `INSERT INTO network_scan_hosts(scan_task_id,ip) VALUES($1,'192.0.2.2') RETURNING id`, finished).Scan(&hostID))
	_, err = db.ExecContext(ctx, `INSERT INTO network_scan_hosts(scan_task_id,ip) VALUES($1,'192.0.2.10')`, finished)
	must(err)
	_, err = db.ExecContext(ctx, `INSERT INTO network_scan_services(scan_host_id,port,http_title) VALUES($1,443,'HTTPS'),($1,80,'HTTP')`, hostID)
	must(err)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "protocol-user"})
	scanRec := httptest.NewRecorder()
	a.scanResults(scanRec, req, finished)
	var report struct {
		Hosts []struct {
			IP       string
			Services []struct {
				Port      int
				HTTPTitle string
			}
		}
	}
	must(json.Unmarshal(scanRec.Body.Bytes(), &report))
	if len(report.Hosts) != 2 || report.Hosts[0].IP != "192.0.2.2" || len(report.Hosts[0].Services) != 2 || report.Hosts[0].Services[0].Port != 80 || report.Hosts[0].Services[1].HTTPTitle != "HTTPS" || report.Hosts[1].Services == nil || len(report.Hosts[1].Services) != 0 {
		t.Fatalf("scan results: %s", scanRec.Body)
	}

	a.failGatewayScan(ctx, gwA, ownRunning)
	a.failGatewayScan(ctx, gwA, otherRunning)
	a.failGatewayScan(ctx, gwA, finished)
	for _, tc := range []struct{ id, want string }{{ownRunning, "failed"}, {otherRunning, "running"}, {finished, "completed"}} {
		var status string
		must(db.QueryRowContext(ctx, `SELECT status FROM network_scan_tasks WHERE id::text=$1`, tc.id).Scan(&status))
		if status != tc.want {
			t.Fatalf("scan task %s status=%q want=%q", tc.id, status, tc.want)
		}
	}
}
