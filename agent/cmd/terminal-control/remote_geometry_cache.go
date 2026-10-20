package main

import (
	"context"
	"time"
)

type remoteGeometryCacheKey struct{}

// Owned by a single screenshot connection, whose events are processed serially.
// Screen capture and a new connection always obtain fresh geometry.
type remoteGeometryCache struct {
	size displaySize
	at   time.Time
}

func remotePointerGeometry(ctx context.Context, phase string) (displaySize, error) {
	cache, _ := ctx.Value(remoteGeometryCacheKey{}).(*remoteGeometryCache)
	if cache != nil && phase == "move" && !cache.at.IsZero() && time.Since(cache.at) < 500*time.Millisecond {
		return cache.size, nil
	}
	size, err := remoteGeometry(ctx)
	if cache != nil {
		if err != nil {
			cache.at = time.Time{} // Do not reuse stale data after a failed refresh.
		} else {
			cache.size, cache.at = size, time.Now()
		}
	}
	return size, err
}
