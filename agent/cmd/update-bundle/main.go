package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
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
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

type stringList []string

func (s *stringList) String() string     { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error { *s = append(*s, v); return nil }

func main() {
	root := flag.String("root", "", "clean staged application root")
	version := flag.String("version", "", "semantic release version")
	min := flag.String("min-version", "", "lowest supported installed version (must match the oldest --base-root)")
	notes := flag.String("notes", "", "release notes")
	key := flag.String("key", "update-signing-private.key", "private signing key")
	pub := flag.String("public-key", "update-public-key", "public trust root")
	out := flag.String("out", "update.tar.gz", "output package")
	generate := flag.Bool("generate-key", false, "generate keypair once")
	agentOnly := flag.Bool("agent", false, "sign only the staged canteen-agent executable")
	configMigrations := flag.String("config-migrations", "", "JSON file describing managed JSON config field renames")
	nextPublicKey := flag.String("next-public-key", "", "base64 Ed25519 public key to add to device trust")
	retirePreviousKey := flag.Bool("retire-previous-key", false, "retire the previous signing key after this package")
	var bases stringList
	flag.Var(&bases, "base-root", "clean installed runtime root; repeat for each supported baseline")
	flag.Parse()
	var err error
	if *agentOnly {
		if *generate || len(bases) != 0 || *configMigrations != "" || *nextPublicKey != "" || *retirePreviousKey {
			err = fmt.Errorf("-agent cannot be combined with key generation, baselines, migrations or key rotation")
		} else {
			err = runAgentBundle(*root, *version, *min, *notes, *key, *pub, *out)
		}
	} else {
		err = runUnifiedOptions(*root, *version, *min, *notes, *key, *pub, *out, *generate, bases, bundleOptions{configMigrationsPath: *configMigrations, nextPublicKeyPath: *nextPublicKey, retirePreviousKey: *retirePreviousKey})
	}
	if e := err; e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}

func run(root, version, min, notes, key, pub, out string, gen bool) error {
	return runUnified(root, version, min, notes, key, pub, out, gen, nil)
}

// runProfile remains as an internal source compatibility shim. Profile selection is no
// longer part of the package format; callers may pass empty only.
func runProfile(root, version, min, notes, key, pub, out string, gen bool, profile string) error {
	if profile != "" {
		return fmt.Errorf("update profiles are no longer supported")
	}
	return run(root, version, min, notes, key, pub, out, gen)
}

func runUnified(root, version, min, notes, key, pub, out string, gen bool, baseRoots []string) error {
	return runUnifiedOptions(root, version, min, notes, key, pub, out, gen, baseRoots, bundleOptions{})
}

type bundleOptions struct {
	configMigrationsPath string
	nextPublicKeyPath    string
	retirePreviousKey    bool
}

func runUnifiedOptions(root, version, min, notes, key, pub, out string, gen bool, baseRoots []string, options bundleOptions) error {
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
	if _, e := updates.Compare(version, version); e != nil {
		return e
	}
	if e := validateMinVersion(version, min); e != nil {
		return e
	}
	target, payload, e := snapshot(root)
	if e != nil {
		return fmt.Errorf("target root: %w", e)
	}
	if err := requireCore(target); err != nil {
		return err
	}
	if e := validateBinaries(root, version); e != nil {
		return e
	}
	var configMigrations []updates.ConfigMigration
	if options.configMigrationsPath != "" {
		migrationJSON, err := os.ReadFile(options.configMigrationsPath)
		if err != nil {
			return fmt.Errorf("read configuration migrations: %w", err)
		}
		if len(migrationJSON) > 1<<20 {
			return fmt.Errorf("configuration migrations file too large")
		}
		if err = json.Unmarshal(migrationJSON, &configMigrations); err != nil {
			return fmt.Errorf("decode configuration migrations: %w", err)
		}
		if configMigrations == nil {
			return fmt.Errorf("configuration migrations must be a JSON array")
		}
	}
	var rotation *updates.KeyRotation
	if options.nextPublicKeyPath != "" {
		encoded, err := os.ReadFile(options.nextPublicKeyPath)
		if err != nil {
			return fmt.Errorf("read next public key: %w", err)
		}
		keyBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(encoded)))
		if err != nil || len(keyBytes) != ed25519.PublicKeySize {
			return fmt.Errorf("invalid next public key")
		}
		rotation = &updates.KeyRotation{PublicKey: base64.StdEncoding.EncodeToString(keyBytes), RetirePrevious: options.retirePreviousKey}
	} else if options.retirePreviousKey {
		return fmt.Errorf("--retire-previous-key requires --next-public-key")
	}
	targetNeedsConfigCapability, targetNeedsKeyRotation := helperCapabilityRequirements(target, configMigrations, rotation)
	if targetNeedsConfigCapability || targetNeedsKeyRotation {
		if err := validateManagedHelperCapability(root, targetNeedsConfigCapability, targetNeedsKeyRotation); err != nil {
			return fmt.Errorf("target updater: %w", err)
		}
	}
	versionFile, e := os.ReadFile(filepath.Join(root, "usr/local/share/screen-kiosk/version"))
	if e != nil || strings.TrimPrefix(strings.TrimSpace(string(versionFile)), "v") != version {
		return fmt.Errorf("staged VERSION must match release version; rebuild the image/application root first")
	}
	private, e := loadSigningKey(key, pub, rotation)
	if e != nil {
		return e
	}

	m := updates.Manifest{Profile: updates.ProfileManaged, Version: version, Arch: "amd64", Notes: notes}
	m.ConfigMigrations = configMigrations
	m.KeyRotation = rotation
	m.Target = filesOf(target)
	all := map[string]updates.File{}
	baseMaps := make([]map[string]updates.File, 0, len(baseRoots))
	baseVersions := make([]string, 0, len(baseRoots))
	for _, baseRoot := range baseRoots {
		vbytes, err := os.ReadFile(filepath.Join(baseRoot, "usr/local/share/screen-kiosk/version"))
		if err != nil {
			return fmt.Errorf("base root %s has no version: %w", baseRoot, err)
		}
		v := strings.TrimPrefix(strings.TrimSpace(string(vbytes)), "v")
		if _, err = updates.Compare(v, version); err != nil {
			return fmt.Errorf("invalid base version in %s", baseRoot)
		}
		bm, _, err := snapshot(baseRoot)
		if err != nil {
			return fmt.Errorf("base root %s: %w", baseRoot, err)
		}
		if err = requireCore(bm); err != nil {
			return fmt.Errorf("base root %s: %w", baseRoot, err)
		}
		if err = validateBinaries(baseRoot, v); err != nil {
			return fmt.Errorf("base root %s: %w", baseRoot, err)
		}
		needsConfigCapability, needsKeyRotation := helperCapabilityRequirements(target, configMigrations, rotation)
		if configurationCapabilityRequired(bm, nil) {
			needsConfigCapability = true
		}
		if err = validateManagedHelperCapability(baseRoot, needsConfigCapability, needsKeyRotation); err != nil {
			return fmt.Errorf("base root %s: %w", baseRoot, err)
		}
		baseMaps = append(baseMaps, bm)
		baseVersions = append(baseVersions, v)
		m.Bases = append(m.Bases, updates.Base{Version: v, Files: filesOf(bm)})
	}
	if len(baseMaps) > 0 {
		oldest := baseVersions[0]
		for _, v := range baseVersions[1:] {
			c, _ := updates.Compare(v, oldest)
			if c < 0 {
				oldest = v
			}
		}
		if min != "" && min != oldest {
			return fmt.Errorf("--min-version must equal the oldest supplied --base-root version (%s)", oldest)
		}
		m.MinVersion = oldest
	} else if min != "" {
		m.MinVersion = min
	} else {
		m.MinVersion = "1.1.4"
	}
	if len(baseMaps) == 0 {
		for p, f := range target {
			all[p] = f
		}
	} else {
		m.Files, m.Remove = selectDiff(target, baseMaps)
	}
	if len(baseMaps) == 0 {
		for _, f := range all {
			m.Files = append(m.Files, f)
		}
		sort.Slice(m.Files, func(i, j int) bool { return m.Files[i].Path < m.Files[j].Path })
	}
	if len(m.Files) == 0 && len(m.Remove) == 0 {
		return fmt.Errorf("no changed managed files")
	}
	if e = updates.ValidateManifestFiles(m); e != nil {
		return e
	}
	return writeBundle(out, m, payload, private)
}

