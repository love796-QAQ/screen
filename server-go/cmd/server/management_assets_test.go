package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestManagementDelivery(t *testing.T) {
	mux := new(app).managementRoutes()
	for _, url := range []string{"/admin-ui.css", "/device-share.js", "/assets/private.env", "/assets/dir%2Fapp-12345678.js", "/assets/app.js"} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
		if w.Code != 404 {
			t.Errorf("%s: %d", url, w.Code)
		}
	}
	for _, url := range []string{"/admin", "/terminal.html", "/sftp.html", "/auth.js", "/scrollbars.css", "/assets/app-12345678.js", "/api/v1/scans/abc/results"} {
		_, pattern := mux.Handler(httptest.NewRequest("GET", url, nil))
		if pattern == "" {
			t.Errorf("missing route %s", url)
		}
	}
	path := filepath.Join(t.TempDir(), "app-12345678.js")
	data := bytes.Repeat([]byte("window.test=1;"), 250)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, encoding := range []string{"gzip, br", "gzip;q=0", ""} {
		r := httptest.NewRequest("GET", "/assets/app-12345678.js", nil)
		r.Header.Set("Accept-Encoding", encoding)
		w := httptest.NewRecorder()
		serveManagementFile(w, r, path, true)
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
			t.Fatal(w.Result())
		}
		var stream io.Reader = w.Body
		if encoding == "gzip, br" {
			z, err := gzip.NewReader(stream)
			if err != nil {
				t.Fatal(err)
			}
			defer z.Close()
			stream = z
		} else if w.Header().Get("Content-Encoding") != "" {
			t.Fatal(encoding)
		}
		got, err := io.ReadAll(stream)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatal(encoding, err)
		}
	}
}

func TestManagementErrorContract(t *testing.T) {
	w := httptest.NewRecorder()
	gatewayMutationError(w, errors.New("private database detail"))
	var body map[string]string
	if json.Unmarshal(w.Body.Bytes(), &body) != nil || w.Code != 500 || body["code"] != "INTERNAL_SERVER_ERROR" || body["error"] == "" || bytes.Contains(w.Body.Bytes(), []byte("private")) {
		t.Fatal(w.Body.String())
	}
}

func TestPageGzipReuseAndReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "admin.html")
	c := new(compressedPage)
	load := func() ([]byte, string) {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		data, tag, err := c.load(f, st)
		if err != nil {
			t.Fatal(err)
		}
		return data, tag
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte("a"), 2048), 0600); err != nil {
		t.Fatal(err)
	}
	a, tag := load()
	b, again := load()
	if &a[0] != &b[0] || tag != again {
		t.Fatal("compressed bytes not reused")
	}
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte("b"), 2048), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, c.info.ModTime(), c.info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if data, newTag := load(); newTag == tag || bytes.Equal(a, data) {
		t.Fatal("stale compressed page")
	}
}
