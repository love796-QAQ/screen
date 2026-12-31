package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// Opt-in test against disposable PostgreSQL, Headscale and a fresh userspace
// tailscaled. A loopback-only HTTP control URL is accepted solely by this test.
func TestHeadscaleEnrollmentLive(t *testing.T) {
	dsn := os.Getenv("TEST_HEADSCALE_DATABASE_URL")
	origin := strings.TrimSuffix(os.Getenv("TEST_HEADSCALE_POLICY_URL"), "/")
	apiKey := os.Getenv("TEST_HEADSCALE_POLICY_API_KEY")
	control := os.Getenv("TEST_HEADSCALE_E2E_CONTROL_HTTP")
	binary := os.Getenv("TEST_HEADSCALE_E2E_TAILSCALE")
	socket := os.Getenv("TEST_HEADSCALE_E2E_SOCKET")
	if dsn == "" || origin == "" || apiKey == "" || control == "" || binary == "" || socket == "" {
		t.Skip("set isolated TEST_HEADSCALE_* database, server and fresh userspace client")
	}
	if origin == strings.TrimSuffix(os.Getenv("HEADSCALE_URL"), "/") {
		t.Fatal("test Headscale must be separate from configured Headscale")
	}
	u, err := url.Parse(control)
	if err != nil || u.Scheme != "http" || net.ParseIP(u.Hostname()) == nil || !net.ParseIP(u.Hostname()).IsLoopback() {
		t.Fatal("test-only HTTP control URL must be an IP loopback")
	}
	dsn, err = tenantTestDatabaseURL(dsn, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	policy, err := readHeadscaleClientPolicy(ctx, origin, apiKey, nil)
	var compact bytes.Buffer
	if err != nil || json.Compact(&compact, policy) != nil || compact.String() != `{"acls":[]}` {
		t.Fatal("isolated Headscale must use a database deny-all policy")
	}
	t.Setenv("HEADSCALE_URL", origin)
	t.Setenv("HEADSCALE_API_KEY", apiKey)
	t.Setenv("HEADSCALE_ENROLL_ENABLED", "true")
	t.Setenv("HEADSCALE_ENROLL_USER_ID", "1")
	t.Setenv("HEADSCALE_ENROLL_POLICY_SHA256", fmt.Sprintf("%x", sha256.Sum256(policy)))
	t.Setenv("HEADSCALE_MANAGE_CLIENT_POLICY", "false")
	a := &app{db: db, memory: map[string]*Gateway{}, conns: map[string]*agentConn{}}
	server := httptest.NewTLSServer(testMux(a))
	t.Cleanup(server.Close)
	dialer := websocket.Dialer{TLSClientConfig: server.Client().Transport.(*http.Transport).TLSClientConfig}
	publicKey, privateKey := newTestIdentity(t)
	gatewayID := fmt.Sprintf("headscale-live-%d", time.Now().UnixNano())
	// Register each row immediately so even partial setup unwinds child first.
	cleanupRow := func(query, id string) {
		t.Cleanup(func() {
			cleanupCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			if _, err := db.ExecContext(cleanupCtx, query, id); err != nil {
				t.Errorf("cannot clean up enrollment fixture (%s): %v", query, err)
			}
		})
	}
	var schoolID, canteenID string
	if err := db.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES($1) RETURNING id::text`, gatewayID).Scan(&schoolID); err != nil {
		t.Fatal(err)
	}
	cleanupRow(`DELETE FROM schools WHERE id=$1::uuid`, schoolID)
	if err := db.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,$2) RETURNING id::text`, schoolID, gatewayID).Scan(&canteenID); err != nil {
		t.Fatal(err)
	}
	cleanupRow(`DELETE FROM canteens WHERE id=$1::uuid`, canteenID)
	if _, err := db.ExecContext(ctx, `INSERT INTO gateways(gateway_id,public_key,canteen_id,status) VALUES($1,$2,$3::uuid,'online')`, gatewayID, publicKey, canteenID); err != nil {
		t.Fatal(err)
	}
	cleanupRow(`DELETE FROM gateways WHERE gateway_id=$1`, gatewayID)
	connect := func() *websocket.Conn {
		t.Helper()
		conn, _, err := dialer.Dial("wss"+strings.TrimPrefix(server.URL, "https")+"/agent/connect", nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
		authenticateTestAgent(t, conn, gatewayID, publicKey, privateKey)
		if ack := readAgentMessage(t, conn); ack.Type != "ACK" {
			t.Fatal("authenticated gateway did not receive ACK")
		}
		return conn
	}
	first := connect()
	if err := first.WriteJSON(map[string]any{"type": "HEADSCALE_ENROLL", "headscaleUrl": origin, "mayIssue": true}); err != nil {
		t.Fatal(err)
	}
	var frame headscaleEnrollment
	if err := first.ReadJSON(&frame); err != nil || frame.Type != "HEADSCALE_ENROLLMENT" || frame.HeadscaleURL != origin || frame.HeadscaleAuthKey == "" {
		t.Fatal("gateway did not receive a real enrollment key")
	}
	command := exec.CommandContext(ctx, binary, "--socket="+socket, "up", "--login-server="+control,
		"--auth-key=file:/proc/self/fd/0", "--hostname=screen-e2e-gateway", "--accept-dns=false", "--accept-routes=false", "--shields-up", "--timeout=25s")
	command.Stdin = strings.NewReader(frame.HeadscaleAuthKey)
	if err := command.Run(); err != nil {
		t.Fatalf("isolated Tailscale client could not redeem enrollment key: %v", err)
	}
	statusCommand := exec.CommandContext(ctx, binary, "--socket="+socket, "status", "--json")
	out, err := statusCommand.Output()
	var status struct {
		Self struct{ PublicKey string }
	}
	if err != nil || json.Unmarshal(out, &status) != nil || status.Self.PublicKey == "" {
		t.Fatal("registered test client did not report a node key")
	}
	second := connect()
	if err := second.WriteJSON(map[string]any{"type": "HEADSCALE_ENROLL", "headscaleUrl": origin, "headscaleNodeKey": status.Self.PublicKey}); err != nil {
		t.Fatal(err)
	}
	var nodeID string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if err := db.QueryRowContext(ctx, `SELECT COALESCE(n.node_id,'') FROM gateway_headscale_nodes n JOIN gateways g ON g.id=n.gateway_db_id WHERE g.gateway_id=$1 AND n.origin=$2`, gatewayID, origin).Scan(&nodeID); err == nil && nodeID != "" {
			break
		}
	}
	if nodeID == "" {
		t.Fatal("real registered node was not bound to the gateway")
	}
	t.Cleanup(func() {
		req, err := http.NewRequest(http.MethodDelete, origin+"/api/v1/node/"+url.PathEscape(nodeID), nil)
		if err == nil {
			req.Header.Set("Authorization", "Bearer "+apiKey)
			if response, err := headscaleHTTPClient.Do(req); err == nil {
				response.Body.Close()
				if response.StatusCode < 200 || response.StatusCode >= 300 {
					t.Errorf("could not remove test Headscale node: HTTP %d", response.StatusCode)
				}
			} else {
				t.Errorf("could not remove test Headscale node: %v", err)
			}
		}
	})
}
