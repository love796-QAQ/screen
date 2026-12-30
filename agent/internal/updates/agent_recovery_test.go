//go:build linux

package updates

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestAgentInterruptedRecovery(t *testing.T) {
	old, priv := targetRoot, PrivateDir
	t.Cleanup(func() { targetRoot, PrivateDir = old, priv })
	targetRoot = t.TempDir()
	PrivateDir = rootPath("var/lib/screen-update")
	for _, dir := range []string{PrivateDir, filepath.Dir(rootPath(AgentResult)), filepath.Dir(rootPath(agentPath))} {
		if e := os.MkdirAll(dir, 0700); e != nil {
			t.Fatal(e)
		}
	}
	write := func(p, v string) {
		if e := os.WriteFile(p, []byte(v), 0755); e != nil {
			t.Fatal(e)
		}
	}
	read := func(p string) string {
		b, e := os.ReadFile(p)
		if e != nil {
			t.Fatal(e)
		}
		return string(b)
	}
	r, d := rootPath(AgentResult), rootPath(agentPath)
	write(r, "running")
	write(d, "stable")
	if e := recoverAgentLocked(false); e != nil || read(r) != "failed" || read(d) != "stable" {
		t.Fatal("download recovery", e)
	}
	write(d+".previous", "stable")
	write(d, "candidate")
	write(r, "running")
	write(filepath.Join(PrivateDir, "agent.pending"), "1.1.9")
	if err := os.Link(d+".previous", d+".restore"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if i == 1 {
			// Power loss after replacing the binary but before clearing the journal.
			write(filepath.Join(PrivateDir, "agent.pending"), "1.1.9")
		}
		if e := recoverAgentLocked(false); e != nil || read(r) != "rolled-back" || read(d) != "stable" {
			t.Fatal("interrupted install recovery", e)
		}
		before, err := os.Stat(d + ".previous")
		if err != nil {
			t.Fatal(err)
		}
		after, err := os.Stat(d)
		if err != nil || !os.SameFile(before, after) {
			t.Fatal("rollback did not reuse the backup")
		}
		if _, err := os.Stat(d + ".restore"); !os.IsNotExist(err) {
			t.Fatal("stale restore link")
		}
	}
}

func TestPreserveAgentOnly(t *testing.T) {
	files := []File{{Path: agentPath, SHA256: "old"}, {Path: "another", SHA256: "target"}}
	current := File{Path: agentPath, SHA256: "installed"}
	got := preserveAgent(files, current)
	if got[0] != current || got[1] != files[1] || files[0].SHA256 != "old" {
		t.Fatal(got)
	}
}

func TestAgentReadyRequiresLiveBinding(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"connected", "bound", "update-ready"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("1.1.14 123"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if !agentReady(dir, "1.1.14", "123") || agentReady(dir, "1.1.14", "124") {
		t.Fatal("wrong process readiness")
	}
	for _, name := range []string{"connected", "bound", "update-ready"} {
		path := filepath.Join(dir, name)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if agentReady(dir, "1.1.14", "123") {
			t.Fatalf("ready without %s", name)
		}
		if err := os.WriteFile(path, []byte("1.1.14 123"), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAgentReplacementGuard(t *testing.T) {
	old := targetRoot
	targetRoot = t.TempDir()
	defer func() { targetRoot = old }()
	stage := t.TempDir()
	for _, dir := range []string{stage, targetRoot} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, agentPath)), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		installed, candidate string
		keep, reject         bool
	}{
		{"", "1.1.14", false, false},
		{"broken", "1.1.13", false, true},
		{"1.1.14", "broken", false, true},
		{"1.1.14", "1.1.13", true, false},
		{"1.1.14", "1.1.14", false, false},
		{"1.1.13", "1.1.14", false, false},
	} {
		for path, v := range map[string]string{rootPath(agentPath): tc.installed, filepath.Join(stage, agentPath): tc.candidate} {
			if v != "" {
				if err := os.WriteFile(path, []byte("#!/bin/sh\necho "+v+"\n"), 0755); err != nil {
					t.Fatal(err)
				}
			}
		}
		keep, err := keepInstalledAgent(stage)
		if (err != nil) != tc.reject || keep != tc.keep {
			t.Fatalf("%+v: keep=%v err=%v", tc, keep, err)
		}
	}
}

func TestBackupAgentSpacePreflight(t *testing.T) {
	oldCheck, oldPrivate := spaceCheck, PrivateDir
	defer func() { spaceCheck, PrivateDir = oldCheck, oldPrivate }()
	PrivateDir = t.TempDir()
	dest := filepath.Join(t.TempDir(), "agent")
	for path, data := range map[string]string{dest: "current", dest + ".previous": "previous"} {
		if err := os.WriteFile(path, []byte(data), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, full := range []string{PrivateDir, filepath.Dir(dest)} {
		spaceCheck = func(path string, size uint64) error {
			if path == full {
				return os.ErrInvalid
			}
			return nil
		}
		if err := backupAgentBinary(dest); err != os.ErrInvalid {
			t.Fatalf("expected preflight failure for %s: %v", full, err)
		}
		if b, err := os.ReadFile(dest + ".previous"); err != nil || string(b) != "previous" {
			t.Fatal("backup overwritten", err)
		}
	}
	spaceCheck = oldCheck
	if err := backupAgentBinary(dest); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(dest + ".previous"); err != nil || string(b) != "current" {
		t.Fatal("backup not refreshed", err)
	}
}

func TestInterruptedAgentStatus(t *testing.T) {
	oldRoot, oldDir := targetRoot, PrivateDir
	targetRoot, PrivateDir = t.TempDir(), t.TempDir()
	t.Cleanup(func() { targetRoot, PrivateDir = oldRoot, oldDir })
	dest := rootPath(agentPath)
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(PrivateDir, "status.json")
	for _, version := range []string{"1.1.13", "1.1.14", ""} {
		if err := os.WriteFile(dest, []byte("#!/bin/sh\necho "+version+"\n"), 0755); err != nil {
			t.Fatal(err)
		}
		s := Status{ID: "local-agent", Component: "agent", Source: "local", Action: "install", Status: "running", Phase: "installing", CurrentVersion: "1.1.13", AvailableVersion: "1.1.14", Available: true, Downloaded: true}
		if err := s.save(); err != nil {
			t.Fatal(err)
		}
		if err := recoverIncompleteStatus(); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var got Status
		if err = json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		if got.ID != s.ID || got.Component != "agent" || got.CurrentVersion != version || got.Status != "failed" || got.Phase != "complete" || got.Available || got.Downloaded || got.AvailableVersion != "" {
			t.Fatalf("unexpected recovered state: %+v", got)
		}
	}
}

func TestAgentStopReleasesBusyStatus(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("recovery requires a root-owned state directory")
	}
	oldRoot, oldDir := targetRoot, PrivateDir
	targetRoot, PrivateDir = t.TempDir(), t.TempDir()
	t.Cleanup(func() { targetRoot, PrivateDir = oldRoot, oldDir })
	s := Status{Component: "agent", Status: "running", Phase: "installing"}
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := RecoverAgent(); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(filepath.Join(PrivateDir, "status.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &s); err != nil || s.Status != "failed" || s.Phase != "complete" {
		t.Fatalf("stop left stale state: %+v, %v", s, err)
	}
}
