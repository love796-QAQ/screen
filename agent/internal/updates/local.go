package updates

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"runtime"
	"strings"
)

// Local uploads use the same signature, extraction and installation checks as downloads.
func runLocal(req Request, s *Status) error {
	if req.Action != "import" && req.Action != "install" {
		return fmt.Errorf("unsupported local update action")
	}
	if e := spaceCheck(PrivateDir, 768<<20); e != nil {
		return e
	}
	s.Source = "local"
	s.Phase = "verifying"
	s.Message = "正在校验本地升级包"
	s.save()
	var data []byte
	var e error
	if req.Action == "import" {
		if !regexp.MustCompile(`^[a-f0-9]{32}$`).MatchString(req.ID) {
			return fmt.Errorf("invalid upload ID")
		}
		path := rootPath(StateDir + "/upload-" + req.ID + ".tar.gz")
		defer os.Remove(path)
		data, e = readLimited(path, 256<<20, false)
	} else {
		data, e = readLimited(PrivateDir+"/local-package.tar.gz", 256<<20, true)
	}
	if e != nil {
		return e
	}
	digest := sha256.Sum256(data)
	packageHash := hex.EncodeToString(digest[:])
	if req.Action == "install" && (req.PackageSHA256 == "" || req.PackageSHA256 != packageHash) {
		return fmt.Errorf("local package changed; upload or confirm again")
	}
	s.PackageSHA256 = packageHash
	kb, e := readLimited(rootPath("/etc/screen-kiosk/update-public-key"), 256, true)
	if e != nil {
		return e
	}
	key, e := base64.StdEncoding.DecodeString(strings.TrimSpace(string(kb)))
	if e != nil {
		return e
	}
	raw, sig, e := localMetadata(data)
	if e != nil {
		return e
	}
	m, e := Verify(raw, sig, key, s.CurrentVersion, runtime.GOARCH)
	if e != nil {
		return e
	}
	if req.Version != "" && req.Version != m.Version {
		return fmt.Errorf("local release changed; upload again")
	}
	if m.RequiresReboot {
		return fmt.Errorf("release requires reboot; unsupported by application updater")
	}
	stage := PrivateDir + "/local-stage"
	if e = os.RemoveAll(stage); e != nil {
		return e
	}
	if e = os.Mkdir(stage, 0700); e != nil {
		return e
	}
	if e = Extract(bytes.NewReader(data), stage, m, raw, sig); e != nil {
		return e
	}
	s.Available, s.Downloaded = true, true
	s.AvailableVersion, s.Notes = m.Version, m.Notes
	s.PackageSize, s.TotalBytes, s.DownloadedBytes = int64(len(data)), int64(len(data)), int64(len(data))
	s.Progress = 100
	if req.Action == "import" {
		if e = atomic(PrivateDir+"/local-package.tar.gz", data, 0600); e != nil {
			return e
		}
		s.Status, s.Phase = "downloaded", "complete"
		s.Message = "本地升级包已通过签名和文件校验，可安装"
		s.save()
		return nil
	}
	s.Status, s.Phase = "running", "installing"
	s.save()
	if e = install(stage, m); e != nil {
		return e
	}
	s.complete(m.Version)
	return nil
}

func localMetadata(data []byte) ([]byte, string, error) {
	gz, e := gzip.NewReader(bytes.NewReader(data))
	if e != nil {
		return nil, "", e
	}
	defer gz.Close()
	tr := tar.NewReader(io.LimitReader(gz, 256<<20+1))
	var raw, sig []byte
	var expanded int64
	for {
		h, e := tr.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, "", e
		}
		expanded += h.Size
		if h.Size < 0 || h.Size > 128<<20 || expanded > 256<<20 {
			return nil, "", fmt.Errorf("package too large")
		}
		switch h.Name {
		case "manifest.json":
			if raw != nil || h.Size > 1<<20 {
				return nil, "", fmt.Errorf("invalid manifest")
			}
			raw, e = io.ReadAll(tr)
		case "signature.ed25519":
			if sig != nil || h.Size > 1024 {
				return nil, "", fmt.Errorf("invalid signature")
			}
			sig, e = io.ReadAll(tr)
		}
		if e != nil {
			return nil, "", e
		}
	}
	if !json.Valid(raw) || len(sig) == 0 {
		return nil, "", fmt.Errorf("missing signed metadata")
	}
	return raw, strings.TrimSpace(string(sig)), nil
}
