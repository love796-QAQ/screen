package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestLegacyTerminalConfigRedirectsIntoCookieScope(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		request := httptest.NewRequest(method, "/terminal-config/gw-test/api/v1/terminal/network?check=1", nil)
		response := httptest.NewRecorder()
		(&app{}).terminalConfig(response, request)
		if response.Code != http.StatusPermanentRedirect || response.Header().Get("Location") != "/api/v1/terminal-config/gw-test/api/v1/terminal/network?check=1" {
			t.Fatalf("legacy %s redirect: status=%d location=%q", method, response.Code, response.Header().Get("Location"))
		}
	}
}

func TestTerminalNetworkAndRemotePermissions(t *testing.T) {
	cases := []struct{ path, method, want string }{
		{"/api/v1/terminal/network", http.MethodGet, "terminal.read"},
		{"/api/v1/terminal/network/wifi", http.MethodGet, "terminal.read"},
		{"/api/v1/terminal/time", http.MethodGet, "terminal.read"},
		{"/api/v1/terminal/time", http.MethodPost, "terminal.manage"},
		{"/api/v1/terminal/time", http.MethodDelete, ""},
		{"/api/v1/terminal/network/known-wifi", http.MethodGet, "terminal.read"},
		{"/api/v1/terminal/network/known-wifi", http.MethodPost, "terminal.manage"},
		{"/api/v1/terminal/network/known-wifi", http.MethodDelete, ""},
		{"/api/v1/terminal/network/hotspot", http.MethodPost, "terminal.manage"},
		{"/api/v1/terminal/network/apply", http.MethodPost, "terminal.manage"},
		{"/api/v1/terminal/network/confirm", http.MethodGet, "terminal.manage"},
		{"/api/v1/terminal/network/confirm", http.MethodPost, "terminal.manage"},
		{"/api/v1/terminal/remote/screen", http.MethodGet, "terminal.input"},
		{"/api/v1/terminal/remote/keyboard-state", http.MethodGet, "terminal.input"},
		{"/api/v1/terminal/remote/desktop", http.MethodGet, "terminal.input"},
		{"/api/v1/terminal/remote/input-stream", http.MethodGet, "terminal.input"},
		{"/api/v1/terminal/remote/input-stream", http.MethodPost, ""},
		{"/api/v1/terminal/remote/desktop/status", http.MethodGet, "terminal.input"},
		{"/api/v1/terminal/remote/desktop", http.MethodPost, ""},
		{"/api/v1/terminal/remote/input", http.MethodPost, "terminal.input"},
		{"/api/v1/terminal/remote/input", http.MethodGet, ""},
		{"/api/v1/terminal/network/apply", http.MethodGet, ""},
		{"/api/v1/terminal/network/execute", http.MethodPost, ""},
	}
	for _, item := range cases {
		if got := terminalPathAction(item.path, item.method); got != item.want {
			t.Errorf("%s %s: got %q, want %q", item.method, item.path, got, item.want)
		}
	}
}

func TestTerminalNoVNCStaticPathAllowlist(t *testing.T) {
	for _, path := range []string{"/novnc/core/rfb.js", "/novnc/app/styles/base.css", "/novnc/vnc.html", "/novnc/locale/en.json", "/novnc/app/images/error.svg", "/novnc/vendor/pako/LICENSE"} {
		if got := terminalPathAction(path, http.MethodGet); got != "terminal.read" {
			t.Errorf("GET %q: got %q, want terminal.read", path, got)
		}
	}
	for _, path := range []string{"/novnc/../secret.js", "/novnc/%2e%2e/secret.js", "/novnc/file.php", "/novnc/", "/novnc//rfb.js", "/novnc/dir\\file.js", "/novnc/file.js/extra"} {
		if got := terminalPathAction(path, http.MethodGet); got != "" {
			t.Errorf("GET %q: unexpectedly allowed as %q", path, got)
		}
	}
	if got := terminalPathAction("/novnc/core/rfb.js", http.MethodHead); got != "" {
		t.Errorf("HEAD static asset unexpectedly allowed as %q", got)
	}
}

