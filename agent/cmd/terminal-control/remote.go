package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	remoteScreenPath        = "/api/v1/terminal/remote/screen"
	remoteInputPath         = "/api/v1/terminal/remote/input"
	remoteKeyboardStatePath = "/api/v1/terminal/remote/keyboard-state"
	remoteMaxJPEG           = 4 << 20
	remoteMaxWidth          = 1600
	remoteMaxHeight         = 900
)

var remoteActionLock sync.Mutex
var remoteScreenLock sync.Mutex
var remoteLastScreen time.Time
var remoteActionTokens = 120.0
var remoteActionTokenTime = time.Now()
var remoteGeometry = displayGeometry
var remoteCapture = captureRemoteScreen
var remoteInputExec = runRemoteInput
var remotePointerOwner string
var remotePointerHeld = map[int]bool{}
var remotePointerModifiers []string
var remotePointerTimer *time.Timer
var remotePointerLease uint64

var remotePointerLeaseDuration = 5 * time.Second

func remotePermission(path, method string) string {
	switch {
	case (path == remoteScreenPath || path == remoteInputStreamPath || path == remoteKeyboardStatePath || path == desktopPath || path == desktopPath+"/status") && method == http.MethodGet:
		return "terminal.input"
	case path == remoteInputPath && method == http.MethodPost:
		return "terminal.input"
	default:
		return ""
	}
}

func (s *service) installRemoteHandlers(mux *http.ServeMux, internal bool) {
	s.installDesktopHandlers(mux, internal)
	mux.HandleFunc(remoteInputStreamPath, s.auth(internal, func(w http.ResponseWriter, r *http.Request) { s.remoteInputStream(w, r, internal) }))
	mux.HandleFunc(remoteScreenPath, s.auth(internal, s.remoteScreen))
	mux.HandleFunc(remoteInputPath, s.auth(internal, s.remoteInput))
	mux.HandleFunc(remoteKeyboardStatePath, s.auth(internal, remoteKeyboardState))
}

