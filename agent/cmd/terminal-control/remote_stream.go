package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const remoteInputStreamPath = "/api/v1/terminal/remote/input-stream"

var remoteInputStreamSlot = make(chan struct{}, 1)
var remoteInputStreams sync.Map // *websocket.Conn -> closed cleanup channel

// Protected by inputLock followed by remoteActionLock, like pointer state.
var remoteStreamOwner string
var remoteKeyboardHeld = map[string]bool{}
var remoteKeyboardTimer *time.Timer
var remoteKeyboardLease uint64
var remoteKeyboardLeaseDuration = 5 * time.Second

func stopRemoteInputStreams() {
	remoteInputStreams.Range(func(key, value any) bool {
		_ = key.(*websocket.Conn).Close()
		select {
		case <-value.(chan struct{}):
		case <-time.After(4 * time.Second):
		}
		return true
	})
}

// The browser sends ordered edges without waiting for individual acknowledgments.
// Acknowledgments confirm execution and drive the existing screenshot refresh rule.
func (s *service) remoteInputStream(w http.ResponseWriter, r *http.Request, internal bool) {
	if r.Method != http.MethodGet || r.URL.RawQuery != "" || !websocket.IsWebSocketUpgrade(r) || !desktopSameOrigin(r, internal) {
		http.Error(w, "same-origin websocket upgrade required", http.StatusForbidden)
		return
	}
	select {
	case remoteInputStreamSlot <- struct{}{}:
		defer func() { <-remoteInputStreamSlot }()
	default:
		http.Error(w, "screenshot input already in use", http.StatusConflict)
		return
	}
	inputLock.Lock()
	remoteActionLock.Lock()
	busy := desktopActive.Load() || remotePointerOwner != "" || len(remoteKeyboardHeld) > 0 || remoteStreamOwner != ""
	if !busy {
		remoteStreamOwner = "connecting" // Reserve before the upgrade response is visible.
	}
	remoteActionLock.Unlock()
	inputLock.Unlock()
	if busy {
		http.Error(w, "remote input already in use", http.StatusConflict)
		return
	}
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }, ReadBufferSize: 4096, WriteBufferSize: 1024, HandshakeTimeout: 5 * time.Second}
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		inputLock.Lock()
		remoteActionLock.Lock()
		if remoteStreamOwner == "connecting" {
			remoteStreamOwner = ""
		}
		remoteActionLock.Unlock()
		inputLock.Unlock()
		return
	}
	done := make(chan struct{})
	remoteInputStreams.Store(ws, done)
	owner := "connecting"
	defer func() {
		_ = ws.Close()
		inputLock.Lock()
		remoteActionLock.Lock()
		if remoteStreamOwner == owner || remoteStreamOwner == "connecting" {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			_ = releaseRemoteKeyboard(ctx)
			if remotePointerOwner == owner {
				if remotePointerReleaseOwned(ctx) == nil {
					clearRemotePointerLease()
				} // Existing pointer lease retries a failed cleanup.
			}
			cancel()
			remoteStreamOwner = ""
		}
		remoteActionLock.Unlock()
		inputLock.Unlock()
		remoteInputStreams.Delete(ws)
		close(done)
	}()
	inputLock.Lock()
	remoteActionLock.Lock()
	busy = desktopActive.Load() || remotePointerOwner != "" || len(remoteKeyboardHeld) > 0
	if !busy {
		remoteStreamOwner = owner
	}
	remoteActionLock.Unlock()
	inputLock.Unlock()
	if busy {
		return
	}
	ws.SetReadLimit(4096)
	streamCtx := context.WithValue(context.Background(), remoteGeometryCacheKey{}, &remoteGeometryCache{})
	for {
		_ = ws.SetReadDeadline(time.Now().Add(30 * time.Second))
		kind, data, err := ws.ReadMessage()
		if err != nil || kind != websocket.TextMessage {
			return
		}
		var message struct {
			remoteInputRequest
			Sequence uint64 `json:"sequence"`
		}
		decoder := json.NewDecoder(strings.NewReader(string(data)))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&message) != nil || !validPointerSession(message.Session) {
			return
		}
		if owner == "connecting" {
			owner = message.Session
		}
		if owner != message.Session {
			return
		}
		inputLock.Lock()
		remoteActionLock.Lock()
		ctx, cancel := context.WithTimeout(streamCtx, 3*time.Second)
		if desktopActive.Load() || (remoteStreamOwner == "" && (len(remoteKeyboardHeld) > 0 || (remotePointerOwner != "" && remotePointerOwner != owner))) {
			err = fmt.Errorf("realtime desktop owns input")
		} else {
			remoteStreamOwner = owner
			err = s.applyRemoteStreamInput(ctx, message.remoteInputRequest)
		}
		cancel()
		remoteActionLock.Unlock()
		inputLock.Unlock()
		_ = ws.SetWriteDeadline(time.Now().Add(3 * time.Second))
		if err != nil {
			_ = ws.WriteJSON(map[string]any{"sequence": message.Sequence, "error": err.Error()})
			return // Never replay an uncertain edge on reconnection.
		}
		if ws.WriteJSON(map[string]any{"sequence": message.Sequence, "sent": true}) != nil {
			return
		}
	}
}

