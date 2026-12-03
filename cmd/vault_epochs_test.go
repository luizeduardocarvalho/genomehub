package cmd

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/store"
	"github.com/luizeduardocarvalho/genomehub/internal/vault"
)

func TestVaultMultiEpochExtractPullAndDash(t *testing.T) {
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
		{"Reviewer", revokedKey},
	} {
		vaultKeygenName = tc.name
		vaultKeygenOut = tc.out
		if err := runVaultKeygen(nil, nil); err != nil {
			t.Fatal(err)
		}
	}

	vaultIdentityPath = adminKey
	vaultInitLab = "EpochLab"
	vaultInitMode = vault.ModePrivate
	if err := runVaultInit(nil, []string{"epoch-vault"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ pub, role string }{
		{memberPub, vault.RoleMember},
		{revokedPub, vault.RoleReviewer},
	} {
		vaultMemberVault = "epoch-vault"
		vaultMemberPubFile = tc.pub
		vaultMemberRole = tc.role
		if err := runVaultAddMember(nil, nil); err != nil {
			t.Fatal(err)
		}
	}

	// Import dataset 1 under KeyEpoch 1.
	fq1 := filepath.Join(dir, "run1.fastq")
	fq1Bytes := []byte("@r1\nACGTACGT\n+\nIIIIIIII\n")
	if err := os.WriteFile(fq1, fq1Bytes, 0o644); err != nil {
		t.Fatal(err)
	}
	vaultImportVault = "epoch-vault"
	vaultImportInput = fq1
	vaultImportFormat = "fastq"
	vaultImportAssembly = "Run_Epoch1"
	if err := runVaultImport(nil, nil); err != nil {
		t.Fatal(err)
	}

	// Remove reviewer -> rotates vault to KeyEpoch 2.
	vaultMemberVault = "epoch-vault"
	vaultMemberSignPub = ""
	vaultMemberPubFile = revokedPub
	if err := runVaultRemoveMember(nil, nil); err != nil {
		t.Fatalf("remove-member: %v", err)
	}

	// Import dataset 2 under KeyEpoch 2.
	fq2 := filepath.Join(dir, "run2.fastq")
	fq2Bytes := []byte("@r2\nTTTTGGGG\n+\nJJJJJJJJ\n")
	if err := os.WriteFile(fq2, fq2Bytes, 0o644); err != nil {
		t.Fatal(err)
	}
	vaultImportInput = fq2
	vaultImportAssembly = "Run_Epoch2"
	if err := runVaultImport(nil, nil); err != nil {
		t.Fatal(err)
	}

	// Continuing member can extract BOTH epoch-1 and epoch-2 datasets locally.
	vaultIdentityPath = memberKey
	origOut := fastaStdout
	defer func() { fastaStdout = origOut }()

	for _, tc := range []struct {
		asm  string
		want []byte
	}{
		{"Run_Epoch1", fq1Bytes},
		{"Run_Epoch2", fq2Bytes},
	} {
		var buf bytes.Buffer
		fastaStdout = &buf
		vaultExtractVault = "epoch-vault"
		vaultExtractAssembly = tc.asm
		vaultExtractOutput = "-"
		if err := runVaultExtract(nil, nil); err != nil {
			t.Fatalf("extract %s after rotation: %v", tc.asm, err)
		}
		if !bytes.Equal(buf.Bytes(), tc.want) {
			t.Fatalf("extract %s mismatch: got %q, want %q", tc.asm, buf.String(), string(tc.want))
		}
	}

	// Also verify vault serve + vault pull + dash across both epochs.
	vDir, err := vaultDir("epoch-vault")
	if err != nil {
		t.Fatal(err)
	}
	vs, err := store.Open(filepath.Join(vDir, "segments"))
	if err != nil {
		t.Fatal(err)
	}
	defer vs.Close()

	vsrv, err := vault.NewServer(vDir, vs)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(vsrv.Handler())
	defer srv.Close()

	// Pull epoch-1 dataset over HTTP after rotation!
	var pulled bytes.Buffer
	fastaStdout = &pulled
	vaultPullServer = srv.URL
	vaultPullAssembly = "Run_Epoch1"
	vaultPullOutput = "-"
	vaultPullCacheMax = ""
	if err := runVaultPull(nil, nil); err != nil {
		t.Fatalf("pull Run_Epoch1 after rotation: %v", err)
	}
	if !bytes.Equal(pulled.Bytes(), fq1Bytes) {
		t.Fatalf("pulled Run_Epoch1 mismatch")
	}

	// Dash unlocks BOTH epochs for continuing member.
	memberID, err := vault.LoadIdentity(memberKey)
	if err != nil {
		t.Fatal(err)
	}
	summary := formatVaultDashSummary(srv.URL, memberID)
	if !strings.Contains(summary, "Run_Epoch1") || !strings.Contains(summary, "Run_Epoch2") {
		t.Fatalf("expected dash summary to show both epochs, got %q", summary)
	}
}
