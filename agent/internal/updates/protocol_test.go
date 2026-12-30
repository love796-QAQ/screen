package updates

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
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

const testAgentPayload = "#!/bin/sh\necho 1.2.0\n"

func fixture(t *testing.T) (Manifest, []byte, string, []byte) {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	sum := sha256.Sum256([]byte(testAgentPayload))
	m := Manifest{Version: "1.2.0", Arch: "amd64", MinVersion: "1.0.0", Files: []File{{Path: "usr/local/bin/canteen-agent", SHA256: hex.EncodeToString(sum[:]), Mode: 0755}}}
	b, _ := json.Marshal(m)
	return m, b, base64.StdEncoding.EncodeToString(ed25519.Sign(priv, b)), pub
}
func TestVerify(t *testing.T) {
	_, b, s, k := fixture(t)
	if _, e := Verify(b, s, k, "1.1.0", "amd64"); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct{ v, a string }{{"1.2.0", "amd64"}, {"1.3.0", "amd64"}, {"0.9.0", "amd64"}, {"1.1.0", "arm64"}} {
		if _, e := Verify(b, s, k, tc.v, tc.a); e == nil {
			t.Fatal("accepted invalid release", tc)
		}
	}
	b[2] ^= 1
	if _, e := Verify(b, s, k, "1.1.0", "amd64"); e == nil {
		t.Fatal("accepted wrong signature")
	}
}

