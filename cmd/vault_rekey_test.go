package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/store"
	"github.com/luizeduardocarvalho/genomehub/internal/vault"
)

func TestVaultRekeyReencryptsAndPurgesPriorEpochs(t *testing.T) {
	dir := t.TempDir()
	origStore := storeDir
	storeDir = filepath.Join(dir, "segments")
	defer func() { storeDir = origStore }()

	origID := vaultIdentityPath
	defer func() { vaultIdentityPath = origID }()

	adminKey := filepath.Join(dir, "admin.key")
	memberKey := filepath.Join(dir, "member.key")
	memberPub := filepath.Join(dir, "member.pub")
	revokedKey := filepath.Join(dir, "revoked.key")
	revokedPub := filepath.Join(dir, "revoked.pub")
	for _, tc := range []struct{ name, out string }{
		{"PI", adminKey},
		{"Member", memberKey},
		{"Revoked", revokedKey},
	} {
		vaultKeygenName = tc.name
		vaultKeygenOut = tc.out
		if err := runVaultKeygen(nil, nil); err != nil {
			t.Fatal(err)
		}
	}

	vaultIdentityPath = adminKey
	vaultInitLab = "RekeyLab"
	vaultInitMode = vault.ModePrivate
	if err := runVaultInit(nil, []string{"rekey-vault"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ pub, role string }{
		{memberPub, vault.RoleMember},
		{revokedPub, vault.RoleReviewer},
	} {
		vaultMemberVault = "rekey-vault"
		vaultMemberPubFile = tc.pub
		vaultMemberRole = tc.role
		if err := runVaultAddMember(nil, nil); err != nil {
			t.Fatal(err)
		}
	}

	faPath := filepath.Join(dir, "bryum.fa")
	faBytes := []byte(">chr1\nACGTACGTACGTACGT\n")
	if err := os.WriteFile(faPath, faBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	fqPath := filepath.Join(dir, "sanionia.fastq")
	fqBytes := []byte("@r1\nGGGGCCCCAAAATTTT\n+\nIIIIIIIIIIIIIIII\n")
	if err := os.WriteFile(fqPath, fqBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	vaultImportVault = "rekey-vault"
	vaultImportInput = faPath
	vaultImportFormat = "fasta"
	vaultImportAssembly = "Bryum_01"
	if err := runVaultImport(nil, nil); err != nil {
		t.Fatal(err)
	}
	vaultImportInput = fqPath
	vaultImportFormat = "fastq"
	vaultImportAssembly = "Sanionia_01"
	if err := runVaultImport(nil, nil); err != nil {
		t.Fatal(err)
	}

	vDir, _ := vaultDir("rekey-vault")
	vs1, err := store.Open(filepath.Join(vDir, "segments"))
	if err != nil {
		t.Fatal(err)
	}
	oldHashes, err := vs1.ListHashes()
	vs1.Close()
	if err != nil || len(oldHashes) != 2 {
		t.Fatalf("expected 2 initial ciphertext hashes, got %d (%v)", len(oldHashes), err)
	}

	vaultMemberVault = "rekey-vault"
	vaultMemberSignPub = ""
	vaultMemberPubFile = revokedPub
	if err := runVaultRemoveMember(nil, nil); err != nil {
		t.Fatal(err)
	}

	vaultIdentityPath = memberKey
	vaultRekeyVault = "rekey-vault"
	if err := runVaultRekey(nil, nil); err == nil {
		t.Fatalf("expected non-admin rekey to fail")
	}

	vaultIdentityPath = adminKey
	if err := runVaultRekey(nil, nil); err != nil {
		t.Fatalf("runVaultRekey failed: %v", err)
	}

	r, err := vault.LoadRoster(filepath.Join(vDir, "vault.json"))
	if err != nil {
		t.Fatal(err)
	}
	if r.KeyEpoch != 3 {
		t.Fatalf("KeyEpoch = %d, want 3", r.KeyEpoch)
	}
	for _, m := range r.Members {
		if len(m.PriorKeys) != 0 {
			t.Fatalf("expected all PriorKeys purged for %s, got %d", m.Name, len(m.PriorKeys))
		}
	}

	vs2, err := store.Open(filepath.Join(vDir, "segments"))
	if err != nil {
		t.Fatal(err)
	}
	for _, oldH := range oldHashes {
		if has, _ := vs2.Has(oldH); has {
			vs2.Close()
			t.Fatalf("expected old ciphertext hash %s to be purged after rekey", oldH)
		}
	}
	newHashes, _ := vs2.ListHashes()
	vs2.Close()
	if len(newHashes) != 2 {
		t.Fatalf("expected 2 new re-encrypted segments, got %d", len(newHashes))
	}

	vaultIdentityPath = memberKey
	origOut := fastaStdout
	defer func() { fastaStdout = origOut }()

	var gotFA, gotFQ bytes.Buffer
	fastaStdout = &gotFA
	vaultExtractVault = "rekey-vault"
	vaultExtractAssembly = "Bryum_01"
	vaultExtractOutput = "-"
	if err := runVaultExtract(nil, nil); err != nil {
		t.Fatalf("extract Bryum_01 after rekey: %v", err)
	}
	if !bytes.Equal(gotFA.Bytes(), faBytes) {
		t.Fatalf("Bryum_01 mismatch after rekey: got %q, want %q", gotFA.String(), string(faBytes))
	}

	fastaStdout = &gotFQ
	vaultExtractAssembly = "Sanionia_01"
	if err := runVaultExtract(nil, nil); err != nil {
		t.Fatalf("extract Sanionia_01 after rekey: %v", err)
	}
	if !bytes.Equal(gotFQ.Bytes(), fqBytes) {
		t.Fatalf("Sanionia_01 mismatch after rekey: got %q, want %q", gotFQ.String(), string(fqBytes))
	}
}
