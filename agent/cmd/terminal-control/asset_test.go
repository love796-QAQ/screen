package main

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAssetCachingGzipAndHeaders(t *testing.T) {
	s := &service{jobs: map[string]job{}}
	mux := http.NewServeMux()
	s.installHandlers(mux, true)

	for _, path := range []string{"/", "/index.html"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("%s: expected 200, got %d", path, rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
			t.Fatalf("%s: expected Cache-Control no-cache, got %q", path, got)
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("%s: expected X-Content-Type-Options nosniff, got %q", path, got)
		}
		if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
			t.Fatalf("%s: expected X-Frame-Options DENY, got %q", path, got)
		}
		if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
			t.Fatalf("%s: expected gzip encoding, got %q", path, got)
		}
		etag := rec.Header().Get("ETag")
		if etag == "" {
			t.Fatalf("%s: missing ETag", path)
		}
		zr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
		if err != nil {
			t.Fatalf("%s: invalid gzip body: %v", path, err)
		}
		plain, err := io.ReadAll(zr)
		_ = zr.Close()
		if err != nil || !bytes.Contains(plain, []byte("themeToggle")) {
			t.Fatalf("%s: decompressed body unexpected (err=%v, len=%d)", path, err, len(plain))
		}

		// Conditional request returns 304 Not Modified
		req304 := httptest.NewRequest(http.MethodGet, path, nil)
		req304.Header.Set("If-None-Match", etag)
		rec304 := httptest.NewRecorder()
		mux.ServeHTTP(rec304, req304)
		if rec304.Code != http.StatusNotModified {
			t.Fatalf("%s: expected 304, got %d", path, rec304.Code)
		}
		if rec304.Body.Len() != 0 {
			t.Fatalf("%s: expected empty 304 body, got %d bytes", path, rec304.Body.Len())
		}

		// HEAD returns 200 with headers and empty body
		reqHead := httptest.NewRequest(http.MethodHead, path, nil)
		reqHead.Header.Set("Accept-Encoding", "gzip")
		recHead := httptest.NewRecorder()
		mux.ServeHTTP(recHead, reqHead)
		if recHead.Code != http.StatusOK || recHead.Body.Len() != 0 || recHead.Header().Get("ETag") != etag {
			t.Fatalf("%s HEAD unexpected: code=%d len=%d etag=%q", path, recHead.Code, recHead.Body.Len(), recHead.Header().Get("ETag"))
		}
	}

	// Verify static CSS/JS assets serve gzip when accepted and uncompressed on gzip;q=0
	for _, path := range []string{"/style.css", "/app.js"} {
		reqNoGz := httptest.NewRequest(http.MethodGet, path, nil)
		reqNoGz.Header.Set("Accept-Encoding", "gzip;q=0")
		recNoGz := httptest.NewRecorder()
		mux.ServeHTTP(recNoGz, reqNoGz)
		if recNoGz.Code != http.StatusOK || recNoGz.Header().Get("Content-Encoding") == "gzip" {
			t.Fatalf("%s with gzip;q=0 unexpected: code=%d enc=%q", path, recNoGz.Code, recNoGz.Header().Get("Content-Encoding"))
		}
		if recNoGz.Header().Get("X-Frame-Options") != "" {
			t.Fatalf("%s should not set X-Frame-Options", path)
		}
	}

	// Check q-value precedence: gzip;q=0, gzip;q=1 accepts gzip
	if !acceptsGzipEncoding("gzip;q=0, gzip;q=1") {
		t.Fatal("expected gzip;q=0, gzip;q=1 to accept gzip")
	}
	if acceptsGzipEncoding("gzip;q=0") {
		t.Fatal("expected gzip;q=0 to reject gzip")
	}

	// Unknown path returns 404 instead of index.html
	req404 := httptest.NewRequest(http.MethodGet, "/does-not-exist", nil)
	rec404 := httptest.NewRecorder()
	mux.ServeHTTP(rec404, req404)
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("/does-not-exist: expected 404, got %d", rec404.Code)
	}
}
