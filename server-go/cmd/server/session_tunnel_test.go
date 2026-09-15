package main

import (
	"context"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type sessionDialResult struct {
	conn net.Conn
	err  error
}

func authenticatedTunnelAgent(t *testing.T, gatewayID string) (*app, *websocket.Conn, func()) {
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
	authenticateTestAgent(t, agent, gatewayID, publicKey, privateKey)
	if ack := readTunnel(t, agent); ack.Type != "ACK" || !ack.Bound {
		agent.Close()
		server.Close()
		t.Fatalf("unexpected agent ack: %+v", ack)
	}
	return a, agent, func() { agent.Close(); server.Close() }
}

func startSessionDial(a *app, ctx context.Context, s *remoteSession) <-chan sessionDialResult {
	result := make(chan sessionDialResult, 1)
	go func() {
		conn, err := a.dialSessionTarget(ctx, s)
		result <- sessionDialResult{conn: conn, err: err}
	}()
	return result
}

func finishSessionDial(t *testing.T, agent *websocket.Conn, result <-chan sessionDialResult) (net.Conn, tunnelMessage) {
	t.Helper()
	open := readTunnel(t, agent)
	if open.Type != "OPEN" || open.StreamID == "" {
		t.Fatalf("unexpected agent OPEN: %+v", open)
	}
	if err := agent.WriteJSON(tunnelMessage{Type: "OPEN_OK", StreamID: open.StreamID}); err != nil {
		t.Fatal(err)
	}
	select {
	case dialed := <-result:
		if dialed.err != nil {
			t.Fatalf("dial session target: %v", dialed.err)
		}
		return dialed.conn, open
	case <-time.After(3 * time.Second):
		t.Fatal("dial did not complete after OPEN_OK")
		return nil, tunnelMessage{}
	}
}

func readTunnelBinary(t *testing.T, agent *websocket.Conn) (string, []byte) {
	t.Helper()
	_ = agent.SetReadDeadline(time.Now().Add(3 * time.Second))
	kind, frame, err := agent.ReadMessage()
	if err != nil || kind != websocket.BinaryMessage {
		t.Fatalf("expected binary tunnel data, kind=%d err=%v", kind, err)
	}
	streamID, data, err := decodeTunnelBinary(frame)
	if err != nil {
		t.Fatal(err)
	}
	return streamID, data
}

func writeTunnelBinary(t *testing.T, agent *websocket.Conn, streamID string, data []byte) {
	t.Helper()
	frame, err := encodeTunnelBinary(streamID, data)
	if err != nil {
		t.Fatal(err)
	}
	if err = agent.WriteMessage(websocket.BinaryMessage, frame); err != nil {
		t.Fatal(err)
	}
}

func TestDialSessionTargetRoundTripAndCancel(t *testing.T) {
	a, agent, closeTest := authenticatedTunnelAgent(t, "gw-session")
	defer closeTest()
	ctx, cancel := context.WithCancel(context.Background())
	conn, open := finishSessionDial(t, agent, startSessionDial(a, ctx, &remoteSession{ID: "session-roundtrip", GatewayID: "gw-session", Host: "192.168.1.20", Port: 80}))
	defer conn.Close()

	if _, err := conn.Write([]byte("client-to-agent")); err != nil {
		t.Fatal(err)
	}
	streamID, data := readTunnelBinary(t, agent)
	if streamID != open.StreamID || string(data) != "client-to-agent" {
		t.Fatalf("unexpected client-to-agent data: stream=%q data=%q", streamID, data)
	}
	writeTunnelBinary(t, agent, open.StreamID, []byte("agent-to-client"))
	buf := make([]byte, 32)
	n, err := conn.Read(buf)
	if err != nil || string(buf[:n]) != "agent-to-client" {
		t.Fatalf("unexpected agent-to-client data: %q, %v", buf[:n], err)
	}

	cancel()
	if closed := readTunnel(t, agent); closed.Type != "CLOSE" || closed.StreamID != open.StreamID {
		t.Fatalf("expected Agent CLOSE after cancellation, got %+v", closed)
	}
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, err = conn.Read(buf); err == nil {
		t.Fatal("cancelled session connection remained readable")
	}
}

func TestDialSessionTargetGatewayDisconnectReleasesIO(t *testing.T) {
	a, agent, closeTest := authenticatedTunnelAgent(t, "gw-disconnect")
	defer closeTest()
	conn, _ := finishSessionDial(t, agent, startSessionDial(a, context.Background(), &remoteSession{ID: "session-disconnect", GatewayID: "gw-disconnect", Host: "192.168.1.30", Port: 22}))
	defer conn.Close()

	if err := agent.Close(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1)
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Read(buf); err == nil {
		t.Fatal("read remained blocked after gateway disconnected")
	}
	_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
	if _, err := conn.Write([]byte("x")); err == nil {
		t.Fatal("write succeeded after gateway disconnected")
	}
}

func TestDialSessionTargetMultipleStreamsDoNotCross(t *testing.T) {
	a, agent, closeTest := authenticatedTunnelAgent(t, "gw-multi")
	defer closeTest()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	firstResult := startSessionDial(a, ctx, &remoteSession{ID: "session-one", GatewayID: "gw-multi", Host: "192.168.1.41", Port: 80})
	secondResult := startSessionDial(a, ctx, &remoteSession{ID: "session-two", GatewayID: "gw-multi", Host: "192.168.1.42", Port: 22})
	opens := map[string]tunnelMessage{}
	for len(opens) < 2 {
		open := readTunnel(t, agent)
		if open.Type != "OPEN" {
			t.Fatalf("unexpected frame while opening streams: %+v", open)
		}
		opens[open.Host] = open
		if err := agent.WriteJSON(tunnelMessage{Type: "OPEN_OK", StreamID: open.StreamID}); err != nil {
			t.Fatal(err)
		}
	}
	first := <-firstResult
	second := <-secondResult
	if first.err != nil || second.err != nil {
		t.Fatalf("stream dials failed: first=%v second=%v", first.err, second.err)
	}
	defer first.conn.Close()
	defer second.conn.Close()

	if _, err := first.conn.Write([]byte("from-one")); err != nil {
		t.Fatal(err)
	}
	if _, err := second.conn.Write([]byte("from-two")); err != nil {
		t.Fatal(err)
	}
	writes := map[string]string{}
	for len(writes) < 2 {
		streamID, data := readTunnelBinary(t, agent)
		writes[streamID] = string(data)
	}
	if got := writes[opens["192.168.1.41"].StreamID]; got != "from-one" {
		t.Fatalf("first stream crossed while writing: got %q", got)
	}
	if got := writes[opens["192.168.1.42"].StreamID]; got != "from-two" {
		t.Fatalf("second stream crossed while writing: got %q", got)
	}

	writeTunnelBinary(t, agent, opens["192.168.1.42"].StreamID, []byte("two"))
	writeTunnelBinary(t, agent, opens["192.168.1.41"].StreamID, []byte("one"))
	readExact := func(conn net.Conn, want string) {
		t.Helper()
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		buf := make([]byte, len(want))
		n, err := conn.Read(buf)
		if err != nil || string(buf[:n]) != want {
			t.Fatalf("stream received %q, want %q (err=%v)", buf[:n], want, err)
		}
	}
	readExact(first.conn, "one")
	readExact(second.conn, "two")
}
