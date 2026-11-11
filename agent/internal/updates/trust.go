package updates

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

const trustKeyPath = "etc/screen-kiosk/update-public-key"
const trustSetPath = "etc/screen-kiosk/update-public-keys.json"

// A rotation first introduces a second trusted key. A later release signed by
// that key may retire the previous key. Neither file is an ordinary payload.
type KeyRotation struct {
	PublicKey      string `json:"publicKey"`
	RetirePrevious bool   `json:"retirePrevious,omitempty"`
}

func decodePublicKey(encoded string) ([]byte, error) {
	b, e := base64.StdEncoding.DecodeString(encoded)
	if e != nil || len(b) != ed25519.PublicKeySize || base64.StdEncoding.EncodeToString(b) != encoded {
		return nil, fmt.Errorf("invalid update public key")
	}
	return b, nil
}

func ValidateKeyRotation(m Manifest) error {
	if m.KeyRotation == nil {
		return nil
	}
	if len(m.Target) == 0 || m.Profile != ProfileManaged {
		return fmt.Errorf("key rotation requires a managed package")
	}
	_, e := decodePublicKey(m.KeyRotation.PublicKey)
	return e
}

func trustedKeys() ([]string, error) {
	data, e := readComponent(targetRoot, trustSetPath, 2048)
	if e != nil {
		return nil, e
	}
	if data.Exists {
		if data.UID != os.Geteuid() || data.Mode.Perm()&0022 != 0 {
			return nil, fmt.Errorf("untrusted update keyring")
		}
		var keys []string
		if json.Unmarshal(data.Data, &keys) != nil || len(keys) < 1 || len(keys) > 2 {
			return nil, fmt.Errorf("invalid update keyring")
		}
		seen := map[string]bool{}
		for _, k := range keys {
			if _, e := decodePublicKey(k); e != nil {
				return nil, e
			}
			if seen[k] {
				return nil, fmt.Errorf("duplicate update trust key")
			}
			seen[k] = true
		}
		return keys, nil
	}
	data, e = readComponent(targetRoot, trustKeyPath, 256)
	if e != nil {
		return nil, e
	}
	if !data.Exists || data.UID != os.Geteuid() || data.Mode.Perm()&0022 != 0 {
		return nil, fmt.Errorf("missing or untrusted update public key")
	}
	k := strings.TrimSpace(string(data.Data))
	if _, e := decodePublicKey(k); e != nil {
		return nil, e
	}
	return []string{k}, nil
}

func verifyTrustedRelease(raw []byte, signature, current, arch string) (Manifest, error) {
	keys, e := trustedKeys()
	if e != nil {
		return Manifest{}, e
	}
	sig, e := base64.StdEncoding.DecodeString(signature)
	if e != nil {
		return Manifest{}, e
	}
	for _, encoded := range keys {
		key, _ := decodePublicKey(encoded)
		if ed25519.Verify(key, raw, sig) {
			m, e := Verify(raw, signature, key, current, arch)
			if e == nil && m.KeyRotation != nil && m.KeyRotation.RetirePrevious && (len(keys) != 2 || keys[1] != m.KeyRotation.PublicKey) {
				return Manifest{}, fmt.Errorf("retirement requires the introduced second trust key")
			}
			return m, e
		}
	}
	return Manifest{}, fmt.Errorf("invalid release signature")
}

func planKeyRotation(m Manifest) ([]fileChange, error) {
	if m.KeyRotation == nil {
		return nil, nil
	}
	keys, e := trustedKeys()
	if e != nil {
		return nil, e
	}
	next, found := m.KeyRotation.PublicKey, false
	for _, key := range keys {
		if key == next {
			found = true
		}
	}
	var changes []fileChange
	if m.KeyRotation.RetirePrevious {
		if len(keys) != 2 || keys[1] != next {
			return nil, fmt.Errorf("retirement requires the introduced second trust key")
		}
		keys = []string{next}
		changes = append(changes, fileChange{Path: trustKeyPath, Data: []byte(next + "\n"), Mode: 0644})
	} else if !found {
		if len(keys) == 2 {
			return nil, fmt.Errorf("finish the pending key rotation before introducing another key")
		}
		keys = append(keys, next)
	}
	b, _ := json.Marshal(keys)
	changes = append(changes, fileChange{Path: trustSetPath, Data: append(b, '\n'), Mode: 0644})
	return changes, nil
}
