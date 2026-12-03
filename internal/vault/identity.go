// Package vault implements Labs & Encrypted Vaults (ADR 0005): researcher
// identities, X25519 key wrapping, 4 KB-padded keyed convergent AES-256-GCM
// segment encryption, signed vault rosters, encrypted manifests, embargo
// enforcement, and write-only sequencing vendor drop-box packages.
//
// All cryptographic primitives come from the Go 1.24 standard library
// (crypto/ed25519, crypto/ecdh, crypto/aes, crypto/cipher) plus github.com/zeebo/blake3.
package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/zeebo/blake3"
)

const (
	wrapAAD           = "genomehub-vault-wrap-v1"
	identityEncAAD    = "genomehub-identity-v2"
	identityPBKDF2Itr = 210_000 // OWASP 2024 recommended minimum for PBKDF2-HMAC-SHA512
)

// ErrPassphraseRequired is returned when loading a passphrase-encrypted (v2)
// researcher identity file without providing a passphrase.
var ErrPassphraseRequired = errors.New("researcher identity is encrypted; passphrase required")

// PublicIdentity is the shareable public bundle of a lab or researcher.
type PublicIdentity struct {
	Name    string `json:"name,omitempty"`
	SignPub string `json:"sign_pub"` // hex-encoded 32-byte Ed25519 public key
	BoxPub  string `json:"box_pub"`  // hex-encoded 32-byte X25519 public key
}

// Identity holds a researcher's Ed25519 signing keypair and X25519 encryption keypair.
type Identity struct {
	Name     string
	SignPriv ed25519.PrivateKey
	SignPub  ed25519.PublicKey
	BoxPriv  *ecdh.PrivateKey
	BoxPub   *ecdh.PublicKey
}

type identityFile struct {
	Version    int    `json:"version"`
	Name       string `json:"name,omitempty"`
	SignPriv   string `json:"sign_priv,omitempty"`
	BoxPriv    string `json:"box_priv,omitempty"`
	KDF        string `json:"kdf,omitempty"`
	Iterations int    `json:"iterations,omitempty"`
	Salt       string `json:"salt,omitempty"`
	Nonce      string `json:"nonce,omitempty"`
	Ciphertext string `json:"ciphertext,omitempty"`
}

type identitySecretPayload struct {
	SignPriv string `json:"sign_priv"`
	BoxPriv  string `json:"box_priv"`
}

// GenerateIdentity creates a fresh Ed25519 + X25519 researcher identity.
func GenerateIdentity(name string) (*Identity, error) {
	signPub, signPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate ed25519 key: %w", err)
	}
	boxPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate x25519 key: %w", err)
	}
	return &Identity{
		Name:     strings.TrimSpace(name),
		SignPriv: signPriv,
		SignPub:  signPub,
		BoxPriv:  boxPriv,
		BoxPub:   boxPriv.PublicKey(),
	}, nil
}

// Public returns the shareable public identity bundle.
func (id *Identity) Public() PublicIdentity {
	return PublicIdentity{
		Name:    id.Name,
		SignPub: hex.EncodeToString(id.SignPub),
		BoxPub:  hex.EncodeToString(id.BoxPub.Bytes()),
	}
}

// SaveIdentity writes the private identity file (0600) and optional public bundle (0644).
func SaveIdentity(privPath, pubPath string, id *Identity) error {
	return SaveIdentityWithPassphrase(privPath, pubPath, id, "")
}

