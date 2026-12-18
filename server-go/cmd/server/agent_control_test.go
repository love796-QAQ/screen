package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func testMux(a *app) http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("/agent/connect", a.ws)

	return m
}

func readAgentMessage(t *testing.T, c *websocket.Conn) agentMessage {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	var m agentMessage
	if err := c.ReadJSON(&m); err != nil {
		t.Fatalf("read websocket frame: %v", err)
	}
	return m
}

func newTestIdentity(t *testing.T) (string, ed25519.PrivateKey) {
	t.Helper()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(publicKey), privateKey
}

func authenticateTestAgent(t *testing.T, c *websocket.Conn, gatewayID, publicKey string, privateKey ed25519.PrivateKey) {
	t.Helper()
	if err := c.WriteJSON(registerMessage{Type: "REGISTER", GatewayID: gatewayID, PublicKey: publicKey}); err != nil {
		t.Fatal(err)
	}
	var challenge gatewayAuthMessage
	if err := c.ReadJSON(&challenge); err != nil {
		t.Fatal(err)
	}
	if challenge.Type != "CHALLENGE" || challenge.Nonce == "" || challenge.GatewayID != gatewayID {
		t.Fatalf("unexpected challenge: %+v", challenge)
	}
	signature := ed25519.Sign(privateKey, gatewayProofPayload(gatewayID, challenge.Nonce))
	if err := c.WriteJSON(gatewayAuthMessage{Type: "PROOF", GatewayID: gatewayID, Nonce: challenge.Nonce,
		Signature: base64.StdEncoding.EncodeToString(signature)}); err != nil {
		t.Fatal(err)
	}
}

func ptr(s string) *string { return &s }
