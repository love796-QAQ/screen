package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
)

const (
	maxSFTPZipFiles         = 64
	maxSFTPZipBytes         = 256 << 20
	sftpDownloadIdleTimeout = 2 * time.Minute
)

type sftpProgressWriter struct {
	w     io.Writer
	mu    sync.Mutex
	timer *time.Timer
}

func (w *sftpProgressWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.timer.Reset(sftpDownloadIdleTimeout)
	w.mu.Unlock()
	return w.w.Write(p)
}
func beginSFTPTransfer(w http.ResponseWriter, parent context.Context) (context.Context, io.Writer, func()) {
	ctx, cancel := context.WithCancel(parent)
	controller := http.NewResponseController(w)
	timer := time.AfterFunc(sftpDownloadIdleTimeout, cancel)
	stop := context.AfterFunc(ctx, func() { _ = controller.SetWriteDeadline(time.Now()) })
	progress := &sftpProgressWriter{w: w, timer: timer}
	return ctx, progress, func() { timer.Stop(); stop(); cancel() }
}

// Renew only after bytes have actually reached the destination. Throttling
// avoids a database and login update for every copy buffer.
type sftpSessionProgressWriter struct {
	w     io.Writer
	touch func() error
	last  time.Time
}

func (w *sftpSessionProgressWriter) Write(p []byte) (int, error) {
	n, err := w.w.Write(p)
	if n > 0 && err == nil && time.Since(w.last) >= 30*time.Second {
		if err = w.touch(); err == nil {
			w.last = time.Now()
		}
	}
	return n, err
}

func (a *app) sftpProgressWriter(ctx context.Context, id string, p loginSession, destination io.Writer, download bool) io.Writer {
	return &sftpSessionProgressWriter{w: destination, touch: func() error {
		return a.touchSFTPTransfer(ctx, id, p, download)
	}}
}

func validSFTPPath(p string) bool {
	if p == "" || len(p) > 4096 || strings.ContainsRune(p, 0) {
		return false
	}
	c := path.Clean(p)
	return c != ".." && !strings.HasPrefix(c, "../")
}

func (a *app) sftpClient(ctx context.Context, remote *remoteSession) (*sftp.Client, func(), error) {
	auth, err := a.sshAuthForSession(ctx, remote)
	if err != nil {
		return nil, nil, err
	}
	client, closeSSH, err := a.sessionSSHClient(ctx, remote, auth)
	auth.Password, auth.PrivateKey = "", ""
	if err != nil {
		return nil, nil, err
	}
	sf, err := sftp.NewClient(client)
	if err != nil {
		closeSSH()
		return nil, nil, err
	}
	return sf, func() {
		closeSSH()
		_ = sf.Close()
	}, nil
}

func (a *app) beginSFTPRequest(w http.ResponseWriter, r *http.Request, id, action string) (context.Context, *remoteSession, func(string), bool) {
	// SFTP mutators are not covered by a generic SSH/session grant.  The
	// runtime gate receives the concrete operation so a read-only role cannot
	// upload, rename, create directories, or remove remote files.
	ctx, remote, release, ok := a.beginSessionWithAction(w, r, id, "ssh", action)
	if !ok {
		return nil, nil, nil, false
	}
	started := time.Now()
	controller := http.NewResponseController(w)
	stopped := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(stopped)
		// Session cancellation must also interrupt a stalled HTTP upload/download.
		_ = controller.SetReadDeadline(time.Now())
		_ = controller.SetWriteDeadline(time.Now())
	})
	return ctx, remote, func(outcome string) {
		if !stop() {
			<-stopped
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			outcome = "expired"
		} else if ctx.Err() != nil {
			outcome = "closed"
		}
		a.recordSessionAudit(context.WithoutCancel(ctx), r, remote, action, outcome, started)
		release()
	}, true
}

type sftpRequest struct {
	Path        string `json:"path"`
	Destination string `json:"destination,omitempty"`
}

type sftpZipRequest struct {
	Paths []string `json:"paths"`
}

