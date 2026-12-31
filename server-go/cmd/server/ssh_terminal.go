package main

// Browser SSH terminal bridge. SSH credentials are resolved server-side from
// the selected saved identity or the device/gateway SSH settings. The browser
// only carries terminal I/O and resize events.
import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/crypto/ssh"
)

const sshHandshakeTimeout = 15 * time.Second

type sshAuthMessage struct {
	Username   string `json:"username"`
	Password   string `json:"password,omitempty"`
	PrivateKey string `json:"privateKey,omitempty"`
}

type terminalResizeMessage struct {
	Type string `json:"type"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

type terminalInputEvent struct {
	data   []byte
	resize *terminalResizeMessage
}

func validSSHAuth(auth sshAuthMessage) bool {
	return strings.TrimSpace(auth.Username) != "" && len(auth.Username) <= 256 && len(auth.Password) <= 4096 && len(auth.PrivateKey) <= 65536 && !(auth.Password != "" && auth.PrivateKey != "")
}

func (a *app) sessionSSHClient(ctx context.Context, s *remoteSession, auth sshAuthMessage) (*ssh.Client, func(), error) {
	callback, err := a.ensureSSHHostTrust(ctx, s)
	if err != nil {
		return nil, nil, err
	}
	conn, err := a.dialSessionTarget(ctx, s)
	if err != nil {
		return nil, nil, err
	}
	// The Agent enrolled key authenticates the bound Gateway and the tunnel.
	// Target SSH hosts are not enrolled separately: an authorized user connects
	// directly through the online bound Gateway to an allowed LAN target.
	return newSessionSSHClientWithCallback(ctx, conn, net.JoinHostPort(s.Host, strconv.Itoa(s.Port)), auth, callback)
}

func newSessionSSHClientWithCallback(ctx context.Context, conn net.Conn, target string, auth sshAuthMessage, callback ssh.HostKeyCallback) (*ssh.Client, func(), error) {
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	closeConn := func() {
		stop()
		_ = conn.Close()
	}
	deadline := time.Now().Add(sshHandshakeTimeout)
	if expires, ok := ctx.Deadline(); ok && expires.Before(deadline) {
		deadline = expires
	}
	if err := conn.SetDeadline(deadline); err != nil {
		closeConn()
		return nil, nil, err
	}
	methods := []ssh.AuthMethod{}
	if auth.Password != "" {
		methods = append(methods, ssh.Password(auth.Password))
	} else {
		if auth.PrivateKey == "" {
			closeConn()
			return nil, nil, errors.New("saved SSH identity has no secret")
		}
		signer, keyErr := ssh.ParsePrivateKey([]byte(auth.PrivateKey))
		if keyErr != nil {
			closeConn()
			return nil, nil, errors.New("saved SSH private key is invalid")
		}
		methods = append(methods, ssh.PublicKeys(signer))
	}
	cfg := &ssh.ClientConfig{User: auth.Username, Auth: methods,
		HostKeyCallback: callback, Timeout: sshHandshakeTimeout}
	cc, channels, requests, err := ssh.NewClientConn(conn, target, cfg)
	if err != nil {
		closeConn()
		return nil, nil, err
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		closeConn()
		_ = cc.Close()
		return nil, nil, err
	}
	client := ssh.NewClient(cc, channels, requests)
	var once sync.Once
	return client, func() {
		once.Do(func() {
			closeConn()
			_ = client.Close()
		})
	}, nil
}

// newSessionSSHClient remains a negative-path test helper. Production callers
// must obtain their callback from ensureSSHHostTrust above.
func newSessionSSHClient(ctx context.Context, conn net.Conn, target string, auth sshAuthMessage) (*ssh.Client, func(), error) {
	return newSessionSSHClientWithCallback(ctx, conn, target, auth, func(string, net.Addr, ssh.PublicKey) error { return errors.New("SSH host key is not trusted") })
}

func friendlySSHError(err error) string {
	if err == nil {
		return "SSH 连接失败"
	}
	text := err.Error()
	lower := strings.ToLower(text)
	switch {
	case errors.As(err, new(*sshHostTrustError)):
		var trust *sshHostTrustError
		_ = errors.As(err, &trust)
		if trust.State == "changed" {
			return "SSH 主机密钥已变更，连接已阻断。请管理员从设备或 PVE 可信控制台核对新指纹后更新信任。"
		}
		return "SSH 主机尚未受信任。请管理员从设备或 PVE 可信控制台核对指纹后确认信任。"
	case strings.Contains(lower, "unable to authenticate"), strings.Contains(lower, "authentication failed"), strings.Contains(lower, "no supported methods"):
		return "SSH 认证失败：目标设备拒绝了当前用户名或密码/私钥，请到该设备的 SSH 设置中修改身份信息"
	case strings.Contains(lower, "connection refused"):
		return "SSH 连接失败：目标设备拒绝了连接，请确认 SSH 服务和端口配置"
	case strings.Contains(lower, "i/o timeout"), strings.Contains(lower, "timeout"):
		return "SSH 连接超时：请确认设备在线、端口正确且网关允许访问该地址"
	case strings.Contains(lower, "no route to host"), strings.Contains(lower, "network is unreachable"), strings.Contains(lower, "target outside allowed networks"):
		return "SSH 连接失败：网关无法到达该设备地址，请检查网段和设备 IP"
	default:
		return "SSH 连接失败：" + text
	}
}

func writeTerminalError(client *websocket.Conn, message string) {
	_ = client.SetWriteDeadline(time.Now().Add(sshHandshakeTimeout))
	_ = client.WriteJSON(map[string]string{"error": message})
}

func writeTerminalReady(client *websocket.Conn) {
	_ = client.SetWriteDeadline(time.Now().Add(sshHandshakeTimeout))
	_ = client.WriteJSON(map[string]bool{"ready": true})
}

func (a *app) sshTerminal(w http.ResponseWriter, r *http.Request, id string) {
	if !a.authSession(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx, remote, release, ok := a.beginSessionForAttachment(w, r, id, "ssh", "ssh_terminal")
	if !ok {
		return
	}
	defer release()
	started, outcome := time.Now(), "failed"
	defer func() {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			outcome = "expired"
		} else if ctx.Err() != nil {
			outcome = "closed"
		}
		a.recordSessionAudit(context.WithoutCancel(ctx), r, remote, "ssh_terminal", outcome, started)
	}()
	up := websocket.Upgrader{}
	client, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer client.Close()
	client.SetReadLimit(1 << 20)
	attachment, err := a.attachSession(ctx, id, principal(r))
	if err != nil {
		writeTerminalError(client, "Session expired or unavailable")
		return
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = a.detachAttachment(cleanupCtx, id, principal(r), attachment)
	}()
	stopClient := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer stopClient()
	auth, err := a.sshAuthForSession(ctx, remote)
	if err != nil {
		outcome = "missing_ssh_identity"
		writeTerminalError(client, "SSH identity is unavailable; reopen SSH settings and choose an identity")
		return
	}
	transportCtx, cancelTransport := context.WithCancel(ctx)
	var lastActivity time.Time
	input, inputDone := readTerminalEventsWithActivity(transportCtx, client, cancelTransport, func() bool {
		if time.Since(lastActivity) < 30*time.Second {
			return true
		}
		_, ok, err := a.touchRemoteSession(transportCtx, id, principal(r), attachment)
		if err != nil || !ok {
			return false
		}
		_, ok, err = a.touchLogin(transportCtx, principal(r))
		if err != nil || !ok {
			return false
		}
		lastActivity = time.Now()
		return true
	})
	defer func() {
		cancelTransport()
		_ = client.Close()
		<-inputDone
	}()
	sshClient, closeSSH, err := a.sessionSSHClient(transportCtx, remote, auth)
	auth.Password, auth.PrivateKey = "", ""
	if err != nil {
		outcome = "connection_failed"
		log.Printf("terminal session %s to %s:%d failed: %v", id, remote.Host, remote.Port, err)
		writeTerminalError(client, friendlySSHError(err))
		return
	}
	defer closeSSH()
	session, err := sshClient.NewSession()
	if err != nil {
		writeTerminalError(client, "SSH session unavailable")
		return
	}
	defer session.Close()
	stdin, err := session.StdinPipe()
	if err != nil {
		return
	}
	stdout, output := io.Pipe()
	defer stdout.Close()
	defer output.Close()
	session.Stdout, session.Stderr = output, output
	if err := session.RequestPty("xterm", 40, 120, ssh.TerminalModes{}); err != nil {
		writeTerminalError(client, "SSH terminal unavailable")
		return
	}
	if err := session.Shell(); err != nil {
		writeTerminalError(client, "SSH shell unavailable")
		return
	}
	writeTerminalReady(client)
	var shellErr error
	shellDone := make(chan struct{})
	go func() {
		shellErr = session.Wait()
		_ = output.CloseWithError(shellErr)
		close(shellDone)
	}()
	outcome = relaySSHTerminalEvents(transportCtx, client, input, stdin, stdout, func(rows, cols int) error {
		return session.WindowChange(rows, cols)
	}, func() error {
		<-shellDone
		return shellErr
	}, func() {
		closeSSH()
		_ = stdout.Close()
		_ = output.Close()
	})
	<-shellDone
	if outcome == "completed" {
		_ = client.SetWriteDeadline(time.Now().Add(sshHandshakeTimeout))
		_ = client.WriteJSON(map[string]bool{"ended": true})
		if _, err := a.endSession(context.Background(), id, principal(r)); err != nil {
			log.Printf("close terminal session %s: %v", id, err)
		}
	}
}

func validTerminalResize(message terminalResizeMessage) bool {
	return message.Type == "resize" && message.Cols >= 20 && message.Cols <= 500 && message.Rows >= 5 && message.Rows <= 200
}

func readTerminalEvents(ctx context.Context, client *websocket.Conn, cancel context.CancelFunc) (<-chan terminalInputEvent, <-chan struct{}) {
	return readTerminalEventsWithActivity(ctx, client, cancel, nil)
}

func readTerminalEventsWithActivity(ctx context.Context, client *websocket.Conn, cancel context.CancelFunc, activity func() bool) (<-chan terminalInputEvent, <-chan struct{}) {
	input := make(chan terminalInputEvent, 16)
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	go func() {
		defer close(done)
		defer close(input)
		defer stop()
		defer cancel()
		defer client.Close()
		for {
			kind, data, err := client.ReadMessage()
			if err != nil {
				return
			}
			if kind != websocket.TextMessage && kind != websocket.BinaryMessage {
				continue
			}
			event := terminalInputEvent{data: data}
			if kind == websocket.TextMessage {
				var resize terminalResizeMessage
				if json.Unmarshal(data, &resize) == nil && resize.Type == "resize" {
					if !validTerminalResize(resize) {
						continue
					}
					event = terminalInputEvent{resize: &resize}
				}
			}
			if event.resize == nil && len(event.data) > 0 && activity != nil && !activity() {
				return
			}
			select {
			case input <- event:
			case <-ctx.Done():
				return
			default:
				// Bound queued input while target connection or SSH setup is pending.
				return
			}
		}
	}()
	return input, done
}

// readTerminalInput remains the byte-only adapter used by the low-level
// relay tests. The production terminal consumes readTerminalEvents so it can
// apply safe xterm.js resize notifications to the remote SSH PTY.
func readTerminalInput(ctx context.Context, client *websocket.Conn, cancel context.CancelFunc) (<-chan []byte, <-chan struct{}) {
	events, eventDone := readTerminalEvents(ctx, client, cancel)
	input := make(chan []byte, 16)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(input)
		for event := range events {
			if event.resize != nil {
				continue
			}
			select {
			case input <- event.data:
			case <-ctx.Done():
				return
			}
		}
		<-eventDone
	}()
	return input, done
}

func relaySSHTerminal(ctx context.Context, client *websocket.Conn, stdin io.Writer, stdout io.Reader, waitShell func() error, closeSSH func()) string {
	transportCtx, cancel := context.WithCancel(ctx)
	input, inputDone := readTerminalInput(transportCtx, client, cancel)
	outcome := relaySSHTerminalInput(transportCtx, client, input, stdin, stdout, waitShell, closeSSH)
	cancel()
	_ = client.Close()
	<-inputDone
	return outcome
}

func relaySSHTerminalEvents(ctx context.Context, client *websocket.Conn, input <-chan terminalInputEvent, stdin io.Writer, stdout io.Reader, resize func(rows, cols int) error, waitShell func() error, closeSSH func()) string {
	relayCtx, cancelRelay := context.WithCancel(ctx)
	defer cancelRelay()
	done := make(chan string, 2)
	var workers sync.WaitGroup
	workers.Add(2)
	go func() {
		defer workers.Done()
		for {
			select {
			case event, ok := <-input:
				if !ok {
					done <- "disconnected"
					return
				}
				if event.resize != nil {
					if err := resize(event.resize.Rows, event.resize.Cols); err != nil {
						done <- "failed"
						return
					}
					continue
				}
				if _, err := stdin.Write(event.data); err != nil {
					done <- "failed"
					return
				}
			case <-relayCtx.Done():
				done <- "closed"
				return
			}
		}
	}()
	go func() {
		defer workers.Done()
		buf := make([]byte, 8192)
		for {
			n, err := stdout.Read(buf)
			if n > 0 {
				_ = client.SetWriteDeadline(time.Now().Add(sshHandshakeTimeout))
				if writeErr := client.WriteMessage(websocket.BinaryMessage, buf[:n]); writeErr != nil {
					done <- "disconnected"
					return
				}
			}
			if err != nil {
				var exitErr *ssh.ExitError
				if (errors.Is(err, io.EOF) && waitShell() == nil) || errors.As(err, &exitErr) {
					done <- "completed"
				} else {
					done <- "failed"
				}
				return
			}
		}
	}()
	var outcome string
	select {
	case outcome = <-done:
	case <-ctx.Done():
		outcome = "closed"
	}
	cancelRelay()
	closeSSH()
	workers.Wait()
	return outcome
}

func relaySSHTerminalInput(ctx context.Context, client *websocket.Conn, input <-chan []byte, stdin io.Writer, stdout io.Reader, waitShell func() error, closeSSH func()) string {
	done := make(chan string, 2)
	var workers sync.WaitGroup
	workers.Add(2)
	go func() {
		defer workers.Done()
		for {
			select {
			case data, ok := <-input:
				if !ok {
					done <- "disconnected"
					return
				}
				if _, err := stdin.Write(data); err != nil {
					done <- "failed"
					return
				}
			case <-ctx.Done():
				done <- "closed"
				return
			}
		}
	}()
	go func() {
		defer workers.Done()
		buf := make([]byte, 8192)
		for {
			n, err := stdout.Read(buf)
			if n > 0 {
				_ = client.SetWriteDeadline(time.Now().Add(sshHandshakeTimeout))
				if writeErr := client.WriteMessage(websocket.BinaryMessage, buf[:n]); writeErr != nil {
					done <- "disconnected"
					return
				}
			}
			if err != nil {
				if errors.Is(err, io.EOF) && waitShell() == nil {
					done <- "completed"
				} else {
					done <- "failed"
				}
				return
			}
		}
	}()
	var outcome string
	select {
	case outcome = <-done:
	case <-ctx.Done():
		outcome = "closed"
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		outcome = "expired"
	} else if ctx.Err() != nil {
		outcome = "closed"
	}
	// Closing both transports unblocks reads and writes before joining workers.
	_ = client.Close()
	closeSSH()
	workers.Wait()
	return outcome
}
