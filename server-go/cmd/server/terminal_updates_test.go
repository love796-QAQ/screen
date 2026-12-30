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
	"strings"
	"testing"
	"time"
)

func TestManagedSnapshotRejectsUninstallableFloor(t *testing.T) {
	var files []updateFile
	for _, p := range updateCorePaths {
		mode := int64(0644)
		if strings.HasPrefix(p, "usr/local/bin/") {
			mode = 0755
		}
		files = append(files, updateFile{Path: p, Mode: mode, SHA256: strings.Repeat("a", 64)})
	}
	m := updateManifest{Profile: "managed", Version: "1.1.4", MinVersion: "1.1.4", Target: files, Files: files}
	if e := validateUpdateContract(m); e == nil {
		t.Fatal("accepted snapshot with no supported installed version")
	}
	m.Version = "1.1.5"
	if e := validateUpdateContract(m); e != nil {
		t.Fatal(e)
	}
}

func testUpdatePackage(t *testing.T, tamper bool) string {
	t.Helper()
	public, private, _ := ed25519.GenerateKey(rand.Reader)
	t.Setenv("TERMINAL_UPDATE_PUBLIC_KEY", base64.StdEncoding.EncodeToString(public))
	t.Setenv("TERMINAL_UPDATE_PUBLIC_KEYS", base64.StdEncoding.EncodeToString(public))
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

func TestAgentUpdateContractAndPublicationIsolation(t *testing.T) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TERMINAL_UPDATE_PUBLIC_KEYS", base64.StdEncoding.EncodeToString(public))
	root := t.TempDir()
	t.Setenv("TERMINAL_UPDATE_STORAGE_DIR", root)
	body := []byte("agent binary")
	digest := sha256.Sum256(body)
	file := updateFile{Path: "usr/local/bin/canteen-agent", SHA256: hex.EncodeToString(digest[:]), Mode: 0755}
	manifest := updateManifest{Profile: "agent", Version: "1.2.3", Arch: "amd64", MinVersion: "1.2.2", Files: []updateFile{file}}
	for name, mutate := range map[string]func(*updateManifest){
		"remove":    func(m *updateManifest) { m.Remove = []string{file.Path} },
		"target":    func(m *updateManifest) { m.Target = []updateFile{file} },
		"base":      func(m *updateManifest) { m.Bases = []updateBase{{Version: "1.2.2"}} },
		"migration": func(m *updateManifest) { m.ConfigMigrations = []updateConfigMigration{{Path: file.Path}} },
		"rotation":  func(m *updateManifest) { m.KeyRotation = &updateKeyRotation{} },
		"reboot":    func(m *updateManifest) { m.RequiresReboot = true },
		"path":      func(m *updateManifest) { m.Files[0].Path = "usr/local/bin/screen-update" },
		"mode":      func(m *updateManifest) { m.Files[0].Mode = 0644 },
		"version":   func(m *updateManifest) { m.MinVersion = m.Version },
	} {
		m := manifest
		m.Files = append([]updateFile(nil), manifest.Files...)
		mutate(&m)
		if _, err := inspectUpdate(writeManagedPackage(t, m, private, body)); err == nil {
			t.Errorf("accepted invalid agent %s", name)
		}
	}
	filename := writeManagedPackage(t, manifest, private, body)
	data, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	ordinary := manifest
	ordinary.Profile = ""
	ordinary.Version = "1.3.0"
	ordinaryData, err := os.ReadFile(writeManagedPackage(t, ordinary, private, body))
	if err != nil {
		t.Fatal(err)
	}
	a := &app{operatorTokens: map[string]loginSession{credentialHash("updates-test"): {Role: "admin", ExpiresAt: time.Now().Add(time.Hour)}}}
	call := func(method, path string, body []byte) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/v1/admin/terminal-updates"+path, bytes.NewReader(body))
		r.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "updates-test"})
		w := httptest.NewRecorder()
		a.adminTerminalUpdates(w, r)
		return w
	}
	ids := make([]string, 0, 2)
	for _, pkg := range [][]byte{ordinaryData, data} {
		w := call("POST", "", pkg)
		var release updateRelease
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &release) != nil {
			t.Fatalf("upload: %d %s", w.Code, w.Body.String())
		}
		ids = append(ids, release.ID)
		if w = call("POST", "/"+release.ID+"/publish", nil); w.Code != 200 {
			t.Fatalf("publish: %d %s", w.Code, w.Body.String())
		}
	}
	for _, tc := range []struct{ query, id string }{{"", ids[0]}, {"&profile=agent", ids[1]}} {
		w := httptest.NewRecorder()
		a.publicTerminalUpdates(w, httptest.NewRequest("GET", "/api/v1/terminal-updates/latest?arch=amd64&version=1.2.2"+tc.query, nil))
		var release updateRelease
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &release) != nil || release.ID != tc.id {
			t.Fatalf("latest %s: %d %s", tc.query, w.Code, w.Body.String())
		}
	}
	if w := call("POST", "/"+ids[1]+"/withdraw", nil); w.Code != 200 {
		t.Fatalf("withdraw: %d %s", w.Code, w.Body.String())
	}
	if _, err = os.Stat(filepath.Join(root, "published-amd64.json")); err != nil {
		t.Fatal("ordinary publication was affected", err)
	}
	if _, err = os.Stat(filepath.Join(root, "published-agent-amd64.json")); !os.IsNotExist(err) {
		t.Fatal("agent publication was not removed", err)
	}
}

