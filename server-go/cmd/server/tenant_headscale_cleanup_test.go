package main

import (
	"slices"
	"testing"
)

func TestWithoutGatewayVia6Routes(t *testing.T) {
	got, err := withoutGatewayVia6Routes([]string{
		"192.168.1.0/24",
		"fd7a:115c:a1e0:b1a::/63", // Also covers b1b, outside the 4via6 range.
		"fd7a:115c:a1e0:b1a::/64",
		"fd7a:115c:a1e0:b1a:c0a8:0100::/120",
		"fd7a:115c:a1e0:b1b::/64",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"192.168.1.0/24", "fd7a:115c:a1e0:b1a::/63", "fd7a:115c:a1e0:b1b::/64"}
	if !slices.Equal(got, want) {
		t.Fatalf("remaining approvals=%v want=%v", got, want)
	}
	if _, err := withoutGatewayVia6Routes([]string{"not-a-prefix"}); err == nil {
		t.Fatal("malformed approved route was silently ignored")
	}
}
