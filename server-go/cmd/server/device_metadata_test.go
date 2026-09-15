package main

import "testing"

func TestValidDeviceMetadata(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value string
		max   int
		want  bool
	}{
		{"normal", "晨检仪 01", 160, true},
		{"blank allowed", "", 160, true},
		{"maximum", "12345", 5, true},
		{"too long", "123456", 5, false},
		{"line break", "line\nbreak", 160, false},
		{"nul", "bad\x00value", 160, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := validDeviceMetadata(tc.value, tc.max); got != tc.want {
				t.Fatalf("validDeviceMetadata(%q, %d) = %v, want %v", tc.value, tc.max, got, tc.want)
			}
		})
	}
}