func testProfileUpdatePackage(t *testing.T, paths []string, profile string) string {
	t.Helper()
	public, private, _ := ed25519.GenerateKey(rand.Reader)
	t.Setenv("TERMINAL_UPDATE_PUBLIC_KEY", base64.StdEncoding.EncodeToString(public))
	t.Setenv("TERMINAL_UPDATE_PUBLIC_KEYS", base64.StdEncoding.EncodeToString(public))
	body := []byte("managed-runtime")
	d := sha256.Sum256(body)
	m := updateManifest{Profile: profile, Version: "1.2.3", Arch: "amd64", MinVersion: "1.1.4"}
	for _, p := range paths {
		mode := int64(420)
		if strings.HasPrefix(p, "usr/local/bin/") || p == "usr/local/lib/screen-maintenance.py" {
			mode = 493
		}
		m.Files = append(m.Files, updateFile{Path: p, SHA256: hex.EncodeToString(d[:]), Mode: mode})
	}
	raw, _ := json.Marshal(m)
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(private, raw))
	filename := filepath.Join(t.TempDir(), "profile.tar.gz")
	f, err := os.Create(filename)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tr := tar.NewWriter(gz)
	entries := []struct {
		name string
		data []byte
		mode int64
	}{{"manifest.json", raw, 420}, {"signature.ed25519", []byte(sig), 420}}
	for _, p := range paths {
		mode := int64(420)
		if strings.HasPrefix(p, "usr/local/bin/") || p == "usr/local/lib/screen-maintenance.py" {
			mode = 493
		}
		entries = append(entries, struct {
			name string
			data []byte
			mode int64
		}{"payload/" + p, body, mode})
	}
	for _, entry := range entries {
		if err := tr.WriteHeader(&tar.Header{Name: entry.name, Size: int64(len(entry.data)), Mode: entry.mode}); err != nil {
			t.Fatal(err)
		}
		if _, err := tr.Write(entry.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tr.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return filename
}

func TestTerminalUpdateProfileClosure(t *testing.T) {
	legacy := testProfileUpdatePackage(t, []string{"usr/local/bin/canteen-agent"}, "")
	if _, err := inspectUpdate(legacy); err != nil {
		t.Fatalf("legacy package rejected: %v", err)
	}
	complete := testProfileUpdatePackage(t, updateCompletePaths, "complete")
	if _, err := inspectUpdate(complete); err != nil {
		t.Fatalf("complete package rejected: %v", err)
	}
	missing := append([]string(nil), updateCompletePaths[:len(updateCompletePaths)-1]...)
	incomplete := testProfileUpdatePackage(t, missing, "complete")
	if _, err := inspectUpdate(incomplete); err == nil {
		t.Fatal("accepted incomplete complete profile")
	}
	unknown := testProfileUpdatePackage(t, []string{"usr/local/bin/canteen-agent"}, "future-v2")
	if _, err := inspectUpdate(unknown); err == nil {
		t.Fatal("accepted unknown profile")
	}
}

func TestTerminalUpdateManagedDeltaContract(t *testing.T) {
	digest := func(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
	target := make([]updateFile, 0, len(updateCorePaths)+1)
	for _, p := range updateCorePaths {
		mode := int64(420)
		if strings.HasPrefix(p, "usr/local/bin/") || p == "usr/local/lib/screen-maintenance.py" {
			mode = 493
		}
		target = append(target, updateFile{Path: p, SHA256: digest("same"), Mode: mode})
	}
	target = append(target, updateFile{Path: "usr/local/share/screen-kiosk/pages/new.html", SHA256: digest("new"), Mode: 420})
	target = append(target, updateFile{Path: "usr/local/lib/screen-custom.py", SHA256: digest("script"), Mode: 493})
	base := append([]updateFile(nil), target...)
	base[len(base)-2] = updateFile{Path: "usr/local/share/screen-kiosk/pages/new.html", SHA256: digest("old"), Mode: 420}
	base = append(base, updateFile{Path: "usr/local/share/screen-kiosk/obsolete.html", SHA256: digest("gone"), Mode: 420})
	m := updateManifest{Profile: "managed", Version: "1.2.0", Arch: "amd64", MinVersion: "1.1.4", Target: target, Bases: []updateBase{{Version: "1.1.4", Files: base}}, Files: []updateFile{target[len(target)-2]}, Remove: []string{"usr/local/share/screen-kiosk/obsolete.html"}}
	if err := validateUpdateContract(m); err != nil {
		t.Fatalf("valid delta rejected: %v", err)
	}
	m.MinVersion = "1.1.3"
	if err := validateUpdateContract(m); err == nil {
		t.Fatal("accepted minimum below migration floor")
	}
	m.MinVersion = "1.1.4"
	m.Files = nil
	if err := validateUpdateContract(m); err == nil {
		t.Fatal("accepted missing changed payload")
	}
	m.Files = []updateFile{target[len(target)-2]}
	m.Remove = nil
	if err := validateUpdateContract(m); err == nil {
		t.Fatal("accepted missing removal")
	}
	m.Remove = []string{"usr/local/share/screen-kiosk/obsolete.html"}
	m.Target = append(m.Target, updateFile{Path: "etc/passwd", SHA256: digest("bad"), Mode: 420})
	if err := validateUpdateContract(m); err == nil {
		t.Fatal("accepted OS path in target inventory")
	}
}

func TestTerminalUpdateManagedNamespaceBoundaries(t *testing.T) {
	for _, p := range []string{"usr/local/bin/screen-helper", "usr/local/lib/screen-helper.py", "usr/local/lib/screen-kiosk/tool.py", "usr/local/share/screen-kiosk/pages/home.html", "etc/systemd/system/screen-extra.timer", "etc/canteen-agent/config.json", "etc/screen-kiosk.conf", "etc/X11/xorg.conf.d/10-kiosk.conf", "etc/xdg/openbox/rc.xml", "etc/screen-kiosk/config.d/feature/one.json", "home/screen/.config/openbox/rc.xml", "home/screen/.config/gtk-3.0/gtk.css", "etc/skel/.config/gtk-3.0/gtk.css"} {
		if !updateManagedPath(p) {
			t.Errorf("expected managed path %q", p)
		}
	}
	for _, p := range []string{"etc/passwd", "etc/screen-kiosk/keys/update.pub", "usr/local/share/screen-kiosk/version", "usr/local/share/screen-kiosk/.hidden", "usr/local/lib/not-screen-owned.py", "usr/local/bin/screen-x/y", "home/screen/.config/openbox/.hidden", "usr/local/share/screen-kiosk/" + strings.Repeat("a", 241)} {
		if updateManagedPath(p) {
			t.Errorf("unexpected managed path %q", p)
		}
	}
}

func managedSnapshotManifest(body []byte) updateManifest {
	d := sha256.Sum256(body)
	digest := hex.EncodeToString(d[:])
	files := make([]updateFile, 0, len(updateCorePaths))
	for _, p := range updateCorePaths {
		mode := int64(420)
		if strings.HasPrefix(p, "usr/local/bin/") {
			mode = 493
		}
		files = append(files, updateFile{Path: p, SHA256: digest, Mode: mode})
	}
	return updateManifest{Profile: "managed", Version: "1.2.3", Arch: "amd64", MinVersion: "1.1.4", Target: append([]updateFile(nil), files...), Files: files}
}

func writeManagedPackage(t *testing.T, m updateManifest, private ed25519.PrivateKey, body []byte) string {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(private, raw))
	filename := filepath.Join(t.TempDir(), "managed.tar.gz")
	f, err := os.Create(filename)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tr := tar.NewWriter(gz)
	write := func(name string, data []byte, mode int64) {
		if err := tr.WriteHeader(&tar.Header{Name: name, Size: int64(len(data)), Mode: mode}); err != nil {
			t.Fatal(err)
		}
		if _, err := tr.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	write("manifest.json", raw, 420)
	write("signature.ed25519", []byte(sig), 420)
	for _, entry := range m.Files {
		write("payload/"+entry.Path, body, entry.Mode)
	}
	if err := tr.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return filename
}

func TestTerminalUpdateDualKeyTrustAndRetirementSigner(t *testing.T) {
	oldPub, oldPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	newPub, newPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TERMINAL_UPDATE_PUBLIC_KEYS", base64.StdEncoding.EncodeToString(oldPub)+", "+base64.StdEncoding.EncodeToString(newPub))
	body := []byte("managed runtime")
	m := managedSnapshotManifest(body)
	if _, err := inspectUpdate(writeManagedPackage(t, m, newPrivate, body)); err != nil {
		t.Fatalf("dual trust did not accept new key: %v", err)
	}
	m.KeyRotation = &updateKeyRotation{PublicKey: base64.StdEncoding.EncodeToString(newPub)}
	if _, err := inspectUpdate(writeManagedPackage(t, m, oldPrivate, body)); err != nil {
		t.Fatalf("staged rotation rejected old-key signature: %v", err)
	}
	m.KeyRotation.RetirePrevious = true
	if _, err := inspectUpdate(writeManagedPackage(t, m, newPrivate, body)); err != nil {
		t.Fatalf("retirement rejected new-key signature: %v", err)
	}
	if _, err := inspectUpdate(writeManagedPackage(t, m, oldPrivate, body)); err == nil {
		t.Fatal("accepted retirement signed by previous key")
	}
	m.KeyRotation.PublicKey = base64.StdEncoding.EncodeToString(oldPub)
	if _, err := inspectUpdate(writeManagedPackage(t, m, oldPrivate, body)); err == nil {
		t.Fatal("accepted retirement where the old key declared itself as the new key")
	}
	m.KeyRotation.PublicKey = base64.StdEncoding.EncodeToString(newPub)
	t.Setenv("TERMINAL_UPDATE_PUBLIC_KEYS", base64.StdEncoding.EncodeToString(newPub))
	if _, err := inspectUpdate(writeManagedPackage(t, m, newPrivate, body)); err == nil {
		t.Fatal("accepted retirement with only one trusted key")
	}
}

func TestUpdatePublicKeysKeepsLegacySingleKeyFallback(t *testing.T) {
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TERMINAL_UPDATE_PUBLIC_KEY", base64.StdEncoding.EncodeToString(public))
	previous, had := os.LookupEnv("TERMINAL_UPDATE_PUBLIC_KEYS")
	if err := os.Unsetenv("TERMINAL_UPDATE_PUBLIC_KEYS"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if had {
			_ = os.Setenv("TERMINAL_UPDATE_PUBLIC_KEYS", previous)
		} else {
			_ = os.Unsetenv("TERMINAL_UPDATE_PUBLIC_KEYS")
		}
	})
	keys, err := updatePublicKeys()
	if err != nil || len(keys) != 1 || !bytes.Equal(keys[0], public) {
		t.Fatalf("legacy single-key fallback failed: %v", err)
	}
}

func TestTerminalUpdateConfigMigrationValidation(t *testing.T) {
	digest := func(v string) string { d := sha256.Sum256([]byte(v)); return hex.EncodeToString(d[:]) }
	target := make([]updateFile, 0, len(updateCorePaths)+1)
	for _, p := range updateCorePaths {
		mode := int64(420)
		if strings.HasPrefix(p, "usr/local/bin/") {
			mode = 493
		}
		target = append(target, updateFile{Path: p, SHA256: digest("core"), Mode: mode})
	}
	config := updateFile{Path: "etc/canteen-agent/config.json", SHA256: digest("new-config"), Mode: 420}
	target = append(target, config)
	base := append([]updateFile(nil), target...)
	base[len(base)-1] = updateFile{Path: config.Path, SHA256: digest("old-config"), Mode: 420}
	m := updateManifest{Profile: "managed", Version: "1.2.0", Arch: "amd64", MinVersion: "1.1.4", Target: target, Bases: []updateBase{{Version: "1.1.4", Files: base}}, Files: []updateFile{config}, ConfigMigrations: []updateConfigMigration{{Path: config.Path, From: "/gateway/old_url", To: "/gateway/url"}}}
	if err := validateUpdateContract(m); err != nil {
		t.Fatalf("valid field migration rejected: %v", err)
	}
	m.ConfigMigrations[0].From = "/gateway/id"
	if err := validateUpdateContract(m); err == nil {
		t.Fatal("accepted migration of device identity")
	}
	m.ConfigMigrations[0].From = "/gateway/~2bad"
	if err := validateUpdateContract(m); err == nil {
		t.Fatal("accepted malformed JSON pointer escape")
	}
	m.ConfigMigrations[0] = updateConfigMigration{Path: config.Path, From: "/gateway/old_url", To: "/gateway/old_url/child"}
	if err := validateUpdateContract(m); err == nil {
		t.Fatal("accepted overlapping source and destination pointers")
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

func TestTerminalUpdateSourceVersions(t *testing.T) {
	m := updateManifest{Version: "1.1.14", MinVersion: "1.1.10"}
	for current, want := range map[string]bool{"": false, "1.1.9": false, "1.1.10": true, "1.1.13": true, "1.1.14": false, "1.1.15": false} {
		if m.supportsSource(current) != want {
			t.Errorf("unexpected eligibility for %q", current)
		}
	}
	m.Bases = []updateBase{{Version: "1.1.10"}, {Version: "1.1.13"}}
	if m.supportsSource("1.1.12") || !m.supportsSource("1.1.13") {
		t.Fatal("delta must match a listed source")
	}
}
