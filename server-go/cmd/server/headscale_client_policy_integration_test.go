package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func enrollHeadscaleSingBox(t *testing.T, ctx context.Context, a *app, name, launcher string) (string, string, string) {
	t.Helper()
	t.Setenv("HEADSCALE_CLIENT_USER_ID", os.Getenv("TEST_HEADSCALE_REAL_LAN_CLIENT_USER_ID"))
	t.Setenv("HEADSCALE_ENROLL_USER_ID", os.Getenv("TEST_HEADSCALE_REAL_LAN_ENROLL_USER_ID"))
	insertUser := func(username, role string, admin bool) string {
		t.Helper()
		var id string
		var version int
		err := a.db.QueryRowContext(ctx, `INSERT INTO users(username,password_hash,role,platform_admin)
			VALUES($1,'unused',$2,$3) RETURNING id::text,auth_version`, username, role, admin).Scan(&id, &version)
		if err != nil {
			t.Fatal(err)
		}
		a.operatorTokens[credentialHash(username)] = loginSession{UserID: id, Version: version, ExpiresAt: time.Now().Add(time.Hour)}
		t.Cleanup(func() {
			// Enrollment audit records refer to the fixture accounts.
			for _, query := range []string{
				"DELETE FROM audit_logs WHERE user_id::text=$1 OR target_user_id::text=$1",
				"DELETE FROM headscale_client_enrollments WHERE user_id::text=$1",
				"DELETE FROM users WHERE id::text=$1",
			} {
				if _, err := a.db.Exec(query, id); err != nil {
					t.Errorf("clean up enrollment fixture: %v", err)
				}
			}
		})
		return id
	}
	a.operatorTokens = make(map[string]loginSession)
	user := insertUser(name, "operator", false)
	admin := name + "-admin"
	insertUser(admin, "admin", true)
	mux := http.NewServeMux()
	const adminPath, userPath = "/api/v1/admin/headscale/clients", "/api/v1/me/headscale/clients"
	mux.HandleFunc(adminPath, a.adminHeadscaleClients)
	mux.HandleFunc(userPath, a.myHeadscaleClients)
	server := httptest.NewTLSServer(mux)
	defer server.Close()
	request := func(path, token string, input map[string]string, result any) {
		t.Helper()
		method := http.MethodGet
		var body io.Reader
		if input != nil {
			method = http.MethodPost
			data, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			body = bytes.NewReader(data)
		}
		req, err := http.NewRequestWithContext(ctx, method, server.URL+path, body)
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: token})
		req.Header.Set("Content-Type", "application/json")
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			detail, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			t.Fatalf("Headscale client %s %s %s failed: HTTP %d %s", method, path, input["action"], resp.StatusCode, detail)
		}
		if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
			t.Fatal(err)
		}
	}
	var record struct{ ID string }
	cmd := exec.CommandContext(ctx, launcher, os.Getenv("HEADSCALE_URL"))
	authID, err := cmd.Output()
	if err != nil || len(bytes.TrimSpace(authID)) == 0 {
		t.Fatalf("get sing-box Auth ID: %v", err)
	}
	a.sshCipher = &sshCredentialCipher{}
	request(userPath, name, map[string]string{"action": "apply", "name": "sing-box", "authId": strings.TrimSpace(string(authID))}, &record)
	request(adminPath, admin, map[string]string{"action": "approve", "id": record.ID}, &record)
	if err := exec.CommandContext(ctx, launcher, "wait").Run(); err != nil {
		t.Fatalf("wait for sing-box: %v", err)
	}
	var list struct{ Clients []headscaleClientRecord }
	request(userPath, name, nil, &list)
	if len(list.Clients) != 1 || list.Clients[0].ID != record.ID || list.Clients[0].State != "registered" || list.Clients[0].NodeID == "" {
		t.Fatal("sing-box client did not reach registered state")
	}
	t.Log("sing-box client enrolled through native Headscale login")
	return user, record.ID, list.Clients[0].NodeID
}

