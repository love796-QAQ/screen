package main

import (
	"context"
	"encoding/binary"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Abrupt RFB peer loss must not leave XTEST keys or mouse buttons held.
func TestDesktopDisconnectReleasesHeldInput(t *testing.T) {
	for _, tool := range []string{"xev", "xdotool"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	isolatedDesktop(t)
	log, err := os.CreateTemp("", "desktop-release-*.log")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(log.Name())
	xev := exec.Command("xev", "-event", "button", "-event", "keyboard", "-geometry", "300x200+30+30")
	xev.Env = desktopEnvironment()
	xev.Stdout, xev.Stderr = log, log
	if err := xev.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = xev.Process.Kill(); _ = xev.Wait(); _ = log.Close() })
	var window string
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		search := exec.Command("xdotool", "search", "--onlyvisible", "--name", ".")
		search.Env = desktopEnvironment()
		out, _ := search.Output()
		if lines := strings.Fields(string(out)); len(lines) > 0 {
			window = lines[0]
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if window == "" {
		t.Fatal("xev window did not appear")
	}
	focus := exec.Command("xdotool", "windowfocus", "--sync", window, "mousemove", "50", "50")
	focus.Env = desktopEnvironment()
	if out, err := focus.CombinedOutput(); err != nil {
		t.Fatalf("focus xev window: %v: %s", err, out)
	}
	time.Sleep(100 * time.Millisecond)

	p, banner, err := startDesktopProcess(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	tracker := newDesktopInputTracker()
	defer func() { p.close(); _ = tracker.release() }()
	feedAndWrite := func(data []byte) error {
		if err := tracker.feed(data); err != nil {
			return err
		}
		_, err := p.conn.Write(data)
		return err
	}
	if err := tracker.feed(banner); err != nil {
		t.Fatal(err)
	}
	if _, err := p.conn.Write(banner); err != nil {
		p.close()
		t.Fatal(err)
	}
	security := make([]byte, 2)
	if _, err := io.ReadFull(p.conn, security); err != nil {
		p.close()
		t.Fatal(err)
	}
	if security[0] != 1 || security[1] != 1 {
		p.close()
		t.Fatalf("unexpected RFB security types %v", security)
	}
	if err := feedAndWrite([]byte{1}); err != nil {
		p.close()
		t.Fatal(err)
	}
	result := make([]byte, 4)
	if _, err := io.ReadFull(p.conn, result); err != nil {
		p.close()
		t.Fatal(err)
	}
	if binary.BigEndian.Uint32(result) != 0 {
		p.close()
		t.Fatalf("RFB auth failed: %v", result)
	}
	if err := feedAndWrite([]byte{1}); err != nil {
		p.close()
		t.Fatal(err)
	}
	serverInit := make([]byte, 24)
	if _, err := io.ReadFull(p.conn, serverInit); err != nil {
		p.close()
		t.Fatal(err)
	}
	name := make([]byte, binary.BigEndian.Uint32(serverInit[20:24]))
	if _, err := io.ReadFull(p.conn, name); err != nil {
		p.close()
		t.Fatal(err)
	}
	refocus := exec.Command("xdotool", "windowfocus", "--sync", window)
	refocus.Env = desktopEnvironment()
	if out, err := refocus.CombinedOutput(); err != nil {
		p.close()
		t.Fatalf("refocus xev window: %v: %s", err, out)
	}

	// Move inside xev's window, press left mouse, then the "a" keysym. These are
	// complete RFB client messages; closing the socket below sends no key-up.
	pointerDown := []byte{5, 1, 0, 50, 0, 50}
	keyDown := []byte{4, 1, 0, 0, 0, 0, 0, 0x61}
	if err := feedAndWrite(pointerDown); err != nil {
		p.close()
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if err := feedAndWrite(keyDown); err != nil {
		p.close()
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	_ = p.conn.Close() // abrupt client disconnect, without matching release packets
	select {
	case <-p.done:
	case <-time.After(3 * time.Second):
		p.close()
		t.Fatal("x11vnc did not exit after RFB disconnect")
	}
	if err := tracker.release(); err != nil {
		t.Fatalf("release tracked input after x11vnc exit: %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	_ = log.Sync()
	_, _ = log.Seek(0, io.SeekStart)
	data, err := io.ReadAll(log)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, "ButtonPress event") || !strings.Contains(text, "KeyPress event") {
		t.Fatalf("xev did not observe injected press events:\n%s", text)
	}
	if !strings.Contains(text, "ButtonRelease event") || !strings.Contains(text, "KeyRelease event") {
		t.Fatalf("abrupt RFB disconnect left held input without matching releases:\n%s", text)
	}
}

func TestDesktopInputWhileFrameOutputBlocked(t *testing.T) {
	for _, tool := range []string{"xev", "xdotool", "stdbuf"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	isolatedDesktop(t)
	log, err := os.CreateTemp("", "desktop-release-*.log")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(log.Name())
	xev := exec.Command("stdbuf", "-oL", "xev", "-event", "button", "-event", "keyboard", "-geometry", "300x200+30+30")
	xev.Env = desktopEnvironment()
	xev.Stdout, xev.Stderr = log, log
	if err := xev.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = xev.Process.Kill(); _ = xev.Wait(); _ = log.Close() })
	var window string
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		search := exec.Command("xdotool", "search", "--onlyvisible", "--name", ".")
		search.Env = desktopEnvironment()
		out, _ := search.Output()
		if lines := strings.Fields(string(out)); len(lines) > 0 {
			window = lines[0]
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if window == "" {
		t.Fatal("xev window did not appear")
	}
	focus := exec.Command("xdotool", "windowfocus", "--sync", window, "mousemove", "50", "50")
	focus.Env = desktopEnvironment()
	if out, err := focus.CombinedOutput(); err != nil {
		t.Fatalf("focus xev window: %v: %s", err, out)
	}
	time.Sleep(100 * time.Millisecond)

	p, banner, err := startDesktopProcess(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	tracker := newDesktopInputTracker()
	defer func() { p.close(); _ = tracker.release() }()
	feedAndWrite := func(data []byte) error {
		if err := tracker.feed(data); err != nil {
			return err
		}
		_, err := p.conn.Write(data)
		return err
	}
	if err := tracker.feed(banner); err != nil {
		t.Fatal(err)
	}
	if _, err := p.conn.Write(banner); err != nil {
		p.close()
		t.Fatal(err)
	}
	security := make([]byte, 2)
	if _, err := io.ReadFull(p.conn, security); err != nil {
		p.close()
		t.Fatal(err)
	}
	if security[0] != 1 || security[1] != 1 {
		p.close()
		t.Fatalf("unexpected RFB security types %v", security)
	}
	if err := feedAndWrite([]byte{1}); err != nil {
		p.close()
		t.Fatal(err)
	}
	result := make([]byte, 4)
	if _, err := io.ReadFull(p.conn, result); err != nil {
		p.close()
		t.Fatal(err)
	}
	if binary.BigEndian.Uint32(result) != 0 {
		p.close()
		t.Fatalf("RFB auth failed: %v", result)
	}
	if err := feedAndWrite([]byte{1}); err != nil {
		p.close()
		t.Fatal(err)
	}
	serverInit := make([]byte, 24)
	if _, err := io.ReadFull(p.conn, serverInit); err != nil {
		p.close()
		t.Fatal(err)
	}
	name := make([]byte, binary.BigEndian.Uint32(serverInit[20:24]))
	if _, err := io.ReadFull(p.conn, name); err != nil {
		p.close()
		t.Fatal(err)
	}
	refocus := exec.Command("xdotool", "windowfocus", "--sync", window)
	refocus.Env = desktopEnvironment()
	if out, err := refocus.CombinedOutput(); err != nil {
		p.close()
		t.Fatalf("refocus xev window: %v: %s", err, out)
	}

	if conn, ok := p.conn.(interface{ SetReadBuffer(int) error }); ok {
		if err := conn.SetReadBuffer(4096); err != nil {
			t.Fatal(err)
		}
	}
	// Request a raw full frame but stop draining it. The frame exceeds the
	// socket buffer, reproducing a slow first-frame consumer without sleeps
	// or network timing assumptions.
	if err := feedAndWrite([]byte{2, 0, 0, 1, 0, 0, 0, 0}); err != nil {
		t.Fatal(err)
	}
	if err := feedAndWrite([]byte{3, 0, 0, 0, 0, 0, 5, 0, 2, 208}); err != nil {
		t.Fatal(err)
	}
	_ = p.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadFull(p.conn, make([]byte, 16)); err != nil {
		t.Fatal(err)
	}
	_ = p.conn.SetReadDeadline(time.Time{})
	if err := feedAndWrite([]byte{5, 1, 0, 50, 0, 50, 5, 0, 0, 50, 0, 50}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		data, err := os.ReadFile(log.Name())
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "ButtonPress event") && strings.Contains(string(data), "ButtonRelease event") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("mouse input blocked behind unread frame output")
}