func validateSFTPZipPaths(paths []string) ([]string, error) {
	if len(paths) == 0 || len(paths) > maxSFTPZipFiles {
		return nil, errors.New("select 1 to 64 files")
	}
	names := make(map[string]bool, len(paths))
	for _, target := range paths {
		if !validSFTPPath(target) {
			return nil, errors.New("invalid path")
		}
		name := path.Base(target)
		if name == "." || name == "/" || strings.Contains(name, "/") || names[name] {
			return nil, errors.New("duplicate or unsafe archive entry name")
		}
		names[name] = true
	}
	return paths, nil
}

func writeSFTPZipFile(zw *zip.Writer, name string, reader io.Reader, size int64) error {
	if name != path.Base(name) || name == "." || name == "/" || size < 0 {
		return errors.New("unsafe archive entry")
	}
	entry, err := zw.Create(name)
	if err != nil {
		return err
	}
	written, err := io.Copy(entry, io.LimitReader(reader, size+1))
	if err != nil || written != size {
		return errors.New("file changed during archive download")
	}
	return nil
}

func decodeSFTPRequest(w http.ResponseWriter, r *http.Request, req *sftpRequest) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	if err := decoder.Decode(req); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("expected one JSON object")
	}
	return nil
}

const maxSFTPFormBytes = 16 << 10

func sftpUploadLimit() (int64, error) {
	value := os.Getenv("MAX_SFTP_UPLOAD_BYTES")
	if value == "" {
		return 1 << 30, nil
	}
	limit, err := strconv.ParseInt(value, 10, 64)
	if err != nil || limit <= 0 {
		return 0, errors.New("MAX_SFTP_UPLOAD_BYTES must be a positive integer")
	}
	return limit, nil
}

type sftpUploadStream struct {
	request sftpRequest
	reader  *multipart.Reader
	file    *multipart.Part
}

func readSFTPUpload(w http.ResponseWriter, r *http.Request, limit int64) (*sftpUploadStream, error) {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if r.ContentLength > limit {
		return nil, &http.MaxBytesError{Limit: limit}
	}
	reader, err := r.MultipartReader()
	if err != nil {
		return nil, err
	}
	upload := &sftpUploadStream{reader: reader}
	seen := make(map[string]bool, 3)
	remaining := int64(maxSFTPFormBytes)
	for {
		part, err := reader.NextPart()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil, errors.New("file is required")
			}
			return nil, err
		}
		name := part.FormName()
		if part.FileName() != "" {
			if name != "file" || len(seen) != 1 || !validSFTPPath(upload.request.Path) {
				return nil, errors.New("path must precede file")
			}
			upload.file = part
			return upload, nil
		}
		if name != "path" {
			return nil, errors.New("unexpected multipart field")
		}
		if seen[name] {
			return nil, errors.New("duplicate multipart field")
		}
		value, err := io.ReadAll(io.LimitReader(part, remaining+1))
		if err != nil {
			return nil, err
		}
		if int64(len(value)) > remaining {
			return nil, &http.MaxBytesError{Limit: maxSFTPFormBytes}
		}
		remaining -= int64(len(value))
		seen[name] = true
		upload.request.Path = string(value)
	}
}

func (upload *sftpUploadStream) copyTo(destination io.Writer) (int64, error) {
	size, err := io.Copy(destination, upload.file)
	if err != nil {
		return size, err
	}
	if _, err := upload.reader.NextPart(); !errors.Is(err, io.EOF) {
		if err != nil {
			return size, err
		}
		return size, errors.New("file must be the final multipart part")
	}
	return size, nil
}

