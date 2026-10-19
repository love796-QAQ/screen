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
)

const (
	remoteScreenPath = "/api/v1/terminal/remote/screen"
	remoteInputPath  = "/api/v1/terminal/remote/input"
	remoteMaxJPEG    = 4 << 20
	remoteMaxWidth   = 1600
	remoteMaxHeight  = 900
)

var remoteActionLock sync.Mutex
var remoteLastScreen time.Time
var remoteLastAction time.Time
var remoteGeometry = displayGeometry
var remoteCapture = captureRemoteScreen

func remotePermission(path, method string) string {
	switch {
	case path == remoteScreenPath && method == http.MethodGet:
		return "terminal.input"
	case path == remoteInputPath && method == http.MethodPost:
		return "terminal.input"
	default:
		return ""
	}
}

func (s *service) installRemoteHandlers(mux *http.ServeMux, internal bool) {
	mux.HandleFunc(remoteScreenPath, s.auth(internal, s.remoteScreen))
	mux.HandleFunc(remoteInputPath, s.auth(internal, s.remoteInput))
}

func (s *service) remoteScreen(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	remoteActionLock.Lock()
	defer remoteActionLock.Unlock()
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
	Action    string `json:"action"`
	X         int    `json:"x"`
	Y         int    `json:"y"`
	Direction string `json:"direction"`
	Amount    int    `json:"amount"`
	Key       string `json:"key"`
}

func (s *service) remoteInput(w http.ResponseWriter, r *http.Request) {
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
	if !remoteRateAllowed(&remoteLastAction, 80*time.Millisecond) {
		http.Error(w, "remote action rate limited", http.StatusTooManyRequests)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	args, err := remoteInputArgs(ctx, req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	cmd := exec.CommandContext(ctx, "xdotool", args...)
	cmd.Env = remoteXEnvironment()
	if output, err := cmd.CombinedOutput(); err != nil {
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

func remoteInputArgs(ctx context.Context, req remoteInputRequest) ([]string, error) {
	switch req.Action {
	case "click":
		geometry, err := displayGeometry(ctx)
		if err != nil {
			return nil, fmt.Errorf("display geometry unavailable")
		}
		return remoteClickArgs(req.X, req.Y, geometry)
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
		if !remoteAllowedKeys[req.Key] {
			return nil, fmt.Errorf("key not allowed")
		}
		return []string{"key", "--clearmodifiers", req.Key}, nil
	default:
		return nil, fmt.Errorf("action not allowed")
	}
}

func remoteClickArgs(x, y int, geometry displaySize) ([]string, error) {
	if x < 0 || y < 0 || x >= geometry.width || y >= geometry.height {
		return nil, fmt.Errorf("coordinates outside display")
	}
	return []string{"mousemove", "--sync", strconv.Itoa(x), strconv.Itoa(y), "click", "1"}, nil
}

var remoteAllowedKeys = map[string]bool{
	"Return": true, "Escape": true, "Tab": true, "BackSpace": true, "Delete": true,
	"space": true, "Left": true, "Right": true, "Up": true, "Down": true,
	"Home": true, "End": true, "Page_Up": true, "Page_Down": true,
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
