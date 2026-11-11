//go:build linux

package updates

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestComponentReadWriteRemove(t *testing.T) {
	root := t.TempDir()
	name := "home/screen/.config/canteen-agent/server-url"
	uid, gid := os.Getuid(), os.Getgid()
	if err := writeComponent(root, name, []byte("https://manager.example/\n"), 0600, uid, gid); err != nil {
		t.Fatal(err)
	}
	got, err := readComponent(root, name, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Exists || string(got.Data) != "https://manager.example/\n" || got.Mode.Perm() != 0600 || got.UID != uid || got.GID != gid {
		t.Fatalf("unexpected component metadata: %+v", got)
	}
	for _, dir := range []string{"home/screen/.config", "home/screen/.config/canteen-agent"} {
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(dir)))
		if err != nil {
			t.Fatal(err)
		}
		if stat, ok := info.Sys().(*syscall.Stat_t); !ok || int(stat.Uid) != uid || int(stat.Gid) != gid {
			t.Fatalf("new directory owner was not applied: %s", dir)
		}
	}
	if err := writeComponent(root, name, []byte("new value"), 0640, uid, gid); err != nil {
		t.Fatal(err)
	}
	got, err = readComponent(root, name, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Data) != "new value" || got.Mode.Perm() != 0640 {
		t.Fatalf("updated component mismatch: %+v", got)
	}
	if err := removeComponent(root, name); err != nil {
		t.Fatal(err)
	}
	got, err = readComponent(root, name, 1024)
	if err != nil || got.Exists {
		t.Fatalf("removed component still exists: %+v, %v", got, err)
	}
	if err := removeComponent(root, name); err != nil {
		t.Fatalf("removing a missing component should succeed: %v", err)
	}
}

func TestComponentPreservesExistingDirectoryOwner(t *testing.T) {
	root := t.TempDir()
	parent := filepath.Join(root, "home/screen/.config")
	if err := os.MkdirAll(parent, 0700); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(parent)
	if err != nil {
		t.Fatal(err)
	}
	stBefore, ok := before.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatal("missing Unix stat data")
	}
	if err := writeComponent(root, "home/screen/.config/openbox/rc.xml", []byte("<rc/>"), 0644, os.Getuid(), os.Getgid()); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(parent)
	if err != nil {
		t.Fatal(err)
	}
	stAfter, ok := after.Sys().(*syscall.Stat_t)
	if !ok || stAfter.Uid != stBefore.Uid || stAfter.Gid != stBefore.Gid || after.Mode().Perm() != before.Mode().Perm() {
		t.Fatal("existing directory owner or mode changed")
	}
}

func TestComponentRejectsSymlinksAndNonregularFiles(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := readComponent(root, "linked/file", 100); err == nil {
		t.Fatal("read followed parent symlink")
	}
	if err := writeComponent(root, "linked/file", []byte("bad"), 0644, -1, -1); err == nil {
		t.Fatal("write followed parent symlink")
	}
	if err := removeComponent(root, "linked/file"); err == nil {
		t.Fatal("remove followed parent symlink")
	}
	if err := os.Symlink(filepath.Join(outside, "target"), filepath.Join(root, "leaf")); err != nil {
		t.Fatal(err)
	}
	if _, err := readComponent(root, "leaf", 100); err == nil {
		t.Fatal("read followed leaf symlink")
	}
	if err := writeComponent(root, "leaf", []byte("bad"), 0644, -1, -1); err == nil {
		t.Fatal("write replaced leaf symlink")
	}
	if err := removeComponent(root, "leaf"); err == nil {
		t.Fatal("remove accepted leaf symlink")
	}
	dir := filepath.Join(root, "directory")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := writeComponent(root, "directory", []byte("bad"), 0644, -1, -1); err == nil {
		t.Fatal("write replaced directory")
	}
	if err := removeComponent(root, "directory"); err == nil {
		t.Fatal("remove accepted directory")
	}
}

func TestComponentRejectsInvalidNamesAndOversize(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"", "/absolute", "../escape", "a/../b", "a//b", `a\b`} {
		if err := writeComponent(root, name, nil, 0644, -1, -1); err == nil {
			t.Errorf("write accepted invalid name %q", name)
		}
	}
	if err := writeComponent(root, "file", []byte("too long"), 0644, -1, -1); err != nil {
		t.Fatal(err)
	}
	if _, err := readComponent(root, "file", 3); err == nil || !strings.Contains(err.Error(), "size limit") {
		t.Fatalf("oversize read error = %v", err)
	}
}
