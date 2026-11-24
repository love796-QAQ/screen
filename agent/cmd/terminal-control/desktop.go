package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

const desktopPath = "/api/v1/terminal/remote/desktop"
const desktopBytesPerSecond = 8_000_000 / 8 // 8 Mbps (1 MB/s) of RFB payload, not 1 MiB/s.

var desktopSlot = make(chan struct{}, 1)
var desktopActive atomic.Bool
var desktopInputOwner string // protected by inputLock
var desktopEnvironment = remoteXEnvironment
var desktopExecutable = "x11vnc"
var desktopConnections sync.Map

type desktopLog struct{ data []byte }

func (b *desktopLog) Write(p []byte) (int, error) {
	n := len(p)
	space := 8192 - len(b.data)
	if space > 0 {
		b.data = append(b.data, p[:min(space, len(p))]...)
	}
	return n, nil
}

func stopAllDesktops() {
	desktopConnections.Range(func(key, value any) bool {
		_ = value.(*websocket.Conn).Close()
		key.(*desktopProcess).close()
		return true
	})
	select {
	case desktopSlot <- struct{}{}:
		<-desktopSlot
	case <-time.After(8 * time.Second):
		log.Print("desktop shutdown deadline exceeded")
	}
}

// Each authenticated WebSocket owns one x11vnc process bound to IPv4 loopback.
// Its input and output threads stay independent under frame backpressure.
// The process and temporary local listener exit with the WebSocket session.
type desktopProcess struct {
	conn net.Conn
	cmd  *exec.Cmd
	done chan struct{}
	once sync.Once
}

func startDesktopProcess(ctx context.Context) (*desktopProcess, []byte, error) {
	geometry, err := remoteGeometry(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("display unavailable")
	}
	width, height := geometry.width, geometry.height
	if width > 1920 || height > 1080 {
		ratio := min(float64(1920)/float64(width), float64(1080)/float64(height))
		width, height = max(1, int(float64(width)*ratio)), max(1, int(float64(height)*ratio))
	}
	reservation, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	address := reservation.Addr().String()
	port := fmt.Sprint(reservation.Addr().(*net.TCPAddr).Port)
	_ = reservation.Close()
	secret := make([]byte, 6)
	if _, err := rand.Read(secret); err != nil {
		return nil, nil, err
	}
	password := base64.RawStdEncoding.EncodeToString(secret)
	passwordFile, err := desktopPasswordFile(password)
	if err != nil {
		return nil, nil, err
	}
	defer passwordFile.Close()
	// Inetd/reverse clients predate LibVNCServer's threaded accept loop and
	// do not initialize its input thread correctly. Use a loopback-only accept.
	// noVNC sends Shift and lock keys explicitly. XKB must apply those states
	// once; x11vnc's modifier adjustment otherwise reverses Caps Lock case.
	args := []string{"-threads", "-localhost", "-listen", "127.0.0.1", "-q", "-o", "/dev/stderr", "-norc", "-rfbauth", "/proc/self/fd/3", "-once", "-display", ":0", "-auth", "/home/screen/.Xauthority", "-nolookup", "-no6", "-rfbport", port, "-nowf", "-repeat", "-nomodtweak", "-input", "KMBC", "-nosel", "-noprimary", "-scale", fmt.Sprintf("%dx%d", width, height)}
	cmd := exec.Command(desktopExecutable, args...)
	cmd.ExtraFiles = []*os.File{passwordFile}
	cmd.Env = desktopEnvironment()
	cleanEnv := make([]string, 0, len(cmd.Env)+1)
	for _, entry := range cmd.Env {
		if !strings.HasPrefix(entry, "WAYLAND_DISPLAY=") && !strings.HasPrefix(entry, "XDG_SESSION_TYPE=") {
			cleanEnv = append(cleanEnv, entry)
		}
	}
	cmd.Env = append(cleanEnv, "XDG_SESSION_TYPE=x11")
	// Explicit env DISPLAY also lets isolated tests supply their own X server.
	for i, arg := range args {
		if arg == "-display" && i+1 < len(args) {
			for _, env := range cmd.Env {
				if strings.HasPrefix(env, "DISPLAY=") {
					cmd.Args[i+2] = strings.TrimPrefix(env, "DISPLAY=")
				}
			}
		}
	}
	for i, arg := range args {
		if arg == "-auth" && i+1 < len(args) {
			for _, env := range cmd.Env {
				if strings.HasPrefix(env, "XAUTHORITY=") {
					cmd.Args[i+2] = strings.TrimPrefix(env, "XAUTHORITY=")
				}
			}
		}
	}
	stderr := &desktopLog{}
	cmd.Stdout, cmd.Stderr = io.Discard, stderr
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	var parent net.Conn
	for deadline := time.Now().Add(6 * time.Second); time.Now().Before(deadline); {
		select {
		case <-done:
			log.Printf("desktop startup: %s", string(stderr.data))
			return nil, nil, fmt.Errorf("desktop startup unavailable")
		default:
		}
		parent, err = net.DialTimeout("tcp4", address, 100*time.Millisecond)
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		_ = cmd.Process.Kill()
		<-done
		return nil, nil, fmt.Errorf("desktop startup unavailable")
	}
	p := &desktopProcess{conn: parent, cmd: cmd, done: done}
	_ = parent.SetReadDeadline(time.Now().Add(6 * time.Second))
	banner := make([]byte, 12)
	if _, err := io.ReadFull(parent, banner); err != nil || !strings.HasPrefix(string(banner), "RFB ") {
		p.close()
		log.Printf("desktop startup: %s", string(stderr.data))
		return nil, nil, fmt.Errorf("desktop startup unavailable")
	}
	if err := authenticateDesktop(parent, banner, password); err != nil {
		p.close()
		return nil, nil, fmt.Errorf("desktop authentication failed: %w", err)
	}
	_ = parent.SetReadDeadline(time.Time{})
	p.conn = desktopAuthenticatedRelay(parent)
	return p, banner, nil
}

