package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestRecoverableGatewayNodeRejectsPreviousActivity(t *testing.T) {
	const created = "2026-12-18T12:00:00.001Z"
	node := headscaleNodeDetails{
		headscaleNode: headscaleNode{ID: "42"},
		CreatedAt:     created,
		PreAuthKey:    headscalePreAuthKey{Used: true},
	}
	node.User.ID = "17"
	for _, tc := range []struct {
		name, lastSeen  string
		online, allowed bool
	}{
		{name: "registration", lastSeen: "2026-12-18T12:00:00Z", allowed: true},
		{name: "equal precision", lastSeen: created, allowed: true},
		{name: "previous activity", lastSeen: "2026-12-18T12:00:00.001000001Z"},
		{name: "online", lastSeen: created, online: true},
		{name: "missing last seen"},
		{name: "invalid last seen", lastSeen: "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node.LastSeen, node.Online = tc.lastSeen, tc.online
			if got := recoverableGatewayNode(&node, 17, ""); got != tc.allowed {
				t.Fatalf("recoverable = %v, want %v", got, tc.allowed)
			}
		})
	}
	node.LastSeen, node.CreatedAt = created, ""
	if recoverableGatewayNode(&node, 17, "") {
		t.Fatal("missing creation timestamp permitted recovery")
	}
	node.CreatedAt, node.LastSeen = created, "2026-12-18T12:00:01Z"
	if !recoverableGatewayNode(&node, 17, "42") || recoverableGatewayNode(&node, 17, "43") {
		t.Fatal("only the recorded node may continue a recovery after reauthentication")
	}
}

func TestHeadscaleEnrollmentPolicy(t *testing.T) {
	cases := []struct {
		name, policy, updatedAt string
		pinMismatch, allowed    bool
	}{
		{name: "isolated", policy: "{\n  \"acls\": []\n}", updatedAt: "2026-12-17T01:00:00Z", allowed: true},
		{name: "file mode", policy: `{"acls":[]}`},
		{name: "implicit allow", policy: `{}`, updatedAt: "2026-12-17T01:00:00Z"},
		{name: "null ACL", policy: `{"acls":null}`, updatedAt: "2026-12-17T01:00:00Z"},
		{name: "additional grant", policy: `{"acls":[],"grants":[{"src":["*"],"dst":["*"],"ip":["*"]}]}`, updatedAt: "2026-12-17T01:00:00Z"},
		{name: "different pin", policy: `{"acls":[]}`, updatedAt: "2026-12-17T01:00:00Z", pinMismatch: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/policy" || r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer test" {
					t.Error("unexpected policy request")
				}
				response := map[string]string{"policy": tc.policy}
				if tc.updatedAt != "" {
					response["updatedAt"] = tc.updatedAt
				}
				_ = json.NewEncoder(w).Encode(response)
			}))
			defer upstream.Close()
			original := headscaleHTTPClient.Transport
			headscaleHTTPClient.Transport = upstream.Client().Transport
			t.Cleanup(func() { headscaleHTTPClient.Transport = original })
			pinInput := tc.policy
			if tc.pinMismatch {
				pinInput += "\n"
			}
			pin := fmt.Sprintf("%x", sha256.Sum256([]byte(pinInput)))
			if err := verifyHeadscaleEnrollmentPolicy(context.Background(), upstream.URL, "test", pin); (err == nil) != tc.allowed {
				t.Fatalf("unexpected policy verification result: %v", err)
			}
		})
	}
}

