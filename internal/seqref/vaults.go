package seqref

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/luizeduardocarvalho/genomehub/internal/vault"
)

var ErrVaultNotConfigured = errors.New("vault is not configured on this machine")

// VaultConfig maps a local <vault-id> to its server URL, optional pinned admin
// public key, identity path, and bounded cache size.
type VaultConfig struct {
	ServerURL    string `json:"server_url"`
	AdminKey     string `json:"admin_key,omitempty"`
	IdentityPath string `json:"identity_path,omitempty"`
	CacheMax     string `json:"cache_max,omitempty"`
}

type VaultRegistryFile struct {
	Version int                    `json:"version"`
	Vaults  map[string]VaultConfig `json:"vaults"`
}

// VaultRegistry manages ~/.genomehub/vaults.json.
type VaultRegistry struct {
	path string
}

func NewVaultRegistry(path string) *VaultRegistry {
	return &VaultRegistry{path: path}
}

func DefaultVaultRegistryPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".genomehub", "vaults.json")
}

func (r *VaultRegistry) Path() string {
	return r.path
}

func (r *VaultRegistry) Load() (VaultRegistryFile, error) {
	out := VaultRegistryFile{
		Version: 1,
		Vaults:  map[string]VaultConfig{},
	}
	raw, err := os.ReadFile(r.path)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return out, fmt.Errorf("read vault registry: %w", err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("parse vault registry %s: %w", r.path, err)
	}
	if out.Vaults == nil {
		out.Vaults = map[string]VaultConfig{}
	}
	return out, nil
}

func (r *VaultRegistry) Lookup(vaultID string) (VaultConfig, error) {
	if !vault.IsSafeVaultID(vaultID) {
		return VaultConfig{}, fmt.Errorf("invalid vault id %q", vaultID)
	}
	reg, err := r.Load()
	if err != nil {
		return VaultConfig{}, err
	}
	cfg, ok := reg.Vaults[vaultID]
	if !ok || strings.TrimSpace(cfg.ServerURL) == "" {
		return VaultConfig{}, fmt.Errorf("%w: %s", ErrVaultNotConfigured, vaultID)
	}
	return cfg, nil
}

func (r *VaultRegistry) ListIDs() ([]string, error) {
	reg, err := r.Load()
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(reg.Vaults))
	for id := range reg.Vaults {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}

func (r *VaultRegistry) Set(vaultID string, cfg VaultConfig) error {
	vaultID = strings.TrimSpace(vaultID)
	if !vault.IsSafeVaultID(vaultID) {
		return fmt.Errorf("invalid vault id %q", vaultID)
	}
	u, err := url.Parse(strings.TrimSpace(cfg.ServerURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("invalid vault server URL %q (expected http:// or https://)", cfg.ServerURL)
	}
	cfg.ServerURL = strings.TrimRight(strings.TrimSpace(cfg.ServerURL), "/")
	if strings.TrimSpace(cfg.AdminKey) != "" {
		resolved, err := vault.ResolveAdminSignPub(cfg.AdminKey)
		if err != nil {
			return err
		}
		cfg.AdminKey = resolved
	}
	cfg.IdentityPath = strings.TrimSpace(cfg.IdentityPath)
	cfg.CacheMax = strings.TrimSpace(cfg.CacheMax)

	reg, err := r.Load()
	if err != nil {
		return err
	}
	reg.Version = 1
	reg.Vaults[vaultID] = cfg
	return WriteJSONAtomic(r.path, reg, 0o600)
}

func (r *VaultRegistry) Remove(vaultID string) (bool, error) {
	reg, err := r.Load()
	if err != nil {
		return false, err
	}
	if _, ok := reg.Vaults[vaultID]; !ok {
		return false, nil
	}
	delete(reg.Vaults, vaultID)
	return true, WriteJSONAtomic(r.path, reg, 0o600)
}

func WriteJSONAtomic(path string, v any, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}