func sftpUploadErrorStatus(err error) int {
	var limitError *http.MaxBytesError
	if errors.As(err, &limitError) {
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusBadRequest
}

// Each operation revalidates session access and resolves its SSH credential
// server-side from the saved device or Gateway configuration.
func (a *app) sftpList(w http.ResponseWriter, r *http.Request, id string) {
	if !a.auth(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx, remote, finish, ok := a.beginSFTPRequest(w, r, id, "sftp_list")
	if !ok {
		return
	}
	outcome := "failed"
	defer func() { finish(outcome) }()
	var req sftpRequest
	if decodeSFTPRequest(w, r, &req) != nil {
		outcome = "invalid_request"
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	if req.Path == "" {
		req.Path = "."
	}
	if !validSFTPPath(req.Path) {
		outcome = "invalid_request"
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	s, done, err := a.sftpClient(ctx, remote)
	if err != nil {
		outcome = "connection_failed"
		log.Printf("SFTP session %s to %s:%d failed: %v", id, remote.Host, remote.Port, err)
		http.Error(w, friendlySSHError(err), http.StatusBadGateway)
		return
	}
	defer done()
	entries, err := s.ReadDir(req.Path)
	if err != nil {
		http.Error(w, "directory listing failed", http.StatusBadRequest)
		return
	}
	type item struct {
		Name    string    `json:"name"`
		Size    int64     `json:"size"`
		Mode    string    `json:"mode"`
		IsDir   bool      `json:"isDir"`
		ModTime time.Time `json:"modTime"`
	}
	out := make([]item, 0, len(entries))
	for _, entry := range entries {
		out = append(out, item{entry.Name(), entry.Size(), entry.Mode().String(), entry.IsDir(), entry.ModTime()})
	}
	outcome = "completed"
	jsonOut(w, map[string]any{"path": req.Path, "entries": out})
}

func (a *app) sftpUpload(w http.ResponseWriter, r *http.Request, id string) {
	if !a.auth(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx, remote, finish, ok := a.beginSFTPRequest(w, r, id, "sftp_upload")
	if !ok {
		return
	}
	outcome := "failed"
	defer func() { finish(outcome) }()
	limit, err := sftpUploadLimit()
	if err != nil {
		outcome = "configuration_failed"
		http.Error(w, "invalid upload size limit configuration", http.StatusInternalServerError)
		return
	}
	upload, err := readSFTPUpload(w, r, limit)
	if err != nil {
		outcome = "invalid_request"
		http.Error(w, "invalid multipart upload or size limit exceeded", sftpUploadErrorStatus(err))
		return
	}
	s, done, err := a.sftpClient(ctx, remote)
	if err != nil {
		outcome = "connection_failed"
		http.Error(w, friendlySSHError(err), http.StatusBadGateway)
		return
	}
	defer done()
	out, err := s.OpenFile(upload.request.Path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		http.Error(w, "file upload failed", http.StatusBadRequest)
		return
	}
	n, copyErr := upload.copyTo(a.sftpProgressWriter(ctx, id, principal(r), out, false))
	closeErr := out.Close()
	if copyErr != nil {
		http.Error(w, "file upload failed", sftpUploadErrorStatus(copyErr))
		return
	}
	if closeErr != nil {
		http.Error(w, "file upload failed", http.StatusBadRequest)
		return
	}
	outcome = "completed"
	jsonOut(w, map[string]any{"ok": true, "path": upload.request.Path, "size": n})
}

func (a *app) sftpDownload(w http.ResponseWriter, r *http.Request, id string) {
	if !a.auth(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx, remote, finish, ok := a.beginSFTPRequest(w, r, id, "sftp_download")
	if !ok {
		return
	}
	outcome := "failed"
	defer func() { finish(outcome) }()
	transferCtx, output, stopTransfer := beginSFTPTransfer(w, ctx)
	defer stopTransfer()
	targetPath := r.URL.Query().Get("path")
	if !validSFTPPath(targetPath) {
		outcome = "invalid_request"
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	s, done, err := a.sftpClient(transferCtx, remote)
	if err != nil {
		outcome = "connection_failed"
		http.Error(w, friendlySSHError(err), http.StatusBadGateway)
		return
	}
	defer done()
	f, err := s.Open(targetPath)
	if err != nil {
		http.Error(w, "file unavailable", http.StatusNotFound)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 0 {
		http.Error(w, "file unavailable", http.StatusNotFound)
		return
	}
	if r.URL.Query().Get("preflight") == "1" {
		outcome = "completed"
		jsonOut(w, map[string]any{"ok": true, "bytes": info.Size()})
		return
	}
	releaseLease, err := a.acquireSFTPDownloadLease(transferCtx, id)
	if err != nil {
		http.Error(w, "session unavailable", http.StatusNotFound)
		return
	}
	defer releaseLease()
	setSFTPDownloadHeaders(w, targetPath, info.Size())
	progress := a.sftpProgressWriter(transferCtx, id, principal(r), output, true)
	remaining, ok := sftpResume(w, r, f, info.Size(), info.ModTime())
	if !ok {
		return
	}
	if n, err := copySFTPDownload(progress, f, remaining); err != nil {
		if n == 0 {
			w.Header().Del("Content-Disposition")
			w.Header().Del("Content-Length")
			w.Header().Del("Content-Type")
			http.Error(w, "file download failed", http.StatusBadGateway)
			return
		}
		// Abort an incomplete download instead of presenting a clean HTTP EOF.
		panic(http.ErrAbortHandler)
	}
	outcome = "completed"
}

func setSFTPDownloadHeaders(w http.ResponseWriter, targetPath string, size int64) {
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(targetPath)}))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
}

func copySFTPDownload(w io.Writer, src io.Reader, size int64) (int64, error) {
	return io.CopyN(w, src, size)
}

// sftpDownloadZip streams a single archive after all selected targets have
// been preflighted as ordinary files. It deliberately has no directory walk
// or symlink following behavior.
func (a *app) sftpDownloadZip(w http.ResponseWriter, r *http.Request, id string) {
	if !a.auth(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if len(r.URL.RawQuery) > 8192 {
		http.Error(w, "archive request URL is too long", http.StatusRequestURITooLong)
		return
	}
	paths, err := validateSFTPZipPaths(r.URL.Query()["path"])
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, remote, finish, ok := a.beginSFTPRequest(w, r, id, "sftp_download_zip")
	if !ok {
		return
	}
	outcome := "failed"
	defer func() { finish(outcome) }()
	transferCtx, output, stopTransfer := beginSFTPTransfer(w, ctx)
	defer stopTransfer()
	s, done, err := a.sftpClient(transferCtx, remote)
	if err != nil {
		outcome = "connection_failed"
		http.Error(w, friendlySSHError(err), http.StatusBadGateway)
		return
	}
	defer done()
	var total int64
	for _, target := range paths {
		info, err := s.Lstat(target)
		if err != nil || !info.Mode().IsRegular() {
			http.Error(w, "selected item is unavailable, a directory, or a symlink", http.StatusBadRequest)
			return
		}
		if info.Size() < 0 || info.Size() > maxSFTPZipBytes-total {
			http.Error(w, "selected files exceed the 256 MiB archive limit", http.StatusRequestEntityTooLarge)
			return
		}
		total += info.Size()
	}
	if r.URL.Query().Get("preflight") == "1" {
		outcome = "completed"
		jsonOut(w, map[string]any{"ok": true, "count": len(paths), "bytes": total})
		return
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": "sftp-files.zip"}))
	w.Header().Set("Content-Type", "application/zip")
	zw := zip.NewWriter(a.sftpProgressWriter(transferCtx, id, principal(r), output, true))
	var releaseLease func()
	defer func() {
		if releaseLease != nil {
			releaseLease()
		}
	}()
	for _, target := range paths {
		info, _ := s.Lstat(target) // already preflighted; re-check below keeps races non-successful.
		if info == nil || !info.Mode().IsRegular() {
			_ = zw.Close()
			panic(http.ErrAbortHandler)
		}
		f, err := s.Open(target)
		if err != nil {
			panic(http.ErrAbortHandler)
		}
		opened, statErr := f.Stat()
		if statErr != nil || !opened.Mode().IsRegular() || opened.Size() != info.Size() {
			_ = f.Close()
			panic(http.ErrAbortHandler)
		}
		if releaseLease == nil {
			releaseLease, err = a.acquireSFTPDownloadLease(transferCtx, id)
			if err != nil {
				_ = f.Close()
				w.Header().Del("Content-Disposition")
				w.Header().Del("Content-Type")
				http.Error(w, "session unavailable", http.StatusNotFound)
				return
			}
		}
		copyErr := writeSFTPZipFile(zw, path.Base(target), f, info.Size())
		closeErr := f.Close()
		if copyErr != nil || closeErr != nil {
			panic(http.ErrAbortHandler)
		}
	}
	if err := zw.Close(); err != nil {
		panic(http.ErrAbortHandler)
	}
	outcome = "completed"
}

func (a *app) sftpMkdir(w http.ResponseWriter, r *http.Request, id string) {
	a.sftpPathOperation(w, r, id, "sftp_mkdir", func(s *sftp.Client, target string) error { return s.Mkdir(target) })
}

func (a *app) sftpRemove(w http.ResponseWriter, r *http.Request, id string) {
	a.sftpPathOperation(w, r, id, "sftp_remove", func(s *sftp.Client, target string) error { return s.Remove(target) })
}

// sftpRename moves a file or directory within the selected SSH target.  Both
// paths are validated before opening an SSH transport so this endpoint cannot
// be used as a malformed-path probe against the Gateway LAN.
func (a *app) sftpRename(w http.ResponseWriter, r *http.Request, id string) {
	if !a.auth(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx, remote, finish, ok := a.beginSFTPRequest(w, r, id, "sftp_rename")
	if !ok {
		return
	}
	outcome := "failed"
	defer func() { finish(outcome) }()
	var req sftpRequest
	if decodeSFTPRequest(w, r, &req) != nil || !validSFTPPath(req.Path) || !validSFTPPath(req.Destination) || req.Path == req.Destination {
		outcome = "invalid_request"
		http.Error(w, "source and destination are required", http.StatusBadRequest)
		return
	}
	s, done, err := a.sftpClient(ctx, remote)
	if err != nil {
		outcome = "connection_failed"
		http.Error(w, friendlySSHError(err), http.StatusBadGateway)
		return
	}
	defer done()
	if err := s.Rename(req.Path, req.Destination); err != nil {
		http.Error(w, "SFTP rename failed", http.StatusBadRequest)
		return
	}
	outcome = "completed"
	jsonOut(w, map[string]any{"ok": true, "from": req.Path, "path": req.Destination})
}

func (a *app) sftpPathOperation(w http.ResponseWriter, r *http.Request, id, action string, operation func(*sftp.Client, string) error) {
	if !a.auth(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx, remote, finish, ok := a.beginSFTPRequest(w, r, id, action)
	if !ok {
		return
	}
	outcome := "failed"
	defer func() { finish(outcome) }()
	var req sftpRequest
	if decodeSFTPRequest(w, r, &req) != nil || !validSFTPPath(req.Path) {
		outcome = "invalid_request"
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	s, done, err := a.sftpClient(ctx, remote)
	if err != nil {
		outcome = "connection_failed"
		http.Error(w, friendlySSHError(err), http.StatusBadGateway)
		return
	}
	defer done()
	if err := operation(s, req.Path); err != nil {
		http.Error(w, "SFTP operation failed", http.StatusBadRequest)
		return
	}
	outcome = "completed"
	jsonOut(w, map[string]any{"ok": true, "path": req.Path})
}

// Single-file downloads may resume within an authenticated SFTP session.
// Leave suffix and multi-range requests to a fresh full download.
func sftpResume(w http.ResponseWriter, r *http.Request, f io.Seeker, size int64, modified time.Time) (int64, bool) {
	h := w.Header()
	h.Set("Accept-Ranges", "bytes")
	date := modified.UTC().Format(http.TimeFormat)
	h.Set("Last-Modified", date)
	raw := r.Header.Get("Range")
	if v := r.Header.Get("If-Range"); v != "" && v != date {
		return size, true
	}
	if !strings.HasPrefix(raw, "bytes=") || !strings.HasSuffix(raw, "-") {
		return size, true
	}
	offset, err := strconv.ParseInt(strings.TrimSuffix(raw[6:], "-"), 10, 64)
	if err != nil || offset < 0 {
		return size, true
	}
	if offset >= size {
		h.Del("Content-Disposition")
		h.Del("Content-Length")
		h.Set("Content-Range", "bytes */"+strconv.FormatInt(size, 10))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return 0, false
	}
	if _, err = f.Seek(offset, io.SeekStart); err != nil {
		h.Del("Content-Disposition")
		h.Del("Content-Length")
		http.Error(w, "file unavailable", 502)
		return 0, false
	}
	h.Set("Content-Length", strconv.FormatInt(size-offset, 10))
	h.Set("Content-Range", "bytes "+strconv.FormatInt(offset, 10)+"-"+strconv.FormatInt(size-1, 10)+"/"+strconv.FormatInt(size, 10))
	w.WriteHeader(http.StatusPartialContent)
	return size - offset, true
}
