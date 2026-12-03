package cmd

import (
	"os"
	"path/filepath"
	"testing"
)

func TestVaultKeygenAndUnlockWithPassphrase(t *testing.T) {
	dir := t.TempDir()
	origStore := storeDir
	storeDir = filepath.Join(dir, "segments")
	defer func() { storeDir = origStore }()

	origID, origPF := vaultIdentityPath, vaultPassphraseFile
	defer func() {
		vaultIdentityPath = origID
		vaultPassphraseFile = origPF
	}()

	passFile := filepath.Join(dir, "pass.txt")
	if err := os.WriteFile(passFile, []byte("super-secret-lab-passphrase\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "pi.key")
	vaultKeygenName = "PI"
	vaultKeygenOut = keyPath
	vaultPassphraseFile = passFile
	if err := runVaultKeygen(nil, nil); err != nil {
		t.Fatalf("runVaultKeygen with passphrase-file: %v", err)
	}

	// Init fails without passphrase.
	vaultIdentityPath = keyPath
	vaultPassphraseFile = ""
	t.Setenv("GENOMEHUB_VAULT_PASSPHRASE", "")
	vaultInitLab = "SecureLab"
	vaultInitMode = "private"
	if err := runVaultInit(nil, []string{"sec-vault"}); err == nil {
		t.Fatalf("expected vault init to fail without passphrase")
	}

	// Init succeeds when GENOMEHUB_VAULT_PASSPHRASE is set.
	t.Setenv("GENOMEHUB_VAULT_PASSPHRASE", "super-secret-lab-passphrase")
	if err := runVaultInit(nil, []string{"sec-vault"}); err != nil {
		t.Fatalf("vault init with env passphrase failed: %v", err)
	}
}