func TestTerminalDesktopWebSocketHandshakeValidation(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/api/v1/terminal-config/gw-test/api/v1/terminal/remote/desktop", nil)
	request.Header.Set("Upgrade", "websocket")
	request.Header.Set("Connection", "keep-alive, Upgrade")
	request.Header.Set("Sec-WebSocket-Version", "13")
	request.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	request.Header.Set("Origin", "http://example.test")
	if !websocketUpgrade(request) || !sameProxyOrigin(request, "http://example.test") {
		t.Fatal("valid same-origin websocket handshake rejected")
	}
	request.Header.Set("Origin", "https://attacker.test")
	if sameProxyOrigin(request, "http://example.test") {
		t.Fatal("cross-origin websocket accepted")
	}
	request.Header.Set("Origin", "http://example.test")
	request.Header.Set("Sec-WebSocket-Version", "12")
	if websocketUpgrade(request) {
		t.Fatal("unsupported websocket version accepted")
	}
}

func TestTerminalDesktopProxyUsesFixedPathAndRelaysFrames(t *testing.T) {
	testTerminalInputProxyFrames(t, "/api/v1/terminal/remote/desktop")
}

func TestTerminalScreenshotInputProxyUsesFixedPathAndRelaysFrames(t *testing.T) {
	testTerminalInputProxyFrames(t, "/api/v1/terminal/remote/input-stream")
}

func testTerminalInputProxyFrames(t *testing.T, path string) {
	upstreamDone := make(chan error, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxy := &app{}
		proxy.proxyTerminalDesktopWithDial(w, r, "gw-test", "terminal.input", time.Now(), func(_ context.Context, _ *remoteSession) (net.Conn, error) {
			client, agent := net.Pipe()
			go func() {
				defer agent.Close()
				reader := bufio.NewReader(agent)
				request, err := http.ReadRequest(reader)
				if err != nil {
					upstreamDone <- err
					return
				}
				if request.RequestURI != path {
					upstreamDone <- fmt.Errorf("unexpected upstream path %q", request.RequestURI)
					return
				}
				if request.Header.Get("Origin") != "" || request.Header.Get("Cookie") != "" || request.Header.Get("Authorization") != "" {
					upstreamDone <- fmt.Errorf("browser credentials or origin forwarded")
					return
				}
				_, err = io.WriteString(agent, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+websocketAccept(request.Header.Get("Sec-WebSocket-Key"))+"\r\n\r\n\x82\x03\x01\x02\x03")
				if err != nil {
					upstreamDone <- err
					return
				}
				// Receive and verify a masked binary frame sent by the browser.
				header := make([]byte, 2)
				if _, err = io.ReadFull(reader, header); err != nil {
					upstreamDone <- err
					return
				}
				if header[0] != 0x82 || header[1]&0x80 == 0 || header[1]&0x7f != 2 {
					upstreamDone <- fmt.Errorf("unexpected client frame header %v", header)
					return
				}
				payload := make([]byte, 6)
				if _, err = io.ReadFull(reader, payload); err != nil {
					upstreamDone <- err
					return
				}
				msg := make([]byte, 2)
				for i := range msg {
					msg[i] = payload[4+i] ^ payload[i%4]
				}
				if string(msg) != "ok" {
					upstreamDone <- fmt.Errorf("unexpected client payload %q", msg)
					return
				}
				upstreamDone <- nil
			}()
			return client, nil
		})
	})
	server := httptest.NewServer(handler)
	defer server.Close()
	url := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/v1/terminal-config/gw-test" + path
	dialer := websocket.Dialer{HandshakeTimeout: time.Second * 3}
	conn, response, err := dialer.Dial(url, http.Header{"Origin": []string{server.URL}})
	if err != nil {
		if response != nil {
			body, _ := io.ReadAll(response.Body)
			t.Fatalf("websocket dial: %v (HTTP %d %q)", err, response.StatusCode, body)
		}
		t.Fatal(err)
	}
	defer conn.Close()
	if err = conn.WriteMessage(websocket.BinaryMessage, []byte("ok")); err != nil {
		t.Fatal(err)
	}
	typ, payload, err := conn.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if typ != websocket.BinaryMessage || string(payload) != "\x01\x02\x03" {
		t.Fatalf("upstream first frame = type %d payload %v", typ, payload)
	}
	select {
	case err = <-upstreamDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("upstream did not receive browser frame")
	}
}