func (p *desktopProcess) close() {
	p.once.Do(func() {
		// EOF lets x11vnc release its input state before a bounded forceful stop.
		_ = p.conn.Close()
		select {
		case <-p.done:
			return
		case <-time.After(700 * time.Millisecond):
		}
		_ = p.cmd.Process.Signal(os.Interrupt)
		select {
		case <-p.done:
			return
		case <-time.After(700 * time.Millisecond):
		}
		_ = p.cmd.Process.Kill()
		<-p.done
	})
}

func desktopSameOrigin(r *http.Request, internal bool) bool {
	if internal {
		return r.Header.Get("Origin") == ""
	}
	u, err := url.Parse(r.Header.Get("Origin"))
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return err == nil && u.User == nil && u.Scheme == scheme && u.Host == r.Host && u.Path == "" && u.RawQuery == "" && u.Fragment == "" && (r.Header.Get("Sec-Fetch-Site") == "" || r.Header.Get("Sec-Fetch-Site") == "same-origin")
}

func (s *service) installDesktopHandlers(mux *http.ServeMux, internal bool) {
	mux.HandleFunc(desktopPath, s.auth(internal, func(w http.ResponseWriter, r *http.Request) { s.desktop(w, r, internal) }))
	mux.HandleFunc(desktopPath+"/status", s.auth(internal, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", 405)
			return
		}
		_, err := exec.LookPath(desktopExecutable)
		jsonReply(w, map[string]bool{"available": err == nil, "active": desktopActive.Load()})
	}))
	mux.HandleFunc("/novnc/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", 405)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/novnc/")
		if name == "" || path.Clean(name) != name || strings.ContainsAny(name, "\\\x00") || strings.HasPrefix(name, "/") || strings.Contains(name, "..") {
			http.NotFound(w, r)
			return
		}
		data, err := webFiles.ReadFile("web/novnc/" + name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		kind := mime.TypeByExtension(path.Ext(name))
		if kind == "" {
			kind = "text/plain; charset=utf-8"
		}
		if path.Ext(name) == ".js" {
			kind = "text/javascript; charset=utf-8"
		}
		w.Header().Set("Content-Type", kind)
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(data)
	})
}