func TestHeadscaleClientPolicyIntegration(t *testing.T) {
	testDSN := os.Getenv("TEST_HEADSCALE_POLICY_DATABASE_URL")
	origin := strings.TrimSuffix(os.Getenv("TEST_HEADSCALE_POLICY_URL"), "/")
	key := os.Getenv("TEST_HEADSCALE_POLICY_API_KEY")
	sourceID := os.Getenv("TEST_HEADSCALE_POLICY_CLIENT_NODE_ID")
	targetID := os.Getenv("TEST_HEADSCALE_POLICY_GATEWAY_NODE_ID")
	singBoxLauncher := os.Getenv("TEST_HEADSCALE_REAL_LAN_SING_BOX_LAUNCHER")
	if testDSN == "" || origin == "" || key == "" || (sourceID == "" && singBoxLauncher == "") || targetID == "" {
		t.Skip("set the TEST_HEADSCALE_POLICY_* variables for isolated PostgreSQL and Headscale")
	}
	if origin == strings.TrimSuffix(os.Getenv("HEADSCALE_URL"), "/") || sourceID == targetID {
		t.Fatal("require an isolated Headscale origin and two distinct test nodes")
	}
	dsn, err := tenantTestDatabaseURL(testDSN, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HEADSCALE_API_KEY", key)
	t.Setenv("HEADSCALE_MANAGE_CLIENT_POLICY", "true")
	t.Setenv("HEADSCALE_USERSPACE_EXPERIMENTAL", "false")
	timeout := 45 * time.Second
	if os.Getenv("TEST_HEADSCALE_REAL_LAN_DIR") != "" {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var dropped <-chan headscaleNodeDetails
	if arg := os.Getenv("TEST_HEADSCALE_REAL_LAN_ENROLL_FAULT"); arg != "" {
		count, err := strconv.Atoi(arg)
		if err != nil || count < 1 || count > 2 {
			t.Fatal("fault test accepts one or two dropped registration replies")
		}
		origin, dropped = dropHeadscaleRegistrationResponse(t, ctx, origin, key, count)
		t.Setenv("SCREEN_HEADSCALE_ENROLL_URL", origin)
	}
	t.Setenv("HEADSCALE_URL", origin)
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(migrate(ctx, db))
	a := &app{db: db}
	var existing int
	must(db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM headscale_client_enrollments WHERE origin=$1) +
		(SELECT count(*) FROM gateway_headscale_nodes WHERE origin=$1) +
		(SELECT count(*) FROM headscale_client_policy_state WHERE origin=$1)`, origin).Scan(&existing))
	if existing != 0 {
		t.Fatal("test Headscale origin already registered in PostgreSQL")
	}
	endpoint, err := headscaleNodeURL(origin)
	must(err)
	base, err := readHeadscaleClientPolicy(ctx, origin, key, nil)
	must(err)
	var compact bytes.Buffer
	if json.Compact(&compact, base) != nil || compact.String() != `{"acls":[]}` {
		t.Fatal("test Headscale must start with an explicit deny-all database policy")
	}
	t.Setenv("HEADSCALE_ENROLL_POLICY_SHA256", headscalePolicySHA(base))
	suffix := fmt.Sprintf("hs-policy-%d", time.Now().UnixNano())
	var user, client string
	if singBoxLauncher != "" {
		user, client, sourceID = enrollHeadscaleSingBox(t, ctx, a, suffix, singBoxLauncher)
	}
	nodes, err := readHeadscaleNodeDetails(ctx, endpoint, key)
	must(err)
	grant := headscalePolicyGrant{SourceID: sourceID, TargetID: targetID, Port: 22}
	var gatewayNodeKey string
	for _, node := range nodes {
		switch node.ID {
		case sourceID:
			grant.SourceKey = node.MachineKey
		case targetID:
			grant.TargetKey = node.MachineKey
			gatewayNodeKey = node.NodeKey
		}
	}
	expected, count, err := buildHeadscaleClientPolicy([]headscalePolicyGrant{grant}, nodes)
	must(err)
	if count != 1 {
		t.Fatal("test nodes must be registered with distinct usable tailnet addresses")
	}
	var expectedLAN []byte
	defer func() {
		withCleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		live, err := readHeadscaleClientPolicy(withCleanup, origin, key, nil)
		if err != nil {
			t.Errorf("cannot read back test policy during cleanup: %v", err)
			return
		}
		if bytes.Equal(live, base) {
			return
		}
		if !bytes.Equal(live, expected) && !bytes.Equal(live, expectedLAN) && string(live) != `{"acls":[]}` {
			t.Error("test policy changed externally during cleanup")
			return
		}
		if _, err := readHeadscaleClientPolicy(withCleanup, origin, key, base); err != nil {
			t.Errorf("cannot restore isolated deny policy: %v", err)
		}
	}()

	insert := func(query string, args ...any) string {
		t.Helper()
		var id string
		must(db.QueryRowContext(ctx, query+" RETURNING id::text", args...).Scan(&id))
		return id
	}
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := db.ExecContext(ctx, query, args...)
		must(err)
	}
	cleanup := func(query string, args ...any) {
		withCleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := db.ExecContext(withCleanup, query, args...); err != nil {
			t.Errorf("cannot remove policy test fixture: %v", err)
		}
	}
	defer cleanup("DELETE FROM headscale_client_policy_state WHERE origin=$1", origin)
	if user == "" {
		user = insert("INSERT INTO users(username,password_hash,role) VALUES($1,'unused','operator')", suffix)
		defer cleanup("DELETE FROM users WHERE id::text=$1", user)
	}
	school := insert("INSERT INTO schools(name) VALUES($1)", suffix)
	defer cleanup("DELETE FROM schools WHERE id::text=$1", school)
	dept := insert("INSERT INTO canteens(school_id,name) VALUES($1::uuid,'Test department')", school)
	defer cleanup("DELETE FROM canteens WHERE id::text=$1", dept)
	role := insert("INSERT INTO organization_roles(school_id,name) VALUES($1::uuid,'Test operator')", school)
	defer cleanup("DELETE FROM organization_roles WHERE id::text=$1", role)
	member := insert("INSERT INTO organization_memberships(user_id,school_id,department_id) VALUES($1::uuid,$2::uuid,$3::uuid)", user, school, dept)
	defer cleanup("DELETE FROM organization_memberships WHERE id::text=$1", member)
	exec("INSERT INTO organization_membership_roles(membership_id,role_id) VALUES($1::uuid,$2::uuid)", member, role)
	exec("INSERT INTO organization_role_permissions(role_id,action,scope) VALUES($1::uuid,'gateway.ssh','organization')", role)
	publicKey, privateKey := newTestIdentity(t)
	gateway := insert("INSERT INTO gateways(gateway_id,canteen_id,public_key,status) VALUES($1,$2::uuid,$3,'online')", suffix, dept, publicKey)
	defer cleanup("DELETE FROM gateways WHERE id::text=$1", gateway)
	userspace := os.Getenv("TEST_HEADSCALE_REAL_LAN_DIR") != "" && os.Getenv("TEST_HEADSCALE_REAL_LAN_USERSPACE") == "1"
	if !userspace {
		exec(`INSERT INTO gateway_headscale_nodes(gateway_db_id,origin,preauth_key_id,preauth_expires_at,node_id,machine_key)
			VALUES($1::uuid,$2,'test-gateway-key',now(),$3,$4)`, gateway, origin, targetID, grant.TargetKey)
	}
	if client == "" {
		client = insert(`INSERT INTO headscale_client_enrollments(origin,user_id,node_id,machine_key)
			VALUES($1,$2::uuid,$3,$4)`, origin, user, sourceID, grant.SourceKey)
		defer cleanup("DELETE FROM headscale_client_enrollments WHERE id::text=$1", client)
	}
	if os.Getenv("TEST_HEADSCALE_REAL_LAN_DIR") != "" {
		testHeadscaleRealLAN(t, ctx, a, dropped, suffix, gateway, role, client, privateKey, nodes, &expectedLAN, grant, insert, exec, cleanup)
		return
	}
	exec("INSERT INTO headscale_client_gateway_grants(client_id,gateway_db_id,port) VALUES($1::uuid,$2::uuid,22)", client, gateway)
	status, err := a.syncHeadscaleClientPolicy(ctx)
	must(err)
	if status.Active != 1 || status.AppliedSHA != headscalePolicySHA(expected) || status.VerifiedAt == nil {
		t.Fatalf("unexpected granted policy status: %+v", status)
	}
	live, err := readHeadscaleClientPolicy(ctx, origin, key, nil)
	must(err)
	if !bytes.Equal(live, expected) {
		t.Fatal("Headscale did not store the single expected SSH rule")
	}
	probeRealHeadscaleClient(t, true)

	exec("DELETE FROM organization_role_permissions WHERE role_id::text=$1 AND action='gateway.ssh'", role)
	status, err = a.syncHeadscaleClientPolicy(ctx)
	must(err)
	if status.Active != 0 || status.AppliedSHA != headscalePolicySHA([]byte(`{"acls":[]}`)) || status.LastError != "" {
		t.Fatalf("unexpected withdrawn policy status: %+v", status)
	}
	live, err = readHeadscaleClientPolicy(ctx, origin, key, nil)
	must(err)
	if string(live) != `{"acls":[]}` {
		t.Fatal("Headscale did not withdraw the removed role permission")
	}
	probeRealHeadscaleClient(t, false)

	// Exercise the authenticated management WebSocket readiness handshake
	// against the same real Headscale; the network listener is simulated here.
	t.Setenv("HEADSCALE_LAN_EXPERIMENTAL", "true")
	t.Setenv("HEADSCALE_ENROLL_ENABLED", "true")
	t.Setenv("HEADSCALE_ENROLL_USER_ID", "1")
	a.memory, a.conns = map[string]*Gateway{}, map[string]*agentConn{}
	server := httptest.NewTLSServer(testMux(a))
	defer server.Close()
	dialer := websocket.Dialer{TLSClientConfig: server.Client().Transport.(*http.Transport).TLSClientConfig}
	listenerIP := verifiedHeadscaleNodeAddresses(nodes)(targetID, grant.TargetKey)
	t.Setenv("HEADSCALE_USERSPACE_EXPERIMENTAL", "true")
	t.Setenv("HEADSCALE_LAN_EXPERIMENTAL", "false")
	exec("INSERT INTO organization_role_permissions(role_id,action,scope) VALUES($1::uuid,'gateway.ssh','organization')", role)
	wsLocal, _, err := dialer.Dial("wss"+strings.TrimPrefix(server.URL, "https")+"/agent/connect", nil)
	must(err)
	defer wsLocal.Close()
	_ = wsLocal.SetReadDeadline(time.Now().Add(15 * time.Second))
	authenticateTestAgent(t, wsLocal, suffix, publicKey, privateKey)
	if ack := readAgentMessage(t, wsLocal); ack.Type != "ACK" {
		t.Fatal("user-space gateway did not receive ACK")
	}
	must(wsLocal.WriteJSON(map[string]any{"type": "HEADSCALE_ENROLL", "headscaleUrl": origin, "headscaleNodeKey": gatewayNodeKey, "headscaleUserspace": true}))
	var localAccess headscaleEnrollment
	var localPreparation struct {
		Type     string                     `json:"type"`
		ID       string                     `json:"headscaleLanPrepareId"`
		Forwards []headscaleLocalTCPForward `json:"localTcpForwards"`
	}
	must(wsLocal.ReadJSON(&localAccess))
	must(wsLocal.ReadJSON(&localPreparation))
	if localAccess.Type != "HEADSCALE_ACCESS_REVOKED" || localPreparation.Type != "HEADSCALE_LAN_PREPARE" ||
		localPreparation.ID == "" || len(localPreparation.Forwards) != 1 ||
		localPreparation.Forwards[0].Port != 22 || len(localPreparation.Forwards[0].Sources) != 0 {
		t.Fatalf("unexpected local access before readiness: access=%+v preparation=%+v", localAccess, localPreparation)
	}
	status, err = a.syncHeadscaleClientPolicy(ctx)
	must(err)
	if status.Active != 0 {
		t.Fatal("local TCP ACL was applied before listener readiness")
	}
	must(wsLocal.WriteJSON(map[string]any{"type": "HEADSCALE_LAN_READY", "headscaleLanPrepareId": localPreparation.ID, "headscaleLanLocalIPv4": listenerIP.String()}))
	readyLocal := headscalePolicyGrant{GatewayID: suffix, Port: 22}
	for limit := time.Now().Add(3 * time.Second); !a.headscaleLocalReadyAddress(readyLocal).IsValid(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(limit) {
			t.Fatal("local readiness acknowledgment was not received")
		}
	}
	status, err = a.syncHeadscaleClientPolicy(ctx)
	must(err)
	if status.Active != 1 || status.AppliedSHA != headscalePolicySHA(expected) {
		t.Fatal("ready local TCP ACL was not applied")
	}
	localAccess, err = a.enrollHeadscale(ctx, suffix, false, gatewayNodeKey, origin)
	must(err)
	sourceIP := verifiedHeadscaleNodeAddresses(nodes)(sourceID, grant.SourceKey)
	if localAccess.Type != "HEADSCALE_ACCESS" || len(localAccess.LocalTCPForwards) != 1 ||
		localAccess.LocalTCPForwards[0].Port != 22 || len(localAccess.LocalTCPForwards[0].Sources) != 1 ||
		localAccess.LocalTCPForwards[0].Sources[0] != sourceIP {
		t.Fatalf("local ACCESS did not include the authorized source: %+v", localAccess)
	}
}

// The namespace harness owns all endpoints and starts the real Agent process.
func testHeadscaleRealLAN(t *testing.T, ctx context.Context, a *app, dropped <-chan headscaleNodeDetails, gatewayKey, gateway, role, client string, identity ed25519.PrivateKey, nodes []headscaleNodeDetails, expectedLAN *[]byte, grant headscalePolicyGrant, insert func(string, ...any) string, execute, cleanup func(string, ...any)) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dir := os.Getenv("TEST_HEADSCALE_REAL_LAN_DIR")
	userspace := os.Getenv("TEST_HEADSCALE_REAL_LAN_USERSPACE") == "1"
	localTCP := userspace && os.Getenv("TEST_HEADSCALE_REAL_LAN_RELAY") != "lan"
	t.Setenv("HEADSCALE_LAN_EXPERIMENTAL", "true")
	t.Setenv("HEADSCALE_USERSPACE_EXPERIMENTAL", fmt.Sprint(userspace))
	t.Setenv("HEADSCALE_ENROLL_ENABLED", "true")
	enrollUser := os.Getenv("TEST_HEADSCALE_REAL_LAN_ENROLL_USER_ID")
	if enrollUser == "" {
		enrollUser = "1"
	}
	t.Setenv("HEADSCALE_ENROLL_USER_ID", enrollUser)
	grant.GatewayID = gatewayKey
	grant.Port = 2222
	permission := headscaleLocalTCPAction
	grant.Permission = permission
	execute("INSERT INTO organization_role_permissions(role_id,action,scope) VALUES($1::uuid,$2,'organization')", role, permission)
	execute("INSERT INTO headscale_client_gateway_grants(client_id,gateway_db_id,port) VALUES($1::uuid,$2::uuid,2222)", client, gateway)
	ip, err := os.ReadFile(filepath.Join(dir, "ga.ip"))
	must(err)
	grant.ListenerIP, err = netip.ParseAddr(strings.TrimSpace(string(ip)))
	must(err)
	legacyIP := grant.ListenerIP
	readyAddress := func() netip.Addr {
		return a.headscaleLocalReadyAddress(grant)
	}

	a.memory, a.conns = map[string]*Gateway{}, map[string]*agentConn{}
	address := os.Getenv("TEST_HEADSCALE_REAL_LAN_MANAGEMENT_ADDR")
	listener, err := net.Listen("tcp", address)
	must(err)
	certificate, err := tls.LoadX509KeyPair(filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key"))
	must(err)
	var managementHandler atomic.Pointer[app]
	managementHandler.Store(a)
	server := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			testMux(managementHandler.Load()).ServeHTTP(w, r)
		}),
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12},
	}
	defer server.Close()
	go func() { _ = server.ServeTLS(listener, "", "") }()
	defer listener.Close()
	config, err := json.Marshal(map[string]any{"server": map[string]string{"url": "https://" + address}, "gateway": map[string]string{"id": gatewayKey}})
	must(err)
	must(os.WriteFile(filepath.Join(dir, "agent.json"), config, 0600))
	must(os.Mkdir(filepath.Join(dir, "agent-state"), 0700))
	must(os.WriteFile(filepath.Join(dir, "agent-state", "agent.key"), identity, 0600))

	probeIP := func(ip netip.Addr, want bool) {
		t.Helper()
		window := 10 * time.Second
		if want {
			// The Agent activates a prepared listener on its next lease exchange.
			window = 55 * time.Second
		}
		for deadline := time.Now().Add(window); ; {
			cmd := exec.CommandContext(ctx, filepath.Join(dir, "probe-client"), ip.String(), fmt.Sprint(grant.Port))
			cmd.Stderr = os.Stderr
			out, err := cmd.Output()
			if err == nil && (string(out) == "allowed\n") == want && (string(out) == "allowed\n" || string(out) == "denied\n") {
				return
			}
			if err != nil || time.Now().After(deadline) {
				t.Fatalf("real client probe wanted allowed=%v, got %q (%v)", want, out, err)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	probe := func(want bool) { probeIP(grant.ListenerIP, want) }
	sync := func(want int, hash string) {
		t.Helper()
		status, err := a.syncHeadscaleClientPolicy(ctx)
		must(err)
		if status.Active != want || status.AppliedSHA != hash || status.VerifiedAt == nil {
			t.Fatalf("unexpected Headscale policy status: %+v", status)
		}
	}
	denyHash := headscalePolicySHA([]byte(`{"acls":[]}`))
	sync(0, denyHash)
	probe(false)
	startEcho := func(ip, response string) *exec.Cmd {
		t.Helper()
		cmd := exec.CommandContext(ctx, filepath.Join(dir, "occupy-port"), ip, response, fmt.Sprint(grant.Port))
		cmd.Stderr = os.Stderr
		out, err := cmd.StdoutPipe()
		must(err)
		must(cmd.Start())
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		line, err := bufio.NewReader(out).ReadString('\n')
		must(err)
		if line != "ready\n" {
			t.Fatalf("echo helper did not start: %q", line)
		}
		return cmd
	}
	var localEcho, decoy *exec.Cmd
	if localTCP {
		localEcho = startEcho("127.0.0.1", "aecho")
	}
	if userspace {
		decoy = startEcho(legacyIP.String(), "wrong")
	}
	agentLog, err := os.Create(filepath.Join(dir, "management-agent.log"))
	must(err)
	defer agentLog.Close()
	var agent *exec.Cmd
	startAgent := func() {
		t.Helper()
		agent = exec.CommandContext(ctx, filepath.Join(dir, "launch-agent"))
		agent.Stdout, agent.Stderr = agentLog, agentLog
		must(agent.Start())
	}
	stopAgent := func() {
		t.Helper()
		must(agent.Process.Kill())
		if err := agent.Wait(); err == nil || agent.ProcessState.ExitCode() != -1 {
			t.Fatalf("Agent did not exit from SIGKILL: %v", err)
		}
		agent = nil
	}
	defer func() {
		if agent != nil {
			_ = agent.Process.Kill()
			_ = agent.Wait()
		}
	}()
	waitReady := func(want bool) {
		t.Helper()
		window := 20 * time.Second
		if want {
			// On first boot the userspace Agent enrolls, reports its new key,
			// then requests listener preparation on a later lease exchange.
			window = 105 * time.Second
		}
		for deadline := time.Now().Add(window); readyAddress().IsValid() != want; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("Agent relay readiness did not become %t; see %s", want, agentLog.Name())
			}
		}
	}
	startAgent()
	var orphan headscaleNodeDetails
	restartedManagement := false
	for range cap(dropped) {
		select {
		case node := <-dropped:
			if orphan.ID != "" && (node.ID != orphan.ID || node.MachineKey != orphan.MachineKey || node.NodeKey == orphan.NodeKey || node.PreAuthKey.ID == orphan.PreAuthKey.ID || !slices.Equal(node.IPAddresses, orphan.IPAddresses)) {
				t.Fatal("gateway did not preserve its node while consuming the first recovery key")
			}
			orphan = node
			if !orphan.PreAuthKey.Used || orphan.PreAuthKey.Reusable || orphan.MachineKey == "" {
				t.Fatal("fault did not create a node from a one-time key")
			}
			t.Logf("Headscale persisted registration for node %s using a one-time key before its response was dropped", orphan.ID)
			// Subsequent requests are forwarded normally. Allow the Agent to
			// retry before moving the recorded enrollment deadline forward.
			select {
			case <-time.After(8 * time.Second):
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			// Move the recorded deadline into the past. Recovery still has to
			// freeze the real Headscale key and recover the original node.
			result, err := a.db.ExecContext(ctx, "UPDATE gateway_headscale_nodes SET preauth_expires_at=now()-interval '1 second' WHERE gateway_db_id=$1::uuid AND origin=$2 AND preauth_key_id=$3 AND node_id IS NULL", gateway, os.Getenv("HEADSCALE_URL"), orphan.PreAuthKey.ID)
			must(err)
			count, err := result.RowsAffected()
			must(err)
			if count != 1 {
				t.Fatal("the consumed key was not recorded as an unbound gateway enrollment")
			}
			const foreign = "mkey:1111111111111111111111111111111111111111111111111111111111111111"
			resultFrame, err := a.enrollHeadscale(ctx, gatewayKey, true, "", os.Getenv("HEADSCALE_URL"), gatewayEnrollmentIdentity{
				machineKey: foreign, localIdentityChecked: true,
			})
			must(err)
			if resultFrame.HeadscaleAuthKey != "" {
				t.Fatal("a different machine key could obtain a recovery key")
			}
			if cap(dropped) == 2 && !restartedManagement {
				restartedManagement = true
				previous := managementHandler.Load()
				fresh := &app{
					db: previous.db, memory: map[string]*Gateway{},
					conns: map[string]*agentConn{},
				}
				managementHandler.Store(fresh)
				previous.mu.RLock()
				connection := previous.conns[gatewayKey]
				previous.mu.RUnlock()
				if connection == nil {
					t.Fatal("gateway was not connected at management restart")
				}
				must(connection.ws.Close())
				t.Log("recreated the management app and closed its authenticated session with PostgreSQL intact")
			}
		case <-time.After(70 * time.Second):
			t.Fatalf("no successful registration response was dropped; see %s", agentLog.Name())
		}
	}
	if orphan.ID != "" {
		origin := os.Getenv("HEADSCALE_URL")
		endpoint, err := headscaleNodeURL(origin)
		must(err)
		deadline := time.Now().Add(110 * time.Second)
		for {
			err := a.db.QueryRowContext(ctx, "SELECT COALESCE(node_id,''),COALESCE(machine_key,'') FROM gateway_headscale_nodes WHERE gateway_db_id=$1::uuid AND origin=$2", gateway, origin).Scan(&grant.TargetID, &grant.TargetKey)
			must(err)
			if grant.TargetID != "" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("gateway did not bind after the dropped response; see %s", agentLog.Name())
			}
			time.Sleep(200 * time.Millisecond)
		}
		nodes, err := readHeadscaleNodeDetails(ctx, endpoint, os.Getenv("HEADSCALE_API_KEY"))
		must(err)
		if grant.TargetKey != orphan.MachineKey {
			t.Fatal("gateway did not bind the original machine")
		}
		if grant.TargetID != orphan.ID {
			t.Fatal("gateway changed its Headscale node ID during recovery")
		}
		var bound headscaleNodeDetails
		for _, node := range nodes {
			if node.ID == grant.TargetID {
				bound = node
				break
			}
		}
		if bound.NodeKey == "" || bound.NodeKey == orphan.NodeKey {
			t.Fatal("the original node did not report the new authenticated node key")
		}
		if !slices.Equal(bound.IPAddresses, orphan.IPAddresses) {
			t.Fatal("gateway changed its Headscale addresses during recovery")
		}
		if bound.PreAuthKey.ID == "" || bound.PreAuthKey.ID == orphan.PreAuthKey.ID ||
			!bound.PreAuthKey.Used || bound.PreAuthKey.Reusable {
			t.Fatal("the original node did not consume a new one-time key")
		}
		t.Logf("gateway recovered node %s at its original addresses with a new node key and one-time enrollment key", grant.TargetID)
		a = managementHandler.Load()

	}
	waitReady(true)
	if userspace {
		grant.ListenerIP = readyAddress()
		if grant.ListenerIP == legacyIP {
			t.Fatal("userspace and system tailscaled unexpectedly share an address")
		}
		origin := os.Getenv("HEADSCALE_URL")
		endpoint, err := headscaleNodeURL(origin)
		must(err)
		nodes, err = readHeadscaleNodeDetails(ctx, endpoint, os.Getenv("HEADSCALE_API_KEY"))
		must(err)
		must(a.db.QueryRowContext(ctx, "SELECT node_id,machine_key FROM gateway_headscale_nodes WHERE gateway_db_id=$1::uuid AND origin=$2", gateway, origin).Scan(&grant.TargetID, &grant.TargetKey))
	}
	policy, count, err := buildHeadscaleClientPolicy([]headscalePolicyGrant{grant}, nodes)
	must(err)
	if count != 1 {
		t.Fatal("expected exactly one relay rule")
	}
	*expectedLAN = policy
	if got := readyAddress(); got != grant.ListenerIP {
		t.Fatalf("Agent acknowledged address %v, expected %v", got, grant.ListenerIP)
	}
	t.Log("Authenticated Agent prepared the real Tailscale TCP listener and acknowledged readiness")
	sync(1, headscalePolicySHA(policy))
	probe(true)
	if userspace {
		probeIP(legacyIP, false)
	}
	t.Log("Real Tailscale client reached the configured echo service through the Agent")
	if orphan.ID != "" {
		return
	}
	stopAgent()
	waitReady(false)
	probe(false)
	if userspace {
		probeIP(legacyIP, false)
		t.Log("System tailscaled endpoint remained inaccessible with its corresponding port occupied")
	}
	sync(0, denyHash)
	startAgent()
	waitReady(true)
	sync(1, headscalePolicySHA(policy))
	probe(true)
	t.Log("Agent SIGKILL withdrew readiness and access, and restart recovered the relay")

	restartTailnet := func(mode string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, filepath.Join(dir, "restart-gateway-tailnet"), dir,
			os.Getenv("TEST_HEADSCALE_REAL_LAN_NAMESPACE_PREFIX"), os.Getenv("TEST_HEADSCALE_REAL_LAN_TAILSCALE_DIR"), mode)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("gateway %s failed: %v\n%s", mode, err, output)
		}
	}
	if !userspace {
		restartTailnet("daemon-stop")
		waitReady(false)
		sync(0, denyHash)
		probe(false)
		restartTailnet("daemon-start")
		waitReady(true)
		sync(1, headscalePolicySHA(policy))
		probe(true)
		t.Log("Real client relay recovered after tailscaled SIGKILL and restart")
	}

	execute("DELETE FROM organization_role_permissions WHERE role_id::text=$1 AND action=$2", role, permission)
	sync(0, denyHash)
	probe(false)
	t.Log("Role removal withdrew the Headscale rule and blocked the real client")

	stopAgent()
	waitReady(false)
	if userspace {
		for _, cmd := range []*exec.Cmd{localEcho, decoy} {
			if cmd != nil {
				must(cmd.Process.Kill())
				_ = cmd.Wait()
			}
		}
		restartTailnet("userspace-reboot")
		if localTCP {
			startEcho("127.0.0.1", "aecho")
		}
	} else {
		restartTailnet("reboot")
	}
	probe(false)
	startAgent()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		a.mu.RLock()
		connected := a.conns[gatewayKey] != nil
		a.mu.RUnlock()
		if connected {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Agent did not reconnect after reboot; see %s", agentLog.Name())
		}
	}
	sync(0, denyHash)
	probe(false)
	execute("INSERT INTO organization_role_permissions(role_id,action,scope) VALUES($1::uuid,$2,'organization')", role, permission)
	waitReady(true)
	if got := readyAddress(); got != grant.ListenerIP {
		t.Fatalf("relay address changed after reboot: %s -> %s", grant.ListenerIP, got)
	}
	sync(1, headscalePolicySHA(policy))
	probe(true)
	t.Log("Gateway network recreation and Agent restart preserved revocation until explicit reauthorization")
}
