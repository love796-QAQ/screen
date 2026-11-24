package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func isolatedRemoteStream(t *testing.T) (*httptest.Server, *[][]string, *sync.Mutex) {
	t.Helper()
	releaseAllRemotePointer()
	oldExec, oldGeometry := remoteInputExec, remoteGeometry
	oldDuration := remoteKeyboardLeaseDuration
	var mu sync.Mutex
	calls := [][]string{}
	remoteInputExec = func(_ context.Context, args []string) ([]byte, error) {
		mu.Lock()
		calls = append(calls, append([]string(nil), args...))
		mu.Unlock()
		return nil, nil
	}
	remoteGeometry = func(context.Context) (displaySize, error) { return displaySize{800, 600}, nil }
	remoteActionTokens = 120
	mux := http.NewServeMux()
	(&service{}).installRemoteHandlers(mux, true)
	server := httptest.NewServer(mux)
	t.Cleanup(func() {
		releaseAllRemotePointer()
		server.Close()
		remoteInputExec, remoteGeometry = oldExec, oldGeometry
		remoteKeyboardLeaseDuration = oldDuration
	})
	return server, &calls, &mu
}

func dialRemoteStream(t *testing.T, server *httptest.Server) *websocket.Conn {
	t.Helper()
	headers := http.Header{
		"X-Terminal-User": {"user-id"}, "X-Terminal-Gateway": {"gateway-id"},
		"X-Terminal-Request-ID": {"request-id"}, "X-Terminal-Action": {"terminal.input"},
		"X-Terminal-Expires": {time.Now().Add(time.Minute).Format(time.RFC3339)},
	}
	ws, response, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+remoteInputStreamPath, headers)
	if err != nil {
		t.Fatalf("stream dial: %v, response %v", err, response)
	}
	t.Cleanup(func() { _ = ws.Close() })
	return ws
}

func sendStream(t *testing.T, ws *websocket.Conn, sequence int, req remoteInputRequest) {
	t.Helper()
	message := struct {
		remoteInputRequest
		Sequence int `json:"sequence"`
	}{req, sequence}
	message.Session = "browser-session-12345"
	if err := ws.WriteJSON(message); err != nil {
		t.Fatal(err)
	}
}

func readStreamAck(t *testing.T, ws *websocket.Conn, sequence int) {
	t.Helper()
	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	var ack struct {
		Sequence int    `json:"sequence"`
		Sent     bool   `json:"sent"`
		Error    string `json:"error"`
	}
	if err := ws.ReadJSON(&ack); err != nil || ack.Sequence != sequence || !ack.Sent || ack.Error != "" {
		t.Fatalf("ack %d = %+v, %v", sequence, ack, err)
	}
}

