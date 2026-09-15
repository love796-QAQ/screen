package main

import "testing"

func TestCanonicalIPAddress(t *testing.T) {
	for _, test := range []struct{ input, want string }{
		{"192.168.1.13/32", "192.168.1.13"},
		{"192.168.1.13", "192.168.1.13"},
		{"2001:db8::8/128", "2001:db8::8"},
		{"  invalid-host  ", "invalid-host"},
	} {
		if got := canonicalIPAddress(test.input); got != test.want {
			t.Errorf("canonicalIPAddress(%q) = %q, want %q", test.input, got, test.want)
		}
	}
}
