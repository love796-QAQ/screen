package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func isolatedDesktop(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"Xvfb", "x11vnc", "xdpyinfo"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	display := fmt.Sprintf(":%d", 200+os.Getpid()%20000)
	x := exec.Command("Xvfb", display, "-screen", "0", "1280x720x24", "-nolisten", "tcp", "-ac")
	x.Stderr = io.Discard
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = x.Process.Kill(); _ = x.Wait() })
	ready := false
	for i := 0; i < 50; i++ {
		probe := exec.Command("xdpyinfo")
		probe.Env = append(os.Environ(), "DISPLAY="+display)
		if probe.Run() == nil {
			ready = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !ready {
		t.Fatal("isolated X display unavailable")
	}
	oldEnv, oldGeo, oldAuthDir := desktopEnvironment, remoteGeometry, desktopAuthDirectory
	desktopAuthDirectory = t.TempDir()
	desktopEnvironment = func() []string {
		return append(os.Environ(), "DISPLAY="+display, "XAUTHORITY=/dev/null")
	}
	remoteGeometry = func(context.Context) (displaySize, error) { return displaySize{1280, 720}, nil }
	t.Cleanup(func() { desktopEnvironment, remoteGeometry, desktopAuthDirectory = oldEnv, oldGeo, oldAuthDir })
}

func TestDesktopLoopbackAndLifecycle(t *testing.T) {
	isolatedDesktop(t)
	p, banner, err := startDesktopProcess(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	address := p.conn.RemoteAddr().(*net.TCPAddr)
	if !address.IP.IsLoopback() {
		t.Fatalf("VNC escaped loopback: %v", address)
	}
	interfaces, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range interfaces {
		ip, _, err := net.ParseCIDR(entry.String())
		if err != nil || ip.IsLoopback() || ip.To4() == nil {
			continue
		}
		endpoint := net.JoinHostPort(ip.String(), fmt.Sprint(address.Port))
		if conn, err := net.DialTimeout("tcp4", endpoint, 100*time.Millisecond); err == nil {
			conn.Close()
			t.Fatalf("VNC listener reachable beyond loopback: %s", endpoint)
		}
	}
	if string(banner) != "RFB 003.008\n" {
		t.Fatalf("invalid banner %q", banner)
	}
	_ = p.conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err = p.conn.Write(banner); err != nil {
		t.Fatal(err)
	}
	security := make([]byte, 2)
	if _, err = io.ReadFull(p.conn, security); err != nil {
		t.Fatal(err)
	}
	if security[0] != 1 || security[1] != 1 {
		t.Fatalf("unexpected socket-only auth %v", security)
	}
	_, _ = p.conn.Write([]byte{1})
	result := make([]byte, 4)
	if _, err = io.ReadFull(p.conn, result); err != nil {
		t.Fatal(err)
	}
	_, _ = p.conn.Write([]byte{1})
	init := make([]byte, 24)
	if _, err = io.ReadFull(p.conn, init); err != nil {
		t.Fatal(err)
	}
	if init[0] != 5 || init[1] != 0 || init[2] != 2 || init[3] != 208 {
		t.Fatalf("unexpected desktop size: %v", init[:4])
	}
	p.close()
	select {
	case <-p.done:
		if conn, err := net.DialTimeout("tcp4", address.String(), 100*time.Millisecond); err == nil {
			conn.Close()
			t.Fatal("VNC listener survived disconnect")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("desktop process survived disconnect")
	}
}

func TestDesktopOriginAndExclusiveSession(t *testing.T) {
	isolatedDesktop(t)
	server := httptest.NewServer((&service{}).handler(false))
	defer server.Close()
	u := "ws" + strings.TrimPrefix(server.URL, "http") + desktopPath
	dial := func(origin string) (*websocket.Conn, *http.Response, error) {
		h := http.Header{}
		h.Set("Origin", origin)
		return websocket.DefaultDialer.Dial(u, h)
	}
	bad, response, err := dial("http://evil.example")
	if bad != nil {
		bad.Close()
	}
	if err == nil || response.StatusCode != 403 {
		t.Fatal("cross-origin desktop accepted")
	}
	first, _, err := dial(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	_, banner, err := first.ReadMessage()
	if err != nil || string(banner) != "RFB 003.008\n" {
		t.Fatalf("websocket banner: %q %v", banner, err)
	}
	second, response, err := dial(server.URL)
	if second != nil {
		second.Close()
	}
	if err == nil || response.StatusCode != 409 {
		t.Fatal("competing desktop accepted")
	}
	first.Close()
	deadline := time.Now().Add(3 * time.Second)
	for desktopActive.Load() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if desktopActive.Load() {
		t.Fatal("desktop remained active after close")
	}
}

// Explicit opt-in fixture for Windows Playwright against a real Xvfb/x11vnc
// desktop. It never connects to a gateway or the user's business screen.
func TestDesktopBrowserFixture(t *testing.T) {
	if os.Getenv("SCREEN_DESKTOP_BROWSER_E2E") != "1" {
		t.Skip("manual browser fixture")
	}
	isolatedDesktop(t)
	mux := http.NewServeMux()
	s := &service{}
	message := exec.Command("xmessage", "-geometry", "700x400+40+40", "-buttons", "Close:0", "-default", "Close", "Lightweight remote desktop test\nMouse, keyboard and display share the current X session.\nPress Enter to close this test window.")
	message.Env = desktopEnvironment()
	if err := message.Start(); err != nil {
		t.Fatal(err)
	}
	messageDone := make(chan struct{})
	go func() { _ = message.Wait(); close(messageDone) }()
	t.Cleanup(func() { _ = message.Process.Kill(); <-messageDone })
	done := make(chan struct{})
	mux.HandleFunc("/__stop", func(w http.ResponseWriter, r *http.Request) { close(done); w.WriteHeader(200) })
	mux.HandleFunc("/__state", func(w http.ResponseWriter, r *http.Request) {
		alive := true
		select {
		case <-messageDone:
			alive = false
		default:
		}
		jsonReply(w, map[string]bool{"active": desktopActive.Load(), "testWindowAlive": alive})
	})
	mux.Handle("/", s.handler(false))
	ln, err := net.Listen("tcp", "127.0.0.1:18089")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: mux}
	go server.Serve(ln)
	defer server.Close()
	t.Log("desktop fixture http://127.0.0.1:18089")
	select {
	case <-done:
	case <-time.After(180 * time.Second):
		t.Fatal("browser fixture timed out")
	}
}