// SaveIdentityWithPassphrase writes the private identity file (0600) and
// optional public bundle (0644). When passphrase is non-empty, private keys are
// encrypted at rest (format version 2) using PBKDF2-HMAC-SHA512 (210k
// iterations, 16-byte random salt) + AES-256-GCM.
func SaveIdentityWithPassphrase(privPath, pubPath string, id *Identity, passphrase string) error {
	if err := os.MkdirAll(filepath.Dir(privPath), 0o700); err != nil {
		return err
	}
	var rec identityFile
	if passphrase == "" {
		rec = identityFile{
			Version:  1,
			Name:     id.Name,
			SignPriv: hex.EncodeToString(id.SignPriv),
			BoxPriv:  hex.EncodeToString(id.BoxPriv.Bytes()),
		}
	} else {
		var salt [16]byte
		if _, err := rand.Read(salt[:]); err != nil {
			return err
		}
		var nonce [12]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return err
		}
		key, err := pbkdf2.Key(sha512.New, passphrase, salt[:], identityPBKDF2Itr, 32)
		if err != nil {
			return fmt.Errorf("derive identity key: %w", err)
		}
		plain, err := json.Marshal(identitySecretPayload{
			SignPriv: hex.EncodeToString(id.SignPriv),
			BoxPriv:  hex.EncodeToString(id.BoxPriv.Bytes()),
		})
		if err != nil {
			return err
		}
		blk, err := aes.NewCipher(key)
		if err != nil {
			return err
		}
		gcm, err := cipher.NewGCM(blk)
		if err != nil {
			return err
		}
		ct := gcm.Seal(nil, nonce[:], plain, []byte(identityEncAAD))
		rec = identityFile{
			Version:    2,
			Name:       id.Name,
			KDF:        "pbkdf2-sha512",
			Iterations: identityPBKDF2Itr,
			Salt:       base64.StdEncoding.EncodeToString(salt[:]),
			Nonce:      base64.StdEncoding.EncodeToString(nonce[:]),
			Ciphertext: base64.StdEncoding.EncodeToString(ct),
		}
	}

	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(privPath, raw, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(privPath, 0o600); err != nil {
		return err
	}
	if pubPath != "" {
		if err := os.MkdirAll(filepath.Dir(pubPath), 0o755); err != nil {
			return err
		}
		pubBytes, err := json.MarshalIndent(id.Public(), "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(pubPath, pubBytes, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// LoadIdentity loads a private researcher identity from disk (unencrypted v1).
// For passphrase-encrypted v2 files, returns ErrPassphraseRequired; use
// LoadIdentityWithPassphrase instead.
func LoadIdentity(privPath string) (*Identity, error) {
	return LoadIdentityWithPassphrase(privPath, "")
}

// LoadIdentityWithPassphrase loads a v1 (unencrypted) or v2 (passphrase-encrypted)
// researcher identity from disk.
func LoadIdentityWithPassphrase(privPath, passphrase string) (*Identity, error) {
	raw, err := os.ReadFile(privPath)
	if err != nil {
		return nil, err
	}
	var f identityFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("parse identity %s: %w", privPath, err)
	}

	var signHex, boxHex string
	switch f.Version {
	case 1:
		signHex = f.SignPriv
		boxHex = f.BoxPriv
	case 2:
		if passphrase == "" {
			return nil, ErrPassphraseRequired
		}
		if f.KDF != "pbkdf2-sha512" || f.Iterations < 10_000 {
			return nil, fmt.Errorf("unsupported identity KDF %q (iterations=%d)", f.KDF, f.Iterations)
		}
		salt, err := base64.StdEncoding.DecodeString(f.Salt)
		if err != nil || len(salt) < 16 {
			return nil, fmt.Errorf("invalid salt in %s", privPath)
		}
		nonce, err := base64.StdEncoding.DecodeString(f.Nonce)
		if err != nil || len(nonce) != 12 {
			return nil, fmt.Errorf("invalid nonce in %s", privPath)
		}
		ct, err := base64.StdEncoding.DecodeString(f.Ciphertext)
		if err != nil {
			return nil, fmt.Errorf("invalid ciphertext in %s", privPath)
		}
		key, err := pbkdf2.Key(sha512.New, passphrase, salt, f.Iterations, 32)
		if err != nil {
			return nil, fmt.Errorf("derive identity key: %w", err)
		}
		blk, err := aes.NewCipher(key)
		if err != nil {
			return nil, err
		}
		gcm, err := cipher.NewGCM(blk)
		if err != nil {
			return nil, err
		}
		plain, err := gcm.Open(nil, nonce, ct, []byte(identityEncAAD))
		if err != nil {
			return nil, fmt.Errorf("unlock identity %s: incorrect passphrase or corrupted file", privPath)
		}
		var sec identitySecretPayload
		if err := json.Unmarshal(plain, &sec); err != nil {
			return nil, fmt.Errorf("parse decrypted identity %s: %w", privPath, err)
		}
		signHex = sec.SignPriv
		boxHex = sec.BoxPriv
	default:
		return nil, fmt.Errorf("unsupported identity version %d", f.Version)
	}

	sp, err := hex.DecodeString(strings.TrimSpace(signHex))
	if err != nil || len(sp) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("invalid ed25519 private key in %s", privPath)
	}
	bp, err := hex.DecodeString(strings.TrimSpace(boxHex))
	if err != nil {
		return nil, fmt.Errorf("invalid x25519 private key in %s", privPath)
	}
	boxPriv, err := ecdh.X25519().NewPrivateKey(bp)
	if err != nil {
		return nil, fmt.Errorf("parse x25519 key in %s: %w", privPath, err)
	}
	signPriv := ed25519.PrivateKey(sp)
	return &Identity{
		Name:     f.Name,
		SignPriv: signPriv,
		SignPub:  signPriv.Public().(ed25519.PublicKey),
		BoxPriv:  boxPriv,
		BoxPub:   boxPriv.PublicKey(),
	}, nil
}

// LoadPublicIdentity loads a researcher or lab public bundle JSON from disk.
func LoadPublicIdentity(pubPath string) (PublicIdentity, error) {
	raw, err := os.ReadFile(pubPath)
	if err != nil {
		return PublicIdentity{}, err
	}
	var pub PublicIdentity
	if err := json.Unmarshal(raw, &pub); err != nil {
		return PublicIdentity{}, fmt.Errorf("parse public identity %s: %w", pubPath, err)
	}
	if err := pub.Validate(); err != nil {
		return PublicIdentity{}, fmt.Errorf("%s: %w", pubPath, err)
	}
	return pub, nil
}

// Validate checks that SignPub and BoxPub are valid 32-byte hex keys.
func (p PublicIdentity) Validate() error {
	sb, err := hex.DecodeString(strings.TrimSpace(p.SignPub))
	if err != nil || len(sb) != ed25519.PublicKeySize {
		return fmt.Errorf("invalid sign_pub")
	}
	bb, err := hex.DecodeString(strings.TrimSpace(p.BoxPub))
	if err != nil {
		return fmt.Errorf("invalid box_pub")
	}
	if _, err := ecdh.X25519().NewPublicKey(bb); err != nil {
		return fmt.Errorf("invalid x25519 box_pub: %w", err)
	}
	return nil
}

// WrappedKey holds a symmetric key wrapped to a single recipient's X25519
// public key using ephemeral ECDH + BLAKE3 KDF + AES-256-GCM.
type WrappedKey struct {
	EphemeralPub string `json:"ephemeral_pub"` // hex X25519 ephemeral public key
	Nonce        string `json:"nonce"`         // base64 12-byte AES-GCM nonce
	Ciphertext   string `json:"ciphertext"`    // base64 AES-GCM ciphertext + tag
}

func deriveWrapKEK(shared, ephPub, recipPub []byte) [32]byte {
	h := blake3.New()
	_, _ = h.Write([]byte(wrapAAD + "\x00"))
	_, _ = h.Write(shared)
	_, _ = h.Write(ephPub)
	_, _ = h.Write(recipPub)
	var kek [32]byte
	h.Digest().Read(kek[:])
	return kek
}

// WrapKey encrypts secret so only the holder of recipientBoxPubHex's private X25519 key can unwrap it.
func WrapKey(recipientBoxPubHex string, secret []byte) (WrappedKey, error) {
	recipBytes, err := hex.DecodeString(strings.TrimSpace(recipientBoxPubHex))
	if err != nil {
		return WrappedKey{}, fmt.Errorf("decode recipient box_pub: %w", err)
	}
	recipPub, err := ecdh.X25519().NewPublicKey(recipBytes)
	if err != nil {
		return WrappedKey{}, fmt.Errorf("invalid recipient box_pub: %w", err)
	}
	ephPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return WrappedKey{}, fmt.Errorf("generate ephemeral x25519 key: %w", err)
	}
	shared, err := ephPriv.ECDH(recipPub)
	if err != nil {
		return WrappedKey{}, fmt.Errorf("x25519 ecdh: %w", err)
	}
	kek := deriveWrapKEK(shared, ephPriv.PublicKey().Bytes(), recipPub.Bytes())

	blk, err := aes.NewCipher(kek[:])
	if err != nil {
		return WrappedKey{}, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return WrappedKey{}, err
	}
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return WrappedKey{}, err
	}
	ct := gcm.Seal(nil, nonce[:], secret, []byte(wrapAAD))
	return WrappedKey{
		EphemeralPub: hex.EncodeToString(ephPriv.PublicKey().Bytes()),
		Nonce:        base64.StdEncoding.EncodeToString(nonce[:]),
		Ciphertext:   base64.StdEncoding.EncodeToString(ct),
	}, nil
}