// runAgentBundle signs the gateway agent alone. The release architecture is
// taken from the staged Linux binary, so cross-compiled builds work on Windows.
func runAgentBundle(root, version, min, notes, key, pub, out string) error {
	if root == "" {
		return fmt.Errorf("root required")
	}
	if _, err := updates.Compare(version, version); err != nil {
		return err
	}
	if err := validateMinVersion(version, min); err != nil {
		return err
	}
	const agentPath = "usr/local/bin/canteen-agent"
	name := filepath.Join(root, filepath.FromSlash(agentPath))
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > 128<<20 {
		return fmt.Errorf("agent must be a nonempty regular file no larger than 128 MiB: %s", name)
	}
	data, err := os.ReadFile(name)
	if err != nil || len(data) == 0 || len(data) > 128<<20 {
		return fmt.Errorf("cannot read staged agent binary: %s", name)
	}
	build, err := buildinfo.Read(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("invalid agent binary: %w", err)
	}
	settings := map[string]string{}
	for _, setting := range build.Settings {
		settings[setting.Key] = setting.Value
	}
	arch := settings["GOARCH"]
	if settings["GOOS"] != "linux" || (arch != "amd64" && arch != "arm64") {
		return fmt.Errorf("agent binary must target linux/amd64 or linux/arm64")
	}
	if !hasVersionFlag(settings["-ldflags"], version) {
		return fmt.Errorf("Agent build version does not match manifest; build with -ldflags '-X main.agentVersion=%s'", version)
	}
	sum := sha256.Sum256(data)
	m := updates.Manifest{Profile: "agent", Version: version, MinVersion: min, Arch: arch, Notes: notes,
		Files: []updates.File{{Path: agentPath, SHA256: hex.EncodeToString(sum[:]), Mode: 0755}}}
	if err = updates.ValidateAgentManifest(m); err != nil {
		return err
	}
	private, err := loadSigningKey(key, pub, nil)
	if err != nil {
		return err
	}
	return writeBundle(out, m, map[string][]byte{agentPath: data}, private)
}

