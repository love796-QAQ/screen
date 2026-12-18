package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestTerminalStartupWaitIsBoundedByRequest(t *testing.T) {
	s := &remoteSession{GatewayID: "test", TargetType: "terminal_config"}
	a := &app{startedAt: time.Now()}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := a.dialTerminalRead(ctx, s); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("startup skipped readiness wait: %v", err)
	}
	a.startedAt = time.Now().Add(-time.Minute)
	ctx2, cancel2 := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel2()
	if _, err := a.dialTerminalRead(ctx2, s); err == nil || ctx2.Err() != nil {
		t.Fatalf("offline gateway waited outside startup window: %v", err)
	}
}

func TestStartupWaitsForAllGateways(t *testing.T) {
	a := &app{headscalePolicyWake: make(chan struct{}, 1), conns: map[string]*agentConn{}}
	ready := &agentConn{headscaleLAN: headscaleLANPreparation{localReady: map[int]bool{22: true}}}
	a.conns["first"] = ready
	select {
	case a.headscalePolicyWake <- struct{}{}:
	default:
	}
	done := make(chan struct{})
	go func() {
		a.waitForGatewayListeners(context.Background(), []string{"first", "second"}, time.Second)
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("published before the second gateway was ready")
	case <-time.After(20 * time.Millisecond):
	}
	a.mu.Lock()
	a.conns["second"] = ready
	a.mu.Unlock()
	select {
	case a.headscalePolicyWake <- struct{}{}:
	default:
	}
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("did not resume")
	}
}
