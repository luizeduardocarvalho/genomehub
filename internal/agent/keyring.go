//go:build agent

package agent

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/vault"
)

const (
	KeyStateUnlocked = "unlocked"
	KeyStateLocked   = "locked"
	KeyStateMissing  = "missing"

	keychainService = "genomehub-vault"
)

var ErrKeyLocked = errors.New("researcher identity is locked; unlock locally before running vault actions")

// Keychain abstracts OS keychain storage without requiring CGO.
type Keychain interface {
	Get(account string) (string, error)
	Set(account, secret string) error
	Delete(account string) error
}

// OSKeychain uses native OS CLI utilities (macOS `security`, Linux `secret-tool`)
// so GenomeHub remains CGO_ENABLED=0 across all build targets.
type OSKeychain struct{}

func (OSKeychain) Get(account string) (string, error) {
	switch runtime.GOOS {
	case "darwin":
		cmd := exec.Command("security", "find-generic-password", "-s", keychainService, "-a", account, "-w")
		out, err := cmd.Output()
		if err != nil {
			return "", fmt.Errorf("macOS keychain lookup failed: %w", err)
		}
		return strings.TrimRight(string(out), "\r\n"), nil
	case "linux":
		cmd := exec.Command("secret-tool", "lookup", "service", keychainService, "account", account)
		out, err := cmd.Output()
		if err != nil {
			return "", fmt.Errorf("secret-tool lookup failed: %w", err)
		}
		return strings.TrimRight(string(out), "\r\n"), nil
	default:
		return "", fmt.Errorf("OS keychain not yet implemented for %s", runtime.GOOS)
	}
}

func (OSKeychain) Set(account, secret string) error {
	switch runtime.GOOS {
	case "darwin":
		cmd := exec.Command("security", "add-generic-password", "-U", "-s", keychainService, "-a", account, "-w", secret)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("macOS keychain save failed: %w (%s)", err, strings.TrimSpace(string(out)))
		}
		return nil
	case "linux":
		cmd := exec.Command("secret-tool", "store", "--label", "GenomeHub Vault Passphrase", "service", keychainService, "account", account)
		cmd.Stdin = bytes.NewBufferString(secret)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("secret-tool save failed: %w (%s)", err, strings.TrimSpace(string(out)))
		}
		return nil
	default:
		return fmt.Errorf("OS keychain not yet implemented for %s", runtime.GOOS)
	}
}

func (OSKeychain) Delete(account string) error {
	switch runtime.GOOS {
	case "darwin":
		cmd := exec.Command("security", "delete-generic-password", "-s", keychainService, "-a", account)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("macOS keychain delete failed: %w (%s)", err, strings.TrimSpace(string(out)))
		}
		return nil
	case "linux":
		cmd := exec.Command("secret-tool", "clear", "service", keychainService, "account", account)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("secret-tool delete failed: %w (%s)", err, strings.TrimSpace(string(out)))
		}
		return nil
	default:
		return fmt.Errorf("OS keychain not yet implemented for %s", runtime.GOOS)
	}
}

type cachedIdentity struct {
	id        *vault.Identity
	expiresAt time.Time
}

// KeyManager loads and caches unlocked researcher identities in memory with a
// bounded TTL, falling back to an optional OS keychain (never writing plaintext
// passphrases to disk or service units).
type KeyManager struct {
	defaultPath string
	ttl         time.Duration
	useKeychain bool
	keychain    Keychain
	now         func() time.Time

	mu    sync.Mutex
	cache map[string]cachedIdentity
}

type KeyManagerOptions struct {
	DefaultPath string
	TTL         time.Duration
	UseKeychain bool
	Keychain    Keychain
	Now         func() time.Time
}

