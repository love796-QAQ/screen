package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRemotePermission(t *testing.T) {
	cases := []struct {
		path, method, want string
	}{
		{remoteScreenPath, http.MethodGet, "terminal.input"},
		{remoteInputPath, http.MethodPost, "terminal.input"},
		{remoteScreenPath, http.MethodPost, ""},
		{remoteInputPath, http.MethodGet, ""},
		{"/api/v1/terminal/remote/other", http.MethodGet, ""},
	}
	for _, tc := range cases {
		if got := remotePermission(tc.path, tc.method); got != tc.want {
			t.Errorf("remotePermission(%q, %q) = %q, want %q", tc.path, tc.method, got, tc.want)
		}
	}
}

func TestRemoteClickBounds(t *testing.T) {
	geometry := displaySize{width: 1920, height: 1080}
	got, err := remoteClickArgs(1919, 1079, geometry)
	want := []string{"mousemove", "1919", "1079", "click", "1"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("valid click = (%v, %v), want (%v, nil)", got, err, want)
	}
	for _, point := range [][2]int{{-1, 0}, {0, -1}, {1920, 0}, {0, 1080}} {
		if _, err := remoteClickArgs(point[0], point[1], geometry); err == nil {
			t.Errorf("accepted out-of-bounds coordinate %v", point)
		}
	}
}

func TestRemoteDoubleClickIsOneBoundedCommand(t *testing.T) {
	previous := remoteGeometry
	remoteGeometry = func(context.Context) (displaySize, error) { return displaySize{800, 600}, nil }
	defer func() { remoteGeometry = previous }()
	args, err := remoteInputArgs(context.Background(), remoteInputRequest{Action: "double-click", X: 100, Y: 100})
	want := []string{"mousemove", "100", "100", "click", "--repeat", "2", "--delay", "100", "1"}
	if err != nil || !reflect.DeepEqual(args, want) {
		t.Fatalf("double click = %v, %v; want %v", args, err, want)
	}
	if _, err := remoteInputArgs(context.Background(), remoteInputRequest{Action: "double-click", X: 800, Y: 100}); err == nil {
		t.Fatal("double click accepted out-of-display coordinates")
	}
}

func TestRepeatedClicksAtSamePositionDoNotWaitForMovement(t *testing.T) {
	for _, tool := range []string{"xvfb-run", "xdotool", "timeout"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("X11 integration tools unavailable: " + tool)
		}
	}
	args, err := remoteClickArgs(100, 100, displaySize{800, 600})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	argv := append([]string{"-a", "sh", "-c", `timeout 1 xdotool "$@" && timeout 1 xdotool "$@"`, "--"}, args...)
	if output, err := exec.CommandContext(ctx, "xvfb-run", argv...).CombinedOutput(); err != nil {
		t.Fatalf("repeated same-position click failed: %v: %s", err, output)
	}
}

func TestRemoteInputArgumentsAreRestricted(t *testing.T) {
	ctx := context.Background()
	valid, err := remoteInputArgs(ctx, remoteInputRequest{Action: "key", Key: "ctrl+r"})
	if err != nil || !reflect.DeepEqual(valid, []string{"key", "--clearmodifiers", "ctrl+r"}) {
		t.Fatalf("valid key args = (%v, %v)", valid, err)
	}
	settings, err := remoteInputArgs(ctx, remoteInputRequest{Action: "key", Key: "ctrl+alt+s"})
	if err != nil || !reflect.DeepEqual(settings, []string{"key", "--clearmodifiers", "ctrl+alt+s"}) {
		t.Fatalf("settings shortcut args = (%v, %v)", settings, err)
	}
	for _, req := range []remoteInputRequest{
		{Action: "key", Key: "ctrl+alt+Delete"},
		{Action: "key", Key: "shell"},
		{Action: "scroll", Direction: "sideways", Amount: 2},
		{Action: "scroll", Direction: "down", Amount: 11},
		{Action: "run", Key: "xdotool"},
	} {
		if _, err := remoteInputArgs(ctx, req); err == nil {
			t.Errorf("accepted unsafe request %+v", req)
		}
	}
	got, err := remoteInputArgs(ctx, remoteInputRequest{Action: "scroll", Direction: "down", Amount: 3})
	want := []string{"click", "--repeat", "3", "--delay", "45", "5"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("scroll args = (%v, %v), want (%v, nil)", got, err, want)
	}
	for _, key := range []string{"a", "7", "ctrl+shift+super+alt+F12", "ctrl+bracketleft", "semicolon"} {
		if _, err := remoteInputArgs(ctx, remoteInputRequest{Action: "key", Key: key}); err != nil {
			t.Errorf("rejected safe key %q: %v", key, err)
		}
	}
}