func (s *service) applyRemoteStreamInput(ctx context.Context, req remoteInputRequest) error {
	if req.CapsLock != nil && (req.Action != "keyboard" || req.Phase != "down" || len(req.Key) != 1 || req.Key[0] < 'a' || req.Key[0] > 'z') {
		return fmt.Errorf("invalid keyboard lock state")
	}
	if req.Action == "heartbeat" {
		if remotePointerOwner == req.Session && len(remotePointerHeld) > 0 {
			refreshRemotePointerLease(req.Session)
		}
		if len(remoteKeyboardHeld) > 0 {
			refreshRemoteKeyboardLease()
		}
		return nil
	}
	if req.Action == "release" {
		err := releaseRemoteKeyboard(ctx)
		if remotePointerOwner == req.Session {
			if pointerErr := remotePointerReleaseOwned(ctx); pointerErr != nil {
				return pointerErr
			}
			clearRemotePointerLease()
		}
		return err
	}
	if req.Action == "keyboard" {
		if req.Phase != "down" && req.Phase != "up" || strings.Contains(req.Key, "+") || (!allowedRemoteModifier(req.Key) && !allowedRemoteKey(req.Key)) {
			return fmt.Errorf("invalid keyboard edge")
		}
		if req.Phase == "up" && !remoteKeyboardHeld[req.Key] {
			found := false
			for i, mod := range remotePointerModifiers {
				if mod == req.Key {
					remotePointerModifiers = append(remotePointerModifiers[:i], remotePointerModifiers[i+1:]...)
					found = true
					break
				}
			}
			if !found {
				return nil
			}
		}
		if req.Phase == "down" {
			if remoteKeyboardHeld[req.Key] {
				refreshRemoteKeyboardLease()
				return nil // X owns repeat while the actual key remains down.
			}
			if len(remoteKeyboardHeld) >= 64 || !remoteInputRateAllowed() {
				return fmt.Errorf("remote action rate limited")
			}
			if req.CapsLock != nil && !remoteKeyboardHeld["Caps_Lock"] {
				if err := syncRemoteCapsLock(ctx, *req.CapsLock); err != nil {
					return fmt.Errorf("无法同步远程大写锁定状态")
				}
			}
			// Record before execution: a failed command may already have reached X.
			remoteKeyboardHeld[req.Key] = true
		}
		if _, err := remoteInputExec(ctx, []string{"key" + req.Phase, req.Key}); err != nil {
			remoteKeyboardHeld[req.Key] = true // Also retain an uncertain synthetic modifier up.
			refreshRemoteKeyboardLease()
			return fmt.Errorf("remote keyboard unavailable")
		}
		if req.Phase == "up" {
			delete(remoteKeyboardHeld, req.Key)
		}
		refreshRemoteKeyboardLease()
		return nil
	}
	if req.Action == "pointer" {
		// Actual keyboard state owns modifiers already pressed in this stream.
		mods := make([]string, 0, len(req.Modifiers))
		for _, mod := range req.Modifiers {
			if !remoteKeyboardHeld[mod] {
				mods = append(mods, mod)
			}
		}
		req.Modifiers = mods
		return s.remotePointerAction(ctx, req)
	}
	if !remoteInputRateAllowed() {
		return fmt.Errorf("remote action rate limited")
	}
	args, err := remoteInputArgs(ctx, req)
	if err != nil {
		return err
	}
	if _, err = remoteInputExec(ctx, args); err != nil {
		return fmt.Errorf("remote action unavailable")
	}
	return nil
}

func releaseRemoteKeyboard(ctx context.Context) error {
	keys := make([]string, 0, len(remoteKeyboardHeld))
	for key := range remoteKeyboardHeld {
		keys = append(keys, key)
	}
	var err error
	if args := remoteInputReleaseArgs(nil, keys); len(args) > 0 {
		_, err = remoteInputExec(ctx, args)
		if err == nil {
			clear(remoteKeyboardHeld)
		}
	}
	refreshRemoteKeyboardLease() // Retry failures even if the socket is already gone.
	return err
}

// A failed xdotool sequence may have partially reached X. Keep all ownership
// until the complete sequence succeeds so cleanup can safely retry every edge.
func remoteInputReleaseArgs(buttons []int, keys []string) []string {
	sort.Ints(buttons)
	sort.Strings(keys)
	args := make([]string, 0, 2*(len(buttons)+len(keys)))
	for _, button := range buttons {
		args = append(args, "mouseup", strconv.Itoa(button))
	}
	// keyup consumes every remaining argument, so it must be the final command.
	if len(keys) > 0 {
		args = append(args, "keyup", "--delay", "0")
		args = append(args, keys...)
	}
	return args
}

func refreshRemoteKeyboardLease() {
	if remoteKeyboardTimer != nil {
		remoteKeyboardTimer.Stop()
	}
	remoteKeyboardTimer = nil
	remoteKeyboardLease++
	if len(remoteKeyboardHeld) == 0 {
		return
	}
	lease := remoteKeyboardLease
	remoteKeyboardTimer = time.AfterFunc(remoteKeyboardLeaseDuration, func() {
		inputLock.Lock()
		defer inputLock.Unlock()
		remoteActionLock.Lock()
		defer remoteActionLock.Unlock()
		if lease != remoteKeyboardLease {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = releaseRemoteKeyboard(ctx)
	})
}
