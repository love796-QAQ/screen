package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
)

func dialTestAgent(t *testing.T, a *app) (*websocket.Conn, func()) {
	t.Helper()
	server := httptest.NewServer(testMux(a))
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/agent/connect"
	connection, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		server.Close()
		t.Fatal(err)
	}
	return connection, func() { connection.Close(); server.Close() }
}

func TestGatewayRejectsInvalidProof(t *testing.T) {
	a := &app{memory: map[string]*Gateway{}, conns: map[string]*agentConn{}, streams: map[string]*streamBridge{}}
	connection, closeTest := dialTestAgent(t, a)
	defer closeTest()
	publicKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := connection.WriteJSON(registerMessage{Type: "REGISTER", GatewayID: "gw-invalid", PublicKey: base64.StdEncoding.EncodeToString(publicKey)}); err != nil {
		t.Fatal(err)
	}
	var challenge gatewayAuthMessage
	if err := connection.ReadJSON(&challenge); err != nil {
		t.Fatal(err)
	}
	badSignature := make([]byte, ed25519.SignatureSize)
	if err := connection.WriteJSON(gatewayAuthMessage{Type: "PROOF", GatewayID: "gw-invalid", Nonce: challenge.Nonce, Signature: base64.StdEncoding.EncodeToString(badSignature)}); err != nil {
		t.Fatal(err)
	}
	var response gatewayAuthMessage
	if err := connection.ReadJSON(&response); err != nil {
		t.Fatal(err)
	}
	if response.Type != "ERROR" || !strings.Contains(response.Error, "invalid gateway identity proof") {
		t.Fatalf("unexpected response: %+v", response)
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if len(a.memory) != 0 || len(a.conns) != 0 {
		t.Fatalf("invalid proof enrolled gateway: memory=%d conns=%d", len(a.memory), len(a.conns))
	}
}

func TestGatewayIDCannotReplaceEnrolledKey(t *testing.T) {
	a := &app{memory: map[string]*Gateway{}, conns: map[string]*agentConn{}, streams: map[string]*streamBridge{}}
	first, closeFirst := dialTestAgent(t, a)
	defer closeFirst()
	firstPublicKey, firstPrivateKey := newTestIdentity(t)
	authenticateTestAgent(t, first, "gw-pinned", firstPublicKey, firstPrivateKey)
	ack := readTunnel(t, first)
	if ack.Type != "ACK" {
		t.Fatalf("unexpected first ack: %+v", ack)
	}

	a.mu.RLock()
	original := a.conns["gw-pinned"]
	a.mu.RUnlock()
	if original == nil {
		t.Fatal("authenticated connection was not registered")
	}

	second, closeSecond := dialTestAgent(t, a)
	defer closeSecond()
	secondPublicKey, secondPrivateKey := newTestIdentity(t)
	authenticateTestAgent(t, second, "gw-pinned", secondPublicKey, secondPrivateKey)
	var response gatewayAuthMessage
	if err := second.ReadJSON(&response); err != nil {
		t.Fatal(err)
	}
	if response.Type != "ERROR" || !strings.Contains(response.Error, "does not match enrolled public key") {
		t.Fatalf("unexpected replacement response: %+v", response)
	}
	a.mu.RLock()
	current := a.conns["gw-pinned"]
	a.mu.RUnlock()
	if current != original {
		t.Fatal("failed replacement displaced authenticated connection")
	}
}

func TestUnauthenticatedHeartbeatCannotChangeGateway(t *testing.T) {
	a := &app{memory: map[string]*Gateway{"victim": {GatewayID: "victim", Status: "offline", PublicKey: base64.StdEncoding.EncodeToString(make([]byte, ed25519.PublicKeySize))}}, conns: map[string]*agentConn{}, streams: map[string]*streamBridge{}}
	connection, closeTest := dialTestAgent(t, a)
	defer closeTest()
	if err := connection.WriteJSON(heartbeatMessage{Type: "HEARTBEAT", GatewayID: "victim"}); err != nil {
		t.Fatal(err)
	}
	var response gatewayAuthMessage
	if err := connection.ReadJSON(&response); err != nil {
		t.Fatal(err)
	}
	if response.Type != "ERROR" {
		t.Fatalf("unexpected response: %+v", response)
	}
	if a.memory["victim"].Status != "offline" {
		t.Fatalf("unauthenticated heartbeat changed status to %q", a.memory["victim"].Status)
	}
}

func TestAuthenticatedHeartbeatUpdatesGatewayMetrics(t *testing.T) {
	a := &app{memory: map[string]*Gateway{"gw-metrics": {GatewayID: "gw-metrics", Status: "online"}}, conns: map[string]*agentConn{}, streams: map[string]*streamBridge{}}
	g, err := a.heartbeat(context.Background(), "gw-metrics", heartbeatMessage{GatewayID: "gw-metrics", ReportedLANCIDR: "192.168.7.0/23", UptimeSeconds: 3600, CPUPercent: 12.5, MemoryTotalBytes: 8 << 30, MemoryUsedBytes: 3 << 30})
	if err != nil {
		t.Fatal(err)
	}
	if g.UptimeSeconds != 3600 || g.CPUPercent != 12.5 || g.MemoryTotalBytes != 8<<30 || g.MemoryUsedBytes != 3<<30 || g.LastHeartbeat == nil {
		t.Fatalf("heartbeat metrics not retained: %+v", g)
	}
	if g.ReportedLANCIDR != "192.168.7.0/23" || len(g.AllowedNetworks) != 0 {
		t.Fatalf("heartbeat LAN report must not alter authorization: %+v", g)
	}
}

func TestLegacyHeartbeatDoesNotClearReportedLAN(t *testing.T) {
	a := &app{memory: map[string]*Gateway{"gw-legacy": {GatewayID: "gw-legacy", Status: "online", ReportedLANCIDR: "10.20.0.0/16", AllowedNetworks: []string{"10.20.30.0/24"}}}, conns: map[string]*agentConn{}, streams: map[string]*streamBridge{}}
	g, err := a.heartbeat(context.Background(), "gw-legacy", heartbeatMessage{GatewayID: "gw-legacy"})
	if err != nil || g.ReportedLANCIDR != "10.20.0.0/16" || len(g.AllowedNetworks) != 1 || g.AllowedNetworks[0] != "10.20.30.0/24" {
		t.Fatalf("legacy heartbeat must preserve report and authorization: gateway=%+v err=%v", g, err)
	}
}