func TestRemotePointerArgsAndSessionValidation(t *testing.T) {
	req := remoteInputRequest{Action: "pointer", Session: "session-123456789", Phase: "down", Button: 3, X: 799, Y: 599}
	got, err := remotePointerArgs(req, displaySize{800, 600})
	want := []string{"mousemove", "799", "599", "mousedown", "3"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("pointer args = %v, %v; want %v", got, err, want)
	}
	req.Modifiers = []string{"ctrl", "shift"}
	got, err = remotePointerArgs(req, displaySize{800, 600})
	if err != nil || !reflect.DeepEqual(got, []string{"mousemove", "799", "599", "keydown", "ctrl", "keydown", "shift", "mousedown", "3"}) {
		t.Fatalf("modified pointer down = %v, %v", got, err)
	}
	for _, mod := range []string{"ctrl", "alt", "shift", "super"} {
		if !allowedRemoteModifier(mod) {
			t.Errorf("valid modifier rejected: %s", mod)
		}
	}
	for _, mod := range []string{"Meta", "delete", "ctrl+alt"} {
		if allowedRemoteModifier(mod) {
			t.Errorf("invalid modifier accepted: %s", mod)
		}
	}
	for _, phase := range []string{"up", "release", "move"} {
		req.Phase = phase
		req.Modifiers = nil
		got, err = remotePointerArgs(req, displaySize{800, 600})
		if err != nil {
			t.Fatal(err)
		}
		if phase != "move" && !reflect.DeepEqual(got[len(got)-2:], []string{"mouseup", "3"}) {
			t.Errorf("%s args = %v", phase, got)
		}
	}
	for _, point := range [][2]int{{-1, 0}, {800, 0}, {0, 600}} {
		req.X, req.Y = point[0], point[1]
		if _, err := remotePointerArgs(req, displaySize{800, 600}); err == nil {
			t.Errorf("accepted point %v", point)
		}
	}
	for _, id := range []string{"short", "session with spaces", "session_123456789"} {
		if validPointerSession(id) {
			t.Errorf("accepted session %q", id)
		}
	}
}

