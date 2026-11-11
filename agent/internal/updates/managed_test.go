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

func record(name string, data []byte, mode int64) File {
	h := sha256.Sum256(data)
	return File{Path: name, Mode: mode, SHA256: hex.EncodeToString(h[:])}
}

func TestManagedNamespaces(t *testing.T) {
	for _, p := range []string{"usr/local/bin/screen-new", "usr/local/lib/screen-kiosk/jobs/new.py", "usr/local/share/screen-kiosk/assets/fonts/test.woff2", "etc/systemd/system/screen-new.service", "etc/polkit-1/rules.d/49-screen-new.rules"} {
		if !ManagedPath(p) {
			t.Errorf("rejected owned namespace %s", p)
		}
	}
	for _, p := range []string{"etc/passwd", "etc/screen-kiosk/update-public-key", "usr/local/share/screen-kiosk/version", "home/screen/config.json", "usr/bin/chromium", "usr/local/bin/other", "etc/systemd/system/ssh.service", "usr/local/share/screen-kiosk/../other", "usr/local/share/screen-kiosk/.hidden", "usr/local/share/screen-kiosk/a\\b"} {
		if ManagedPath(p) {
			t.Errorf("accepted protected path %s", p)
		}
	}
}

func TestManagedSnapshotRequiresInstallableVersionRange(t *testing.T) {
	var files []File
	for _, p := range CorePaths {
		mode := int64(0644)
		if strings.HasPrefix(p, "usr/local/bin/") {
			mode = 0755
		}
		files = append(files, record(p, []byte("snapshot"), mode))
	}
	m := Manifest{Profile: ProfileManaged, Version: "1.1.4", MinVersion: "1.1.4", Target: files, Files: files}
	if e := ValidateManifestFiles(m); e == nil {
		t.Fatal("accepted snapshot with no eligible installed version")
	}
	m.Version = "1.1.5"
	if e := ValidateManifestFiles(m); e != nil {
		t.Fatal(e)
	}
}

func TestUnifiedDeltaTransaction(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux ownership and mode checks")
	}
	for _, scenario := range []string{"success", "health", "baseline-drift", "unsupported-version", "interrupted"} {
		t.Run(scenario, func(t *testing.T) {
			oldPrivate, oldRoot, oldCmd, oldHealth, oldSpace, oldLookup := PrivateDir, targetRoot, commandHook, healthHook, spaceCheck, lookupPath
			t.Cleanup(func() {
				PrivateDir, targetRoot, commandHook, healthHook, spaceCheck, lookupPath = oldPrivate, oldRoot, oldCmd, oldHealth, oldSpace, oldLookup
			})
			PrivateDir, targetRoot = t.TempDir(), t.TempDir()
			stage := t.TempDir()
			base := Base{Version: "1.1.4"}
			for _, p := range CorePaths {
				mode := int64(0644)
				if strings.HasPrefix(p, "usr/local/bin/") || p == "usr/local/lib/screen-maintenance.py" {
					mode = 0755
				}
				f := record(p, []byte("unchanged"), mode)
				base.Files = append(base.Files, f)
				os.MkdirAll(filepath.Dir(rootPath(p)), 0755)
				os.WriteFile(rootPath(p), []byte("unchanged"), os.FileMode(mode))
			}
			removed := "usr/local/share/screen-kiosk/assets/old.txt"
			added := "usr/local/share/screen-kiosk/assets/new.txt"
			os.MkdirAll(filepath.Dir(rootPath(removed)), 0755)
			os.WriteFile(rootPath(removed), []byte("old asset"), 0644)
			target := append([]File(nil), base.Files...)
			base.Files = append(base.Files, record(removed, []byte("old asset"), 0644))
			f := record(added, []byte("new asset"), 0644)
			target = append(target, f)
			m := Manifest{Profile: ProfileManaged, Version: "1.1.5", MinVersion: "1.1.4", Target: target, Bases: []Base{base}, Files: []File{f}, Remove: []string{removed}}
			if e := ValidateManifestFiles(m); e != nil {
				t.Fatal(e)
			}
			os.MkdirAll(filepath.Dir(filepath.Join(stage, added)), 0755)
			os.WriteFile(filepath.Join(stage, added), []byte("new asset"), 0644)
			os.MkdirAll(rootPath("var/lib/screen-kiosk"), 0755)
			os.WriteFile(rootPath("var/lib/screen-kiosk/version"), []byte("v1.1.4\n"), 0644)
			os.WriteFile(rootPath("usr/local/share/screen-kiosk/version"), []byte("1.1.4\n"), 0644)
			var calls []string
			commandHook = func(a ...string) error { calls = append(calls, strings.Join(a, " ")); return nil }
			spaceCheck = func(string, uint64) error { return nil }
			lookupPath = func(s string) (string, error) { return s, nil }
			healthHook = func() error {
				if scenario == "health" {
					return fmt.Errorf("injected")
				}
				return nil
			}
			if scenario == "baseline-drift" {
				os.WriteFile(rootPath(base.Files[0].Path), []byte("locally modified"), 0755)
			}
			if scenario == "unsupported-version" {
				os.WriteFile(rootPath("usr/local/share/screen-kiosk/version"), []byte("1.1.3\n"), 0644)
			}
			if scenario == "interrupted" {
				p := filepath.Join(PrivateDir, "backup", removed)
				os.MkdirAll(filepath.Dir(p), 0700)
				os.WriteFile(p, []byte("old asset"), 0644)
				os.Remove(rootPath(removed))
				os.WriteFile(rootPath(added), []byte("new asset"), 0644)
				writeJSON(PrivateDir+"/transaction.json", journal{Profile: ProfileManaged, OldVersion: "1.1.4", Files: []backupFile{{Path: removed, Existed: true, Mode: 0644}, {Path: added, Existed: false}}})
				if e := recoverTransaction(); e != nil {
					t.Fatal(e)
				}
			} else {
				e := install(stage, m)
				if (e == nil) != (scenario == "success") {
					t.Fatalf("scenario=%s error=%v", scenario, e)
				}
			}
			_, newErr := os.Stat(rootPath(added))
			old, oldErr := os.ReadFile(rootPath(removed))
			if scenario == "success" {
				if newErr != nil || !os.IsNotExist(oldErr) {
					t.Fatal("delta not applied")
				}
			} else if !os.IsNotExist(newErr) || oldErr != nil || string(old) != "old asset" {
				t.Fatal("delta rollback or preflight failed")
			}
			if (scenario == "baseline-drift" || scenario == "unsupported-version") && strings.Contains(strings.Join(calls, "\n"), "systemctl stop") {
				t.Fatal("stopped services before rejecting baseline")
			}
		})
	}
}
