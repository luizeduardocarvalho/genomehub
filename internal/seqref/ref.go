package seqref

import (
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/vault"
	"github.com/zeebo/blake3"
)

const (
	KindVault  = "vault"
	KindPublic = "public"
)

// Reference is an opaque, digest-pinned GenomeHub Sequence Reference (ADR 0008):
//
//	genomehub:vault/<vault-id>/<assembly>@blake3:<digest>
//	genomehub:vault/<vault-id>@blake3:<digest>          (assembly name omitted)
//	genomehub:public/<assembly>@blake3:<digest>
type Reference struct {
	Kind     string `json:"kind"`
	VaultID  string `json:"vault_id,omitempty"`
	Assembly string `json:"assembly,omitempty"`
	Digest   string `json:"digest"` // lowercase 64-char blake3 hex (without "blake3:" prefix)
}

func Parse(raw string) (Reference, error) {
	s := strings.TrimSpace(raw)
	const prefix = "genomehub:"
	if !strings.HasPrefix(s, prefix) {
		return Reference{}, fmt.Errorf("invalid reference %q: must start with %q", raw, prefix)
	}
	body := strings.TrimPrefix(s, prefix)
	at := strings.LastIndex(body, "@blake3:")
	if at <= 0 {
		return Reference{}, fmt.Errorf("invalid reference %q: missing @blake3:<digest>", raw)
	}
	pathPart := body[:at]
	digestHex := strings.ToLower(strings.TrimSpace(body[at+len("@blake3:"):]))
	if !isValidDigestHex(digestHex) {
		return Reference{}, fmt.Errorf("invalid reference %q: digest must be 64 hex characters", raw)
	}

	parts := strings.Split(pathPart, "/")
	switch parts[0] {
	case KindVault:
		if len(parts) != 2 && len(parts) != 3 {
			return Reference{}, fmt.Errorf("invalid vault reference %q", raw)
		}
		vaultID := parts[1]
		if !vault.IsSafeVaultID(vaultID) {
			return Reference{}, fmt.Errorf("invalid vault id %q in reference", vaultID)
		}
		var assembly string
		if len(parts) == 3 {
			assembly = parts[2]
			if !isSafeAssemblyName(assembly) {
				return Reference{}, fmt.Errorf("invalid assembly name %q in reference", assembly)
			}
		}
		return Reference{
			Kind:     KindVault,
			VaultID:  vaultID,
			Assembly: assembly,
			Digest:   digestHex,
		}, nil

	case KindPublic:
		if len(parts) != 2 {
			return Reference{}, fmt.Errorf("invalid public reference %q", raw)
		}
		assembly := parts[1]
		if !isSafeAssemblyName(assembly) {
			return Reference{}, fmt.Errorf("invalid assembly name %q in reference", assembly)
		}
		return Reference{
			Kind:     KindPublic,
			Assembly: assembly,
			Digest:   digestHex,
		}, nil

	default:
		return Reference{}, fmt.Errorf("invalid reference %q: unknown kind %q", raw, parts[0])
	}
}

func (r Reference) String() string {
	switch r.Kind {
	case KindVault:
		if r.Assembly == "" {
			return fmt.Sprintf("genomehub:vault/%s@blake3:%s", r.VaultID, r.Digest)
		}
		return fmt.Sprintf("genomehub:vault/%s/%s@blake3:%s", r.VaultID, r.Assembly, r.Digest)
	case KindPublic:
		return fmt.Sprintf("genomehub:public/%s@blake3:%s", r.Assembly, r.Digest)
	default:
		return ""
	}
}

// DigestOnly returns a copy of a vault reference with the assembly name stripped.
func (r Reference) DigestOnly() Reference {
	cp := r
	if cp.Kind == KindVault {
		cp.Assembly = ""
	}
	return cp
}

// VaultDatasetDigest computes the canonical plaintext BLAKE3 digest of a
// VaultManifest's streams. Because it depends only on stream names, lengths,
// and plaintext hashes, it stays invariant across vault rekey and matches
// PublicDatasetDigest after vault publish.
func VaultDatasetDigest(vm *vault.VaultManifest) string {
	h := blake3.New()
	_, _ = h.Write([]byte("gh-dataset-digest-v1\x00"))
	for _, st := range vm.Streams {
		fmt.Fprintf(h, "%d:%s\x00%d\x00%s\x00", len(st.Name), st.Name, st.Length, normalizeBlake3(st.Hash))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// PublicDatasetDigest computes the canonical plaintext BLAKE3 digest of a
// public Manifest's chromosomes using the exact same framing as VaultDatasetDigest.
func PublicDatasetDigest(m *manifest.Manifest) string {
	h := blake3.New()
	_, _ = h.Write([]byte("gh-dataset-digest-v1\x00"))
	for _, c := range m.Chromosomes {
		fmt.Fprintf(h, "%d:%s\x00%d\x00%s\x00", len(c.Name), c.Name, c.Length, normalizeBlake3(c.Hash))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ForVault builds a canonical vault Reference for vm.
func ForVault(vm *vault.VaultManifest, digestOnly bool) Reference {
	ref := Reference{
		Kind:     KindVault,
		VaultID:  vm.VaultID,
		Assembly: vm.Assembly,
		Digest:   VaultDatasetDigest(vm),
	}
	if digestOnly {
		ref.Assembly = ""
	}
	return ref
}

// ForPublic builds a canonical public Reference for m.
func ForPublic(m *manifest.Manifest) Reference {
	return Reference{
		Kind:     KindPublic,
		Assembly: m.Assembly,
		Digest:   PublicDatasetDigest(m),
	}
}

func normalizeBlake3(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if strings.HasPrefix(s, "blake3:") {
		return s
	}
	return "blake3:" + s
}

func isValidDigestHex(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func isSafeAssemblyName(s string) bool {
	if s == "" || len(s) > 256 || s == "." || s == ".." {
		return false
	}
	if strings.Contains(s, "..") {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c == '/' || c == '\\' || c == '@' || c == 0x7f {
			return false
		}
	}
	return true
}
