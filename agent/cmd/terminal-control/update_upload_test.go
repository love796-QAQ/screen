package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalUploadQueuesImportWithoutManager(t *testing.T) {
	updateTestEnvironment(t)
	w := callUpdate(t, false, "/upload", "package bytes")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	data, e := os.ReadFile(filepath.Join(updateDirectory, "request.json"))
	if e != nil {
		t.Fatal(e)
	}
	var req struct{ ID, Action, Source string }
	if e = json.Unmarshal(data, &req); e != nil {
		t.Fatal(e)
	}
	if req.Action != "import" || req.Source != "local" {
		t.Fatal(req)
	}
	data, e = os.ReadFile(filepath.Join(updateDirectory, "upload-"+req.ID+".tar.gz"))
	if e != nil || string(data) != "package bytes" {
		t.Fatal(string(data), e)
	}
}

func TestLocalUploadRejectsBusyAndRemoteRequests(t *testing.T) {
	updateTestEnvironment(t)
	if w := callUpdate(t, true, "/upload", "package"); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	checkRejectedBeforeRead := func() {
		t.Helper()
		body := strings.NewReader("package")
		req := httptest.NewRequest("POST", "/api/v1/terminal/updates/upload", body)
		rec := httptest.NewRecorder()
		uploadLocalUpdate(rec, req)
		if rec.Code != 409 || int64(body.Len()) != body.Size() {
			t.Fatalf("status=%d unread=%d/%d", rec.Code, body.Len(), body.Size())
		}
	}
	t.Run("concurrent upload", func(t *testing.T) {
		localUpload.Lock()
		defer localUpload.Unlock()
		checkRejectedBeforeRead()
	})
	seedUpdateState(t, map[string]any{"status": "installing"})
	checkRejectedBeforeRead()
	seedUpdateState(t, map[string]any{"status": "idle"})
	if w := callUpdate(t, false, "/upload", "package"); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestLocalInstallRequiresMatchingSource(t *testing.T) {
	updateTestEnvironment(t)
	seedUpdateState(t, map[string]any{"status": "downloaded", "source": "local", "available": true, "downloaded": true, "availableVersion": "1.2.0", "packageSha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"})
	if w := callUpdate(t, false, "/install", `{"version":"1.2.0"}`); w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := callUpdate(t, false, "/install", `{"version":"1.2.0","source":"local","packageSha256":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}`); w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := callUpdate(t, false, "/install", `{"version":"1.2.0","source":"local","packageSha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}
