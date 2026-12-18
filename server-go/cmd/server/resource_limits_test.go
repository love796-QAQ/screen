package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestAgentWebSocketBackpressureHasWriteDeadline(t *testing.T) {
	t.Run("agent", func(t *testing.T) {
		connections := make(chan *websocket.Conn, 1)
		stop := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer ws.Close()
			_ = ws.UnderlyingConn().(*net.TCPConn).SetWriteBuffer(1024)
			connections <- ws
			<-stop
		}))
		defer server.Close()
		defer close(stop)
		peer, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer peer.Close()
		_ = peer.UnderlyingConn().(*net.TCPConn).SetReadBuffer(1024)
		ws := <-connections
		result := make(chan error, 1)
		go func() {
			message := map[string]string{"data": strings.Repeat("x", 4<<20)}
			result <- writeJSONAgent(&agentConn{ws: ws}, message)
		}()
		select {
		case err := <-result:
			var timeout net.Error
			if !errors.As(err, &timeout) || !timeout.Timeout() {
				t.Fatalf("expected bounded write timeout, got %v", err)
			}
		case <-time.After(8 * time.Second):
			t.Fatal("backpressured websocket write did not terminate")
		}
		if _, err := ws.UnderlyingConn().Write([]byte("x")); !errors.Is(err, net.ErrClosed) {
			t.Fatalf("failed websocket was not closed: %v", err)
		}
	})
}

func TestDialSessionCancelledBeforeOpen(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a := &app{}
	if conn, err := a.dialSessionTarget(ctx, &remoteSession{}); conn != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled dial started work: %v", err)
	}
}

func uploadRequest(t *testing.T, fields [][2]string, files int) (*http.Request, []byte) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for _, field := range fields {
		if err := writer.WriteField(field[0], field[1]); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < files; i++ {
		file, err := writer.CreateFormFile("file", "payload.bin")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = file.Write(bytes.Repeat([]byte{1, 2, 3, 4}, 8192))
	}
	_ = writer.Close()
	r := httptest.NewRequest(http.MethodPost, "/upload", bytes.NewReader(body.Bytes()))
	r.Header.Set("Content-Type", writer.FormDataContentType())
	return r, append([]byte(nil), body.Bytes()...)
}

func TestSFTPUploadStreamsWithoutSpooling(t *testing.T) {
	fields := [][2]string{{"path", "upload.bin"}}
	r, _ := uploadRequest(t, fields, 1)
	upload, err := readSFTPUpload(httptest.NewRecorder(), r, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	size, err := upload.copyTo(&data)
	if err != nil || size != 32768 || !bytes.Equal(data.Bytes(), bytes.Repeat([]byte{1, 2, 3, 4}, 8192)) {
		t.Fatalf("upload truncated: size=%d err=%v", size, err)
	}
	// MultipartReader sets the standard library's sentinel but must not store
	// any temporary file or parsed form values on the request.
	if r.MultipartForm != nil && (len(r.MultipartForm.File) > 0 || len(r.MultipartForm.Value) > 0) {
		t.Fatal("upload was spooled as a multipart form")
	}
	for name, fields := range map[string][][2]string{
		"missing":     {},
		"duplicate":   {{"path", "one.bin"}, {"path", "two.bin"}},
		"large-field": {{"path", strings.Repeat("x", maxSFTPFormBytes+1)}},
	} {
		t.Run(name, func(t *testing.T) {
			r, _ := uploadRequest(t, fields, 1)
			if _, err := readSFTPUpload(httptest.NewRecorder(), r, 1<<20); err == nil {
				t.Fatal("invalid metadata was accepted")
			}
		})
	}
	r, _ = uploadRequest(t, fields, 2)
	upload, err = readSFTPUpload(httptest.NewRecorder(), r, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = upload.copyTo(io.Discard); err == nil {
		t.Fatal("multiple files were accepted")
	}
}

func TestSFTPUploadByteLimit(t *testing.T) {
	fields := [][2]string{{"path", "upload.bin"}}
	for _, knownLength := range []bool{true, false} {
		r, _ := uploadRequest(t, fields, 1)
		if !knownLength {
			r.ContentLength = -1
		}
		upload, err := readSFTPUpload(httptest.NewRecorder(), r, 16384)
		if err == nil {
			_, err = upload.copyTo(io.Discard)
		}
		if sftpUploadErrorStatus(err) != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized upload must return 413, got %v", err)
		}
	}
	for _, value := range []string{"0", "-1", "not-a-size"} {
		t.Setenv("MAX_SFTP_UPLOAD_BYTES", value)
		if _, err := sftpUploadLimit(); err == nil {
			t.Fatal("invalid upload limit was accepted")
		}
	}
}
