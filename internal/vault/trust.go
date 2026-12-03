package vault

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// TrustRecord stores local anti-rollback and admin-key pinning state for a
// remote vault under ~/.genomehub/vaults/<vault-id>/trust.json (mode 0600).
type TrustRecord struct {
	Version      int       `json:"version"`
	VaultID      string    `json:"vault_id"`
	PinnedAdmins []string  `json:"pinned_admins"`
	MinKeyEpoch  int       `json:"min_key_epoch"`
	LastUpdated  time.Time `json:"last_updated"`
}

// ResolveAdminSignPub parses an explicit --admin-key argument, accepting either
// a 64-char hex Ed25519 public key or a path to a researcher.pub JSON file.
func ResolveAdminSignPub(spec string) (string, error) {
	s := strings.TrimSpace(spec)
	if s == "" {
		return "", nil
	}
	if b, err := hex.DecodeString(s); err == nil && len(b) == ed25519.PublicKeySize {
		return strings.ToLower(s), nil
	}
	pub, err := LoadPublicIdentity(s)
	if err != nil {
		return "", fmt.Errorf("invalid --admin-key %q (expected 64-char hex sign_pub or path to researcher.pub): %w", spec, err)
	}
	return strings.ToLower(pub.SignPub), nil
}

// VerifyAndPinRoster enforces cryptographic admin pinning and monotonic
// anti-rollback checks on a fetched vault roster:
//   - Always verifies r.Verify() first.
//   - If explicitAdminSpec is non-empty, requires r.SignedBy to match it.
//   - If trustPath exists, rejects any roster signed by an unpinned admin, any
//     key_epoch < MinKeyEpoch, or an older UpdatedAt within the same key_epoch.
//   - Otherwise (TOFU on first connect), pins the roster's admin set and epoch.
func VerifyAndPinRoster(trustPath string, r *Roster, explicitAdminSpec string) (firstPin bool, err error) {
	if err := r.Verify(); err != nil {
		return false, err
	}
	signer := strings.ToLower(strings.TrimSpace(r.SignedBy))

	explicitAdmin, err := ResolveAdminSignPub(explicitAdminSpec)
	if err != nil {
		return false, err
	}
	if explicitAdmin != "" && signer != explicitAdmin {
		return false, fmt.Errorf("vault %q roster signed by %s, does not match pinned --admin-key %s",
			r.VaultID, signer[:min(12, len(signer))], explicitAdmin[:min(12, len(explicitAdmin))])
	}

	raw, readErr := os.ReadFile(trustPath)
	if readErr != nil && !os.IsNotExist(readErr) {
		return false, fmt.Errorf("read vault trust record: %w", readErr)
	}

	if os.IsNotExist(readErr) {
		rec := TrustRecord{
			Version:      1,
			VaultID:      r.VaultID,
			PinnedAdmins: collectAdminKeys(r),
			MinKeyEpoch:  r.KeyEpoch,
			LastUpdated:  r.UpdatedAt.UTC(),
		}
		if err := saveTrustRecord(trustPath, rec); err != nil {
			return false, err
		}
		return true, nil
	}

	var rec TrustRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return false, fmt.Errorf("parse vault trust record %s: %w", trustPath, err)
	}
	if rec.VaultID != r.VaultID {
		return false, fmt.Errorf("vault trust mismatch: expected %q, got %q", rec.VaultID, r.VaultID)
	}
	if !containsKey(rec.PinnedAdmins, signer) {
		return false, fmt.Errorf("vault %q roster signed by unpinned admin %s (possible forged roster or MITM; delete %s only if admin rotation was verified out-of-band)",
			r.VaultID, signer[:min(12, len(signer))], trustPath)
	}
	if r.KeyEpoch < rec.MinKeyEpoch {
		return false, fmt.Errorf("roster rollback detected for vault %q: server offered key epoch %d < pinned minimum epoch %d",
			r.VaultID, r.KeyEpoch, rec.MinKeyEpoch)
	}
	if r.KeyEpoch == rec.MinKeyEpoch && r.UpdatedAt.UTC().Before(rec.LastUpdated.UTC()) {
		return false, fmt.Errorf("roster rollback detected for vault %q: server offered older roster timestamp %s < pinned %s",
			r.VaultID, r.UpdatedAt.UTC().Format(time.RFC3339), rec.LastUpdated.UTC().Format(time.RFC3339))
	}

	// Valid forward update signed by an already-pinned admin: advance high-water
	// marks and adopt the current admin list.
	changed := false
	if r.KeyEpoch > rec.MinKeyEpoch {
		rec.MinKeyEpoch = r.KeyEpoch
		changed = true
	}
	if r.UpdatedAt.UTC().After(rec.LastUpdated.UTC()) {
		rec.LastUpdated = r.UpdatedAt.UTC()
		changed = true
	}
	newAdmins := collectAdminKeys(r)
	if strings.Join(newAdmins, ",") != strings.Join(rec.PinnedAdmins, ",") {
		rec.PinnedAdmins = newAdmins
		changed = true
	}
	if changed {
		if err := saveTrustRecord(trustPath, rec); err != nil {
			return false, err
		}
	}
	return false, nil
}

func collectAdminKeys(r *Roster) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, m := range r.Members {
		if m.Role == RoleAdmin {
			k := strings.ToLower(strings.TrimSpace(m.SignPub))
			if _, ok := seen[k]; !ok {
				seen[k] = struct{}{}
				out = append(out, k)
			}
		}
	}
	sort.Strings(out)
	return out
}

func containsKey(list []string, target string) bool {
	for _, k := range list {
		if strings.EqualFold(k, target) {
			return true
		}
	}
	return false
}

func saveTrustRecord(path string, rec TrustRecord) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}