func TestHeadscaleEnrollmentKeyAndNodeMatch(t *testing.T) {
	expiry := time.Date(2026, 12, 17, 1, 3, 0, 0, time.UTC)
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test" {
			t.Error("missing upstream authorization")
		}
		switch r.URL.Path {
		case "/api/v1/preauthkey":
			var request map[string]json.RawMessage
			if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&request) != nil ||
				string(request["user"]) != `"17"` || string(request["expiration"]) != `"2026-12-17T01:03:00Z"` ||
				request["reusable"] != nil || request["ephemeral"] != nil {
				t.Error("invalid single-use registration request")
			}
			fmt.Fprint(w, `{"preAuthKey":{"id":"42","key":"single-use-test"}}`)
		case "/api/v1/node":
			fmt.Fprint(w, `{"nodes":[{"id":"5","machineKey":"mkey:other","registerMethod":"REGISTER_METHOD_AUTH_KEY","preAuthKey":{"id":"41"}},{"id":"6","machineKey":"mkey:target","nodeKey":"nodekey:target","registerMethod":"REGISTER_METHOD_AUTH_KEY","preAuthKey":{"id":"42"}}]}`)
		default:
			t.Error("unexpected Headscale API request")
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	original := headscaleHTTPClient.Transport
	headscaleHTTPClient.Transport = upstream.Client().Transport
	t.Cleanup(func() { headscaleHTTPClient.Transport = original })

	ctx := context.Background()
	key, err := createHeadscaleEnrollmentKey(ctx, upstream.URL, "test", 17, expiry)
	if err != nil || key.ID != "42" || key.Key == "" {
		t.Fatal("single-use enrollment key creation failed")
	}
	nodes, err := readHeadscaleNodeDetails(ctx, upstream.URL+"/api/v1/node", "test")
	if err != nil {
		t.Fatal(err)
	}
	match, err := enrolledHeadscaleNode(nodes, key.ID)
	if err != nil || match == nil || match.ID != "6" || match.NodeKey != "nodekey:target" || match.MachineKey != "mkey:target" {
		t.Fatal("did not bind the node redeemed with the issued key")
	}
	if !match.matchesReportedKey("nodekey:target") || match.matchesReportedKey("") || match.matchesReportedKey("nodekey:other") {
		t.Fatal("the reported key must match the authoritative Headscale node key")
	}
	if match, err := enrolledHeadscaleNode(append(nodes, nodes[1]), key.ID); err == nil || match != nil {
		t.Fatal("ambiguous enrollment key was accepted")
	}
	if match, err := enrolledHeadscaleNode(nodes, "99"); err != nil || match != nil {
		t.Fatal("unknown enrollment key was accepted")
	}
}