func loadSigningKey(key, pub string, rotation *updates.KeyRotation) (ed25519.PrivateKey, error) {
	b, e := os.ReadFile(key)
	if e != nil {
		return nil, e
	}
	private, e := base64.StdEncoding.DecodeString(stringTrim(b))
	if e != nil || len(private) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("invalid private key")
	}
	pb, e := os.ReadFile(pub)
	if e != nil {
		return nil, e
	}
	public, e := base64.StdEncoding.DecodeString(strings.TrimSpace(string(pb)))
	if e != nil || len(public) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("invalid public key")
	}
	if e = validateSigningKey(private, public, rotation); e != nil {
		return nil, e
	}
	return private, nil
}

func writeBundle(out string, m updates.Manifest, payload map[string][]byte, private ed25519.PrivateKey) error {
	data := map[string][]byte{}
	for _, f := range m.Files {
		data["payload/"+f.Path] = payload[f.Path]
	}
	raw, e := json.Marshal(m)
	if e != nil {
		return e
	}
	if len(raw) > 1<<20 {
		return fmt.Errorf("signed manifest exceeds 1 MiB limit")
	}
	var payloadBytes int64
	for _, b := range data {
		payloadBytes += int64(len(b))
	}
	if payloadBytes+int64(len(raw))+256 > 256<<20 {
		return fmt.Errorf("unpacked update exceeds 256 MiB limit")
	}
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(private, raw))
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
	if e = write("manifest.json", raw, 0644); e == nil {
		e = write("signature.ed25519", []byte(sig), 0644)
	}
	for _, v := range m.Files {
		if e == nil {
			e = write("payload/"+v.Path, data["payload/"+v.Path], v.Mode)
		}
	}
	if e == nil {
		e = tw.Close()
	}
	if e == nil {
		e = gz.Close()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	return e
}

func validateSigningKey(private ed25519.PrivateKey, configuredPublic ed25519.PublicKey, rotation *updates.KeyRotation) error {
	expected := configuredPublic
	if rotation != nil && rotation.RetirePrevious {
		key, err := base64.StdEncoding.DecodeString(rotation.PublicKey)
		if err != nil || len(key) != ed25519.PublicKeySize {
			return fmt.Errorf("invalid rotation public key")
		}
		expected = key
	}
	if len(private) != ed25519.PrivateKeySize || !bytes.Equal(expected, private[32:]) {
		return fmt.Errorf("signing key does not match the required trusted key")
	}
	return nil
}

func validateManagedHelperCapability(root string, requireConfiguration, requireKeyRotation bool) error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("advanced updater compatibility must be validated on Linux; Windows cannot execute the staged updater")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, filepath.Join(root, "usr/local/bin/screen-update"), "--capabilities").Output()
	if err != nil {
		return fmt.Errorf("baseline updater capability probe failed: %w", err)
	}
	return validateCapabilityJSON(out, requireConfiguration, requireKeyRotation)
}

