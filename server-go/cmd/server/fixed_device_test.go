package main

import "testing"

func TestFixedWebProtocolCompatibility(t *testing.T) {
	for _, sample := range []struct {
		protocol string
		port     int
		want     string
	}{
		{"http", 443, "http"}, {"https", 80, "https"}, {"", 443, "https"}, {"", 8443, "https"}, {"", 80, "http"},
	} {
		if got := fixedWebProtocol(sample.protocol, sample.port); got != sample.want {
			t.Fatalf("%q/%d: got %q want %q", sample.protocol, sample.port, got, sample.want)
		}
	}
}

func TestFixedSSHCredentialSelectionIsStrict(t *testing.T) {
	if !validSSHCredential("root", "password", "secret") || validSSHCredential("", "password", "secret") {
		t.Fatal("password validation regression")
	}
	if validSSHCredential("root", "private_key", "not a key") {
		t.Fatal("invalid key must not be accepted or fall back")
	}
}
