package main

import (
	"context"
	"net/http/httptest"
	"testing"
)

func TestManagementNetworkConfirmation(t *testing.T) {
	p := networkPending{ManagementGateway: "gateway-a", ManagementRequest: "request-a"}
	base := httptest.NewRequest("POST", "/api/v1/terminal/network/confirm", nil)
	if managementConfirmationAllowed(p, base) {
		t.Fatal("local request confirmed management change")
	}
	for _, tc := range []struct {
		gateway, request string
		allowed          bool
	}{
		{"gateway-a", "request-a", false},
		{"gateway-b", "request-b", false},
		{"gateway-a", "", false},
		{"gateway-a", "request-b", true},
	} {
		r := base.WithContext(context.WithValue(base.Context(), managementContextKey{}, managementRequest{tc.gateway, tc.request}))
		if managementConfirmationAllowed(p, r) != tc.allowed {
			t.Fatalf("unexpected result for %+v", tc)
		}
	}
	if !managementConfirmationAllowed(networkPending{}, base) {
		t.Fatal("local confirmation rejected")
	}
}