func TestRemotePointerOwnershipAndFailureLease(t *testing.T) {
	inputLock.Lock()
	defer inputLock.Unlock()
	remoteActionLock.Lock()
	defer remoteActionLock.Unlock()
	oldGeometry, oldExec, oldOwner, oldHeld, oldTimer, oldLease := remoteGeometry, remoteInputExec, remotePointerOwner, remotePointerHeld, remotePointerTimer, remotePointerLease
	remoteGeometry = func(context.Context) (displaySize, error) { return displaySize{800, 600}, nil }
	calls := [][]string{}
	remoteInputExec = func(_ context.Context, args []string) ([]byte, error) {
		calls = append(calls, append([]string(nil), args...))
		return nil, nil
	}
	remotePointerOwner = ""
	remotePointerHeld = map[int]bool{}
	remotePointerTimer = nil
	t.Cleanup(func() {
		clearRemotePointerLease()
		remoteGeometry, remoteInputExec, remotePointerOwner, remotePointerHeld, remotePointerTimer, remotePointerLease = oldGeometry, oldExec, oldOwner, oldHeld, oldTimer, oldLease
	})
	base := remoteInputRequest{Action: "pointer", Session: "session-123456789", Button: 1, X: 10, Y: 20}
	invalidMods := base
	invalidMods.Phase = "down"
	invalidMods.Modifiers = []string{"Meta"}
	if err := (&service{}).remotePointerAction(context.Background(), invalidMods); err == nil {
		t.Fatal("accepted unknown pointer modifier")
	}
	base.Phase = "down"
	if err := (&service{}).remotePointerAction(context.Background(), base); err != nil {
		t.Fatal(err)
	}
	if remotePointerOwner != base.Session || !remotePointerHeld[1] || remotePointerTimer == nil {
		t.Fatal("down did not establish owner and lease")
	}
	duplicate := base
	duplicate.Button = 2
	if err := (&service{}).remotePointerAction(context.Background(), duplicate); err == nil {
		t.Fatal("accepted second held button")
	}
	other := base
	other.Session = "another-session-12345"
	other.Phase = "move"
	if err := (&service{}).remotePointerAction(context.Background(), other); err == nil {
		t.Fatal("competing session moved held pointer")
	}
	base.Phase = "up"
	base.X = 30
	if err := (&service{}).remotePointerAction(context.Background(), base); err != nil {
		t.Fatal(err)
	}
	if remotePointerOwner != "" || len(remotePointerHeld) != 0 || remotePointerTimer != nil {
		t.Fatal("up did not release owner and lease")
	}
	if !reflect.DeepEqual(calls[1], []string{"mousemove", "30", "20", "mouseup", "1"}) {
		t.Fatalf("up sequence = %v", calls[1])
	}
	base.Phase = "down"
	remoteInputExec = func(context.Context, []string) ([]byte, error) { return nil, fmt.Errorf("injected failure") }
	if err := (&service{}).remotePointerAction(context.Background(), base); err == nil {
		t.Fatal("expected injected command failure")
	}
	if len(remotePointerHeld) != 0 || remotePointerOwner != "" {
		t.Fatal("failed down left a held button")
	}
}

