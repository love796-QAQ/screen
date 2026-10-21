package updates

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
)

type partialDownload struct {
	URL          string `json:"url"`
	ManifestJSON string `json:"manifestJSON"`
	Signature    string `json:"signature"`
}

func download(c *http.Client, u *url.URL, env Envelope, s *Status) error {
	wanted := partialDownload{u.String(), env.ManifestJSON, env.Signature}
	var previous partialDownload
	if b, e := readLimited(PrivateDir+"/partial.json", 1<<20, true); e == nil {
		_ = json.Unmarshal(b, &previous)
	}
	var offset int64
	if wanted == previous {
		if i, e := os.Stat(PrivateDir + "/package.tmp"); e == nil && i.Mode().IsRegular() {
			offset = i.Size()
		}
	} else {
		_ = os.Remove(PrivateDir + "/package.tmp")
		_ = os.Remove(PrivateDir + "/download.json")
	}
	if offset < 0 || offset > 256<<20 || (env.PackageSize > 0 && offset > env.PackageSize) {
		offset = 0
		_ = os.Remove(PrivateDir + "/package.tmp")
	}
	if e := writeJSON(PrivateDir+"/partial.json", wanted); e != nil {
		return e
	}
	req, e := http.NewRequest("GET", u.String(), nil)
	if e != nil {
		return e
	}
	if offset > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(offset, 10)+"-")
	}
	r, e := c.Do(req)
	if e != nil {
		return e
	}
	defer r.Body.Close()
	if r.StatusCode == http.StatusRequestedRangeNotSatisfiable && offset > 0 && env.PackageSize > 0 && offset == env.PackageSize {
		s.DownloadedBytes = offset
		return nil
	}
	expectedEnd := int64(-1)
	switch r.StatusCode {
	case http.StatusOK:
		offset = 0
	case http.StatusPartialContent:
		var start, end, total int64
		var extra string
		n, _ := fmt.Sscanf(r.Header.Get("Content-Range"), "bytes %d-%d/%d%s", &start, &end, &total, &extra)
		if n != 3 || start != offset || end < start || total <= end || total > 256<<20 || (env.PackageSize > 0 && total != env.PackageSize) {
			return fmt.Errorf("invalid Content-Range")
		}
		expectedEnd = end + 1
	default:
		return fmt.Errorf("下载管理端更新包失败：HTTP %d", r.StatusCode)
	}
	flags := os.O_CREATE | os.O_WRONLY
	if offset == 0 {
		flags |= os.O_TRUNC
	} else {
		flags |= os.O_APPEND
	}
	f, e := os.OpenFile(PrivateDir+"/package.tmp", flags, 0600)
	if e != nil {
		return e
	}
	defer func() { f.Sync(); f.Close() }()
	s.DownloadedBytes = offset
	s.Phase = "downloading"
	s.save()
	buf := make([]byte, 64<<10)
	for {
		n, re := r.Body.Read(buf)
		if n > 0 {
			s.DownloadedBytes += int64(n)
			if s.DownloadedBytes > 256<<20 || (expectedEnd >= 0 && s.DownloadedBytes > expectedEnd) {
				return fmt.Errorf("package exceeds declared limit")
			}
			if _, e = f.Write(buf[:n]); e != nil {
				return e
			}
			if s.TotalBytes > 0 {
				s.Progress = int(s.DownloadedBytes * 100 / s.TotalBytes)
			}
			s.save()
			var cancel Request
			if b, e := readLimited(StateDir+"/request.json", 4096, false); e == nil {
				_ = json.Unmarshal(b, &cancel)
				if cancel.Action == "cancel" {
					f.Close()
					_ = os.Remove(PrivateDir + "/package.tmp")
					_ = os.Remove(PrivateDir + "/partial.json")
					s.Status = "cancelled"
					s.Phase = "cancelled"
					s.Message = "下载已取消"
					return nil
				}
			}
		}
		if re == io.EOF {
			break
		}
		if re != nil {
			return re
		}
	}
	if e = f.Sync(); e != nil {
		return e
	}
	if expectedEnd >= 0 && s.DownloadedBytes != expectedEnd {
		return fmt.Errorf("range download truncated")
	}
	if env.PackageSize > 0 && s.DownloadedBytes != env.PackageSize {
		return fmt.Errorf("package size mismatch")
	}
	return nil
}
