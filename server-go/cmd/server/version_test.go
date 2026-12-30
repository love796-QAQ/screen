package main

import "testing"

func TestHealthzPayloadReportsServerVersionAndDependencies(t *testing.T) {
	payload := healthzPayload(true, false)
	if payload["version"] != "1.0.10" {
		t.Fatalf("healthz version = %v, want 1.0.10", payload["version"])
	}
	if payload["ok"] != false || payload["postgres"] != true || payload["redis"] != false {
		t.Fatalf("healthz dependency status = %#v", payload)
	}
}
