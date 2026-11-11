package main

import (
	"encoding/json"
	"os"
	"path/filepath"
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
	seedUpdateState(t, map[string]any{"status": "installing"})
	if w := callUpdate(t, false, "/upload", "package"); w.Code != 409 {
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
