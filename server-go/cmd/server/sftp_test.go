package main

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

func TestValidSFTPPath(t *testing.T) {
	for _, p := range []string{"/tmp/file", "relative/file", "."} {
		if !validSFTPPath(p) {
			t.Errorf("expected valid path %q", p)
		}
	}
	for _, p := range []string{"", "../etc", "a/../../etc", "bad\x00path"} {
		if validSFTPPath(p) {
			t.Errorf("expected invalid path %q", p)
		}
	}
}

func TestValidateSFTPZipPaths(t *testing.T) {
	paths, err := validateSFTPZipPaths([]string{"/tmp/one.txt", "relative/two.txt"})
	if err != nil || len(paths) != 2 {
		t.Fatalf("valid archive paths rejected: %v", err)
	}
	for _, paths := range [][]string{{}, {"../escape"}, {"/tmp/same", "other/same"}, make([]string, maxSFTPZipFiles+1)} {
		if _, err := validateSFTPZipPaths(paths); err == nil {
			t.Errorf("unsafe archive paths accepted: %#v", paths)
		}
	}
}

func TestWriteSFTPZipFileContentAndLimit(t *testing.T) {
	var out bytes.Buffer
	writer := zip.NewWriter(&out)
	if err := writeSFTPZipFile(writer, "report.txt", strings.NewReader("safe content"), int64(len("safe content"))); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	reader, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil || len(reader.File) != 1 || reader.File[0].Name != "report.txt" {
		t.Fatalf("invalid zip output: %v", err)
	}
	f, err := reader.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(f)
	_ = f.Close()
	if string(got) != "safe content" {
		t.Fatalf("zip content = %q", got)
	}
	for _, tc := range []struct {
		name string
		data string
		size int64
	}{{"../escape", "x", 1}, {"short", "x", 2}, {"long", "xyz", 1}} {
		var bad bytes.Buffer
		zw := zip.NewWriter(&bad)
		if err := writeSFTPZipFile(zw, tc.name, strings.NewReader(tc.data), tc.size); err == nil {
			t.Errorf("unsafe zip entry accepted: %+v", tc)
		}
		_ = zw.Close()
	}
}

func TestSFTPDownloadHeadersAndExactLengthCopy(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		size int64
		want string
	}{{"complete", "report data", 11, "report data"}, {"empty", "", 0, ""}} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			setSFTPDownloadHeaders(w, "/remote/report.txt", tc.size)
			if got := w.Header().Get("Content-Length"); got != strconv.FormatInt(tc.size, 10) {
				t.Fatalf("Content-Length = %q, want %d", got, tc.size)
			}
			if got := w.Header().Get("Content-Type"); got != "application/octet-stream" {
				t.Fatalf("Content-Type = %q", got)
			}
			n, err := copySFTPDownload(w, strings.NewReader(tc.body), tc.size)
			if err != nil || n != tc.size || w.Body.String() != tc.want {
				t.Fatalf("copy = (%d, %v), body %q", n, err, w.Body.String())
			}
		})
	}

	w := httptest.NewRecorder()
	n, err := copySFTPDownload(w, strings.NewReader("short"), 10)
	if !errors.Is(err, io.EOF) || n != 5 || w.Body.String() != "short" {
		t.Fatalf("truncated copy = (%d, %v), body %q", n, err, w.Body.String())
	}
}