func (s *service) desktop(w http.ResponseWriter, r *http.Request, internal bool) {
	if r.Method != http.MethodGet || r.URL.RawQuery != "" || !websocket.IsWebSocketUpgrade(r) || !desktopSameOrigin(r, internal) {
		http.Error(w, "same-origin websocket upgrade required", 403)
		return
	}
	if _, err := exec.LookPath(desktopExecutable); err != nil {
		http.Error(w, "desktop component unavailable", 503)
		return
	}
	select {
	case desktopSlot <- struct{}{}:
		defer func() { <-desktopSlot }()
	default:
		http.Error(w, "desktop already in use", 409)
		return
	}
	inputLock.Lock()
	for _, protocol := range websocket.Subprotocols(r) {
		if session, ok := strings.CutPrefix(protocol, "screen-input."); ok && validPointerSession(session) {
			desktopInputOwner = session
			break
		}
	}
	desktopActive.Store(true)
	inputLock.Unlock()
	defer func() {
		inputLock.Lock()
		desktopInputOwner = ""
		desktopActive.Store(false)
		inputLock.Unlock()
	}()
	releaseAllRemotePointer()
	p, banner, err := startDesktopProcess(r.Context())
	if err != nil {
		http.Error(w, "desktop startup unavailable", 503)
		return
	}
	defer p.close()
	tracker := newDesktopInputTracker()
	defer func() {
		p.close()
		if err := tracker.release(); err != nil {
			log.Printf("remote desktop input cleanup: %v", err)
		}
	}()
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }, Subprotocols: []string{"binary"}, ReadBufferSize: 4096, WriteBufferSize: 32 * 1024, HandshakeTimeout: 8 * time.Second}
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	desktopConnections.Store(p, ws)
	defer desktopConnections.Delete(p)
	ws.SetReadLimit(1 << 20)
	_ = ws.SetReadDeadline(time.Now().Add(60 * time.Second))
	ws.SetPongHandler(func(string) error { return ws.SetReadDeadline(time.Now().Add(60 * time.Second)) })
	if err := ws.WriteMessage(websocket.BinaryMessage, banner); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() {
		defer func() { done <- struct{}{} }()
		for {
			kind, data, err := ws.ReadMessage()
			if err != nil {
				return
			}
			if kind != websocket.BinaryMessage {
				return
			}
			if err := tracker.feed(data); err != nil {
				log.Printf("remote desktop input rejected: %v", err)
				return
			}
			_ = ws.SetReadDeadline(time.Now().Add(60 * time.Second))
			_ = p.conn.SetWriteDeadline(time.Now().Add(8 * time.Second))
			if _, err = p.conn.Write(data); err != nil {
				return
			}
		}
	}()
	go func() {
		defer func() { done <- struct{}{} }()
		buffer := make([]byte, 32*1024)
		for {
			n, err := p.conn.Read(buffer)
			if err != nil {
				return
			}
			_ = ws.SetWriteDeadline(time.Now().Add(8 * time.Second))
			if err = ws.WriteMessage(websocket.BinaryMessage, buffer[:n]); err != nil {
				return
			}
			// Cap each active desktop at approximately 8 Mbps. RFB transmits
			// changed rectangles and the producer is backpressured, not queued.
			time.Sleep(time.Duration(n) * time.Second / desktopBytesPerSecond)
		}
	}()
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-done:
			_ = ws.Close()
			_ = p.conn.Close()
			<-done
			log.Print("remote desktop disconnected")
			return
		case <-r.Context().Done():
			_ = ws.Close()
			_ = p.conn.Close()
			<-done
			<-done
			return
		case <-ping.C:
			if err := ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(3*time.Second)); err != nil {
				_ = ws.Close()
				_ = p.conn.Close()
				<-done
				<-done
				return
			}
		}
	}
}
