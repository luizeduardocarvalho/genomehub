package vault

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	ModePrivate = "private"
	ModeRelay   = "relay"

	RoleAdmin    = "admin"
	RoleMember   = "member"
	RoleReviewer = "reviewer"

	FormatFASTA = "fasta"
	FormatFASTQ = "fastq"
	FormatBlob  = "blob"
)

// Member is one authorized researcher/reviewer entry in vault.json.
type Member struct {
	Name       string     `json:"name,omitempty"`
	SignPub    string     `json:"sign_pub"`
	BoxPub     string     `json:"box_pub"`
	Role       string     `json:"role"`
	WrappedKey WrappedKey `json:"wrapped_key"`
}

// Roster is the signed vault.json metadata and key-wrapping table for a Vault.
type Roster struct {
	Version   int       `json:"version"`
	VaultID   string    `json:"vault_id"`
	LabName   string    `json:"lab_name,omitempty"`
	Mode      string    `json:"mode"` // "private" (default) or "relay"
	KeyEpoch  int       `json:"key_epoch"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Members   []Member  `json:"members"`
	SignedBy  string    `json:"signed_by"` // admin Ed25519 public key hex
	Signature string    `json:"signature"` // hex Ed25519 signature over canonical unsigned payload
}

// VaultSegment references one encrypted ciphertext blob in the vault store
// along with its per-segment AES-256 key (kept strictly inside the encrypted manifest).
type VaultSegment struct {
	Hash      string `json:"hash"`       // "blake3:<cipher_hash>"
	Key       string `json:"key"`        // base64 32-byte K_seg
	PlainLen  int    `json:"plain_len"`  // original unpadded plaintext length
	CipherLen int    `json:"cipher_len"` // encrypted blob length on disk/wire
}

// DecodeKey returns the 32-byte per-segment AES key.
func (s VaultSegment) DecodeKey() ([32]byte, error) {
	var k [32]byte
	b, err := base64.StdEncoding.DecodeString(s.Key)
	if err != nil || len(b) != 32 {
		return k, fmt.Errorf("invalid segment key encoding")
	}
	copy(k[:], b)
	return k, nil
}

// VaultStream is one chromosome (for FASTA) or logical file stream (for FASTQ/blob).
type VaultStream struct {
	Name     string         `json:"name"`
	Length   int64          `json:"length"`
	Hash     string         `json:"hash"` // "blake3:<plaintext_hash>"
	Segments []VaultSegment `json:"segments"`
}

// VaultManifest is the plaintext JSON manifest sealed inside <opaque-id>.manifest.enc.
type VaultManifest struct {
	Version      int           `json:"version"`
	VaultID      string        `json:"vault_id"`
	KeyEpoch     int           `json:"key_epoch"`
	Assembly     string        `json:"assembly"`
	Format       string        `json:"format"` // "fasta" | "fastq" | "blob"
	Organism     string        `json:"organism,omitempty"`
	Accession    string        `json:"accession,omitempty"`
	TaxonomyID   int           `json:"taxonomy_id,omitempty"`
	Source       string        `json:"source,omitempty"`
	Notes        string        `json:"notes,omitempty"`
	EmbargoUntil *time.Time    `json:"embargo_until,omitempty"`
	TotalBytes   int64         `json:"total_bytes"`
	CreatedAt    time.Time     `json:"created_at"`
	Streams      []VaultStream `json:"streams"`
}

// CheckEmbargo returns a non-nil error if the dataset is still under embargo at now.
func (m *VaultManifest) CheckEmbargo(now time.Time) error {
	if m.EmbargoUntil == nil {
		return nil
	}
	if now.Before(*m.EmbargoUntil) {
		return fmt.Errorf("assembly %q is under embargo until %s (pass --override-embargo --confirm-public %s to override)",
			m.Assembly, m.EmbargoUntil.UTC().Format(time.RFC3339), m.Assembly)
	}
	return nil
}

// InitRoster creates a new signed vault roster with a fresh random 256-bit
// K_vault wrapped to admin. Mode defaults to ModePrivate.
func InitRoster(vaultID, labName, mode string, admin *Identity) (*Roster, [32]byte, error) {
	var vaultKey [32]byte
	vaultID = strings.TrimSpace(vaultID)
	if !IsSafeVaultID(vaultID) {
		return nil, vaultKey, fmt.Errorf("invalid vault id %q (use letters, digits, '.', '_', '-')", vaultID)
	}
	if mode == "" {
		mode = ModePrivate
	}
	if mode != ModePrivate && mode != ModeRelay {
		return nil, vaultKey, fmt.Errorf("invalid vault mode %q (expected %q or %q)", mode, ModePrivate, ModeRelay)
	}
	if _, err := rand.Read(vaultKey[:]); err != nil {
		return nil, vaultKey, err
	}
	pub := admin.Public()
	wrapped, err := WrapKey(pub.BoxPub, vaultKey[:])
	if err != nil {
		return nil, vaultKey, err
	}
	now := time.Now().UTC().Truncate(time.Second)
	r := &Roster{
		Version:   1,
		VaultID:   vaultID,
		LabName:   strings.TrimSpace(labName),
		Mode:      mode,
		KeyEpoch:  1,
		CreatedAt: now,
		UpdatedAt: now,
		Members: []Member{{
			Name:       pub.Name,
			SignPub:    pub.SignPub,
			BoxPub:     pub.BoxPub,
			Role:       RoleAdmin,
			WrappedKey: wrapped,
		}},
	}
	if err := r.sign(admin); err != nil {
		return nil, vaultKey, err
	}
	return r, vaultKey, nil
}

func (r *Roster) canonicalPayload() ([]byte, error) {
	cp := *r
	cp.Signature = ""
	cp.Members = append([]Member(nil), r.Members...)
	sort.Slice(cp.Members, func(i, j int) bool { return cp.Members[i].SignPub < cp.Members[j].SignPub })
	return json.Marshal(cp)
}

func (r *Roster) sign(admin *Identity) error {
	r.SignedBy = admin.Public().SignPub
	r.UpdatedAt = time.Now().UTC().Truncate(time.Second)
	msg, err := r.canonicalPayload()
	if err != nil {
		return err
	}
	r.Signature = hex.EncodeToString(ed25519.Sign(admin.SignPriv, msg))
	return nil
}

// Verify checks that the roster signature is valid and was produced by a listed admin.
func (r *Roster) Verify() error {
	if r.Version != 1 {
		return fmt.Errorf("unsupported vault roster version %d", r.Version)
	}
	if !IsSafeVaultID(r.VaultID) {
		return fmt.Errorf("invalid vault id %q", r.VaultID)
	}
	if r.Mode != ModePrivate && r.Mode != ModeRelay {
		return fmt.Errorf("invalid vault mode %q", r.Mode)
	}
	var signerFound bool
	for _, m := range r.Members {
		if m.SignPub == r.SignedBy && m.Role == RoleAdmin {
			signerFound = true
			break
		}
	}
	if !signerFound {
		return fmt.Errorf("roster signer %q is not an admin member", r.SignedBy)
	}
	pubBytes, err := hex.DecodeString(strings.TrimSpace(r.SignedBy))
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return fmt.Errorf("invalid roster signer key")
	}
	sigBytes, err := hex.DecodeString(strings.TrimSpace(r.Signature))
	if err != nil {
		return fmt.Errorf("invalid roster signature encoding")
	}
	msg, err := r.canonicalPayload()
	if err != nil {
		return err
	}
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), msg, sigBytes) {
		return fmt.Errorf("vault roster signature verification failed")
	}
	return nil
}

// UnwrapVaultKey verifies the roster and decrypts K_vault for id.
func (r *Roster) UnwrapVaultKey(id *Identity) ([32]byte, error) {
	var key [32]byte
	if err := r.Verify(); err != nil {
		return key, err
	}
	pub := id.Public()
	for _, m := range r.Members {
		if m.SignPub == pub.SignPub {
			raw, err := UnwrapKey(id, m.WrappedKey)
			if err != nil {
				return key, err
			}
			if len(raw) != 32 {
				return key, fmt.Errorf("unwrapped vault key length %d, want 32", len(raw))
			}
			copy(key[:], raw)
			return key, nil
		}
	}
	return key, fmt.Errorf("identity %s is not a member of vault %q", pub.SignPub[:12], r.VaultID)
}

// AddMember wraps vaultKey for member and re-signs the roster with admin.
func (r *Roster) AddMember(admin *Identity, vaultKey [32]byte, member PublicIdentity, role string) error {
	if err := r.Verify(); err != nil {
		return err
	}
	if err := r.requireAdmin(admin); err != nil {
		return err
	}
	if err := member.Validate(); err != nil {
		return err
	}
	switch role {
	case RoleAdmin, RoleMember, RoleReviewer:
	default:
		return fmt.Errorf("invalid role %q (expected admin, member, or reviewer)", role)
	}
	wrapped, err := WrapKey(member.BoxPub, vaultKey[:])
	if err != nil {
		return err
	}
	entry := Member{
		Name:       member.Name,
		SignPub:    member.SignPub,
		BoxPub:     member.BoxPub,
		Role:       role,
		WrappedKey: wrapped,
	}
	replaced := false
	for i := range r.Members {
		if r.Members[i].SignPub == member.SignPub {
			r.Members[i] = entry
			replaced = true
			break
		}
	}
	if !replaced {
		r.Members = append(r.Members, entry)
	}
	return r.sign(admin)
}

// RemoveMemberAndRotate removes removeSignPub from the roster, generates a fresh
// K_vault at KeyEpoch+1, re-wraps it for all remaining members, and re-signs.
func (r *Roster) RemoveMemberAndRotate(admin *Identity, removeSignPub string) ([32]byte, error) {
	var newKey [32]byte
	if err := r.Verify(); err != nil {
		return newKey, err
	}
	if err := r.requireAdmin(admin); err != nil {
		return newKey, err
	}
	if removeSignPub == admin.Public().SignPub {
		return newKey, fmt.Errorf("cannot remove the active signing admin")
	}

	var kept []Member
	removed := false
	for _, m := range r.Members {
		if m.SignPub == removeSignPub {
			removed = true
			continue
		}
		kept = append(kept, m)
	}
	if !removed {
		return newKey, fmt.Errorf("member %q not found in vault %q", removeSignPub, r.VaultID)
	}
	if _, err := rand.Read(newKey[:]); err != nil {
		return newKey, err
	}
	for i := range kept {
		w, err := WrapKey(kept[i].BoxPub, newKey[:])
		if err != nil {
			return newKey, err
		}
		kept[i].WrappedKey = w
	}
	r.Members = kept
	r.KeyEpoch++
	if err := r.sign(admin); err != nil {
		return newKey, err
	}
	return newKey, nil
}

func (r *Roster) requireAdmin(id *Identity) error {
	pub := id.Public().SignPub
	for _, m := range r.Members {
		if m.SignPub == pub && m.Role == RoleAdmin {
			return nil
		}
	}
	return fmt.Errorf("identity %s does not have admin role in vault %q", pub[:12], r.VaultID)
}

// SaveRoster writes vault.json into an isolated 0700 directory.
func SaveRoster(path string, r *Roster) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// LoadRoster reads and verifies vault.json from disk.
func LoadRoster(path string) (*Roster, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var r Roster
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("parse roster %s: %w", path, err)
	}
	if err := r.Verify(); err != nil {
		return nil, err
	}
	return &r, nil
}

// IsSafeVaultID ensures a vault identifier cannot escape ~/.genomehub/vaults/.
func IsSafeVaultID(id string) bool {
	if id == "" || id == "." || id == ".." || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}
