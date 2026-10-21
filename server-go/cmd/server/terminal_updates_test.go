package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testUpdatePackage(t *testing.T, tamper bool) string {
	t.Helper()
	public, private, _ := ed25519.GenerateKey(rand.Reader)
	t.Setenv("TERMINAL_UPDATE_PUBLIC_KEY", base64.StdEncoding.EncodeToString(public))
	body := []byte("application")
	d := sha256.Sum256(body)
	m := updateManifest{Version: "1.2.3", Arch: "amd64", MinVersion: "0.0.0", Files: []updateFile{{Path: "usr/local/bin/canteen-agent", SHA256: hex.EncodeToString(d[:]), Mode: 493}}}
	raw, _ := json.Marshal(m)
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(private, raw))
	if tamper {
		body = []byte("tampered")
	}
	filename := filepath.Join(t.TempDir(), "package.tar.gz")
	f, _ := os.Create(filename)
	gz := gzip.NewWriter(f)
	tr := tar.NewWriter(gz)
	for _, entry := range []struct {
		name string
		data []byte
		mode int64
	}{{"manifest.json", raw, 420}, {"signature.ed25519", []byte(sig), 420}, {"payload/usr/local/bin/canteen-agent", body, 493}} {
		if e := tr.WriteHeader(&tar.Header{Name: entry.name, Size: int64(len(entry.data)), Mode: entry.mode}); e != nil {
			t.Fatal(e)
		}
		tr.Write(entry.data)
	}
	tr.Close()
	gz.Close()
	f.Close()
	return filename
}
func TestTerminalUpdateSignedPackage(t *testing.T) {
	f := testUpdatePackage(t, false)
	r, e := inspectUpdate(f)
	if e != nil {
		t.Fatal(e)
	}
	if r.Manifest.Version != "1.2.3" || r.ManifestJSON == "" || r.PackageSHA256 != r.ID {
		t.Fatal(r)
	}
}
func TestTerminalUpdateRejectTamperedPayload(t *testing.T) {
	f := testUpdatePackage(t, true)
	if _, e := inspectUpdate(f); e == nil {
		t.Fatal("accepted tampered payload")
	}
}
func TestTerminalUpdatePublicWithoutBinding(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TERMINAL_UPDATE_STORAGE_DIR", root)
	r := updateRelease{Manifest: updateManifest{Version: "1.2.3", Arch: "amd64"}, ManifestJSON: "e30=", Signature: "sig"}
	if e := writeUpdateJSON(filepath.Join(root, "published-amd64.json"), r); e != nil {
		t.Fatal(e)
	}
	a := &app{}
	w := httptest.NewRecorder()
	a.publicTerminalUpdates(w, httptest.NewRequest("GET", "/api/v1/terminal-updates/latest?arch=amd64&version=1.0.0", nil))
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	w = httptest.NewRecorder()
	a.publicTerminalUpdates(w, httptest.NewRequest("POST", "/api/v1/terminal-updates/latest?arch=amd64", nil))
	if w.Code != 405 {
		t.Fatal(w.Code)
	}
}
func TestTerminalUpdateActions(t *testing.T) {
	for _, path := range []string{"/api/v1/terminal/updates/check", "/api/v1/terminal/updates/start"} {
		if terminalPathAction(path, "POST") != "terminal.manage" || terminalPathAction(path, "GET") != "" {
			t.Fatal(path)
		}
	}
	if terminalPathAction("/api/v1/terminal/updates", "GET") != "terminal.read" {
		t.Fatal("status")
	}
}

func TestTerminalUpdateNoNewVersion(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TERMINAL_UPDATE_STORAGE_DIR", root)
	a := &app{}
	for _, current := range []string{"1.2.3", "1.2.4", "2.0.0"} {
		release := updateRelease{Manifest: updateManifest{Version: "1.2.3", Arch: "amd64"}, ManifestJSON: "signed"}
		if e := writeUpdateJSON(filepath.Join(root, "published-amd64.json"), release); e != nil {
			t.Fatal(e)
		}
		w := httptest.NewRecorder()
		a.publicTerminalUpdates(w, httptest.NewRequest("GET", "/api/v1/terminal-updates/latest?arch=amd64&version="+current, nil))
		var body map[string]any
		if e := json.Unmarshal(w.Body.Bytes(), &body); e != nil {
			t.Fatal(e)
		}
		if w.Code != 200 || body["available"] != false || body["manifestJSON"] != nil {
			t.Fatalf("%s: %d %s", current, w.Code, w.Body.String())
		}
	}
	os.Remove(filepath.Join(root, "published-amd64.json"))
	w := httptest.NewRecorder()
	a.publicTerminalUpdates(w, httptest.NewRequest("GET", "/api/v1/terminal-updates/latest?arch=amd64&version=1.0.0", nil))
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
}

func TestTerminalUpdateManagementLifecycle(t *testing.T) {
	t.Setenv("TERMINAL_UPDATE_STORAGE_DIR", t.TempDir())
	filename := testUpdatePackage(t, false)
	body, _ := os.ReadFile(filename)
	a := &app{operatorTokens: map[string]loginSession{credentialHash("updates-test"): {Role: "admin", ExpiresAt: time.Now().Add(time.Hour)}}}
	call := func(method, path string, body []byte, authenticated bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1/admin/terminal-updates"+path, bytes.NewReader(body))
		if authenticated {
			req.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "updates-test"})
		}
		w := httptest.NewRecorder()
		a.adminTerminalUpdates(w, req)
		return w
	}
	if w := call("POST", "", body, false); w.Code != 401 {
		t.Fatalf("unauthorized upload: %d", w.Code)
	}
	w := call("POST", "", body, true)
	if w.Code != 200 {
		t.Fatalf("upload: %d %s", w.Code, w.Body.String())
	}
	var release updateRelease
	if err := json.Unmarshal(w.Body.Bytes(), &release); err != nil {
		t.Fatal(err)
	}
	if release.UploadedAt == "" || !release.SignatureVerified {
		t.Fatal("missing verified upload metadata")
	}
	id := release.ID
	for _, step := range []struct {
		method, path string
		code         int
	}{
		{"GET", "", 200}, {"POST", "/" + id + "/publish", 200}, {"DELETE", "/" + id, 409},
		{"POST", "/" + id + "/withdraw", 200}, {"POST", "/" + id + "/withdraw", 409}, {"DELETE", "/" + id, 200}, {"DELETE", "/" + id, 404},
	} {
		w = call(step.method, step.path, nil, true)
		if w.Code != step.code {
			t.Fatalf("%s %s: %d %s", step.method, step.path, w.Code, w.Body.String())
		}
	}
	w = httptest.NewRecorder()
	a.publicTerminalUpdates(w, httptest.NewRequest("GET", "/api/v1/terminal-updates/latest?arch=amd64&version=1.0.0", nil))
	if w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte(`"available":false`)) {
		t.Fatal(w.Body.String())
	}
}
