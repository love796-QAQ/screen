package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestHeadscaleAccessRecovery(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("uses the Linux Tailscale command contract")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("TEST_TAILSCALE_SHIELDS", filepath.Join(dir, "shields"))
	program := `#!/bin/sh
case "$1" in
	debug)
		printf '{"ControlURL":"https://headscale.test","ShieldsUp":%s}' "$(cat "$TEST_TAILSCALE_SHIELDS")"
		;;
	set)
		printf '%s' "${2#--shields-up=}" > "$TEST_TAILSCALE_SHIELDS"
		;;
	*) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "tailscale"), []byte(program), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(os.Getenv("TEST_TAILSCALE_SHIELDS"), []byte("true"), 0600); err != nil {
		t.Fatal(err)
	}
	// Imitate persisted preferences and the marker left by a killed agent.
	if err := os.WriteFile(os.Getenv("TEST_TAILSCALE_SHIELDS"), []byte("false"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(headscaleAccessMarker(dir), []byte("https://headscale.test"), 0600); err != nil {
		t.Fatal(err)
	}
	if !restoreHeadscaleShields(dir) {
		t.Fatal("failed to restore shields from the recovery marker")
	}
	data, err := os.ReadFile(os.Getenv("TEST_TAILSCALE_SHIELDS"))
	if err != nil || string(data) != "true" {
		t.Fatal("shields still down after recovery")
	}
	if _, err := os.Stat(headscaleAccessMarker(dir)); !os.IsNotExist(err) {
		t.Fatal("recovery marker still present")
	}

}

func TestHeadscaleRecoveryWithoutMarkerDoesNotInvokeTailscale(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("uses a Linux command fixture")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	called := filepath.Join(dir, "called")
	t.Setenv("TEST_TAILSCALE_CALLED", called)
	if err := os.WriteFile(filepath.Join(dir, "tailscale"), []byte("#!/bin/sh\ntouch \"$TEST_TAILSCALE_CALLED\"\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if !restoreHeadscaleShields(dir) {
		t.Fatal("recovery without a marker should succeed")
	}
	if _, err := os.Stat(called); !os.IsNotExist(err) {
		t.Fatal("recovery without a marker invoked Tailscale")
	}
}
