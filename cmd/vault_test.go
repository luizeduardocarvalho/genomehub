package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

func TestVaultEndToEndWorkflow(t *testing.T) {
	dir := t.TempDir()
	origStore := storeDir
	storeDir = filepath.Join(dir, "segments")
	defer func() { storeDir = origStore }()

	origID := vaultIdentityPath
	defer func() { vaultIdentityPath = origID }()

	adminKey := filepath.Join(dir, "admin.key")
	adminPub := filepath.Join(dir, "admin.pub")
	vaultKeygenName = "PI"
	vaultKeygenOut = adminKey
	if err := runVaultKeygen(nil, nil); err != nil {
		t.Fatalf("keygen admin: %v", err)
	}

	memberKey := filepath.Join(dir, "member.key")
	memberPub := filepath.Join(dir, "member.pub")
	vaultKeygenName = "Postdoc"
	vaultKeygenOut = memberKey
	if err := runVaultKeygen(nil, nil); err != nil {
		t.Fatalf("keygen member: %v", err)
	}

	vaultIdentityPath = adminKey
	vaultInitLab = "AntarcticMossLab"
	vaultInitMode = "private"
	if err := runVaultInit(nil, []string{"moss-2026"}); err != nil {
		t.Fatalf("vault init: %v", err)
	}

	vaultMemberVault = "moss-2026"
	vaultMemberPubFile = memberPub
	vaultMemberRole = "member"
	if err := runVaultAddMember(nil, nil); err != nil {
		t.Fatalf("vault add-member: %v", err)
	}

	fastqPath := filepath.Join(dir, "sanionia_run1.fastq")
	fastqBytes := bytes.Repeat([]byte("@read1\nACGTACGTACGTACGT\n+\nIIIIIIIIIIIIIIII\n"), 200)
	if err := os.WriteFile(fastqPath, fastqBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	sealPath := filepath.Join(dir, "sanionia_run1.ghseal")
	vaultSealToPub = adminPub
	vaultSealInput = fastqPath
	vaultSealOut = sealPath
	vaultSealFormat = "auto"
	vaultSealNotes = "Nanopore run 1"
	if err := runVaultSeal(nil, nil); err != nil {
		t.Fatalf("vault seal: %v", err)
	}

	vaultIdentityPath = adminKey
	vaultUnsealVault = "moss-2026"
	vaultUnsealIn = sealPath
	vaultUnsealAssembly = "Sanionia_Raw_01"
	vaultUnsealOrganism = "Sanionia uncinata"
	vaultUnsealEmbargo = "2099-01-01"
	if err := runVaultUnseal(nil, nil); err != nil {
		t.Fatalf("vault unseal: %v", err)
	}

	vaultIdentityPath = memberKey
	extractedFQ := filepath.Join(dir, "extracted.fastq")
	vaultExtractVault = "moss-2026"
	vaultExtractAssembly = "Sanionia_Raw_01"
	vaultExtractOutput = extractedFQ
	if err := runVaultExtract(nil, nil); err != nil {
		t.Fatalf("member extract FASTQ: %v", err)
	}
	gotFQ, err := os.ReadFile(extractedFQ)
	if err != nil || !bytes.Equal(gotFQ, fastqBytes) {
		t.Fatalf("extracted FASTQ mismatch")
	}

	faPath := filepath.Join(dir, "bryum.fa")
	if err := os.WriteFile(faPath, []byte(">chr1\nACGTACGTACGTACGTACGTACGT\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	vaultIdentityPath = adminKey
	vaultImportVault = "moss-2026"
	vaultImportInput = faPath
	vaultImportFormat = "fasta"
	vaultImportAssembly = "Bryum_Unpub"
	vaultImportOrganism = "Bryum argenteum"
	vaultImportEmbargo = "2099-12-31"
	if err := runVaultImport(nil, nil); err != nil {
		t.Fatalf("vault import fasta: %v", err)
	}

	if _, err := os.Stat(storeDir); !os.IsNotExist(err) {
		t.Fatalf("hard isolation violated: public store %s was created during private vault import", storeDir)
	}

	pubCat := filepath.Join(dir, "public-catalog")
	vaultPubVault = "moss-2026"
	vaultPubAssembly = "Bryum_Unpub"
	vaultPubCatalog = pubCat
	vaultPubSignKey = ""
	vaultPubOverrideEmbargo = false
	vaultPubConfirmPublic = ""
	if err := runVaultPublish(nil, nil); err == nil {
		t.Fatalf("expected vault publish to fail while embargo is active")
	}

	vaultIdentityPath = memberKey
	vaultPubOverrideEmbargo = true
	vaultPubConfirmPublic = "Bryum_Unpub"
	if err := runVaultPublish(nil, nil); err == nil {
		t.Fatalf("expected non-admin embargo override to fail")
	}

	vaultIdentityPath = adminKey
	if err := runVaultPublish(nil, nil); err != nil {
		t.Fatalf("admin override vault publish failed: %v", err)
	}
	pubM, err := manifest.Read(filepath.Join(pubCat, "Bryum_Unpub.manifest.json"))
	if err != nil {
		t.Fatalf("read published public manifest: %v", err)
	}
	if pubM.Assembly != "Bryum_Unpub" || pubM.TotalBases != 24 {
		t.Fatalf("unexpected published manifest: %+v", pubM)
	}
	ps, err := store.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	hashes, _ := ps.ListHashes()
	ps.Close()
	if len(hashes) == 0 {
		t.Fatalf("expected published plaintext segments in public store")
	}
	chroms, err := reconstructFromManifest(filepath.Join(pubCat, "Bryum_Unpub.manifest.json"), false)
	if err != nil || len(chroms) != 1 || string(chroms[0].Sequence) != "ACGTACGTACGTACGTACGTACGT" {
		t.Fatalf("reconstruct published FASTA failed: %v %+v", err, chroms)
	}

	vaultMemberVault = "moss-2026"
	vaultMemberPubFile = memberPub
	vaultMemberSignPub = ""
	if err := runVaultRemoveMember(nil, nil); err != nil {
		t.Fatalf("vault remove-member: %v", err)
	}
	vaultIdentityPath = memberKey
	vaultListID = "moss-2026"
	if err := runVaultList(nil, nil); err == nil {
		t.Fatalf("expected removed member vault list to fail")
	}
	vaultIdentityPath = adminKey
	var buf bytes.Buffer
	origOut := fastaStdout
	fastaStdout = &buf
	defer func() { fastaStdout = origOut }()
	vaultImportAssembly = "Bryum_Epoch2"
	vaultImportEmbargo = ""
	if err := runVaultImport(nil, nil); err != nil {
		t.Fatal(err)
	}
	vaultExtractAssembly = "Bryum_Epoch2"
	vaultExtractOutput = "-"
	if err := runVaultExtract(nil, nil); err != nil {
		t.Fatalf("vault extract to stdout failed: %v", err)
	}
	parsed, err := fasta.ReadFrom(&buf)
	if err != nil || len(parsed) != 1 || string(parsed[0].Sequence) != "ACGTACGTACGTACGTACGTACGT" {
		t.Fatalf("stdout vault FASTA mismatch: %v %+v", err, parsed)
	}
}