func TestDecodeSFTPRequest(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"valid_path", `{"path":"/tmp/file"}`, true},
		{"valid_empty", `{}`, true},
		{"multiple_objects", `{"path":"/tmp/file"}{}`, false},
		{"malformed", `{"username":`, false},
		{"oversized_body", `{"path":"` + strings.Repeat("x", 16<<10) + `"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var req sftpRequest
			r := httptest.NewRequest(http.MethodPost, "/sftp/list", strings.NewReader(tc.body))
			err := decodeSFTPRequest(httptest.NewRecorder(), r, &req)
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v, got error %v", tc.valid, err)
			}
		})
	}
}

func TestSFTPHandlersAuthenticateBeforeSessionAccess(t *testing.T) {
	a := &app{operatorTokens: map[string]loginSession{credentialHash("test-platform-token"): {Role: "admin", ExpiresAt: time.Now().Add(time.Hour)}}}
	for name, handler := range map[string]func(http.ResponseWriter, *http.Request, string){
		"list": a.sftpList, "upload": a.sftpUpload, "download": a.sftpDownload, "download_zip": a.sftpDownloadZip,
		"mkdir": a.sftpMkdir, "remove": a.sftpRemove, "rename": a.sftpRename, "terminal": a.sshTerminal,
	} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/invalid/"+name, nil)
			handler(w, r, "invalid")
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("unauthenticated request returned %d", w.Code)
			}
			w = httptest.NewRecorder()
			r = httptest.NewRequest(http.MethodDelete, "/api/v1/sessions/invalid/"+name, nil)
			r.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "test-platform-token"})
			handler(w, r, "invalid")
			if w.Code != http.StatusMethodNotAllowed {
				t.Fatalf("incorrect method returned %d", w.Code)
			}
		})
	}
}

type sshDeadlineConn struct {
	net.Conn
	deadlines chan time.Time
}

func (c *sshDeadlineConn) SetDeadline(deadline time.Time) error {
	c.deadlines <- deadline
	return c.Conn.SetDeadline(deadline)
}

func TestSSHHandshakeHasDeadlineAndCancels(t *testing.T) {
	local, remote := net.Pipe()
	defer remote.Close()
	defer local.Close()
	conn := &sshDeadlineConn{Conn: local, deadlines: make(chan time.Time, 4)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	started := time.Now()
	go func() {
		_, cleanup, err := newSessionSSHClient(ctx, conn, "127.0.0.1:2222", sshAuthMessage{Username: "root", Password: "test-password"})
		if cleanup != nil {
			cleanup()
		}
		done <- err
	}()
	select {
	case deadline := <-conn.deadlines:
		if offset := deadline.Sub(started); offset < 14*time.Second || offset > 16*time.Second {
			t.Fatalf("unexpected handshake deadline offset: %v", offset)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("handshake did not set a transport deadline")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("canceled handshake unexpectedly succeeded")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SSH handshake did not stop after cancellation")
	}
}

func startConsumerSSHServer(t *testing.T) (string, ssh.PublicKey, <-chan error) {
	t.Helper()
	_, privateKey := newTestIdentity(t)
	signer, err := ssh.NewSignerFromKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(meta ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
		if meta.User() != "root" || string(password) != "test-password" {
			return nil, errors.New("invalid test credentials")
		}
		return nil, nil
	}}
	cfg.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan net.Conn, 1)
	closed := make(chan error, 1)
	t.Cleanup(func() {
		_ = listener.Close()
		select {
		case conn := <-accepted:
			_ = conn.Close()
		default:
		}
	})
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			closed <- err
			return
		}
		accepted <- conn
		defer conn.Close()
		server, channels, requests, err := ssh.NewServerConn(conn, cfg)
		if err != nil {
			closed <- err
			return
		}
		defer server.Close()
		go ssh.DiscardRequests(requests)
		var workers sync.WaitGroup
		for ch := range channels {
			if ch.ChannelType() != "session" {
				_ = ch.Reject(ssh.UnknownChannelType, "unsupported channel")
				continue
			}
			channel, reqs, err := ch.Accept()
			if err != nil {
				continue
			}
			workers.Add(1)
			go func() {
				defer workers.Done()
				defer channel.Close()
				for req := range reqs {
					var subsystem struct{ Name string }
					if req.Type != "subsystem" || ssh.Unmarshal(req.Payload, &subsystem) != nil || subsystem.Name != "sftp" {
						_ = req.Reply(false, nil)
						continue
					}
					_ = req.Reply(true, nil)
					fs := sftp.NewRequestServer(channel, sftp.InMemHandler())
					_ = fs.Serve()
					_ = fs.Close()
					return
				}
			}()
		}
		workers.Wait()
		closed <- server.Wait()
	}()
	return listener.Addr().String(), signer.PublicKey(), closed
}

func TestSSHHandshakeClearsDeadlineAndSFTPCancellation(t *testing.T) {
	target, hostKey, closed := startConsumerSSHServer(t)
	raw, err := net.DialTimeout("tcp", target, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	conn := &sshDeadlineConn{Conn: raw, deadlines: make(chan time.Time, 4)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, cleanup, err := newSessionSSHClientWithCallback(ctx, conn, target, sshAuthMessage{Username: "root", Password: "test-password"}, ssh.FixedHostKey(hostKey))
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if first, second := <-conn.deadlines, <-conn.deadlines; first.IsZero() || !second.IsZero() {
		t.Fatalf("handshake deadlines were not installed and cleared: %v, %v", first, second)
	}
	files, err := sftp.NewClient(client)
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	f, err := files.Create("test.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(f, "test-content"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	entries, err := files.ReadDir(".")
	if err != nil || len(entries) != 1 || entries[0].Name() != "test.txt" {
		t.Fatalf("SFTP directory listing failed: %+v, %v", entries, err)
	}
	cancel()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("SSH/SFTP transport did not close after cancellation")
	}
	if _, err = files.ReadDir("."); err == nil {
		t.Fatal("SFTP operation succeeded after session cancellation")
	}
}

func TestTerminalDisconnectCancelsSSHSetup(t *testing.T) {
	local, remote := net.Pipe()
	defer local.Close()
	defer remote.Close()
	conn := &sshDeadlineConn{Conn: local, deadlines: make(chan time.Time, 4)}
	done := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		client, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			done <- err
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		_, inputDone := readTerminalInput(ctx, client, cancel)
		_, cleanup, err := newSessionSSHClient(ctx, conn, "127.0.0.1:2222", sshAuthMessage{Username: "root", Password: "test-password"})
		if cleanup != nil {
			cleanup()
		}
		cancel()
		_ = client.Close()
		<-inputDone
		done <- err
	}))
	defer server.Close()
	client, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	select {
	case <-conn.deadlines:
	case <-time.After(2 * time.Second):
		t.Fatal("SSH setup did not start")
	}
	_ = client.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("SSH setup unexpectedly succeeded after browser disconnect")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("browser disconnect left SSH setup running")
	}
}

func TestRelaySSHTerminalCancelsBlockedDirections(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stdinRead, stdinWrite := io.Pipe()
	stdoutRead, stdoutWrite := io.Pipe()
	closePipes := func() {
		_ = stdinRead.Close()
		_ = stdinWrite.Close()
		_ = stdoutRead.Close()
		_ = stdoutWrite.Close()
	}
	defer closePipes()
	done := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			done <- "upgrade_failed"
			return
		}
		done <- relaySSHTerminal(ctx, conn, stdinWrite, stdoutRead, func() error { return nil }, closePipes)
	}))
	defer server.Close()
	client, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.WriteMessage(websocket.TextMessage, []byte("input awaiting SSH consumer")); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case outcome := <-done:
		if outcome != "closed" {
			t.Fatalf("unexpected outcome: %q", outcome)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("terminal workers did not return after cancellation")
	}
}

func TestRelaySSHTerminalDrainsOutputBeforeClose(t *testing.T) {
	done := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			done <- "upgrade_failed"
			return
		}
		done <- relaySSHTerminal(context.Background(), conn, io.Discard, strings.NewReader("last terminal output"), func() error { return nil }, func() {})
	}))
	defer server.Close()
	client, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_ = client.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, output, err := client.ReadMessage()
	if err != nil || string(output) != "last terminal output" {
		t.Fatalf("lost final terminal output: %q, %v", output, err)
	}
	select {
	case outcome := <-done:
		if outcome != "completed" {
			t.Fatalf("unexpected outcome: %q", outcome)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("terminal remained open after remote exit")
	}
}

func TestValidSSHAuthBounds(t *testing.T) {
	for _, tc := range []struct {
		auth  sshAuthMessage
		valid bool
	}{
		{sshAuthMessage{Username: "root"}, true},
		{sshAuthMessage{Username: strings.Repeat("x", 256), Password: strings.Repeat("y", 4096)}, true},
		{sshAuthMessage{Username: strings.Repeat("x", 257)}, false},
		{sshAuthMessage{Username: "root", Password: strings.Repeat("y", 4097)}, false},
	} {
		if validSSHAuth(tc.auth) != tc.valid {
			t.Errorf("unexpected validation for username length %d, password length %d", len(tc.auth.Username), len(tc.auth.Password))
		}
	}
}
