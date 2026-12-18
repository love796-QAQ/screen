package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Optional real-node probe: the isolated target must serve SSH on port 22.
// The test never launches a shell or modifies a device or system service.
func probeRealHeadscaleClient(t *testing.T, want bool) {
	t.Helper()
	binary := os.Getenv("TEST_HEADSCALE_PROBE_TAILSCALE")
	socket := os.Getenv("TEST_HEADSCALE_PROBE_SOCKET")
	target := os.Getenv("TEST_HEADSCALE_PROBE_TARGET")
	if binary == "" && socket == "" && target == "" {
		return
	}
	if binary == "" || socket == "" || target == "" {
		t.Fatal("all TEST_HEADSCALE_PROBE_* variables must be set")
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		// Prime the peer-to-peer discovery path; a test relay may be offline.
		pingCtx, pingCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = exec.CommandContext(pingCtx, binary, "--socket="+socket, "ping", "--timeout=2s", "--c=1", target).Run()
		pingCancel()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		cmd := exec.CommandContext(ctx, binary, "--socket="+socket, "nc", target, "22")
		var out bytes.Buffer
		cmd.Stdout = &out
		stdin, err := cmd.StdinPipe()
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			cancel()
			t.Fatal(err)
		}
		_ = cmd.Wait()
		_ = stdin.Close()
		cancel()
		if strings.Contains(out.String(), "SSH-") == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("real client access did not converge to allowed=%v", want)
		}
		time.Sleep(time.Second)
	}
}
