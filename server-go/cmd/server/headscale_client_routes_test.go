package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestClientSubnetPolicy(t *testing.T) {
	t.Setenv("HEADSCALE_BROWSER_NODE_ID", "1")
	const route = "10.106.2.174/32"
	for _, raw := range []string{"0.0.0.0/0", "10.0.0.0/7", "192.168.1.1/24", "100.64.0.0/10", "::/0", "8.8.8.8/32"} {
		if clientSubnetAllowed(raw) {
			t.Fatal(raw)
		}
	}
	n := headscaleNodeDetails{headscaleNode: headscaleNode{ID: "5", Online: true, IPAddresses: []string{"100.64.0.5"}}, MachineKey: "k", AvailableRoutes: []string{route}}
	grants := []headscalePolicyGrant{{Scope: "mesh", SourceID: "5", SourceKey: "k"}}
	check := func(expected bool) {
		b, _, e := buildHeadscaleClientPolicy(grants, []headscaleNodeDetails{n})
		if e != nil || strings.Contains(string(b), route+":*") != expected {
			t.Fatal(string(b), e)
		}
	}
	check(false)
	n.ApprovedRoutes = []string{route}
	n.SubnetRoutes = []string{route}
	check(true)
	n.AvailableRoutes = nil
	check(false)
	n.AvailableRoutes = []string{route}
	n.MachineKey = "changed"
	check(false)
	if !subnetConflict([]headscaleNodeDetails{n}, "6", "10.106.2.0/24") {
		t.Fatal("overlap")
	}
}

func TestClientSubnetGrantExpiry(t *testing.T) {
	t.Setenv("HEADSCALE_BROWSER_NODE_ID", "1")
	const route = "10.106.2.174/32"
	provider := headscaleNodeDetails{headscaleNode: headscaleNode{ID: "5", Online: true, IPAddresses: []string{"100.64.0.5"}}, MachineKey: "provider", AvailableRoutes: []string{route}, ApprovedRoutes: []string{route}, SubnetRoutes: []string{route}}
	client := headscaleNodeDetails{headscaleNode: headscaleNode{ID: "6", Online: true, IPAddresses: []string{"100.64.0.6"}}, MachineKey: "client"}
	nodes := []headscaleNodeDetails{provider, client}
	expires := time.Now().Add(time.Hour)
	grant := headscalePolicyGrant{Scope: "subnet", SourceID: "6", SourceKey: "client", TargetID: "5", TargetKey: "provider", Prefix: route, ExpiresAt: &expires}
	policy, _, err := buildHeadscaleClientPolicy([]headscalePolicyGrant{grant}, nodes)
	if err != nil || !strings.Contains(string(policy), route+":*") {
		t.Fatal(string(policy), err)
	}
	expires = time.Now().Add(-time.Second)
	policy, _, err = buildHeadscaleClientPolicy([]headscalePolicyGrant{grant}, nodes)
	if err != nil || strings.Contains(string(policy), route+":*") {
		t.Fatal(string(policy), err)
	}
	// The client's separate mesh permission continues to cover the subnet.
	mesh := headscalePolicyGrant{Scope: "mesh", SourceID: "6", SourceKey: "client"}
	providerScope := headscalePolicyGrant{Scope: "provider", SourceID: "5", SourceKey: "provider"}
	policy, _, err = buildHeadscaleClientPolicy([]headscalePolicyGrant{grant, mesh, providerScope}, nodes)
	if err != nil || !strings.Contains(string(policy), route+":*") {
		t.Fatal(string(policy), err)
	}
}

