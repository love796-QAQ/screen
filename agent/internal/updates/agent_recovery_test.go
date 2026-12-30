//go:build linux

package updates

import (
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
	for i := 0; i < 2; i++ {
		if e := recoverAgentLocked(false); e != nil || read(r) != "rolled-back" || read(d) != "stable" {
			t.Fatal("interrupted install recovery", e)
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