// UnwrapKey decrypts a WrappedKey using id's private X25519 key.
func UnwrapKey(id *Identity, w WrappedKey) ([]byte, error) {
	ephBytes, err := hex.DecodeString(strings.TrimSpace(w.EphemeralPub))
	if err != nil {
		return nil, fmt.Errorf("decode ephemeral_pub: %w", err)
	}
	ephPub, err := ecdh.X25519().NewPublicKey(ephBytes)
	if err != nil {
		return nil, fmt.Errorf("invalid ephemeral_pub: %w", err)
	}
	nonce, err := base64.StdEncoding.DecodeString(w.Nonce)
	if err != nil || len(nonce) != 12 {
		return nil, fmt.Errorf("invalid wrap nonce")
	}
	ct, err := base64.StdEncoding.DecodeString(w.Ciphertext)
	if err != nil {
		return nil, fmt.Errorf("decode wrap ciphertext: %w", err)
	}
	shared, err := id.BoxPriv.ECDH(ephPub)
	if err != nil {
		return nil, fmt.Errorf("x25519 ecdh: %w", err)
	}
	kek := deriveWrapKEK(shared, ephPub.Bytes(), id.BoxPub.Bytes())

	blk, err := aes.NewCipher(kek[:])
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, nonce, ct, []byte(wrapAAD))
	if err != nil {
		return nil, fmt.Errorf("unwrap key: authentication failed")
	}
	return plain, nil
}
