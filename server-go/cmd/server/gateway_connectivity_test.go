package main

import (
	"testing"
	"time"
)

func TestGatewayConnectedUsesServerHeartbeatWindow(t *testing.T) {
	now := time.Date(2026, 9, 20, 6, 0, 0, 0, time.UTC)
	fresh := now.Add(-59 * time.Second)
	expired := now.Add(-61 * time.Second)
	if !gatewayConnected(&fresh, now) {
		t.Fatal("fresh pending heartbeat must be connected")
	}
	if gatewayConnected(&expired, now) {
		t.Fatal("expired pending heartbeat must be offline")
	}
	if gatewayConnected(nil, now) {
		t.Fatal("missing heartbeat must be offline")
	}
	if !gatewayConnected(&fresh, now) {
		t.Fatal("bound gateway uses the same connectivity window")
	}
}
