package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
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
	data, tag, err := pageGzip[path].load(f, st)
	if err != nil {
		http.Error(w, "read failed", 500)
		return
	}
	w.Header().Set("Content-Encoding", "gzip")
	w.Header().Set("ETag", tag)
	http.ServeContent(w, r, path, st.ModTime(), bytes.NewReader(data))
}

// Bound memory to one representation per entry point. Never cache arbitrary asset names.
var pageGzip = map[string]*compressedPage{
	"/web/admin.html": {}, "/web/terminal.html": {}, "/web/sftp.html": {},
}

type compressedPage struct {
	sync.Mutex
	info os.FileInfo
	data []byte
	tag  string
}

func (c *compressedPage) load(f *os.File, st os.FileInfo) ([]byte, string, error) {
	if c != nil {
		c.Lock()
		defer c.Unlock()
		if c.info != nil && os.SameFile(c.info, st) && c.info.ModTime().Equal(st.ModTime()) && c.info.Size() == st.Size() {
			return c.data, c.tag, nil
		}
	}
	var buf bytes.Buffer
	level := gzip.BestSpeed
	if c != nil {
		level = gzip.DefaultCompression
	}
	z, _ := gzip.NewWriterLevel(&buf, level)
	if _, err := io.Copy(z, f); err != nil {
		return nil, "", err
	}
	if err := z.Close(); err != nil {
		return nil, "", err
	}
	data := buf.Bytes()
	tag := fmt.Sprintf(`"%x"`, sha256.Sum256(data))
	if c != nil {
		c.info, c.data, c.tag = st, data, tag
	}
	return data, tag, nil
}
