// Package sign provides ed25519 manifest signing for GenomeHub. The origin
// holds a private key and signs the manifests it serves; clients pin the
// origin's public key and verify the detached signature. Because the signature
// travels with the manifest, a peer can relay an origin-signed manifest without
// being able to forge it — closing the untrusted-peer authenticity gap that TLS
// (one transport hop) does not.
package sign

import (
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
)

// Signer holds an ed25519 keypair and signs manifest bytes.
type Signer struct {
	priv ed25519.PrivateKey
	pub  ed25519.PublicKey
}

// Generate creates a fresh keypair.
func Generate() (*Signer, error) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		return nil, err
	}
	return &Signer{priv: priv, pub: pub}, nil
}

// Sign returns the detached signature over data.
func (s *Signer) Sign(data []byte) []byte { return ed25519.Sign(s.priv, data) }

// PublicHex / PrivateHex render the keys as hex for storage.
func (s *Signer) PublicHex() string  { return hex.EncodeToString(s.pub) }
func (s *Signer) PrivateHex() string { return hex.EncodeToString(s.priv) }

// LoadSigner reads a private key (hex) from a file.
func LoadSigner(path string) (*Signer, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	priv, err := hex.DecodeString(strings.TrimSpace(string(b)))
	if err != nil {
		return nil, fmt.Errorf("decode private key: %w", err)
	}
	if len(priv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("private key is %d bytes, want %d", len(priv), ed25519.PrivateKeySize)
	}
	pk := ed25519.PrivateKey(priv)
	return &Signer{priv: pk, pub: pk.Public().(ed25519.PublicKey)}, nil
}

// Verify reports whether sig is a valid signature over data for the given
// public key (hex).
func Verify(pubHex string, data, sig []byte) (bool, error) {
	pub, err := hex.DecodeString(strings.TrimSpace(pubHex))
	if err != nil {
		return false, fmt.Errorf("decode public key: %w", err)
	}
	if len(pub) != ed25519.PublicKeySize {
		return false, fmt.Errorf("public key is %d bytes, want %d", len(pub), ed25519.PublicKeySize)
	}
	return ed25519.Verify(ed25519.PublicKey(pub), data, sig), nil
}

// ResolvePublic accepts either a hex public key or a path to a file containing
// one, and returns the hex string. Lets clients pass --verify-key inline or by
// file.
func ResolvePublic(hexOrPath string) (string, error) {
	v := strings.TrimSpace(hexOrPath)
	if v == "" {
		return "", fmt.Errorf("empty key")
	}
	if info, err := os.Stat(v); err == nil && !info.IsDir() {
		b, err := os.ReadFile(v)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(b)), nil
	}
	return v, nil
}

// ResolvePublicKeys resolves a trust specification into one or more validated
// lowercase ed25519 public key hex strings. spec may be:
//   - a single 64-char hex public key,
//   - comma-separated hex keys and/or file paths, or
//   - a path to a multi-line trust-bundle file (blank lines and '#' comments
//     ignored; optional trailing label/comment after whitespace allowed).
func ResolvePublicKeys(spec string) ([]string, error) {
	s := strings.TrimSpace(spec)
	if s == "" {
		return nil, fmt.Errorf("empty key specification")
	}

	seen := map[string]struct{}{}
	var keys []string
	addKey := func(raw string) error {
		k := strings.ToLower(strings.TrimSpace(raw))
		pub, err := hex.DecodeString(k)
		if err != nil {
			return fmt.Errorf("decode public key %q: %w", raw, err)
		}
		if len(pub) != ed25519.PublicKeySize {
			return fmt.Errorf("public key %q is %d bytes, want %d", raw, len(pub), ed25519.PublicKeySize)
		}
		if _, dup := seen[k]; !dup {
			seen[k] = struct{}{}
			keys = append(keys, k)
		}
		return nil
	}

	for _, item := range strings.Split(s, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if info, err := os.Stat(item); err == nil && !info.IsDir() {
			b, err := os.ReadFile(item)
			if err != nil {
				return nil, fmt.Errorf("read key file %s: %w", item, err)
			}
			for _, line := range strings.Split(string(b), "\n") {
				if idx := strings.IndexByte(line, '#'); idx >= 0 {
					line = line[:idx]
				}
				fields := strings.Fields(line)
				if len(fields) == 0 {
					continue
				}
				if err := addKey(fields[0]); err != nil {
					return nil, fmt.Errorf("%s: %w", item, err)
				}
			}
			continue
		}
		if err := addKey(item); err != nil {
			return nil, err
		}
	}

	if len(keys) == 0 {
		return nil, fmt.Errorf("no public keys found in %q", spec)
	}
	return keys, nil
}

// VerifyAny checks whether sig is a valid ed25519 signature over data under
// any key in pubKeys. Returns the matching key hex and true on match.
func VerifyAny(pubKeys []string, data, sig []byte) (matchedKey string, ok bool, err error) {
	for _, k := range pubKeys {
		valid, verr := Verify(k, data, sig)
		if verr != nil {
			return "", false, verr
		}
		if valid {
			return k, true, nil
		}
	}
	return "", false, nil
}