func NewKeyManager(opts KeyManagerOptions) *KeyManager {
	if opts.DefaultPath == "" {
		home, _ := os.UserHomeDir()
		opts.DefaultPath = filepath.Join(home, ".genomehub", "researcher.key")
	}
	if opts.TTL <= 0 {
		opts.TTL = 30 * time.Minute
	}
	if opts.Keychain == nil {
		opts.Keychain = OSKeychain{}
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &KeyManager{
		defaultPath: opts.DefaultPath,
		ttl:         opts.TTL,
		useKeychain: opts.UseKeychain,
		keychain:    opts.Keychain,
		now:         opts.Now,
		cache:       map[string]cachedIdentity{},
	}
}

func (km *KeyManager) DefaultPath() string {
	return km.defaultPath
}

func (km *KeyManager) resolvePath(path string) string {
	p := strings.TrimSpace(path)
	if p == "" {
		p = km.defaultPath
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

// Unlock decrypts an identity file with passphrase and holds it in memory for
// the configured TTL (or ttl override if > 0).
func (km *KeyManager) Unlock(path, passphrase string, ttl time.Duration) (*vault.Identity, error) {
	resolved := km.resolvePath(path)
	id, err := vault.LoadIdentityWithPassphrase(resolved, passphrase)
	if err != nil {
		return nil, err
	}
	if ttl <= 0 {
		ttl = km.ttl
	}
	km.mu.Lock()
	km.cache[resolved] = cachedIdentity{
		id:        id,
		expiresAt: km.now().Add(ttl),
	}
	km.mu.Unlock()
	return id, nil
}

// Lock clears all unlocked identities from memory.
func (km *KeyManager) Lock() {
	km.mu.Lock()
	clear(km.cache)
	km.mu.Unlock()
}

// Get returns an unlocked Identity for path (or DefaultPath if empty).
// Resolution order:
//  1. In-memory TTL cache
//  2. Unencrypted v1 key file
//  3. GENOMEHUB_VAULT_PASSPHRASE env var (if set)
//  4. OS keychain (if enabled)
//
// If none succeed for an encrypted key, returns ErrKeyLocked.
func (km *KeyManager) Get(path string) (*vault.Identity, error) {
	resolved := km.resolvePath(path)
	now := km.now()

	km.mu.Lock()
	if entry, ok := km.cache[resolved]; ok {
		if now.Before(entry.expiresAt) {
			km.mu.Unlock()
			return entry.id, nil
		}
		delete(km.cache, resolved)
	}
	km.mu.Unlock()

	if _, err := os.Stat(resolved); err != nil {
		return nil, err
	}

	// Try unencrypted v1 identity first.
	id, err := vault.LoadIdentity(resolved)
	if err == nil {
		km.putCache(resolved, id)
		return id, nil
	}
	if !errors.Is(err, vault.ErrPassphraseRequired) {
		return nil, err
	}

	// Try environment variable (useful in tests or interactive shell runs).
	if envPass := os.Getenv("GENOMEHUB_VAULT_PASSPHRASE"); envPass != "" {
		id, err := vault.LoadIdentityWithPassphrase(resolved, envPass)
		if err != nil {
			return nil, err
		}
		km.putCache(resolved, id)
		return id, nil
	}

	// Try OS keychain if configured.
	if km.useKeychain && km.keychain != nil {
		if pass, kerr := km.keychain.Get(resolved); kerr == nil && pass != "" {
			id, err := vault.LoadIdentityWithPassphrase(resolved, pass)
			if err != nil {
				return nil, err
			}
			km.putCache(resolved, id)
			return id, nil
		}
	}

	return nil, ErrKeyLocked
}

func (km *KeyManager) putCache(resolved string, id *vault.Identity) {
	km.mu.Lock()
	km.cache[resolved] = cachedIdentity{
		id:        id,
		expiresAt: km.now().Add(km.ttl),
	}
	km.mu.Unlock()
}

// State returns KeyStateUnlocked, KeyStateLocked, or KeyStateMissing plus the
// public identity if unlocked.
func (km *KeyManager) State(path string) (state string, pub *vault.PublicIdentity, expiresAt *time.Time) {
	resolved := km.resolvePath(path)
	if _, err := os.Stat(resolved); err != nil {
		return KeyStateMissing, nil, nil
	}
	id, err := km.Get(resolved)
	if err != nil {
		if errors.Is(err, ErrKeyLocked) {
			return KeyStateLocked, nil, nil
		}
		return KeyStateLocked, nil, nil
	}
	p := id.Public()
	km.mu.Lock()
	if entry, ok := km.cache[resolved]; ok {
		exp := entry.expiresAt.UTC()
		expiresAt = &exp
	}
	km.mu.Unlock()
	return KeyStateUnlocked, &p, expiresAt
}