func TestRemoteInputStreamPipelinesEdgesAndDisconnectReleases(t *testing.T) {
	server, calls, mu := isolatedRemoteStream(t)
	ws := dialRemoteStream(t, server)
	// A connected stream also excludes legacy HTTP requests from other tabs.
	request, _ := http.NewRequest(http.MethodPost, server.URL+remoteInputPath, strings.NewReader(`{"action":"key","key":"Tab","session":"different-session-12345"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Terminal-User", "user-id")
	request.Header.Set("X-Terminal-Gateway", "gateway-id")
	request.Header.Set("X-Terminal-Request-ID", "another-request-id")
	request.Header.Set("X-Terminal-Action", "terminal.input")
	request.Header.Set("X-Terminal-Expires", time.Now().Add(time.Minute).Format(time.RFC3339))
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusConflict {
		t.Fatalf("HTTP competed with connected stream: status %d", response.StatusCode)
	}
	// Send everything before reading any response, preserving native edge order.
	for i, req := range []remoteInputRequest{
		{Action: "keyboard", Phase: "down", Key: "ctrl"},
		{Action: "pointer", Phase: "down", Button: 1, X: 10, Y: 10, Modifiers: []string{"ctrl"}},
		{Action: "pointer", Phase: "move", Button: 1, X: 20, Y: 20},
		{Action: "pointer", Phase: "up", Button: 1, X: 20, Y: 20},
	} {
		sendStream(t, ws, i+1, req)
	}
	for sequence := 1; sequence <= 4; sequence++ {
		readStreamAck(t, ws, sequence)
	}
	mu.Lock()
	want := [][]string{{"keydown", "ctrl"}, {"mousemove", "10", "10", "mousedown", "1"}, {"mousemove", "20", "20"}, {"mousemove", "20", "20", "mouseup", "1"}}
	if !reflect.DeepEqual(*calls, want) {
		t.Errorf("edges or modifier ownership = %v, want %v", *calls, want)
	}
	mu.Unlock()
	_ = ws.Close()
	stopRemoteInputStreams()
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual((*calls)[len(*calls)-1], []string{"keyup", "--delay", "0", "ctrl"}) {
		t.Fatalf("disconnect failed to release keyboard: %v", *calls)
	}
}

func TestRemoteInputStreamRejectsUnauthenticatedAndCrossOrigin(t *testing.T) {
	server, _, _ := isolatedRemoteStream(t)
	for _, headers := range []http.Header{nil, {"Origin": {"https://other.test"}, "X-Terminal-User": {"user"}, "X-Terminal-Gateway": {"gw"}, "X-Terminal-Request-ID": {"id"}, "X-Terminal-Action": {"terminal.input"}, "X-Terminal-Expires": {time.Now().Add(time.Minute).Format(time.RFC3339)}}} {
		ws, response, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+remoteInputStreamPath, headers)
		if err == nil {
			ws.Close()
			t.Fatal("accepted unauthorized or cross-origin stream")
		}
		if response != nil {
			response.Body.Close()
		}
	}
}

func TestRemoteInputStreamDesktopTakeoverBeforeFirstMessageClearsReservation(t *testing.T) {
	server, _, _ := isolatedRemoteStream(t)
	ws := dialRemoteStream(t, server)
	desktopActive.Store(true)
	defer desktopActive.Store(false)
	sendStream(t, ws, 1, remoteInputRequest{Action: "keyboard", Phase: "down", Key: "a"})
	_ = ws.SetReadDeadline(time.Now().Add(time.Second))
	var ack map[string]any
	// The desktop may take over before or just after the WebSocket was upgraded;
	// either a rejection acknowledgment or an immediate close is valid.
	_ = ws.ReadJSON(&ack)
	stopRemoteInputStreams()
	inputLock.Lock()
	remoteActionLock.Lock()
	defer inputLock.Unlock()
	defer remoteActionLock.Unlock()
	if remoteStreamOwner != "" || len(remoteKeyboardHeld) != 0 {
		t.Fatalf("takeover left reservation or key: owner %q, held %v", remoteStreamOwner, remoteKeyboardHeld)
	}
}

func TestRemoteInputStreamKeyboardLeaseHeartbeatAndRepeat(t *testing.T) {
	server, calls, mu := isolatedRemoteStream(t)
	remoteKeyboardLeaseDuration = 120 * time.Millisecond
	ws := dialRemoteStream(t, server)
	sendStream(t, ws, 1, remoteInputRequest{Action: "keyboard", Phase: "down", Key: "a"})
	readStreamAck(t, ws, 1)
	sendStream(t, ws, 2, remoteInputRequest{Action: "keyboard", Phase: "down", Key: "a"})
	readStreamAck(t, ws, 2)
	for sequence := 3; sequence <= 5; sequence++ {
		time.Sleep(60 * time.Millisecond)
		sendStream(t, ws, sequence, remoteInputRequest{Action: "heartbeat"})
		readStreamAck(t, ws, sequence)
	}
	mu.Lock()
	if !reflect.DeepEqual(*calls, [][]string{{"keydown", "a"}}) {
		t.Errorf("heartbeat/repeat generated unexpected edges: %v", *calls)
	}
	mu.Unlock()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		released := len(*calls) == 2 && reflect.DeepEqual((*calls)[1], []string{"keyup", "--delay", "0", "a"})
		mu.Unlock()
		if released {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("keyboard lease did not release without heartbeat")
}

func TestRemoteInputStreamForwardsLockAndFunctionKeyEdges(t *testing.T) {
	server, calls, mu := isolatedRemoteStream(t)
	ws := dialRemoteStream(t, server)
	var want [][]string
	for _, key := range []string{"Caps_Lock", "Num_Lock", "KP_End", "KP_Add", "Print", "Pause", "Menu"} {
		for _, phase := range []string{"down", "up"} {
			want = append(want, []string{"key" + phase, key})
			sendStream(t, ws, len(want), remoteInputRequest{Action: "keyboard", Phase: phase, Key: key})
			readStreamAck(t, ws, len(want))
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(*calls, want) {
		t.Fatalf("keyboard commands = %v, want %v", *calls, want)
	}
}

func TestRemoteInputStreamSyncsCapsBeforeFirstLetter(t *testing.T) {
	server, calls, mu := isolatedRemoteStream(t)
	oldReader := readRemoteCapsLock
	readRemoteCapsLock = func(context.Context) (bool, error) { return false, nil }
	t.Cleanup(func() { readRemoteCapsLock = oldReader })
	ws := dialRemoteStream(t, server)
	caps := true
	sendStream(t, ws, 1, remoteInputRequest{Action: "keyboard", Phase: "down", Key: "a", CapsLock: &caps})
	readStreamAck(t, ws, 1)
	sendStream(t, ws, 2, remoteInputRequest{Action: "keyboard", Phase: "up", Key: "a"})
	readStreamAck(t, ws, 2)
	mu.Lock()
	defer mu.Unlock()
	if want := [][]string{{"key", "Caps_Lock"}, {"keydown", "a"}, {"keyup", "a"}}; !reflect.DeepEqual(*calls, want) {
		t.Fatalf("Caps Lock did not precede letter: %v", *calls)
	}
}

func TestRemoteInputStreamFailedDownStillReleasesAndModifiersSurviveMouseUp(t *testing.T) {
	server, _, _ := isolatedRemoteStream(t)
	ws := dialRemoteStream(t, server)
	// A modifier initially pressed outside the frame is owned by the pointer;
	// keyboard capture can take ownership without mouse-up releasing that key.
	for i, req := range []remoteInputRequest{
		{Action: "pointer", Phase: "down", Button: 1, X: 10, Y: 10, Modifiers: []string{"shift"}},
		{Action: "keyboard", Phase: "down", Key: "shift"},
		{Action: "pointer", Phase: "up", Button: 1, X: 10, Y: 10},
	} {
		sendStream(t, ws, i+1, req)
		readStreamAck(t, ws, i+1)
	}
	inputLock.Lock()
	remoteActionLock.Lock()
	if !remoteKeyboardHeld["shift"] {
		t.Error("mouse-up released keyboard-held shift")
	}
	oldExec := remoteInputExec
	remoteInputExec = func(ctx context.Context, args []string) ([]byte, error) {
		if args[0] == "keydown" {
			return nil, fmt.Errorf("failure after X may have received it")
		}
		return oldExec(ctx, args)
	}
	remoteActionLock.Unlock()
	inputLock.Unlock()
	sendStream(t, ws, 4, remoteInputRequest{Action: "keyboard", Phase: "down", Key: "b"})
	var ack map[string]any
	_ = ws.SetReadDeadline(time.Now().Add(time.Second))
	if err := ws.ReadJSON(&ack); err != nil || ack["error"] == nil {
		t.Fatalf("failed down did not report error: %v %v", ack, err)
	}
	stopRemoteInputStreams()
	inputLock.Lock()
	remoteActionLock.Lock()
	defer inputLock.Unlock()
	defer remoteActionLock.Unlock()
	if len(remoteKeyboardHeld) != 0 || remoteStreamOwner != "" {
		t.Fatalf("failed edge survived disconnect: keys %v owner %q", remoteKeyboardHeld, remoteStreamOwner)
	}
}

func TestRemoteInputCleanupBatchesAndRetriesOwnership(t *testing.T) {
	_, _, _ = isolatedRemoteStream(t)
	inputLock.Lock()
	remoteActionLock.Lock()
	defer inputLock.Unlock()
	defer remoteActionLock.Unlock()
	remoteKeyboardHeld = map[string]bool{"shift": true, "a": true}
	remotePointerHeld = map[int]bool{3: true, 1: true}
	remotePointerModifiers = []string{"super", "shift", "ctrl"}
	calls := [][]string{}
	fail := true
	remoteInputExec = func(_ context.Context, args []string) ([]byte, error) {
		calls = append(calls, append([]string(nil), args...))
		if fail {
			return nil, fmt.Errorf("partial batch failure")
		}
		return nil, nil
	}
	ctx := context.Background()
	if err := remotePointerReleaseOwned(ctx); err == nil {
		t.Fatal("failed pointer batch reported success")
	}
	if len(remotePointerHeld) != 2 || len(remotePointerModifiers) != 3 || !remoteKeyboardHeld["shift"] {
		t.Fatal("failed pointer batch discarded ownership")
	}
	fail = false
	if err := remotePointerReleaseOwned(ctx); err != nil {
		t.Fatal(err)
	}
	pointerWant := []string{"mouseup", "1", "mouseup", "3", "keyup", "--delay", "0", "ctrl", "super"}
	if !reflect.DeepEqual(calls, [][]string{pointerWant, pointerWant}) || !remoteKeyboardHeld["shift"] || len(remotePointerHeld) != 0 || len(remotePointerModifiers) != 0 {
		t.Fatalf("pointer retry or keyboard ownership failed: calls=%v", calls)
	}
	fail = true
	if err := releaseRemoteKeyboard(ctx); err == nil || len(remoteKeyboardHeld) != 2 {
		t.Fatal("failed keyboard batch discarded ownership or reported success")
	}
	fail = false
	if err := releaseRemoteKeyboard(ctx); err != nil || len(remoteKeyboardHeld) != 0 {
		t.Fatalf("keyboard retry failed: %v", err)
	}
	keyboardWant := []string{"keyup", "--delay", "0", "a", "shift"}
	if !reflect.DeepEqual(calls[2:], [][]string{keyboardWant, keyboardWant}) {
		t.Fatalf("keyboard batch retry=%v", calls[2:])
	}
	if err := releaseRemoteKeyboard(ctx); err != nil {
		t.Fatal(err)
	}
	if err := remotePointerReleaseOwned(ctx); err != nil || len(calls) != 4 {
		t.Fatalf("empty cleanup executed commands: %v %v", calls, err)
	}
}