func TestClientSubnetPostgres(t *testing.T) {

	dsn, err := tenantTestDatabaseURL(os.Getenv("TEST_TENANT_DATABASE_URL"), os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Skip(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	// Exercise the final migrated CHECK independently of live gateway identity.
	if headscaleLocalTCPPermission(25000) != headscaleLocalTCPAction {
		t.Fatal("4via6 must release the former relay port range")
	}
	if _, err := db.ExecContext(ctx, `CREATE TEMP TABLE gateway_port_probe (LIKE headscale_client_gateway_grants INCLUDING CONSTRAINTS);
 INSERT INTO gateway_port_probe(client_id,gateway_db_id,port)
 SELECT gen_random_uuid(),gen_random_uuid(),p FROM unnest(ARRAY[20000,25000,39999]) p;
 DROP TABLE gateway_port_probe`); err != nil {
		t.Fatal(err)
	}
	suffix := fmt.Sprintf("hs-lan-%d", time.Now().UnixNano())
	insert := func(q string, args ...any) string {
		t.Helper()
		var id string
		if err := db.QueryRowContext(ctx, q+" RETURNING id::text", args...).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	user := insert(`INSERT INTO users(username,password_hash,role) VALUES($1,'unused','operator')`, suffix)
	defer exec(`DELETE FROM users WHERE id::text=$1`, user)
	t.Setenv("HEADSCALE_MANAGE_CLIENT_POLICY", "false")
	t.Setenv("HEADSCALE_BROWSER_NODE_ID", "1")
	const route = "10.106.2.174/32"
	n := headscaleNodeDetails{headscaleNode: headscaleNode{ID: "5", Online: true, IPAddresses: []string{"100.64.0.5"}}, MachineKey: "k", AvailableRoutes: []string{route}, ApprovedRoutes: []string{"192.168.1.0/24"}}
	reader := headscaleNodeDetails{headscaleNode: headscaleNode{ID: "6", Online: true, IPAddresses: []string{"100.64.0.6"}}, MachineKey: "read"}
	browser := headscaleNodeDetails{headscaleNode: headscaleNode{ID: "1", Online: true, IPAddresses: []string{"100.64.0.1"}}, MachineKey: "server"}
	var deleteAllowed, deleted bool
	var rejected int
	policy := `{"acls":[]}`
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/reject":
			var auth struct{ AuthID string }
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&auth) != nil || auth.AuthID != "auth-test" {
				t.Error("wrong native rejection")
			}
			rejected++
			if rejected == 2 {
				w.WriteHeader(404)
				fmt.Fprint(w, `{"code":5}`)
				return
			}
			jsonOut(w, struct{}{})
		case "/api/v1/policy/check":
			if r.Method != "POST" {
				t.Error("expected policy check")
			}
			jsonOut(w, struct{}{})
		case "/api/v1/policy":
			if r.Method == "PUT" {
				var in struct{ Policy string }
				json.NewDecoder(r.Body).Decode(&in)
				policy = in.Policy
			}
			jsonOut(w, map[string]any{"policy": policy, "updatedAt": time.Now()})
		case "/api/v1/node":
			nodes := []headscaleNodeDetails{browser, reader}
			if !deleted {
				nodes = append(nodes, n)
			}
			jsonOut(w, map[string]any{"nodes": nodes})
		case "/api/v1/node/5":
			if r.Method != http.MethodDelete || !deleteAllowed {
				w.WriteHeader(503)
				return
			}
			deleted = true
			jsonOut(w, struct{}{})
		case "/api/v1/node/5/approve_routes":
			var body struct{ Routes []string }
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil {
				t.Error("bad update")
			}
			n.ApprovedRoutes = body.Routes
			jsonOut(w, map[string]any{})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	old := headscaleHTTPClient
	headscaleHTTPClient = srv.Client()
	defer func() { headscaleHTTPClient = old }()
	id := insert("INSERT INTO headscale_client_enrollments(origin,user_id,node_id,machine_key,application_state,gateway_scope) VALUES($1,$2,'5','k','registered','')", srv.URL, user)
	defer exec("DELETE FROM headscale_client_enrollments WHERE id=$1", id)
	defer exec("DELETE FROM audit_logs WHERE user_id=$1", user)
	cfg := headscaleClientConfig{origin: srv.URL, apiKey: "test"}
	a := &app{db: db}
	change := func(admin bool, action, prefix string, want int) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/", strings.NewReader(fmt.Sprintf(`{"action":%q,"id":%q,"prefix":%q}`, action, id, prefix)))
		r.Header.Set("Content-Type", "application/json")
		a.updateHeadscaleClient(w, r, cfg, user, admin)
		if w.Code != want {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	t.Setenv("HEADSCALE_CLIENT_USER_ID", "8")
	ghost := n
	ghost.Online = false
	ghost.User.ID = "8"
	ghost.CreatedAt = time.Now().Add(-time.Hour).Format(time.RFC3339)
	if tokens := a.orphanTokens(ctx, srv.URL, []headscaleNodeDetails{ghost}); len(tokens) != 0 {
		t.Fatal("offered cleanup of bound offline node")
	}
	ghost.ID = "55"
	ghost.MachineKey = "unbound"
	if tokens := a.orphanTokens(ctx, srv.URL, []headscaleNodeDetails{ghost}); tokens["55"] == "" {
		t.Fatal("missing offline orphan")
	}
	a.sshCipher = &sshCredentialCipher{}
	secret, err := a.sshCipher.seal("auth-test")
	if err != nil {
		t.Fatal(err)
	}
	registeredID := id
	for _, action := range []string{"reject", "cancel"} {
		id = insert("INSERT INTO headscale_client_enrollments(origin,user_id,application_state,auth_hash,auth_cipher) VALUES($1,$2,'pending',$3,$4)", srv.URL, user, action, secret)
		change(action == "reject", action, "", 200)
		exec("DELETE FROM headscale_client_enrollments WHERE id=$1", id)
	}
	if rejected != 2 {
		t.Fatal("missing Headscale rejection")
	}
	id = registeredID
	change(false, "approveRoute", route, 403)
	change(true, "approveRoute", "10.1.1.1/32", 409)
	change(true, "approveRoute", route, 200)
	if !slices.Contains(n.ApprovedRoutes, route) {
		t.Fatal("not approved")
	}
	w := httptest.NewRecorder()
	a.listHeadscaleClients(w, httptest.NewRequest("GET", "/", nil), cfg, user, true)
	if !strings.Contains(w.Body.String(), route) {
		t.Fatal(w.Body.String())
	}
	n.SubnetRoutes = []string{route}
	for _, scope := range []string{"all", ""} {
		exec("UPDATE headscale_client_enrollments SET gateway_scope=$1 WHERE id=$2", scope, id)
		w := httptest.NewRecorder()
		a.listHeadscaleClients(w, httptest.NewRequest("GET", "/", nil), cfg, user, true)
		var result struct{ EffectiveScopes []headscalePolicyGrant }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || !slices.ContainsFunc(result.EffectiveScopes, func(g headscalePolicyGrant) bool { return g.ClientID == id && g.Scope == "provider" }) {
			t.Fatalf("missing route provider for scope %q: %s", scope, w.Body.String())
		}
	}
	for _, key := range []string{"HEADSCALE_MANAGE_CLIENT_POLICY", "HEADSCALE_BROWSER_AUTO_GRANTS", "HEADSCALE_USERSPACE_EXPERIMENTAL"} {
		t.Setenv(key, "true")
	}
	t.Setenv("HEADSCALE_URL", srv.URL)
	t.Setenv("HEADSCALE_API_KEY", "test")
	t.Setenv("HEADSCALE_ENROLL_POLICY_SHA256", headscalePolicySHA([]byte(policy)))
	exec("UPDATE users SET platform_admin=true,role='admin' WHERE id=$1", user)
	var version int
	if e := db.QueryRow("SELECT auth_version FROM users WHERE id=$1", user).Scan(&version); e != nil {
		t.Fatal(e)
	}
	a.operatorTokens = map[string]loginSession{credentialHash("test"): {UserID: user, Version: version, ExpiresAt: time.Now().Add(time.Hour)}}
	b := insert("INSERT INTO headscale_client_enrollments(origin,user_id,node_id,machine_key) VALUES($1,$2,'1','server')", srv.URL, user)
	defer exec("DELETE FROM headscale_client_enrollments WHERE id=$1", b)
	defer exec("DELETE FROM headscale_client_policy_state WHERE origin=$1", srv.URL)
	hub := shareHub{a: a, jump: "test:2222", web: []string{"agent.test:18494"}}
	create := func(subnet, host string, want int) string {
		req := httptest.NewRequest("POST", "/", strings.NewReader(fmt.Sprintf(`{"Client":%q,"Subnet":%q,"Target":%q,"SSHPort":2222,"Minutes":60}`, id, subnet, host)))
		req.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "test"})
		w := httptest.NewRecorder()
		hub.admin(w, req)
		if w.Code != want {
			state, _ := a.headscaleClientPolicyState(ctx, srv.URL)
			t.Fatal(w.Code, w.Body.String(), state.LastError)
		}
		var out map[string]string
		json.Unmarshal(w.Body.Bytes(), &out)
		return out["id"]
	}
	create(route, "10.106.2.175", 409)
	create("", "100.64.0.1", 409)
	self := create("", "", 200)
	sub := create(route, "10.106.2.174", 200)
	if hub.lookup(ctx, self) == nil || hub.lookup(ctx, sub) == nil || !strings.Contains(policy, "10.106.2.174:2222") || !strings.Contains(policy, "100.64.0.5:2222") {
		t.Fatal("missing share grants", policy)
	}
	if strings.Contains(policy, route+":*") {
		t.Fatal("implicit grant", policy)
	}
	exec("UPDATE headscale_client_enrollments SET gateway_scope='mesh' WHERE id=$1", id)
	exec("UPDATE headscale_client_enrollments SET gateway_scope='' WHERE id=$1", id)
	if hub.lookup(ctx, sub) == nil {
		t.Fatal("scope change revoked share")
	}
	rid := insert("INSERT INTO headscale_client_enrollments(origin,user_id,node_id,machine_key,application_state) VALUES($1,$2,'6','read','registered')", srv.URL, user)
	defer exec("DELETE FROM headscale_client_enrollments WHERE id=$1", rid)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = saveSubnetGrant(ctx, tx, srv.URL, rid, id, route, nil); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err = a.syncHeadscaleClientPolicy(ctx); err != nil || !strings.Contains(policy, route+":*") || strings.Contains(policy, "100.64.0.5:*") || !strings.Contains(policy, "100.64.0.6") {
		t.Fatal(err, policy)
	}
	change(true, "disableRoute", route, 200)
	var count int
	if err = db.QueryRow("SELECT count(*) FROM headscale_subnet_grants WHERE client_id=$1", rid).Scan(&count); err != nil || count != 0 || strings.Contains(policy, route+":*") {
		t.Fatal(err, count, policy)
	}
	if hub.lookup(ctx, sub) != nil || hub.lookup(ctx, self) == nil || strings.Contains(policy, "10.106.2.174:2222") {
		t.Fatal("incorrect route revocation", policy)
	}
	change(true, "revoke", "", 502)
	var active bool
	if err = db.QueryRow("SELECT revoked_at IS NULL AND application_state='registered' FROM headscale_client_enrollments WHERE id=$1", id).Scan(&active); err != nil || !active {
		t.Fatal("failed deletion archived client", err)
	}
	exec("UPDATE headscale_client_enrollments SET revoked_at=now(),application_state='revoked' WHERE id=$1", id)
	w = httptest.NewRecorder()
	a.listHeadscaleClients(w, httptest.NewRequest("GET", "/", nil), cfg, user, true)
	if !strings.Contains(w.Body.String(), "cleanup_required") {
		t.Fatal("legacy node hidden in history", w.Body.String())
	}
	deleteAllowed = true
	change(true, "revoke", "", 200)
	change(true, "revoke", "", 409)
	if err = db.QueryRow("SELECT revoked_at IS NOT NULL AND node_id IS NULL AND machine_key IS NULL FROM headscale_client_enrollments WHERE id=$1", id).Scan(&active); err != nil || !active || !deleted {
		t.Fatal("node or identity retained", err)
	}
	if hub.lookup(ctx, self) != nil {
		t.Fatal("share survived client removal")
	}
	if !slices.Equal(n.ApprovedRoutes, []string{"192.168.1.0/24"}) {
		t.Fatal(n.ApprovedRoutes)
	}
}

type timeoutTransport func(*http.Request) (*http.Response, error)

func (f timeoutTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestClientSubnetReadbackAfterTimeout(t *testing.T) {
	old := headscaleHTTPClient
	defer func() { headscaleHTTPClient = old }()
	writes, reads := 0, 0
	headscaleHTTPClient = &http.Client{Timeout: 5 * time.Second, Transport: timeoutTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method == "POST" {
			writes++
			return nil, context.DeadlineExceeded
		}
		reads++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"nodes":[{"id":"5","machineKey":"key","approvedRoutes":["10.0.0.0/24"]}]}`))}, nil
	})}
	cfg := headscaleClientConfig{origin: "https://example.test", apiKey: "test"}
	if err := cfg.approveRoutes(context.Background(), "5", "key", []string{"10.0.0.0/24"}); err != nil {
		t.Fatal(err)
	}
	if err := cfg.approveRoutes(context.Background(), "5", "key", nil); err == nil {
		t.Fatal("accepted wrong routes")
	}
	if writes != 2 || reads != 2 {
		t.Fatal(writes, reads)
	}
}
