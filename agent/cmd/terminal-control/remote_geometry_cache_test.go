package main

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestScreenshotGeometryCacheRefreshAndFailure(t *testing.T) {
	previous := remoteGeometry
	t.Cleanup(func() { remoteGeometry = previous })
	calls := 0
	size := displaySize{1920, 1080}
	fail := false
	remoteGeometry = func(context.Context) (displaySize, error) {
		calls++
		if fail {
			return displaySize{}, fmt.Errorf("display unavailable")
		}
		return size, nil
	}
	cache := &remoteGeometryCache{}
	ctx := context.WithValue(context.Background(), remoteGeometryCacheKey{}, cache)
	if _, err := remotePointerGeometry(ctx, "down"); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		got, err := remotePointerGeometry(ctx, "move")
		if err != nil || got != size {
			t.Fatalf("cached move = %v, %v", got, err)
		}
	}
	if calls != 1 {
		t.Fatalf("20 moves repeated geometry queries: %d", calls)
	}
	size = displaySize{1280, 720}
	got, err := remotePointerGeometry(ctx, "up")
	if err != nil || got != size || calls != 2 {
		t.Fatalf("up did not refresh changed display: %v %v %d", got, err, calls)
	}
	cache.at = time.Now().Add(-time.Second)
	if _, err := remotePointerGeometry(ctx, "move"); err != nil || calls != 3 {
		t.Fatalf("expired move did not refresh: %v, %d", err, calls)
	}
	fail = true
	if _, err := remotePointerGeometry(ctx, "down"); err == nil {
		t.Fatal("accepted failed geometry refresh")
	}
	if _, err := remotePointerGeometry(ctx, "move"); err == nil || calls != 5 {
		t.Fatalf("reused stale geometry after failure: %v, %d", err, calls)
	}
	fail = false
	other := context.WithValue(context.Background(), remoteGeometryCacheKey{}, &remoteGeometryCache{})
	if _, err := remotePointerGeometry(other, "move"); err != nil || calls != 6 {
		t.Fatalf("new connection reused old cache: %v, %d", err, calls)
	}
	if _, err := remotePointerGeometry(context.Background(), "move"); err != nil || calls != 7 {
		t.Fatalf("legacy input unexpectedly cached: %v, %d", err, calls)
	}
}
