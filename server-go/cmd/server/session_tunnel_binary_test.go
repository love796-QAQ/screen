package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// authenticatedBinaryTunnelAgent is intentionally a protocol-level test peer:
// it proves that a registered Agent exchanges TCP data only as WebSocket
// binary frames while authentication and control frames remain JSON.
func authenticatedBinaryTunnelAgent(t *testing.T, gatewayID string) (*app, *websocket.Conn, func()) {
	t.Helper()
	a := &app{memory: map[string]*Gateway{}, conns: map[string]*agentConn{}, streams: map[string]*streamBridge{}}
	publicKey, privateKey := newTestIdentity(t)
	a.memory[gatewayID] = &Gateway{GatewayID: gatewayID, PublicKey: publicKey, Status: "online", CanteenID: ptr("canteen")}
	server := httptest.NewServer(testMux(a))
	agent, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/agent/connect", nil)
	if err != nil {
		server.Close()
		t.Fatal(err)
	}
	if err := agent.WriteJSON(registerMessage{Type: "REGISTER", GatewayID: gatewayID, PublicKey: publicKey}); err != nil {
		agent.Close()
		server.Close()
		t.Fatal(err)
	}
	var challenge gatewayAuthMessage
	if err := agent.ReadJSON(&challenge); err != nil {
		agent.Close()
		server.Close()
		t.Fatal(err)
	}
	if challenge.Type != "CHALLENGE" || challenge.Nonce == "" {
		t.Fatal("binary Agent did not receive registration challenge")
	}
	signature := ed25519.Sign(privateKey, gatewayProofPayload(gatewayID, challenge.Nonce))
	if err := agent.WriteJSON(gatewayAuthMessage{Type: "PROOF", GatewayID: gatewayID, Nonce: challenge.Nonce, Signature: base64.StdEncoding.EncodeToString(signature)}); err != nil {
		agent.Close()
		server.Close()
		t.Fatal(err)
	}
	var ack struct {
		Type  string `json:"type"`
		Bound bool   `json:"bound"`
	}
	_ = agent.SetReadDeadline(time.Now().Add(10 * time.Second))
	if err := agent.ReadJSON(&ack); err != nil || ack.Type != "ACK" || !ack.Bound {
		agent.Close()
		server.Close()
		t.Fatalf("unexpected binary Agent ack: %+v err=%v", ack, err)
	}
	return a, agent, func() { agent.Close(); server.Close() }
}

func TestBinarySessionTunnelRoundTripAndControlCompatibility(t *testing.T) {
	a, agent, closeTest := authenticatedBinaryTunnelAgent(t, "gw-binary")
	defer closeTest()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	conn, open := finishSessionDial(t, agent, startSessionDial(a, ctx, &remoteSession{ID: "binary-session", GatewayID: "gw-binary", Host: "192.168.1.43", Port: 8080}))
	defer conn.Close()

	if _, err := conn.Write([]byte("upload-body")); err != nil {
		t.Fatal(err)
	}
	_ = agent.SetReadDeadline(time.Now().Add(3 * time.Second))
	kind, frame, err := agent.ReadMessage()
	if err != nil || kind != websocket.BinaryMessage {
		t.Fatalf("server did not send binary DATA: kind=%d err=%v", kind, err)
	}
	streamID, data, err := decodeTunnelBinary(frame)
	if err != nil || streamID != open.StreamID || string(data) != "upload-body" {
		t.Fatalf("unexpected server binary DATA: stream=%q data=%q err=%v", streamID, data, err)
	}
	frame, err = encodeTunnelBinary(open.StreamID, []byte("download-body"))
	if err != nil {
		t.Fatal(err)
	}
	if err = agent.WriteMessage(websocket.BinaryMessage, frame); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len("download-body"))
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, err := conn.Read(buf)
	if err != nil || string(buf[:n]) != "download-body" {
		t.Fatalf("unexpected Agent binary DATA: %q %v", buf[:n], err)
	}
	cancel()
	if closed := readTunnel(t, agent); closed.Type != "CLOSE" || closed.StreamID != open.StreamID {
		t.Fatalf("binary data mode broke JSON CLOSE control frame: %+v", closed)
	}
}

func TestBinarySessionTunnelPreservesLargeFileTransfer(t *testing.T) {
	a, agent, closeTest := authenticatedBinaryTunnelAgent(t, "gw-binary-file")
	defer closeTest()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	conn, open := finishSessionDial(t, agent, startSessionDial(a, ctx, &remoteSession{ID: "binary-file-session", GatewayID: "gw-binary-file", Host: "192.168.1.43", Port: 8080}))
	defer conn.Close()

	// A multi-megabyte payload forces the stream bridge to use many 32 KiB
	// frames, just as a browser upload or SFTP transfer does.
	payload := make([]byte, 4<<20)
	for i := range payload {
		payload[i] = byte((i*31 + i/251) % 251)
	}
	want := sha256.Sum256(payload)

	uploadRead := make(chan []byte, 1)
	uploadErr := make(chan error, 1)
	go func() {
		var received bytes.Buffer
		for received.Len() < len(payload) {
			kind, frame, err := agent.ReadMessage()
			if err != nil {
				uploadErr <- err
				return
			}
			if kind != websocket.BinaryMessage {
				uploadErr <- io.ErrUnexpectedEOF
				return
			}
			streamID, data, err := decodeTunnelBinary(frame)
			if err != nil || streamID != open.StreamID {
				uploadErr <- io.ErrUnexpectedEOF
				return
			}
			received.Write(data)
		}
		uploadRead <- received.Bytes()
	}()
	if _, err := conn.Write(payload); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-uploadErr:
		t.Fatalf("binary upload read failed: %v", err)
	case got := <-uploadRead:
		if hash := sha256.Sum256(got); hash != want {
			t.Fatalf("binary upload hash mismatch: got %x want %x", hash, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("binary upload did not finish")
	}

	downloadErr := make(chan error, 1)
	go func() {
		for offset := 0; offset < len(payload); {
			end := offset + 32<<10
			if end > len(payload) {
				end = len(payload)
			}
			frame, err := encodeTunnelBinary(open.StreamID, payload[offset:end])
			if err != nil {
				downloadErr <- err
				return
			}
			if err = agent.WriteMessage(websocket.BinaryMessage, frame); err != nil {
				downloadErr <- err
				return
			}
			offset = end
		}
		downloadErr <- nil
	}()
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("binary download read failed: %v", err)
	}
	if err := <-downloadErr; err != nil {
		t.Fatalf("binary download write failed: %v", err)
	}
	if hash := sha256.Sum256(got); hash != want {
		t.Fatalf("binary download hash mismatch: got %x want %x", hash, want)
	}
}

func TestTunnelBinaryFrameRejectsInvalidStreamIdentity(t *testing.T) {
	if _, err := encodeTunnelBinary("not-a-stream", []byte("x")); err == nil {
		t.Fatal("accepted invalid stream identity")
	}
	if _, _, err := decodeTunnelBinary(append([]byte{1}, []byte("0123456789abcdef0123456789abcdeg")...)); err == nil {
		t.Fatal("accepted non-hex stream identity")
	}
}
