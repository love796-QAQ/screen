package main

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSFTPResume(t *testing.T) {
	for _, tc := range []struct {
		start, match string
		code         int
		left         int64
	}{{"bytes=3-", "", 206, 2}, {"bytes=5-", "", 416, 0}, {"bytes=3-", "changed", 200, 5}} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Range", tc.start)
		r.Header.Set("If-Range", tc.match)
		w := httptest.NewRecorder()
		f := strings.NewReader("hello")
		got, ok := sftpResume(w, r, f, 5, time.Unix(100, 0))
		if got != tc.left || w.Code != tc.code || ok != (tc.code < 400) || ok && int64(f.Len()) != got {
			t.Fatal(tc, got, w.Code)
		}
	}
}
