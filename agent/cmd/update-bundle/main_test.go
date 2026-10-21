package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestReproducibleBundle(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "root")
	for _, p := range []string{"usr/local/bin", "usr/local/share/screen-kiosk"} {
		os.MkdirAll(filepath.Join(root, p), 0700)
	}
	source := filepath.Join(tmp, "main.go")
	os.WriteFile(source, []byte("package main\nvar agentVersion string\nfunc main(){println(agentVersion)}\n"), 0600)
	for _, name := range []string{"canteen-agent", "screen-terminal-control"} {
		cmd := exec.Command("go", "build", "-ldflags=-X main.agentVersion=1.2.0", "-o", filepath.Join(root, "usr/local/bin", name), source)
		cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0")
		if b, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("fixture build: %v %s", e, b)
		}
	}
	os.WriteFile(filepath.Join(root, "usr/local/share/screen-kiosk/version"), []byte("1.2.0\n"), 0644)
	key, pub := filepath.Join(tmp, "private"), filepath.Join(tmp, "public")
	if e := run("", "", "", "", key, pub, "", true); e != nil {
		t.Fatal(e)
	}
	if e := run("", "", "", "", key, pub, "", true); e == nil {
		t.Fatal("overwrote private key")
	}
	publicBefore, _ := os.ReadFile(pub)
	otherKey := filepath.Join(tmp, "second-private")
	if e := run("", "", "", "", otherKey, pub, "", true); e == nil {
		t.Fatal("overwrote existing public trust root")
	}
	publicAfter, _ := os.ReadFile(pub)
	if !bytes.Equal(publicBefore, publicAfter) {
		t.Fatal("public trust root changed")
	}
	if _, e := os.Stat(otherKey); !os.IsNotExist(e) {
		t.Fatal("left unusable orphan private key")
	}
	var outputs [][]byte
	for _, n := range []string{"one", "two"} {
		out := filepath.Join(tmp, n)
		if e := run(root, "1.2.0", "1.0.0", "notes", key, pub, out, false); e != nil {
			t.Fatal(e)
		}
		b, _ := os.ReadFile(out)
		outputs = append(outputs, b)
	}
	if !bytes.Equal(outputs[0], outputs[1]) {
		t.Fatal("bundle not reproducible")
	}
	os.WriteFile(pub, []byte("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n"), 0644)
	if e := run(root, "1.2.0", "1.0.0", "notes", key, pub, filepath.Join(tmp, "wrong-key"), false); e == nil {
		t.Fatal("accepted mismatched signing and trust keys")
	}
	os.WriteFile(pub, publicBefore, 0644)
	if e := run(root, "1.3.0", "1.0.0", "notes", key, pub, filepath.Join(tmp, "bad"), false); e == nil {
		t.Fatal("allowed version drift")
	}
}
