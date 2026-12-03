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

func TestVaultServePullAndDashOpaqueVsUnlocked(t *testing.T) {
	dir := t.TempDir()
	origStore := storeDir
	storeDir = filepath.Join(dir, "segments")
	defer func() { storeDir = origStore }()

	origID := vaultIdentityPath
	defer func() { vaultIdentityPath = origID }()

	// Create admin and member identities.
	adminKey := filepath.Join(dir, "admin.key")
	memberKey := filepath.Join(dir, "member.key")
	memberPub := filepath.Join(dir, "member.pub")
	vaultKeygenName = "PI"
	vaultKeygenOut = adminKey
	if err := runVaultKeygen(nil, nil); err != nil {
		t.Fatal(err)
	}
	vaultKeygenName = "Researcher"
	vaultKeygenOut = memberKey
	if err := runVaultKeygen(nil, nil); err != nil {
		t.Fatal(err)
	}

	// Init a private vault, add member, import a FASTQ dataset.
	vaultIdentityPath = adminKey
	vaultInitLab = "MossLab"
	vaultInitMode = vault.ModePrivate
	if err := runVaultInit(nil, []string{"antarctic-01"}); err != nil {
		t.Fatal(err)
	}
	vaultMemberVault = "antarctic-01"
	vaultMemberPubFile = memberPub
	vaultMemberRole = vault.RoleMember
	if err := runVaultAddMember(nil, nil); err != nil {
		t.Fatal(err)
	}

	fqSrc := filepath.Join(dir, "polytrichum.fastq")
	fqData := bytes.Repeat([]byte("@readA\nGGGGCCCCAAAATTTT\n+\nIIIIIIIIIIIIIIII\n"), 50)
	if err := os.WriteFile(fqSrc, fqData, 0o644); err != nil {
		t.Fatal(err)
	}
	vaultImportVault = "antarctic-01"
	vaultImportInput = fqSrc
	vaultImportFormat = "fastq"
	vaultImportAssembly = "Polytrichum_Run1"
	vaultImportOrganism = "Polytrichum alpinum"
	vaultImportEmbargo = "2099-06-01"
	if err := runVaultImport(nil, nil); err != nil {
		t.Fatal(err)
	}

	// Start vault HTTP server on the isolated vault dir.
	vDir, err := vaultDir("antarctic-01")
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

	// Member pulls the raw FASTQ streamed directly to stdout ('-') with a separate client store!
	clientDir := t.TempDir()
	storeDir = filepath.Join(clientDir, "segments")
	vaultIdentityPath = memberKey

	var pulled bytes.Buffer
	origOut := fastaStdout
	fastaStdout = &pulled
	defer func() { fastaStdout = origOut }()

	vaultPullServer = srv.URL
	vaultPullAssembly = "Polytrichum_Run1"
	vaultPullOutput = "-"
	vaultPullCacheMax = "5MB"
	if err := runVaultPull(nil, nil); err != nil {
		t.Fatalf("runVaultPull failed: %v", err)
	}
	if !bytes.Equal(pulled.Bytes(), fqData) {
		t.Fatalf("pulled FASTQ mismatch (got %d bytes, want %d)", pulled.Len(), len(fqData))
	}

	// Verify dash helper shows unlocked dataset name for member, and rejects outsider.
	memberID, err := vault.LoadIdentity(memberKey)
	if err != nil {
		t.Fatal(err)
	}
	unlockedSummary := formatVaultDashSummary(srv.URL, memberID)
	if !strings.Contains(unlockedSummary, "Polytrichum_Run1") || !strings.Contains(unlockedSummary, "unlocked") {
		t.Fatalf("expected unlocked dash summary with assembly name, got %q", unlockedSummary)
	}
	unauthSummary := formatVaultDashSummary(srv.URL, nil)
	if strings.Contains(unauthSummary, "Polytrichum") {
		t.Fatalf("unauthenticated summary must never leak assembly name: %q", unauthSummary)
	}
}