func (s *service) remoteScreen(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	remoteScreenLock.Lock()
	defer remoteScreenLock.Unlock()
	if !remoteRateAllowed(&remoteLastScreen, 500*time.Millisecond) {
		http.Error(w, "screen refresh rate limited", http.StatusTooManyRequests)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	geometry, err := remoteGeometry(ctx)
	if err != nil {
		if ctx.Err() != nil {
			http.Error(w, "screen capture timed out", http.StatusGatewayTimeout)
		} else {
			http.Error(w, "display geometry unavailable", http.StatusServiceUnavailable)
		}
		return
	}
	jpeg, err := remoteCapture(ctx)
	if err != nil || len(jpeg) == 0 || len(jpeg) > remoteMaxJPEG {
		if ctx.Err() != nil {
			http.Error(w, "screen capture timed out", http.StatusGatewayTimeout)
		} else {
			http.Error(w, "screen capture unavailable", http.StatusServiceUnavailable)
		}
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Screen-Width", strconv.Itoa(geometry.width))
	w.Header().Set("X-Screen-Height", strconv.Itoa(geometry.height))
	w.Header().Set("Content-Length", strconv.Itoa(len(jpeg)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(jpeg)
}

func captureRemoteScreen(ctx context.Context) ([]byte, error) {
	// ImageMagick's import is a fixed screenshot operation; no request data is
	// interpolated into command arguments. Resize before JPEG encoding to cap
	// both CPU work and response resolution.
	cmd := exec.CommandContext(ctx, "import", "-window", "root", "-resize", "1600x900>", "-quality", "75", "jpeg:-")
	cmd.Env = remoteXEnvironment()
	var out limitedBuffer
	out.limit = remoteMaxJPEG
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil || out.overflow {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("screenshot exceeds size limit")
	}
	return out.buf.Bytes(), nil
}

type limitedBuffer struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.limit {
		b.overflow = true
		return 0, fmt.Errorf("output exceeds limit")
	}
	return b.buf.Write(p)
}

type remoteInputRequest struct {
	Action    string   `json:"action"`
	X         int      `json:"x"`
	Y         int      `json:"y"`
	Direction string   `json:"direction"`
	Amount    int      `json:"amount"`
	Key       string   `json:"key"`
	Session   string   `json:"session"`
	Phase     string   `json:"phase"`
	Button    int      `json:"button"`
	Modifiers []string `json:"modifiers"`
	CapsLock  *bool    `json:"capsLock,omitempty"`
}

func (s *service) remoteInput(w http.ResponseWriter, r *http.Request) {
	if desktopActive.Load() {
		http.Error(w, "realtime desktop owns input", http.StatusConflict)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req remoteInputRequest
	if decodeJSON(w, r, &req) != nil {
		return
	}
	inputLock.Lock()
	defer inputLock.Unlock()
	remoteActionLock.Lock()
	defer remoteActionLock.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if desktopActive.Load() {
		http.Error(w, "realtime desktop owns input", http.StatusConflict)
		return
	}
	if remoteStreamOwner != "" {
		http.Error(w, "screenshot input stream owns input", http.StatusConflict)
		return
	}
	if req.Action != "pointer" {
		if remotePointerOwner != "" && req.Session != remotePointerOwner {
			http.Error(w, "pointer owned by active session", http.StatusConflict)
			return
		}
		if !remoteInputRateAllowed() {
			http.Error(w, "remote action rate limited", http.StatusTooManyRequests)
			return
		}
	}
	if req.Action == "pointer" {
		if err := s.remotePointerAction(ctx, req); err != nil {
			status := http.StatusBadRequest
			if strings.Contains(err.Error(), "rate limited") {
				status = http.StatusTooManyRequests
			}
			if strings.Contains(err.Error(), "owned by another") {
				status = http.StatusConflict
			}
			if strings.Contains(err.Error(), "unavailable") || strings.Contains(err.Error(), "geometry") {
				status = http.StatusServiceUnavailable
			}
			http.Error(w, err.Error(), status)
			return
		}
		jsonReply(w, map[string]bool{"sent": true})
		return
	}
	args, err := remoteInputArgs(ctx, req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if output, err := remoteInputExec(ctx, args); err != nil {
		if ctx.Err() != nil {
			http.Error(w, "remote action timed out", http.StatusGatewayTimeout)
		} else {
			_ = output
			http.Error(w, "remote action unavailable", http.StatusServiceUnavailable)
		}
		return
	}
	jsonReply(w, map[string]bool{"sent": true})
}

func runRemoteInput(ctx context.Context, args []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "xdotool", args...)
	cmd.Env = remoteXEnvironment()
	return cmd.CombinedOutput()
}

func (s *service) remotePointerAction(ctx context.Context, req remoteInputRequest) error {
	if !validPointerSession(req.Session) || (req.Phase != "move" && req.Phase != "down" && req.Phase != "up" && req.Phase != "release") || req.Button < 1 || req.Button > 3 {
		return fmt.Errorf("invalid pointer action")
	}
	if req.Phase != "down" && len(req.Modifiers) != 0 {
		return fmt.Errorf("modifiers are only valid on down")
	}
	if req.Phase == "down" {
		seen := map[string]bool{}
		for _, mod := range req.Modifiers {
			if !allowedRemoteModifier(mod) || seen[mod] {
				return fmt.Errorf("invalid pointer modifiers")
			}
			seen[mod] = true
		}
	}
	var geometry displaySize
	if req.Phase != "release" {
		var err error
		geometry, err = remotePointerGeometry(ctx, req.Phase)
		if err != nil {
			return fmt.Errorf("display geometry unavailable")
		}
		if _, err := remotePointerArgs(req, geometry); err != nil {
			return err
		}
	}
	if remotePointerOwner != "" && remotePointerOwner != req.Session {
		return fmt.Errorf("pointer owned by another session")
	}
	if req.Phase == "down" && len(remotePointerHeld) > 0 {
		return fmt.Errorf("button already down")
	}
	if (req.Phase == "up" || req.Phase == "release") && len(remotePointerHeld) == 0 && remotePointerOwner == "" {
		return nil // pagehide and cancellation releases are intentionally idempotent
	}
	if req.Phase == "up" && !remotePointerHeld[req.Button] {
		return nil
	}
	if req.Phase == "move" || req.Phase == "down" {
		if !remoteInputRateAllowed() {
			return fmt.Errorf("remote action rate limited")
		}
	}
	if req.Phase == "release" {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		err := remotePointerReleaseOwned(cleanupCtx)
		cancel()
		if err != nil {
			refreshRemotePointerLease(req.Session)
			return fmt.Errorf("remote pointer unavailable")
		}
		clearRemotePointerLease()
		return nil
	}
	var args []string
	args, _ = remotePointerArgs(req, geometry)
	if _, err := remoteInputExec(ctx, args); err != nil {
		// A failed command can have reached X before the client observed the error.
		if req.Phase == "down" {
			remotePointerCleanup([]int{req.Button})
			remotePointerCleanupKeys(req.Modifiers)
		}
		if remotePointerOwner == req.Session {
			buttons := make([]int, 0, len(remotePointerHeld))
			for button := range remotePointerHeld {
				buttons = append(buttons, button)
			}
			remotePointerCleanup(buttons)
			remotePointerHeld = map[int]bool{}
			remotePointerCleanupKeys(remotePointerModifiers)
			remotePointerModifiers = nil
			clearRemotePointerLease()
		}
		return fmt.Errorf("remote pointer unavailable")
	}
	switch req.Phase {
	case "down":
		remotePointerOwner = req.Session
		remotePointerHeld[req.Button] = true
		remotePointerModifiers = append([]string(nil), req.Modifiers...)
		refreshRemotePointerLease(req.Session)
	case "move":
		if remotePointerOwner == req.Session && len(remotePointerHeld) > 0 {
			refreshRemotePointerLease(req.Session)
		}
	case "up":
		delete(remotePointerHeld, req.Button)
		if len(remotePointerHeld) == 0 {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), time.Second)
			err := remotePointerReleaseOwned(cleanupCtx)
			cancel()
			if err != nil {
				refreshRemotePointerLease(req.Session)
				return fmt.Errorf("remote pointer unavailable")
			}
			clearRemotePointerLease()
		} else {
			refreshRemotePointerLease(req.Session)
		}
	}
	return nil
}

func validPointerSession(s string) bool {
	if len(s) < 16 || len(s) > 80 {
		return false
	}
	for _, r := range s {
		if !(unicode.IsLetter(r) && r <= unicode.MaxASCII || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}

func remotePointerArgs(req remoteInputRequest, geometry displaySize) ([]string, error) {
	if req.Phase != "release" {
		if _, err := remoteClickArgs(req.X, req.Y, geometry); err != nil {
			return nil, err
		}
	}
	args := []string{"mousemove", strconv.Itoa(req.X), strconv.Itoa(req.Y)}
	switch req.Phase {
	case "move":
		return args, nil
	case "down":
		for _, mod := range req.Modifiers {
			args = append(args, "keydown", mod)
		}
		return append(args, "mousedown", strconv.Itoa(req.Button)), nil
	case "up":
		return append(args, "mouseup", strconv.Itoa(req.Button)), nil
	case "release":
		return []string{"mouseup", strconv.Itoa(req.Button)}, nil
	default:
		return nil, fmt.Errorf("invalid pointer phase")
	}
}

func refreshRemotePointerLease(owner string) {
	if remotePointerTimer != nil {
		remotePointerTimer.Stop()
	}
	remotePointerLease++
	lease := remotePointerLease
	remotePointerTimer = time.AfterFunc(remotePointerLeaseDuration, func() {
		inputLock.Lock()
		defer inputLock.Unlock()
		remoteActionLock.Lock()
		defer remoteActionLock.Unlock()
		if lease != remotePointerLease || owner != remotePointerOwner {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		if err := remotePointerReleaseOwned(ctx); err != nil {
			cancel()
			refreshRemotePointerLease(owner)
			return
		}
		cancel()
		remotePointerOwner = ""
		remotePointerTimer = nil
		remotePointerLease++
	})
}

func remotePointerCleanup(buttons []int) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if args := remoteInputReleaseArgs(buttons, nil); len(args) > 0 {
		_, _ = remoteInputExec(ctx, args)
	}
}

func remotePointerCleanupKeys(modifiers []string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	keys := make([]string, 0, len(modifiers))
	for _, mod := range modifiers {
		if remoteKeyboardHeld[mod] {
			continue
		}
		keys = append(keys, mod)
	}
	if args := remoteInputReleaseArgs(nil, keys); len(args) > 0 {
		_, _ = remoteInputExec(ctx, args)
	}
}

func remotePointerReleaseOwned(ctx context.Context) error {
	buttons := make([]int, 0, len(remotePointerHeld))
	for button := range remotePointerHeld {
		buttons = append(buttons, button)
	}
	keys := make([]string, 0, len(remotePointerModifiers))
	for _, mod := range remotePointerModifiers {
		if remoteKeyboardHeld[mod] { // A physical modifier can outlive a pointer gesture.
			continue
		}
		keys = append(keys, mod)
	}
	if args := remoteInputReleaseArgs(buttons, keys); len(args) > 0 {
		if _, err := remoteInputExec(ctx, args); err != nil {
			return err
		}
	}
	clear(remotePointerHeld)
	remotePointerModifiers = nil
	return nil
}

func allowedRemoteModifier(mod string) bool {
	return mod == "ctrl" || mod == "alt" || mod == "shift" || mod == "super"
}

// releaseAllRemotePointer is used during graceful shutdown to clear only input
// state owned by this remote-control handler.
func releaseAllRemotePointer() {
	stopRemoteInputStreams()
	inputLock.Lock()
	defer inputLock.Unlock()
	remoteActionLock.Lock()
	defer remoteActionLock.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	err := remotePointerReleaseOwned(ctx)
	keyErr := releaseRemoteKeyboard(ctx)
	cancel()
	if err != nil || keyErr != nil {
		return
	}
	clearRemotePointerLease()
}

func clearRemotePointerLease() {
	if remotePointerTimer != nil {
		remotePointerTimer.Stop()
	}
	remotePointerTimer = nil
	remotePointerOwner = ""
	remotePointerLease++
}

func remoteInputArgs(ctx context.Context, req remoteInputRequest) ([]string, error) {
	switch req.Action {
	case "click", "double-click":
		geometry, err := remoteGeometry(ctx)
		if err != nil {
			return nil, fmt.Errorf("display geometry unavailable")
		}
		args, err := remoteClickArgs(req.X, req.Y, geometry)
		if err == nil && req.Action == "double-click" {
			args = append(args[:len(args)-1], "--repeat", "2", "--delay", "100", "1")
		}
		return args, err
	case "scroll":
		if req.Amount < 1 || req.Amount > 10 || (req.Direction != "up" && req.Direction != "down") {
			return nil, fmt.Errorf("invalid scroll")
		}
		button := "5"
		if req.Direction == "up" {
			button = "4"
		}
		args := []string{"click", "--repeat", strconv.Itoa(req.Amount), "--delay", "45", button}
		return args, nil
	case "key":
		if !allowedRemoteKey(req.Key) {
			return nil, fmt.Errorf("key not allowed")
		}
		return []string{"key", "--clearmodifiers", req.Key}, nil
	default:
		return nil, fmt.Errorf("action not allowed")
	}
}

func allowedRemoteKey(key string) bool {
	if remoteAllowedKeys[key] {
		return true
	}
	parts := strings.Split(key, "+")
	if len(parts) == 0 || len(parts) > 5 {
		return false
	}
	mods := map[string]bool{}
	for _, m := range parts[:len(parts)-1] {
		if (m != "ctrl" && m != "alt" && m != "shift" && m != "super") || mods[m] {
			return false
		}
		mods[m] = true
	}
	base := parts[len(parts)-1]
	if len(parts) == 1 { // Keep existing explicitly allowed chords while permitting safe complete keys.
		if remoteAllowedKeys[base] {
			return true
		}
	}
	if len(base) == 1 && (base[0] >= 'a' && base[0] <= 'z' || base[0] >= 'A' && base[0] <= 'Z' || base[0] >= '0' && base[0] <= '9') {
		return true
	}
	if strings.HasPrefix(base, "F") {
		n, e := strconv.Atoi(strings.TrimPrefix(base, "F"))
		if e == nil && n >= 1 && n <= 12 {
			return true
		}
	}
	if map[string]bool{"Return": true, "Escape": true, "Tab": true, "BackSpace": true, "space": true, "Left": true, "Right": true, "Up": true, "Down": true, "Home": true, "End": true, "Page_Up": true, "Page_Down": true, "Insert": true, "minus": true, "equal": true, "bracketleft": true, "bracketright": true, "backslash": true, "semicolon": true, "apostrophe": true, "grave": true, "comma": true, "period": true, "slash": true, "exclam": true, "quotedbl": true, "numbersign": true, "dollar": true, "percent": true, "ampersand": true, "parenleft": true, "parenright": true, "asterisk": true, "plus": true, "colon": true, "less": true, "greater": true, "question": true, "at": true, "asciicircum": true, "underscore": true, "braceleft": true, "bar": true, "braceright": true, "asciitilde": true}[base] {
		return true
	}
	return false
}

func remoteClickArgs(x, y int, geometry displaySize) ([]string, error) {
	if x < 0 || y < 0 || x >= geometry.width || y >= geometry.height {
		return nil, fmt.Errorf("coordinates outside display")
	}
	// --sync waits for a movement event, which may never arrive when the pointer
	// is already at (x,y). X11 orders the move and click in this command itself.
	return []string{"mousemove", strconv.Itoa(x), strconv.Itoa(y), "click", "1"}, nil
}

var remoteAllowedKeys = map[string]bool{
	"Return": true, "Escape": true, "Tab": true, "BackSpace": true, "Delete": true,
	"space": true, "Left": true, "Right": true, "Up": true, "Down": true,
	"Home": true, "End": true, "Page_Up": true, "Page_Down": true,
	"Caps_Lock": true, "Num_Lock": true, "Scroll_Lock": true,
	"Print": true, "Pause": true, "Menu": true,
	"KP_Insert": true, "KP_End": true, "KP_Down": true, "KP_Next": true,
	"KP_Left": true, "KP_Begin": true, "KP_Right": true, "KP_Home": true,
	"KP_Up": true, "KP_Prior": true, "KP_Delete": true,
	"KP_Divide": true, "KP_Multiply": true, "KP_Subtract": true, "KP_Add": true,
	"KP_Enter": true, "KP_Equal": true, "KP_Separator": true,
	"F5": true, "ctrl+r": true, "ctrl+l": true, "ctrl+alt+s": true,
}

type displaySize struct{ width, height int }

func displayGeometry(ctx context.Context) (displaySize, error) {
	geometryCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(geometryCtx, "xdotool", "getdisplaygeometry")
	cmd.Env = remoteXEnvironment()
	out, err := cmd.Output()
	if err != nil {
		return displaySize{}, err
	}
	fields := strings.Fields(string(out))
	if len(fields) != 2 {
		return displaySize{}, fmt.Errorf("invalid display geometry")
	}
	w, e1 := strconv.Atoi(fields[0])
	h, e2 := strconv.Atoi(fields[1])
	if e1 != nil || e2 != nil || w < 1 || h < 1 || w > 32768 || h > 32768 {
		return displaySize{}, fmt.Errorf("invalid display geometry")
	}
	return displaySize{width: w, height: h}, nil
}

func remoteXEnvironment() []string {
	env := os.Environ()
	return append(env, "DISPLAY=:0", "XAUTHORITY=/home/screen/.Xauthority")
}

func remoteRateAllowed(last *time.Time, interval time.Duration) bool {
	now := time.Now()
	if now.Sub(*last) < interval {
		return false
	}
	*last = now
	return true
}

// remoteInputRateAllowed permits ordinary typing and wheel streams while still
// bounding command volume. The request lock serializes access to this bucket.
func remoteInputRateAllowed() bool {
	now := time.Now()
	elapsed := now.Sub(remoteActionTokenTime).Seconds()
	if elapsed > 0 {
		remoteActionTokens += elapsed * 60
		if remoteActionTokens > 120 {
			remoteActionTokens = 120
		}
		remoteActionTokenTime = now
	}
	if remoteActionTokens < 1 {
		return false
	}
	remoteActionTokens--
	return true
}
