package main

import "testing"

func TestHeadscaleApplicationAuthID(t *testing.T) {
	for _, tc := range []struct {
		input, want string
		ok          bool
	}{
		{" abc123 ", "abc123", true},
		{"https://hs.example/register/abc123", "abc123", true},
		{"https://other.example/register/abc123", "", false},
		{"https://hs.example/register/abc123?x=1", "", false},
		{"https://hs.example/register/a/b", "", false},
		{"", "", false},
		{"a b", "", false},
	} {
		got, ok := headscaleApplicationAuthID(tc.input, "https://hs.example")
		if got != tc.want || ok != tc.ok {
			t.Errorf("input %q: got %q, %v", tc.input, got, ok)
		}
	}
}
