package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"example.edu/canteen-agent/internal/updates"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func main() {
	root := flag.String("root", "", "clean staged application root")
	version := flag.String("version", "", "semantic release version")
	min := flag.String("min-version", "0.0.0", "minimum installed version")
	notes := flag.String("notes", "", "release notes")
	key := flag.String("key", "update-signing-private.key", "private signing key")
	pub := flag.String("public-key", "update-public-key", "public trust root")
	out := flag.String("out", "update.tar.gz", "output package")
	generate := flag.Bool("generate-key", false, "generate keypair once")
	flag.Parse()
	if e := run(*root, *version, *min, *notes, *key, *pub, *out, *generate); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
func run(root, version, min, notes, key, pub, out string, gen bool) error {
	if gen {
		public, private, e := ed25519.GenerateKey(rand.Reader)
		if e != nil {
			return e
		}
		pf, e := os.OpenFile(pub, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if e != nil {
			return fmt.Errorf("public key already exists or is unwritable: %w", e)
		}
		f, e := os.OpenFile(key, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			pf.Close()
			os.Remove(pub)
			return e
		}
		if _, e = f.WriteString(base64.StdEncoding.EncodeToString(private) + "\n"); e != nil {
			f.Close()
			pf.Close()
			os.Remove(pub)
			os.Remove(key)
			return e
		}
		f.Close()
		_, e = pf.WriteString(base64.StdEncoding.EncodeToString(public) + "\n")
		pf.Close()
		return e
	}
	if root == "" {
		return fmt.Errorf("root required")
	}
	if _, e := updates.Compare(version, min); e != nil {
		return e
	}
	vb, e := os.ReadFile(filepath.Join(root, "usr/local/share/screen-kiosk/version"))
	if e != nil || strings.TrimPrefix(strings.TrimSpace(string(vb)), "v") != version {
		return fmt.Errorf("staged VERSION must match release version; rebuild the image/application root first")
	}
	kb, e := os.ReadFile(key)
	if e != nil {
		return e
	}
	private, e := base64.StdEncoding.DecodeString(stringTrim(kb))
	if e != nil || len(private) != ed25519.PrivateKeySize {
		return fmt.Errorf("invalid private key")
	}
	pb, e := os.ReadFile(pub)
	if e != nil {
		return e
	}
	public, e := base64.StdEncoding.DecodeString(strings.TrimSpace(string(pb)))
	if e != nil || !bytes.Equal(public, private[32:]) {
		return fmt.Errorf("signing key does not match trusted public key")
	}
	if e = validateBinaries(root, version); e != nil {
		return e
	}
	m := updates.Manifest{Version: version, Arch: "amd64", MinVersion: min, Notes: notes}
	var names []string
	for p := range updates.Allowed {
		if i, e := os.Lstat(filepath.Join(root, p)); e == nil {
			if !i.Mode().IsRegular() {
				return fmt.Errorf("nonregular payload")
			}
			names = append(names, p)
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		return fmt.Errorf("empty application root")
	}
	data := map[string][]byte{}
	for _, p := range names {
		b, e := os.ReadFile(filepath.Join(root, p))
		if e != nil {
			return e
		}
		i, _ := os.Stat(filepath.Join(root, p))
		mode := int64(0644)
		if i.Mode().Perm()&0111 != 0 || strings.HasPrefix(p, "usr/local/bin/") || p == "usr/local/lib/screen-maintenance.py" {
			mode = 0755
		}
		sum := sha256.Sum256(b)
		m.Files = append(m.Files, updates.File{Path: p, SHA256: hex.EncodeToString(sum[:]), Mode: mode})
		data["payload/"+p] = b
	}
	raw, _ := json.Marshal(m)
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(private, raw))
	data["manifest.json"] = raw
	data["signature.ed25519"] = []byte(sig)
	f, e := os.Create(out)
	if e != nil {
		return e
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	write := func(n string, b []byte, mode int64) error {
		if e := tw.WriteHeader(&tar.Header{Name: n, Mode: mode, Size: int64(len(b)), Typeflag: tar.TypeReg, Uid: 0, Gid: 0}); e != nil {
			return e
		}
		_, e := tw.Write(b)
		return e
	}
	for _, n := range []string{"manifest.json", "signature.ed25519"} {
		if e = write(n, data[n], 0644); e != nil {
			return e
		}
	}
	for _, v := range m.Files {
		if e = write("payload/"+v.Path, data["payload/"+v.Path], v.Mode); e != nil {
			return e
		}
	}
	if e = tw.Close(); e != nil {
		return e
	}
	if e = gz.Close(); e != nil {
		return e
	}
	return f.Close()
}
func stringTrim(b []byte) string {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		b = b[:len(b)-1]
	}
	return string(b)
}

func validateBinaries(root, version string) error {
	for _, name := range []string{"canteen-agent", "screen-terminal-control"} {
		p := filepath.Join(root, "usr/local/bin", name)
		i, e := buildinfo.ReadFile(p)
		if e != nil {
			return fmt.Errorf("missing or invalid application binary %s: %w", name, e)
		}
		settings := map[string]string{}
		for _, v := range i.Settings {
			settings[v.Key] = v.Value
		}
		if settings["GOOS"] != "linux" || settings["GOARCH"] != "amd64" {
			return fmt.Errorf("binary must target linux/amd64: %s", name)
		}
		if name == "canteen-agent" && !hasVersionFlag(settings["-ldflags"], version) {
			return fmt.Errorf("Agent build version does not match manifest; use agent/build.sh")
		}
	}
	return nil
}

func hasVersionFlag(flags, version string) bool {
	for _, s := range strings.Fields(flags) {
		if s == "main.agentVersion="+version {
			return true
		}
	}
	return false
}
