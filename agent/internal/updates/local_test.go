package updates

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalPackageImportAndRevalidation(t *testing.T) {
	oldRoot, oldPrivate, oldSpace := targetRoot, PrivateDir, spaceCheck
	targetRoot, PrivateDir = t.TempDir(), t.TempDir()
	spaceCheck = func(string, uint64) error { return nil }
	t.Cleanup(func() { targetRoot, PrivateDir, spaceCheck = oldRoot, oldPrivate, oldSpace })
	m, raw, sig, key := fixture(t)
	id, path := stageLocalTest(t, m, raw, sig, key)
	s := Status{CurrentVersion: "1.1.2"}
	if e := runLocal(Request{ID: id, Action: "import"}, &s); e != nil {
		t.Fatal(e)
	}
	if s.Source != "local" || !s.Downloaded || !s.Available || s.AvailableVersion != m.Version {
		t.Fatalf("bad status: %+v", s)
	}
	if _, e := os.Stat(path); !os.IsNotExist(e) {
		t.Fatal("upload was not cleaned")
	}
	if e := runLocal(Request{Action: "install", Source: "local", Version: m.Version, PackageSHA256: strings.Repeat("0", 64)}, &s); e == nil {
		t.Fatal("accepted replaced package identity")
	}
	oldCommand, oldHealth, oldLookup := commandHook, healthHook, lookupPath
	t.Cleanup(func() { commandHook, healthHook, lookupPath = oldCommand, oldHealth, oldLookup })
	commandHook = func(...string) error { return nil }
	healthHook = func() error { return nil }
	lookupPath = func(name string) (string, error) { return name, nil }
	for _, directory := range []string{"usr/local/bin", "usr/local/share/screen-kiosk", "var/lib/screen-kiosk"} {
		if e := os.MkdirAll(rootPath(directory), 0700); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.WriteFile(rootPath("usr/local/share/screen-kiosk/version"), []byte("1.1.2\n"), 0644); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(rootPath("var/lib/screen-kiosk/version"), []byte("v1.1.2\n"), 0644); e != nil {
		t.Fatal(e)
	}
	if e := runLocal(Request{Action: "install", Source: "local", Version: m.Version, PackageSHA256: s.PackageSHA256}, &s); e != nil {
		t.Fatal(e)
	}
	if installed() != m.Version || s.Status != "succeeded" {
		t.Fatalf("installation failed: %+v", s)
	}
	if e := os.WriteFile(PrivateDir+"/local-package.tar.gz", []byte("tampered"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := runLocal(Request{Action: "install", Source: "local", Version: m.Version, PackageSHA256: s.PackageSHA256}, &s); e == nil {
		t.Fatal("accepted damaged cached package")
	}
}

func TestLocalMetadataRejectsInvalidArchive(t *testing.T) {
	if _, _, e := localMetadata([]byte("invalid")); e == nil {
		t.Fatal("accepted invalid archive")
	}
}

func stageLocalTest(t *testing.T, m Manifest, raw []byte, sig string, key []byte) (string, string) {
	t.Helper()
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	for _, entry := range []struct {
		name string
		body []byte
		mode int64
	}{
		{"manifest.json", raw, 0644}, {"signature.ed25519", []byte(sig), 0644},
		{"payload/" + m.Files[0].Path, []byte(testAgentPayload), 0755},
	} {
		if e := tw.WriteHeader(&tar.Header{Name: entry.name, Size: int64(len(entry.body)), Mode: entry.mode, Typeflag: tar.TypeReg}); e != nil {
			t.Fatal(e)
		}
		if _, e := tw.Write(entry.body); e != nil {
			t.Fatal(e)
		}
	}
	if e := tw.Close(); e != nil {
		t.Fatal(e)
	}
	if e := gz.Close(); e != nil {
		t.Fatal(e)
	}
	keyPath := rootPath("/etc/screen-kiosk/update-public-key")
	if e := os.MkdirAll(filepath.Dir(keyPath), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(keyPath, []byte(base64.StdEncoding.EncodeToString(key)), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.MkdirAll(rootPath(StateDir), 0700); e != nil {
		t.Fatal(e)
	}
	id := strings.Repeat("a", 32)
	path := rootPath(StateDir + "/upload-" + id + ".tar.gz")
	if e := os.WriteFile(path, archive.Bytes(), 0600); e != nil {
		t.Fatal(e)
	}
	return id, path
}

func TestLocalAgentImport(t *testing.T) {
	oldRoot, oldPrivate, oldSpace := targetRoot, PrivateDir, spaceCheck
	targetRoot, PrivateDir = t.TempDir(), t.TempDir()
	spaceCheck = func(string, uint64) error { return nil }
	t.Cleanup(func() { targetRoot, PrivateDir, spaceCheck = oldRoot, oldPrivate, oldSpace })
	m, _, _, _ := fixture(t)
	m.Profile = "agent"
	key, priv, _ := ed25519.GenerateKey(rand.Reader)
	raw, _ := json.Marshal(m)
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, raw))
	dest := rootPath(agentPath)
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		t.Fatal(err)
	}
	setCurrent := func(v string) {
		if err := os.WriteFile(dest, []byte("#!/bin/sh\necho "+v+"\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	setCurrent("1.1.0")
	id, _ := stageLocalTest(t, m, raw, sig, key)
	s := Status{CurrentVersion: "9.0.0"}
	if err := runLocal(Request{ID: id, Action: "import"}, &s); err != nil {
		t.Fatal(err)
	}
	if s.Component != "agent" || s.CurrentVersion != "1.1.0" || s.AvailableVersion != m.Version || !s.Downloaded {
		t.Fatalf("wrong component: %+v", s)
	}
	setCurrent("1.3.0")
	if err := runLocal(Request{Action: "install", Version: m.Version, PackageSHA256: s.PackageSHA256}, &s); err == nil || !strings.Contains(err.Error(), "not a newer") {
		t.Fatalf("expected downgrade refusal after import: %v", err)
	}
	if _, err := verifyAgentRelease(raw, sig, "0.9.0"); err == nil {
		t.Fatal("accepted old baseline")
	}
	if _, err := verifyAgentRelease(raw, sig+"!", "1.1.0"); err == nil {
		t.Fatal("accepted bad signature")
	}
}
