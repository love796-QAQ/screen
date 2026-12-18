package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
)

// Check live state before replacing a deployment, never on service restart.
func checkMeshDeployment(live bool) error {
	if !headscaleEnrollmentEnabled() || !headscaleClientPolicyEnabled() || !headscaleLANEnabled() || !headscaleOption("HEADSCALE_BROWSER_AUTO_GRANTS", true) {
		return errors.New("remote access requires HEADSCALE_ENROLL_ENABLED and HEADSCALE_MANAGE_CLIENT_POLICY=true; remove disabled userspace, LAN or browser overrides")
	}
	endpoint, err := headscaleNodeURL(strings.TrimSpace(os.Getenv("HEADSCALE_URL")))
	if err != nil {
		return err
	}
	key := strings.TrimSpace(os.Getenv("HEADSCALE_API_KEY"))
	if key == "" {
		return errors.New("set HEADSCALE_API_KEY")
	}
	for _, name := range []string{"HEADSCALE_ENROLL_USER_ID", "HEADSCALE_CLIENT_USER_ID", "HEADSCALE_BROWSER_NODE_ID"} {
		id, err := strconv.ParseUint(os.Getenv(name), 10, 64)
		if err != nil || id == 0 || strconv.FormatUint(id, 10) != os.Getenv(name) {
			return fmt.Errorf("set %s to a positive numeric ID", name)
		}
	}
	if os.Getenv("HEADSCALE_ENROLL_USER_ID") == os.Getenv("HEADSCALE_CLIENT_USER_ID") {
		return errors.New("use separate Headscale users for gateways and clients")
	}
	digest, err := hex.DecodeString(strings.TrimSpace(os.Getenv("HEADSCALE_ENROLL_POLICY_SHA256")))
	if err != nil || len(digest) != 32 {
		return errors.New("set HEADSCALE_ENROLL_POLICY_SHA256 to the verified initial policy digest")
	}
	if !live {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	nodes, err := readHeadscaleNodeDetails(ctx, endpoint, key)
	if err != nil {
		return errors.New("cannot read Headscale nodes; check URL, TLS and API key")
	}
	for _, n := range nodes {
		if n.ID == browserAutoNode() && n.Online && verifiedHeadscaleNodeAddresses(nodes)(n.ID, n.MachineKey).IsValid() && verifiedNodeAddresses(nodes, netip.MustParsePrefix("fd7a:115c:a1e0::/48"))(n.ID, n.MachineKey).IsValid() {
			return nil
		}
	}
	return errors.New("HEADSCALE_BROWSER_NODE_ID must identify the online management node with both mesh addresses; complete registration before upgrading")
}
