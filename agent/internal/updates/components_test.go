package updates

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func testComponent(name, value string) []byte {
	if name == agentPath {
		if value == "old" {
			return []byte("#!/bin/sh\necho 1.1.4\n")
		}
		return []byte("#!/bin/sh\necho 1.1.5\n")
	}
	return []byte(value)
}

func TestCompleteComponentTransaction(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("complete gateway transactions require Linux file mode semantics")
	}
	for _, failure := range []string{"none", "health", "reload", "dependency", "interrupted"} {
		t.Run(failure, func(t *testing.T) {
			oldPrivate, oldRoot, oldCmd, oldHealth, oldSpace, oldLookup := PrivateDir, targetRoot, commandHook, healthHook, spaceCheck, lookupPath
			t.Cleanup(func() {
				PrivateDir, targetRoot, commandHook, healthHook, spaceCheck, lookupPath = oldPrivate, oldRoot, oldCmd, oldHealth, oldSpace, oldLookup
			})
			PrivateDir, targetRoot = t.TempDir(), t.TempDir()
			stage := t.TempDir()
			m := Manifest{Profile: ProfileComplete, Version: "1.1.5", MinVersion: "1.1.4", Arch: "amd64"}
			for _, name := range CompletePaths {
				mode := os.FileMode(0644)
				if strings.HasPrefix(name, "usr/local/bin/") || strings.HasSuffix(name, "screen-maintenance.py") {
					mode = 0755
				}
				for _, root := range []string{targetRoot, stage} {
					p := filepath.Join(root, name)
					if e := os.MkdirAll(filepath.Dir(p), 0755); e != nil {
						t.Fatal(e)
					}
					data := testComponent(name, "old")
					if root == stage {
						data = testComponent(name, "new")
					}
					if e := os.WriteFile(p, data, mode); e != nil {
						t.Fatal(e)
					}
				}
				h := sha256.Sum256(testComponent(name, "new"))
				m.Files = append(m.Files, File{Path: name, Mode: int64(mode), SHA256: hex.EncodeToString(h[:])})
			}
			os.MkdirAll(rootPath("var/lib/screen-kiosk"), 0755)
			os.WriteFile(rootPath("var/lib/screen-kiosk/version"), []byte("v1.1.4\nagent=1.1.4\ninstall-mode=offline-or-pxe\n"), 0644)
			os.MkdirAll(rootPath("usr/local/share/screen-kiosk"), 0755)
			os.WriteFile(rootPath("usr/local/share/screen-kiosk/version"), []byte("1.1.4\n"), 0644)
			spaceCheck = func(string, uint64) error { return nil }
			lookupPath = func(s string) (string, error) {
				if failure == "dependency" && s == "x11vnc" {
					return "", fmt.Errorf("missing")
				}
				return s, nil
			}
			var calls []string
			reloadFailed := false
			commandHook = func(a ...string) error {
				calls = append(calls, strings.Join(a, " "))
				if failure == "reload" && len(a) > 1 && a[1] == "daemon-reload" && !reloadFailed {
					reloadFailed = true
					return fmt.Errorf("injected reload failure")
				}
				return nil
			}
			healthHook = func() error {
				if failure == "health" {
					return fmt.Errorf("injected health failure")
				}
				return nil
			}
			if failure == "interrupted" {
				j := journal{Profile: ProfileComplete, OldVersion: "1.1.4"}
				for _, f := range m.Files {
					p := filepath.Join(PrivateDir, "backup", f.Path)
					os.MkdirAll(filepath.Dir(p), 0700)
					os.WriteFile(p, testComponent(f.Path, "old"), os.FileMode(f.Mode))
					os.WriteFile(rootPath(f.Path), testComponent(f.Path, "new"), os.FileMode(f.Mode))
					j.Files = append(j.Files, backupFile{Path: f.Path, Existed: true, Mode: os.FileMode(f.Mode)})
				}
				writeJSON(PrivateDir+"/transaction.json", j)
				if e := recoverTransaction(); e != nil {
					t.Fatal(e)
				}
				if e := recoverTransaction(); e != nil {
					t.Fatal(e)
				}
			} else {
				e := install(stage, m)
				if (e == nil) != (failure == "none") {
					t.Fatalf("failure=%s error=%v", failure, e)
				}
			}
			for _, f := range m.Files {
				b, _ := os.ReadFile(rootPath(f.Path))
				want := "old"
				if failure == "none" {
					want = "new"
				}
				if string(b) != string(testComponent(f.Path, want)) {
					t.Fatalf("%s: %q, want %q", f.Path, b, want)
				}
			}
			allCalls := strings.Join(calls, "\n")
			if failure == "dependency" && strings.Contains(allCalls, "systemctl stop") {
				t.Fatal("stopped services before dependency check")
			}
			if failure != "dependency" && !strings.Contains(allCalls, "systemctl daemon-reload") {
				t.Fatal("did not reload installed/restored units")
			}
			if failure == "none" && !strings.Contains(allCalls, "screen-update --capabilities") {
				t.Fatal("new updater not checked")
			}
		})
	}
}

func TestComponentParentRejectsSymlink(t *testing.T) {
	old := targetRoot
	targetRoot = t.TempDir()
	t.Cleanup(func() { targetRoot = old })
	os.MkdirAll(rootPath("usr/local"), 0755)
	if e := os.Symlink(t.TempDir(), rootPath("usr/local/bin")); e != nil {
		t.Skip(e)
	}
	if e := prepareComponentParent("usr/local/bin/screen-update"); e == nil {
		t.Fatal("followed symlink parent")
	}
}
