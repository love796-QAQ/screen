package updates

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func profileManifest(paths []string, profile string) Manifest {
	d := sha256.Sum256([]byte("fixture"))
	m := Manifest{Profile: profile}
	for _, p := range paths {
		mode := int64(0644)
		if strings.HasPrefix(p, "usr/local/bin/") || p == "usr/local/lib/screen-maintenance.py" {
			mode = 0755
		}
		m.Files = append(m.Files, File{Path: p, SHA256: hex.EncodeToString(d[:]), Mode: mode})
	}
	return m
}

func TestProfilePathContracts(t *testing.T) {
	legacy := make([]string, 0, len(LegacyAllowed))
	for p := range LegacyAllowed {
		legacy = append(legacy, p)
	}
	if err := ValidateManifestFiles(profileManifest(legacy, "")); err != nil {
		t.Fatalf("legacy compatibility: %v", err)
	}
	if err := ValidateManifestFiles(profileManifest(legacy, ProfileComplete)); err == nil {
		t.Fatal("accepted incomplete complete profile")
	}
	complete := profileManifest(CompletePaths, ProfileComplete)
	complete.MinVersion = "1.1.4"
	if err := ValidateManifestFiles(complete); err != nil {
		t.Fatalf("complete closure: %v", err)
	}
	complete.MinVersion = "1.1.3"
	if err := ValidateManifestFiles(complete); err == nil {
		t.Fatal("accepted complete profile below migration floor")
	}
	if err := ValidateManifestFiles(profileManifest(CompletePaths, "unknown")); err == nil {
		t.Fatal("accepted unknown profile")
	}
}

func TestProfileRestrictionsAndMissingRuntimeFiles(t *testing.T) {
	paths := append([]string(nil), CompletePaths...)
	paths = paths[:len(paths)-1]
	incomplete := profileManifest(paths, ProfileComplete)
	incomplete.MinVersion = "1.1.4"
	if err := ValidateManifestFiles(incomplete); err == nil {
		t.Fatal("accepted package missing final complete path")
	}

	d := sha256.Sum256([]byte("fixture"))
	bad := profileManifest(append(append([]string(nil), CompletePaths...), "etc/canteen-agent/config.json"), ProfileComplete)
	bad.MinVersion = "1.1.4"
	if err := ValidateManifestFiles(bad); err == nil {
		t.Fatal("accepted machine configuration path")
	}
	wrongMode := profileManifest(CompletePaths, ProfileComplete)
	wrongMode.MinVersion = "1.1.4"
	wrongMode.Files[0].Mode = 0644
	if err := ValidateManifestFiles(wrongMode); err == nil {
		t.Fatal("accepted incorrect complete-profile mode")
	}
	legacy := Manifest{Files: []File{{Path: "usr/local/bin/screen-update", SHA256: hex.EncodeToString(d[:]), Mode: 0755}}}
	if err := ValidateManifestFiles(legacy); err == nil {
		t.Fatal("legacy profile accepted expanded helper path")
	}
}