func TestHeadscaleEnrollmentWebSocket(t *testing.T) {
	dsn, err := tenantTestDatabaseURL(os.Getenv("TEST_HEADSCALE_DATABASE_URL"), os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Skip("set TEST_HEADSCALE_DATABASE_URL to an isolated PostgreSQL database")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}

	var redeemed atomic.Bool
	var issued atomic.Int32
	policy := `{"acls":[]}`
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer enrollment-test-api" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v1/policy":
			_ = json.NewEncoder(w).Encode(map[string]string{"policy": policy, "updatedAt": "2026-12-17T01:00:00Z"})
		case "/api/v1/preauthkey":
			issued.Add(1)
			fmt.Fprint(w, `{"preAuthKey":{"id":"42","key":"test-single-use-key"}}`)
		case "/api/v1/node":
			if redeemed.Load() {
				fmt.Fprint(w, `{"nodes":[{"id":"6","machineKey":"mkey:test","nodeKey":"nodekey:test","registerMethod":"REGISTER_METHOD_AUTH_KEY","preAuthKey":{"id":"42"}}]}`)
			} else {
				fmt.Fprint(w, `{"nodes":[]}`)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	original := headscaleHTTPClient.Transport
	headscaleHTTPClient.Transport = upstream.Client().Transport
	defer func() { headscaleHTTPClient.Transport = original }()
	t.Setenv("HEADSCALE_ENROLL_ENABLED", "true")
	t.Setenv("HEADSCALE_URL", upstream.URL)
	t.Setenv("HEADSCALE_API_KEY", "enrollment-test-api")
	t.Setenv("HEADSCALE_ENROLL_USER_ID", "17")
	t.Setenv("HEADSCALE_ENROLL_POLICY_SHA256", fmt.Sprintf("%x", sha256.Sum256([]byte(policy))))

	a := &app{db: db, memory: map[string]*Gateway{}, conns: map[string]*agentConn{}}
	server := httptest.NewTLSServer(testMux(a))
	defer server.Close()
	dialer := websocket.Dialer{TLSClientConfig: server.Client().Transport.(*http.Transport).TLSClientConfig}
	publicKey, privateKey := newTestIdentity(t)
	gatewayID := fmt.Sprintf("headscale-e2e-%d", time.Now().UnixNano())
	var schoolID, canteenID string
	if err := db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES($1) RETURNING id::text`, gatewayID).Scan(&schoolID); err != nil {
		t.Fatal(err)
	}
	defer db.Exec(`DELETE FROM schools WHERE id=$1::uuid`, schoolID)
	if err := db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,$2) RETURNING id::text`, schoolID, gatewayID).Scan(&canteenID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO gateways(gateway_id,public_key,canteen_id,status) VALUES($1,$2,$3::uuid,'online')`, gatewayID, publicKey, canteenID); err != nil {
		t.Fatal(err)
	}
	defer db.Exec(`DELETE FROM gateways WHERE gateway_id=$1`, gatewayID)
	defer db.Exec(`DELETE FROM gateway_registry WHERE gateway_id=$1`, gatewayID)
	connect := func() *websocket.Conn {
		t.Helper()
		conn, _, err := dialer.Dial("wss"+strings.TrimPrefix(server.URL, "https")+"/agent/connect", nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		authenticateTestAgent(t, conn, gatewayID, publicKey, privateKey)
		if ack := readAgentMessage(t, conn); ack.Type != "ACK" {
			t.Fatal("authenticated gateway did not receive ACK")
		}
		return conn
	}
	write := func(conn *websocket.Conn, mayIssue bool, key string) {
		t.Helper()
		if err := conn.WriteJSON(map[string]any{"type": "HEADSCALE_ENROLL", "headscaleUrl": upstream.URL, "mayIssue": mayIssue, "headscaleNodeKey": key}); err != nil {
			t.Fatal(err)
		}
	}

	first := connect()
	defer first.Close()
	write(first, true, "")
	var frame headscaleEnrollment
	if err := first.ReadJSON(&frame); err != nil || frame.Type != "HEADSCALE_ENROLLMENT" || frame.HeadscaleURL != upstream.URL || frame.HeadscaleAuthKey != "test-single-use-key" {
		t.Fatal("authenticated gateway did not receive its enrollment key")
	}
	redeemed.Store(true)
	second := connect()
	defer second.Close()
	write(second, false, "nodekey:test")
	for deadline := time.Now().Add(3 * time.Second); ; {
		var nodeID, machineKey string
		err := db.QueryRowContext(ctx, `SELECT COALESCE(node_id,''),COALESCE(machine_key,'') FROM gateway_headscale_nodes WHERE origin=$1`, upstream.URL).Scan(&nodeID, &machineKey)
		if err != nil {
			t.Fatal(err)
		}
		if nodeID == "6" && machineKey == "mkey:test" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Headscale node ownership was not persisted")
		}
		time.Sleep(25 * time.Millisecond)
	}
	third := connect()
	defer third.Close()
	write(third, false, "nodekey:test")
	frame = headscaleEnrollment{}
	third.SetReadDeadline(time.Now().Add(3 * time.Second))
	if err := third.ReadJSON(&frame); err != nil || frame.Type != "HEADSCALE_REGISTERED" || frame.HeadscaleNodeKey != "nodekey:test" || frame.HeadscaleURL != upstream.URL {
		t.Fatalf("missing registration confirmation: %s %v", frame.Type, err)
	}
	if issued.Load() != 1 {
		t.Fatal("enrollment issued more than one key")
	}
}
