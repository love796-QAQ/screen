package agentstate

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestConnectionForLocalUpgrade(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "server-url")
	now := time.Unix(1700000000, 0)
	mark := func(name string, age time.Duration) {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now, now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	check := func(wantConn, wantBind string) {
		t.Helper()
		c, b := Connection(config, dir, now)
		if c != wantConn || b != wantBind {
			t.Fatalf("got %s/%s, want %s/%s", c, b, wantConn, wantBind)
		}
	}
	check("disconnected", "unknown")
	mark("connected", time.Second)
	check("connected", "unbound")
	mark("bound", time.Second)
	check("connected", "bound")
	mark("connected", 65*time.Second)
	check("disconnected", "unknown")
	mark("connected", time.Second)
	mark("server-url", 0)
	check("disconnected", "unknown")
}
