package main

import (
	"bytes"
	"compress/gzip"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Only fingerprinted Vite bundles may be cached across releases.
var bundleName = regexp.MustCompile(`^[a-zA-Z0-9_.-]+-[a-zA-Z0-9_-]{8,}\.(js|css|woff2)$`)

func managementAsset(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	if !bundleName.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	serveManagementFile(w, r, "/web/assets/"+name, true)
}

func acceptsGzip(header string) bool {
	for _, item := range strings.Split(header, ",") {
		name, params, err := mime.ParseMediaType(strings.TrimSpace(item))
		if err != nil || name != "gzip" {
			continue
		}
		if q, ok := params["q"]; ok {
			v, err := strconv.ParseFloat(q, 64)
			return err == nil && v > 0 && v <= 1
		}
		return true
	}
	return false
}

func serveManagementFile(w http.ResponseWriter, r *http.Request, path string, immutable bool) {
	f, err := os.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if immutable {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.Header().Add("Vary", "Accept-Encoding")
	if st.Size() < 1024 || filepath.Ext(path) == ".woff2" || r.Header.Get("Range") != "" || !acceptsGzip(r.Header.Get("Accept-Encoding")) {
		http.ServeContent(w, r, path, st.ModTime(), f)
		return
	}
	// Keep live web-directory replacements visible without restarting the server.
	var buf bytes.Buffer
	z, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	_, err = io.Copy(z, f)
	if closeErr := z.Close(); err != nil || closeErr != nil {
		http.Error(w, "read failed", 500)
		return
	}
	w.Header().Set("Content-Encoding", "gzip")
	http.ServeContent(w, r, path, st.ModTime(), bytes.NewReader(buf.Bytes()))
}
