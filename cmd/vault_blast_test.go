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

func TestVaultStripQualAndDirectBlast(t *testing.T) {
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
	outsiderKey := filepath.Join(dir, "outsider.key")
	for _, tc := range []struct{ name, out string }{
		{"PI", adminKey},
		{"Researcher", memberKey},
		{"Outsider", outsiderKey},
	} {
		vaultKeygenName = tc.name
		vaultKeygenOut = tc.out
		if err := runVaultKeygen(nil, nil); err != nil {
			t.Fatal(err)
		}
	}

	// Init private vault and add member.
	vaultIdentityPath = adminKey
	vaultInitLab = "AntarcticMossLab"
	vaultInitMode = vault.ModePrivate
	if err := runVaultInit(nil, []string{"moss-vault"}); err != nil {
		t.Fatal(err)
	}
	vaultMemberVault = "moss-vault"
	vaultMemberPubFile = memberPub
	vaultMemberRole = vault.RoleMember
	if err := runVaultAddMember(nil, nil); err != nil {
		t.Fatal(err)
	}

	// 1. Import raw FASTQ as-is AND with --strip-qual.
	fqPath := filepath.Join(dir, "sanionia_run1.fastq")
	fqContent := "@read_1\nAAAAACCCCCGGGGGTTTTT\n+\nIIIIIIIIIIIIIIIIIIII\n@read_2\nTGCATGCATGCATGCATGCA\n+\nJJJJJJJJJJJJJJJJJJJJ\n"
	if err := os.WriteFile(fqPath, []byte(fqContent), 0o644); err != nil {
		t.Fatal(err)
	}

	origStrip := vaultImportStripQual
	defer func() { vaultImportStripQual = origStrip }()

	vaultImportVault = "moss-vault"
	vaultImportInput = fqPath
	vaultImportFormat = "fastq"
	vaultImportAssembly = "Sanionia_RawFQ"
	vaultImportOrganism = "Sanionia uncinata"
	vaultImportEmbargo = "2099-01-01"
	vaultImportStripQual = false
	if err := runVaultImport(nil, nil); err != nil {
		t.Fatal(err)
	}

	vaultImportAssembly = "Sanionia_Stripped"
	vaultImportStripQual = true
	if err := runVaultImport(nil, nil); err != nil {
		t.Fatal(err)
	}
	vaultImportStripQual = false

	// Verify stripped import extracts as clean FASTA without quality scores.
	var strippedBuf bytes.Buffer
	origOut := fastaStdout
	fastaStdout = &strippedBuf
	vaultExtractVault = "moss-vault"
	vaultExtractAssembly = "Sanionia_Stripped"
	vaultExtractOutput = "-"
	if err := runVaultExtract(nil, nil); err != nil {
		fastaStdout = origOut
		t.Fatalf("extract stripped dataset: %v", err)
	}
	fastaStdout = origOut
	wantFASTA := ">read_1\nAAAAACCCCCGGGGGTTTTT\n>read_2\nTGCATGCATGCATGCATGCA\n"
	if strippedBuf.String() != wantFASTA {
		t.Fatalf("stripped import extracted:\n%q\nwant:\n%q", strippedBuf.String(), wantFASTA)
	}

	// 2. Import two identical-segment FASTA assemblies to verify convergent vault dedup BLAST.
	fa1 := filepath.Join(dir, "bryum1.fa")
	fa2 := filepath.Join(dir, "bryum2.fa")
	sharedSeq := strings.Repeat("AAAAACCCCCGGGGGTTTTT", 10)
	if err := os.WriteFile(fa1, []byte(">chr1\n"+sharedSeq+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fa2, []byte(">chrA\n"+sharedSeq+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ path, asm string }{{fa1, "Bryum_A"}, {fa2, "Bryum_B"}} {
		vaultImportInput = tc.path
		vaultImportFormat = "fasta"
		vaultImportAssembly = tc.asm
		if err := runVaultImport(nil, nil); err != nil {
			t.Fatal(err)
		}
	}

	// Start vault HTTP server.
	vDir, err := vaultDir("moss-vault")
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

	// Switch to a clean laptop client store dir.
	laptopDir := t.TempDir()
	storeDir = filepath.Join(laptopDir, "segments")
	vaultIdentityPath = memberKey

	// 3. Test `vault pull --strip-qual` on the raw FASTQ.
	var pulledFA bytes.Buffer
	fastaStdout = &pulledFA
	origPullStrip := vaultPullStripQual
	defer func() {
		fastaStdout = origOut
		vaultPullStripQual = origPullStrip
	}()
	vaultPullServer = srv.URL
	vaultPullAssembly = "Sanionia_RawFQ"
	vaultPullOutput = "-"
	vaultPullCacheMax = "5MB"
	vaultPullStripQual = true
	if err := runVaultPull(nil, nil); err != nil {
		t.Fatalf("vault pull --strip-qual failed: %v", err)
	}
	fastaStdout = origOut
	if pulledFA.String() != wantFASTA {
		t.Fatalf("vault pull --strip-qual got:\n%q\nwant:\n%q", pulledFA.String(), wantFASTA)
	}

	// 4. Test `genomehub blast --vault <server>` on raw FASTQ AND dedup FASTAs.
	queryPath := filepath.Join(laptopDir, "cold_gene.fa")
	if err := os.WriteFile(queryPath, []byte(">cold_gene\nCCCCCGGGGG\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	countFile := filepath.Join(laptopDir, "vault_blast_count.txt")
	fakeBlast := filepath.Join(laptopDir, "fake-blastn.sh")
	script := `#!/bin/sh
subj=""
while [ $# -gt 0 ]; do
  if [ "$1" = "-subject" ]; then
    shift
    subj="$1"
  fi
  shift
done
if [ "$subj" != "-" ]; then
  echo "expected zero-disk stdin subject '-', got $subj" >&2
  exit 2
fi
awk -v cf="` + countFile + `" '
  /^>/ { count++; name=substr($0,2); next }
  /CCCCCGGGGG/ { pos=index($0,"CCCCCGGGGG"); printf "cold_gene\t%s\t100.0\t10\t0\t0\t1\t10\t%d\t%d\t1e-20\t50.0\n", name, pos, pos+9 }
  END { print count >> cf }
'
`
	if err := os.WriteFile(fakeBlast, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origQ, origM, origB, origO, origVS, origVI, origCM := blastQuery, blastMode, blastBin, blastOut, blastVaultServer, blastVaultIdentity, blastCacheMax
	defer func() {
		blastQuery, blastMode, blastBin, blastOut, blastVaultServer, blastVaultIdentity, blastCacheMax = origQ, origM, origB, origO, origVS, origVI, origCM
	}()

	// 4a. Stream BLAST across raw FASTQ + stripped FASTA.
	fqOut := filepath.Join(laptopDir, "fq_hits.tsv")
	blastQuery = queryPath
	blastMode = "auto"
	blastBin = fakeBlast
	blastOut = fqOut
	blastVaultServer = srv.URL
	blastVaultIdentity = memberKey
	blastCacheMax = "5MB"

	if err := runBlast(nil, []string{"Sanionia_RawFQ", "Sanionia_Stripped"}); err != nil {
		t.Fatalf("vault stream blast failed: %v", err)
	}
	hitsBytes, err := os.ReadFile(fqOut)
	if err != nil {
		t.Fatal(err)
	}
	hitsText := string(hitsBytes)
	if !strings.Contains(hitsText, "Sanionia_RawFQ\tcold_gene\tread_1\t") {
		t.Fatalf("missing hit on Sanionia_RawFQ:\n%s", hitsText)
	}
	if !strings.Contains(hitsText, "Sanionia_Stripped\tcold_gene\tread_1\t") {
		t.Fatalf("missing hit on Sanionia_Stripped:\n%s", hitsText)
	}

	// 4b. Dedup BLAST across Bryum_A & Bryum_B (identical convergent segment searched ONCE!).
	_ = os.Remove(countFile)
	dedupOut := filepath.Join(laptopDir, "dedup_hits.tsv")
	blastMode = "auto"
	blastOut = dedupOut
	if err := runBlast(nil, []string{"Bryum_A", "Bryum_B"}); err != nil {
		t.Fatalf("vault dedup blast failed: %v", err)
	}
	cntBytes, err := os.ReadFile(countFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(cntBytes)) != "1" {
		t.Fatalf("expected 1 unique deduplicated vault segment searched, got %q", strings.TrimSpace(string(cntBytes)))
	}
	dedupText, err := os.ReadFile(dedupOut)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(dedupText), "Bryum_A\tcold_gene\tchr1\t") || !strings.Contains(string(dedupText), "Bryum_B\tcold_gene\tchrA\t") {
		t.Fatalf("dedup vault blast did not map hits to both assemblies:\n%s", string(dedupText))
	}

	// 4c. Outsider identity must be rejected by private vault server.
	blastVaultIdentity = outsiderKey
	if err := runBlast(nil, []string{"Sanionia_RawFQ"}); err == nil {
		t.Fatalf("expected unauthorized error for outsider identity")
	}
}