func TestRecoverBusyStatusWithoutTransaction(t *testing.T) {
	oldDir, oldRoot := PrivateDir, targetRoot
	defer func() { PrivateDir, targetRoot = oldDir, oldRoot }()
	PrivateDir, targetRoot = t.TempDir(), t.TempDir()
	os.MkdirAll(rootPath("usr/local/share/screen-kiosk"), 0755)
	os.WriteFile(rootPath("usr/local/share/screen-kiosk/version"), []byte("1.1.1\n"), 0644)
	for _, phase := range []string{"checking", "downloading"} {
		if err := writeJSON(PrivateDir+"/status.json", Status{Status: "running", Phase: phase, Available: true, Downloaded: true}); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(PrivateDir+"/package.tmp", []byte("partial archive"), 0600)
		if err := recoverTransaction(); err != nil {
			t.Fatal(err)
		}
		if err := recoverIncompleteStatus(); err != nil {
			t.Fatal(err)
		}
		var s Status
		b, _ := os.ReadFile(PrivateDir + "/status.json")
		if err := json.Unmarshal(b, &s); err != nil {
			t.Fatal(err)
		}
		if s.Status != "failed" || s.Phase != "complete" || s.Available || s.Downloaded || s.CurrentVersion != "1.1.1" {
			t.Fatalf("stale busy status: %+v", s)
		}
		if b, _ := os.ReadFile(PrivateDir + "/package.tmp"); string(b) != "partial archive" {
			t.Fatal("partial download was lost")
		}
	}
	if err := writeJSON(PrivateDir+"/status.json", Status{Status: "succeeded", CurrentVersion: "1.1.2"}); err != nil {
		t.Fatal(err)
	}
	if err := recoverIncompleteStatus(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(PrivateDir + "/status.json")
	var s Status
	json.Unmarshal(b, &s)
	if s.Status != "succeeded" {
		t.Fatal("completed update was changed")
	}
}

func TestInstalledReleaseIsNotOfferedAgain(t *testing.T) {
	s := Status{CurrentVersion: "1.1.1", Available: true, AvailableVersion: "1.1.2", Downloaded: true, Status: "running", Phase: "installing"}
	s.complete("1.1.2")
	if s.Available || s.Downloaded || s.AvailableVersion != "" || s.CurrentVersion != "1.1.2" || s.Status != "succeeded" {
		t.Fatalf("installed release remains actionable: %+v", s)
	}
	old := PrivateDir
	defer func() { PrivateDir = old }()
	PrivateDir = t.TempDir()
	writeJSON(PrivateDir+"/status.json", Status{Status: "succeeded", CurrentVersion: "1.1.2", AvailableVersion: "1.1.2", Available: true, Downloaded: true})
	if err := recoverIncompleteStatus(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(PrivateDir + "/status.json")
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	if s.Available || s.Downloaded || s.AvailableVersion != "" {
		t.Fatal("legacy success record remains actionable")
	}
}
func TestTarValidation(t *testing.T) {
	m, raw, sig, _ := fixture(t)
	for _, attack := range []string{"", "../escape", "payload/usr/local/bin/canteen-agent-link", "duplicate", "symlink", "digest"} {
		var b bytes.Buffer
		gz := gzip.NewWriter(&b)
		tw := tar.NewWriter(gz)
		add := func(name string, data []byte, typ byte) {
			tw.WriteHeader(&tar.Header{Name: name, Size: int64(len(data)), Mode: 0755, Typeflag: typ})
			tw.Write(data)
		}
		add("manifest.json", raw, tar.TypeReg)
		add("signature.ed25519", []byte(sig), tar.TypeReg)
		payload := []byte(testAgentPayload)
		if attack == "digest" {
			payload = []byte("no")
		}
		add("payload/"+m.Files[0].Path, payload, tar.TypeReg)
		switch attack {
		case "duplicate":
			add("manifest.json", raw, tar.TypeReg)
		case "symlink":
			add("payload/x", nil, tar.TypeSymlink)
		case "../escape", "payload/usr/local/bin/canteen-agent-link":
			add(attack, nil, tar.TypeReg)
		}
		tw.Close()
		gz.Close()
		e := Extract(&b, t.TempDir(), m, raw, sig)
		if attack == "" && e != nil {
			t.Fatal(e)
		}
		if attack != "" && e == nil {
			t.Fatal("accepted attack", attack)
		}
	}
}
func TestSource(t *testing.T) {
	base, e := sameSource(mustURL("http://manager:8080"), "/api/pkg")
	if e != nil || base.Host != "manager:8080" {
		t.Fatal(e)
	}
	for _, s := range []string{"http://evil/pkg", "//evil/pkg", "https://manager:8080/pkg", "http://user@manager:8080/pkg"} {
		if _, e := sameSource(mustURL("http://manager:8080"), s); e == nil {
			t.Fatal("accepted external source", s)
		}
	}
}

func mustURL(s string) *url.URL { u, _ := url.Parse(s); return u }
func TestRollbackAndInterruptedRecovery(t *testing.T) {
	root := t.TempDir()
	backup := t.TempDir()
	p := "usr/local/bin/canteen-agent"
	added := "usr/local/bin/screen-terminal-control"
	for _, base := range []string{root, backup} {
		if e := os.MkdirAll(filepath.Join(base, "usr/local/bin"), 0700); e != nil {
			t.Fatal(e)
		}
	}
	os.WriteFile(filepath.Join(root, p), []byte("new"), 0755)
	os.WriteFile(filepath.Join(root, added), []byte("new-only"), 0755)
	os.WriteFile(filepath.Join(backup, p), []byte("old"), 0755)
	files := []backupFile{{Path: p, Existed: true, Mode: 0755}, {Path: added, Existed: false}}
	for i := 0; i < 2; i++ {
		if e := restoreFiles(root, backup, files); e != nil {
			t.Fatal(e)
		}
		b, _ := os.ReadFile(filepath.Join(root, p))
		if string(b) != "old" {
			t.Fatal("old version not restored")
		}
		if _, e := os.Stat(filepath.Join(root, added)); !os.IsNotExist(e) {
			t.Fatal("new-only file not removed")
		}
	}
	if e := restoreFiles(root, backup, []backupFile{{Path: "var/lib/canteen-agent/agent.key"}}); e == nil {
		t.Fatal("allowed identity overwrite")
	}
}
func TestInstallTransactionSandbox(t *testing.T) {
	for _, failure := range []string{"none", "restart", "health", "pending", "recovery"} {
		t.Run(failure, func(t *testing.T) {
			oldPrivate, oldRoot, oldCmd, oldHealth, oldSpace, oldLookup := PrivateDir, targetRoot, commandHook, healthHook, spaceCheck, lookupPath
			t.Cleanup(func() {
				PrivateDir, targetRoot, commandHook, healthHook, spaceCheck, lookupPath = oldPrivate, oldRoot, oldCmd, oldHealth, oldSpace, oldLookup
			})
			PrivateDir = t.TempDir()
			targetRoot = t.TempDir()
			stage := t.TempDir()
			for _, p := range []string{"usr/local/bin", "usr/local/share/screen-kiosk", "var/lib/screen-kiosk"} {
				os.MkdirAll(rootPath(p), 0700)
				os.MkdirAll(filepath.Join(stage, p), 0700)
			}
			p := "usr/local/bin/canteen-agent"
			oldBinary, newBinary := "#!/bin/sh\necho 1.0.0\n", "#!/bin/sh\necho 1.1.0\n"
			os.WriteFile(rootPath(p), []byte(oldBinary), 0755)
			os.WriteFile(rootPath("usr/local/share/screen-kiosk/version"), []byte("1.0.0\n"), 0644)
			os.WriteFile(rootPath("var/lib/screen-kiosk/version"), []byte("v1.0.0\noldcommit\n"), 0644)
			os.WriteFile(filepath.Join(stage, p), []byte(newBinary), 0755)
			m := Manifest{Version: "1.1.0", Files: []File{{Path: p, Mode: 0755}}}
			spaceCheck = func(string, uint64) error { return nil }
			lookupPath = func(s string) (string, error) { return s, nil }
			commandHook = func(a ...string) error {
				if failure == "restart" && len(a) > 1 && a[1] == "start" {
					return fmt.Errorf("injected restart failure")
				}
				return nil
			}
			healthHook = func() error {
				if failure == "health" {
					return fmt.Errorf("injected health failure")
				}
				return nil
			}
			if failure == "pending" {
				os.WriteFile(rootPath("var/lib/screen-kiosk/network-pending.json"), []byte("{}"), 0600)
			}
			if failure == "recovery" {
				os.MkdirAll(filepath.Join(PrivateDir, "backup/usr/local/bin"), 0700)
				os.WriteFile(filepath.Join(PrivateDir, "backup", p), []byte(oldBinary), 0755)
				os.WriteFile(rootPath(p), []byte("interrupted-new"), 0755)
				j := journal{OldVersion: "1.0.0", OldDisplay: []byte("v1.0.0\noldcommit\n"), HadDisplay: true, Files: []backupFile{{Path: p, Existed: true, Mode: 0755}}}
				writeJSON(filepath.Join(PrivateDir, "transaction.json"), j)
				if e := recoverTransaction(); e != nil {
					t.Fatal(e)
				}
				if e := recoverTransaction(); e != nil {
					t.Fatal("nonidempotent recovery", e)
				}
			} else {
				e := install(stage, m)
				if failure == "none" && e != nil {
					t.Fatal(e)
				}
				if failure != "none" && e == nil {
					t.Fatal("injected failure ignored")
				}
			}
			b, _ := os.ReadFile(rootPath(p))
			v := installed()
			expected, version := oldBinary, "1.0.0"
			if failure == "none" {
				expected, version = newBinary, "1.1.0"
			}
			if string(b) != expected || v != version {
				t.Fatalf("state=%q version=%s", b, v)
			}
			if _, e := os.Stat(filepath.Join(PrivateDir, "transaction.json")); !os.IsNotExist(e) {
				t.Fatal("transaction not cleared")
			}
			if failure != "none" {
				display, _ := os.ReadFile(rootPath("var/lib/screen-kiosk/version"))
				if string(display) != "v1.0.0\noldcommit\n" {
					t.Fatal("display version not restored")
				}
			}
		})
	}
}
