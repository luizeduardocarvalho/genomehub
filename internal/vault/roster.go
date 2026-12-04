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

type EpochWrappedKey struct {
	Epoch      int        `json:"epoch"`
	WrappedKey WrappedKey `json:"wrapped_key"`
}

type Member struct {
	Name       string            `json:"name,omitempty"`
	SignPub    string            `json:"sign_pub"`
	BoxPub     string            `json:"box_pub"`
	Role       string            `json:"role"`
	WrappedKey WrappedKey        `json:"wrapped_key"`
	PriorKeys  []EpochWrappedKey `json:"prior_keys,omitempty"`
}

type Roster struct {
	Version   int       `json:"version"`
	VaultID   string    `json:"vault_id"`
	LabName   string    `json:"lab_name,omitempty"`
	Mode      string    `json:"mode"`
	KeyEpoch  int       `json:"key_epoch"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Members   []Member  `json:"members"`
	SignedBy  string    `json:"signed_by"`
	Signature string    `json:"signature"`
}

type VaultSegment struct {
	Hash      string `json:"hash"`
	Key       string `json:"key"`
	PlainLen  int    `json:"plain_len"`
	CipherLen int    `json:"cipher_len"`
}

func (s VaultSegment) DecodeKey() ([32]byte, error) {
	var k [32]byte
	b, err := base64.StdEncoding.DecodeString(s.Key)
	if err != nil || len(b) != 32 {
		return k, fmt.Errorf("invalid segment key encoding")
	}
	copy(k[:], b)
	return k, nil
}

type VaultStream struct {
	Name     string         `json:"name"`
	Length   int64          `json:"length"`
	Hash     string         `json:"hash"`
	Segments []VaultSegment `json:"segments"`
}

type VaultManifest struct {
	Version      int           `json:"version"`
	VaultID      string        `json:"vault_id"`
	KeyEpoch     int           `json:"key_epoch"`
	Assembly     string        `json:"assembly"`
	Format       string        `json:"format"`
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
	cp.Members = make([]Member, len(r.Members))
	for i, m := range r.Members {
		cp.Members[i] = m
		if len(m.PriorKeys) > 0 {
			pk := append([]EpochWrappedKey(nil), m.PriorKeys...)
			sort.Slice(pk, func(a, b int) bool { return pk[a].Epoch < pk[b].Epoch })
			cp.Members[i].PriorKeys = pk
		}
	}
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

func (r *Roster) UnwrapAllVaultKeys(id *Identity) (map[int][32]byte, error) {
	if err := r.Verify(); err != nil {
		return nil, err
	}
	pub := id.Public()
	for _, m := range r.Members {
		if m.SignPub != pub.SignPub {
			continue
		}
		out := make(map[int][32]byte, 1+len(m.PriorKeys))
		raw, err := UnwrapKey(id, m.WrappedKey)
		if err != nil {
			return nil, err
		}
		if len(raw) != 32 {
			return nil, fmt.Errorf("unwrapped vault key length %d, want 32", len(raw))
		}
		var cur [32]byte
		copy(cur[:], raw)
		out[r.KeyEpoch] = cur

		for _, pk := range m.PriorKeys {
			pRaw, err := UnwrapKey(id, pk.WrappedKey)
			if err != nil {
				return nil, fmt.Errorf("unwrap prior epoch %d key: %w", pk.Epoch, err)
			}
			if len(pRaw) != 32 {
				return nil, fmt.Errorf("unwrapped prior epoch %d key length %d, want 32", pk.Epoch, len(pRaw))
			}
			var k [32]byte
			copy(k[:], pRaw)
			out[pk.Epoch] = k
		}
		return out, nil
	}
	return nil, fmt.Errorf("identity %s is not a member of vault %q", pub.SignPub[:12], r.VaultID)
}

func (r *Roster) UnwrapVaultKeysOrdered(id *Identity) ([][32]byte, error) {
	byEpoch, err := r.UnwrapAllVaultKeys(id)
	if err != nil {
		return nil, err
	}
	epochs := make([]int, 0, len(byEpoch))
	for ep := range byEpoch {
		epochs = append(epochs, ep)
	}
	sort.Slice(epochs, func(i, j int) bool { return epochs[i] > epochs[j] })
	keys := make([][32]byte, 0, len(epochs))
	for _, ep := range epochs {
		keys = append(keys, byEpoch[ep])
	}
	return keys, nil
}

func OpenManifestAnyKey(keys [][32]byte, enc []byte) (*VaultManifest, [32]byte, error) {
	var lastErr error
	for _, k := range keys {
		vm, err := OpenManifest(k, enc)
		if err == nil {
			return vm, k, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no vault keys available")
	}
	var zero [32]byte
	return nil, zero, lastErr
}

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

	var priorKeys []EpochWrappedKey
	adminPub := admin.Public().SignPub
	for _, m := range r.Members {
		if m.SignPub == adminPub && len(m.PriorKeys) > 0 {
			for _, pk := range m.PriorKeys {
				raw, err := UnwrapKey(admin, pk.WrappedKey)
				if err != nil {
					return fmt.Errorf("unwrap admin prior epoch %d key: %w", pk.Epoch, err)
				}
				w, err := WrapKey(member.BoxPub, raw)
				if err != nil {
					return err
				}
				priorKeys = append(priorKeys, EpochWrappedKey{Epoch: pk.Epoch, WrappedKey: w})
			}
			sort.Slice(priorKeys, func(i, j int) bool { return priorKeys[i].Epoch < priorKeys[j].Epoch })
			break
		}
	}

	entry := Member{
		Name:       member.Name,
		SignPub:    member.SignPub,
		BoxPub:     member.BoxPub,
		Role:       role,
		WrappedKey: wrapped,
		PriorKeys:  priorKeys,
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
	prevEpoch := r.KeyEpoch
	for i := range kept {
		prior := append([]EpochWrappedKey(nil), kept[i].PriorKeys...)
		prior = append(prior, EpochWrappedKey{
			Epoch:      prevEpoch,
			WrappedKey: kept[i].WrappedKey,
		})
		sort.Slice(prior, func(a, b int) bool { return prior[a].Epoch < prior[b].Epoch })
		w, err := WrapKey(kept[i].BoxPub, newKey[:])
		if err != nil {
			return newKey, err
		}
		kept[i].PriorKeys = prior
		kept[i].WrappedKey = w
	}
	r.Members = kept
	r.KeyEpoch++
	if err := r.sign(admin); err != nil {
		return newKey, err
	}
	return newKey, nil
}

func (r *Roster) RotateAndPurgePriorKeys(admin *Identity) ([32]byte, error) {
	var newKey [32]byte
	if err := r.Verify(); err != nil {
		return newKey, err
	}
	if err := r.requireAdmin(admin); err != nil {
		return newKey, err
	}
	if _, err := rand.Read(newKey[:]); err != nil {
		return newKey, err
	}
	updated := make([]Member, len(r.Members))
	for i, m := range r.Members {
		w, err := WrapKey(m.BoxPub, newKey[:])
		if err != nil {
			return newKey, err
		}
		m.WrappedKey = w
		m.PriorKeys = nil
		updated[i] = m
	}
	r.Members = updated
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