func TestRemotePointerLeaseExpiresAndReleaseIsIdempotent(t *testing.T) {
	inputLock.Lock()
	remoteActionLock.Lock()
	oldGeometry, oldExec, oldOwner, oldHeld, oldMods, oldTimer, oldLease, oldDuration := remoteGeometry, remoteInputExec, remotePointerOwner, remotePointerHeld, remotePointerModifiers, remotePointerTimer, remotePointerLease, remotePointerLeaseDuration
	locked := true
	defer func() {
		if locked {
			remoteActionLock.Unlock()
			inputLock.Unlock()
		}
	}()
	t.Cleanup(func() {
		inputLock.Lock()
		remoteActionLock.Lock()
		clearRemotePointerLease()
		remoteGeometry, remoteInputExec, remotePointerOwner, remotePointerHeld, remotePointerModifiers, remotePointerTimer, remotePointerLease, remotePointerLeaseDuration = oldGeometry, oldExec, oldOwner, oldHeld, oldMods, oldTimer, oldLease, oldDuration
		remoteActionLock.Unlock()
		inputLock.Unlock()
	})
	remoteGeometry = func(context.Context) (displaySize, error) { return displaySize{800, 600}, nil }
	remotePointerOwner = ""
	remotePointerHeld = map[int]bool{}
	remotePointerModifiers = nil
	remotePointerTimer = nil
	remotePointerLeaseDuration = 25 * time.Millisecond
	calls := [][]string{}
	remoteInputExec = func(_ context.Context, args []string) ([]byte, error) {
		calls = append(calls, append([]string(nil), args...))
		return nil, nil
	}
	req := remoteInputRequest{Action: "pointer", Session: "session-123456789", Phase: "down", Button: 1, X: 10, Y: 10, Modifiers: []string{"ctrl", "shift"}}
	if err := (&service{}).remotePointerAction(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	remoteActionLock.Unlock()
	inputLock.Unlock()
	locked = false
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		inputLock.Lock()
		remoteActionLock.Lock()
		expired := remotePointerOwner == "" && len(remotePointerHeld) == 0 && remotePointerTimer == nil
		remoteActionLock.Unlock()
		inputLock.Unlock()
		if expired {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	inputLock.Lock()
	remoteActionLock.Lock()
	locked = true
	if remotePointerOwner != "" || len(remotePointerHeld) != 0 {
		t.Fatal("lease did not clear held pointer")
	}
	foundRelease := false
	for _, args := range calls {
		if reflect.DeepEqual(args, []string{"mouseup", "1", "keyup", "--delay", "0", "ctrl", "shift"}) {
			foundRelease = true
		}
	}
	if !foundRelease {
		t.Fatalf("lease cleanup missing button/modifier up: %v", calls)
	}
	req.Phase = "release"
	req.Modifiers = nil
	if err := (&service{}).remotePointerAction(context.Background(), req); err != nil {
		t.Fatalf("idempotent release failed: %v", err)
	}
	remoteActionLock.Unlock()
	inputLock.Unlock()
	locked = false
}

func TestRemotePointerDragKeepsButtonHeldInXvfb(t *testing.T) {
	for _, tool := range []string{"xvfb-run", "xdotool", "xev"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("X11 integration tools unavailable: " + tool)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	script := `log=/tmp/remote-pointer-xev-$$.log; xev -event button -event mouse -geometry 200x200+10+10 >"$log" 2>&1 & p=$!; trap 'kill "$p" 2>/dev/null; wait "$p" 2>/dev/null; rm -f "$log"' EXIT; sleep .25; xdotool mousemove 50 50; xdotool mousemove 50 50 mousedown 1; xdotool mousemove 60 60; xdotool mousemove 60 60 mouseup 1; sleep .2; grep -q 'ButtonPress' "$log" && grep -q 'state 0x100' "$log" && grep -q 'ButtonRelease' "$log"`
	if out, err := exec.CommandContext(ctx, "xvfb-run", "-a", "sh", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("Xvfb drag sequence failed: %v: %s", err, out)
	}
}

func TestRemotePointerIsNotBlockedByScreenshotCapture(t *testing.T) {
	oldGeometry, oldCapture, oldLast := remoteGeometry, remoteCapture, remoteLastScreen
	oldExec, oldOwner, oldHeld, oldMods, oldTimer, oldLease := remoteInputExec, remotePointerOwner, remotePointerHeld, remotePointerModifiers, remotePointerTimer, remotePointerLease
	started, unblock := make(chan struct{}), make(chan struct{})
	var unblockOnce sync.Once
	unblockCapture := func() { unblockOnce.Do(func() { close(unblock) }) }
	t.Cleanup(func() {
		unblockCapture()
		remoteScreenLock.Lock()
		remoteGeometry, remoteCapture, remoteLastScreen = oldGeometry, oldCapture, oldLast
		remoteScreenLock.Unlock()
		inputLock.Lock()
		remoteActionLock.Lock()
		clearRemotePointerLease()
		remoteInputExec, remotePointerOwner, remotePointerHeld, remotePointerModifiers, remotePointerTimer, remotePointerLease = oldExec, oldOwner, oldHeld, oldMods, oldTimer, oldLease
		remoteActionLock.Unlock()
		inputLock.Unlock()
	})
	remoteGeometry = func(context.Context) (displaySize, error) { return displaySize{800, 600}, nil }
	remoteCapture = func(context.Context) ([]byte, error) { close(started); <-unblock; return []byte("jpeg"), nil }
	remoteLastScreen = time.Time{}
	remotePointerOwner = ""
	remotePointerHeld = map[int]bool{}
	remotePointerModifiers = nil
	remotePointerTimer = nil
	remoteInputExec = func(context.Context, []string) ([]byte, error) { return nil, nil }
	screenDone := make(chan struct{})
	go func() { callRemoteScreen(t, "terminal.input"); close(screenDone) }()
	<-started
	inputDone := make(chan error, 1)
	go func() {
		inputLock.Lock()
		defer inputLock.Unlock()
		remoteActionLock.Lock()
		defer remoteActionLock.Unlock()
		req := remoteInputRequest{Action: "pointer", Session: "session-123456789", Phase: "down", Button: 1, X: 10, Y: 10}
		if err := (&service{}).remotePointerAction(context.Background(), req); err != nil {
			inputDone <- err
			return
		}
		req.Phase = "up"
		inputDone <- (&service{}).remotePointerAction(context.Background(), req)
	}()
	select {
	case err := <-inputDone:
		if err != nil {
			unblockCapture()
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		unblockCapture()
		<-inputDone
		t.Fatal("pointer input waited for screenshot capture")
	}
	unblockCapture()
	<-screenDone
}

func TestRemoteScreenshotOutputBound(t *testing.T) {
	b := &limitedBuffer{limit: 4}
	if _, err := b.Write([]byte("jpeg")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write([]byte("x")); err == nil || !b.overflow {
		t.Fatal("oversized screenshot output was not rejected")
	}
}

func TestRemoteScreenHeadersAndJPEGLimit(t *testing.T) {
	oldGeometry, oldCapture, oldLast := remoteGeometry, remoteCapture, remoteLastScreen
	t.Cleanup(func() { remoteGeometry, remoteCapture, remoteLastScreen = oldGeometry, oldCapture, oldLast })
	remoteGeometry = func(context.Context) (displaySize, error) { return displaySize{2560, 1440}, nil }
	remoteCapture = func(context.Context) ([]byte, error) { return []byte("jpeg-fixture"), nil }
	remoteLastScreen = time.Time{}
	w := callRemoteScreen(t, "terminal.input")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/jpeg" || w.Body.String() != "jpeg-fixture" {
		t.Fatalf("screen response: status=%d type=%q body=%q", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}
	if w.Header().Get("X-Screen-Width") != "2560" || w.Header().Get("X-Screen-Height") != "1440" {
		t.Fatalf("screen dimensions = %sx%s", w.Header().Get("X-Screen-Width"), w.Header().Get("X-Screen-Height"))
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q", w.Header().Get("Cache-Control"))
	}

	remoteLastScreen = time.Time{}
	remoteCapture = func(context.Context) ([]byte, error) { return make([]byte, remoteMaxJPEG+1), nil }
	w = callRemoteScreen(t, "terminal.input")
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("oversize JPEG status = %d, want 503", w.Code)
	}
}

func TestRemoteScreenTimeoutAndPermission(t *testing.T) {
	oldGeometry, oldCapture, oldLast := remoteGeometry, remoteCapture, remoteLastScreen
	t.Cleanup(func() { remoteGeometry, remoteCapture, remoteLastScreen = oldGeometry, oldCapture, oldLast })
	remoteGeometry = func(context.Context) (displaySize, error) { return displaySize{1920, 1080}, nil }
	remoteCapture = func(ctx context.Context) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	remoteLastScreen = time.Time{}
	w := callRemoteScreen(t, "terminal.input")
	if w.Code != http.StatusGatewayTimeout {
		t.Fatalf("timeout status = %d, want 504", w.Code)
	}

	called := false
	remoteCapture = func(context.Context) ([]byte, error) { called = true; return []byte("jpeg"), nil }
	remoteLastScreen = time.Time{}
	w = callRemoteScreen(t, "terminal.manage")
	if w.Code != http.StatusForbidden || called {
		t.Fatalf("wrong permission status=%d captureCalled=%v", w.Code, called)
	}
}

func callRemoteScreen(t *testing.T, action string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	(&service{}).installRemoteHandlers(mux, true)
	req := httptest.NewRequest(http.MethodGet, remoteScreenPath, nil)
	req.Header.Set("X-Terminal-Expires", time.Now().Add(time.Minute).Format(time.RFC3339))
	req.Header.Set("X-Terminal-User", "user-id")
	req.Header.Set("X-Terminal-Gateway", "gateway-id")
	req.Header.Set("X-Terminal-Request-ID", "request-id")
	req.Header.Set("X-Terminal-Action", action)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

func TestRemoteScreenGeometryFailurePreventsCapture(t *testing.T) {
	oldGeometry, oldCapture, oldLast := remoteGeometry, remoteCapture, remoteLastScreen
	t.Cleanup(func() { remoteGeometry, remoteCapture, remoteLastScreen = oldGeometry, oldCapture, oldLast })
	remoteGeometry = func(context.Context) (displaySize, error) { return displaySize{}, fmt.Errorf("no display") }
	called := false
	remoteCapture = func(context.Context) ([]byte, error) { called = true; return []byte("jpeg"), nil }
	remoteLastScreen = time.Time{}
	w := callRemoteScreen(t, "terminal.input")
	if w.Code != http.StatusServiceUnavailable || called || !strings.Contains(w.Body.String(), "geometry") {
		t.Fatalf("geometry failure status=%d captureCalled=%v body=%q", w.Code, called, w.Body.String())
	}
}