func configurationCapabilityRequired(files map[string]updates.File, migrations []updates.ConfigMigration) bool {
	if len(migrations) > 0 {
		return true
	}
	for p := range files {
		if updates.ConfigPath(p) {
			return true
		}
	}
	return false
}

func helperCapabilityRequirements(files map[string]updates.File, migrations []updates.ConfigMigration, rotation *updates.KeyRotation) (bool, bool) {
	return configurationCapabilityRequired(files, migrations), rotation != nil
}

func validateCapabilityJSON(out []byte, requireConfiguration, requireKeyRotation bool) error {
	var caps struct {
		ManagedUpdates       bool `json:"managedUpdates"`
		ConfigurationUpdates bool `json:"configurationUpdates"`
		KeyRotation          bool `json:"keyRotation"`
	}
	if json.Unmarshal(out, &caps) != nil || !caps.ManagedUpdates {
		return fmt.Errorf("baseline updater does not support managed signed updates")
	}
	if requireConfiguration && !caps.ConfigurationUpdates {
		return fmt.Errorf("baseline updater does not support configuration updates")
	}
	if requireKeyRotation && !caps.KeyRotation {
		return fmt.Errorf("baseline updater does not support signing key rotation")
	}
	return nil
}

func validateMinVersion(version, min string) error {
	if min == "" {
		return nil
	}
	c, err := updates.Compare(version, min)
	if err != nil {
		return err
	}
	if c <= 0 {
		return fmt.Errorf("release version must be newer than the minimum installed version")
	}
	return nil
}

func selectDiff(target map[string]updates.File, bases []map[string]updates.File) ([]updates.File, []string) {
	changed, removed := map[string]updates.File{}, map[string]bool{}
	for _, base := range bases {
		for p, f := range target {
			old, ok := base[p]
			if !ok || old.SHA256 != f.SHA256 || old.Mode != f.Mode {
				changed[p] = f
			}
		}
		for p := range base {
			if _, ok := target[p]; !ok {
				removed[p] = true
			}
		}
	}
	files := make([]updates.File, 0, len(changed))
	for _, f := range changed {
		files = append(files, f)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	paths := make([]string, 0, len(removed))
	for p := range removed {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	return files, paths
}

func snapshot(root string) (map[string]updates.File, map[string][]byte, error) {
	files, data := map[string]updates.File{}, map[string][]byte{}
	err := filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, e := filepath.Rel(root, name)
		if e != nil {
			return e
		}
		p := filepath.ToSlash(rel)
		if p == "." {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			if updates.ManagedPath(p) {
				return fmt.Errorf("managed path is a symlink: %s", p)
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		if !updates.ManagedPath(p) {
			return nil
		}
		info, e := entry.Info()
		if e != nil {
			return e
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("managed path is not a regular file: %s", p)
		}
		b, e := os.ReadFile(name)
		if e != nil {
			return e
		}
		sum := sha256.Sum256(b)
		mode := int64(0644)
		if info.Mode().Perm()&0111 != 0 {
			mode = 0755
		}
		files[p] = updates.File{Path: p, SHA256: hex.EncodeToString(sum[:]), Mode: mode}
		data[p] = b
		return nil
	})
	return files, data, err
}
func filesOf(m map[string]updates.File) []updates.File {
	out := make([]updates.File, 0, len(m))
	for _, f := range m {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}
func requireCore(files map[string]updates.File) error {
	for _, p := range updates.CorePaths {
		if _, ok := files[p]; !ok {
			return fmt.Errorf("managed runtime source is missing %s", p)
		}
	}
	return nil
}
func stringTrim(b []byte) string { return strings.TrimRight(string(b), "\r\n") }

func validateBinaries(root, version string) error {
	for _, name := range []string{"canteen-agent", "screen-terminal-control", "screen-update"} {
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
		if name == "canteen-agent" && !hasVersionFlag(settings["-ldflags"], "") {
			return fmt.Errorf("missing Agent build version; use agent/build.sh")
		}
	}
	return nil
}
func hasVersionFlag(flags, version string) bool {
	for _, s := range strings.Fields(flags) {
		if v, ok := strings.CutPrefix(s, "main.agentVersion="); ok && (version == "" || v == version) {
			if _, e := updates.Compare(v, v); e != nil {
				return false
			}
			return true
		}
	}
	return false
}
func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
