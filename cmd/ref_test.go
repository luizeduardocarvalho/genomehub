package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/seqref"
)

func TestRefCommandsAndRefExecutionWorkflow(t *testing.T) {
	dir := t.TempDir()
	origStore := storeDir
	origIdentity := vaultIdentityPath
	origPassFile := vaultPassphraseFile
	defer func() {
		storeDir = origStore
		vaultIdentityPath = origIdentity
		vaultPassphraseFile = origPassFile
		vaultRefVaultID = ""
		vaultRefServer = ""
		vaultRefAdminKey = ""
		vaultRefDigestOnly = false
		refManifestPath = ""
		verifyRefFlag = ""
		verifyIdentity = ""
		regionRefFlag = ""
		regionSpecs = nil
		regionOutPath = ""
		regionIdentity = ""
		blastRefs = nil
		blastQuery = ""
		blastBin = "blastn"
		blastOut = ""
		blastVaultIdentity = ""
	}()

	storeDir = filepath.Join(dir, "segments")
	t.Setenv("GENOMEHUB_VAULT_PASSPHRASE", "ref-test-pass")

	// 1. Keygen + init vault + import FASTA.
	piKey := filepath.Join(dir, "pi.key")
	vaultKeygenName = "PI"
	vaultKeygenOut = piKey
	if err := runVaultKeygen(nil, nil); err != nil {
		t.Fatal(err)
	}
	vaultIdentityPath = piKey
	vaultInitLab = "Ref Lab"
	vaultInitMode = "private"
	if err := runVaultInit(nil, []string{"ref-moss"}); err != nil {
		t.Fatal(err)
	}

	faPath := filepath.Join(dir, "bryum.fa")
	if err := os.WriteFile(faPath, []byte(">chr1\nAAAACCCCGGGGTTTTAAAACCCCGGGGTTTT\n>chr2\nTGCATGCATGCATGCATGCA\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	vaultImportVault = "ref-moss"
	vaultImportInput = faPath
	vaultImportFormat = "fasta"
	vaultImportAssembly = "Bryum_v1"
	vaultImportOrganism = "Bryum"
	vaultImportEmbargo = ""
	vaultImportNotes = ""
	vaultImportStripQual = false
	if err := runVaultImport(nil, nil); err != nil {
		t.Fatal(err)
	}

	// 2. Capture `genomehub vault ref` (named + digest-only).
	captureStdout := func(fn func() error) string {
		t.Helper()
		old := os.Stdout
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		os.Stdout = w
		runErr := fn()
		_ = w.Close()
		os.Stdout = old
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(r)
		_ = r.Close()
		if runErr != nil {
			t.Fatalf("command failed: %v", runErr)
		}
		return strings.TrimSpace(buf.String())
	}

	vaultRefVaultID = "ref-moss"
	vaultRefDigestOnly = false
	namedRef := captureStdout(func() error { return runVaultRef(nil, []string{"Bryum_v1"}) })
	parsedNamed, err := seqref.Parse(namedRef)
	if err != nil || parsedNamed.Kind != seqref.KindVault || parsedNamed.VaultID != "ref-moss" || parsedNamed.Assembly != "Bryum_v1" {
		t.Fatalf("unexpected named vault ref %q (err=%v)", namedRef, err)
	}

	vaultRefDigestOnly = true
	digestRef := captureStdout(func() error { return runVaultRef(nil, []string{"Bryum_v1"}) })
	parsedDigest, err := seqref.Parse(digestRef)
	if err != nil || parsedDigest.Assembly != "" || parsedDigest.Digest != parsedNamed.Digest {
		t.Fatalf("unexpected digest-only vault ref %q (err=%v)", digestRef, err)
	}

	// 3. `genomehub verify --ref` works for both named and digest-only vault refs,
	//    and rejects a tampered digest.
	verifyRefFlag = namedRef
	verifyIdentity = piKey
	if out := captureStdout(func() error { return runVerify(nil, nil) }); !strings.Contains(out, "verified "+namedRef) {
		t.Fatalf("unexpected verify output: %s", out)
	}
	verifyRefFlag = digestRef
	if out := captureStdout(func() error { return runVerify(nil, nil) }); !strings.Contains(out, "verified "+digestRef) {
		t.Fatalf("unexpected digest-only verify output: %s", out)
	}
	verifyRefFlag = "genomehub:vault/ref-moss/Bryum_v1@blake3:" + strings.Repeat("0", 64)
	if err := runVerify(nil, nil); err == nil || !strings.Contains(err.Error(), "digest mismatch") {
		t.Fatalf("expected digest mismatch error, got %v", err)
	}

	// 4. `genomehub region --ref` extracts exact coordinates from vault.
	regOut := filepath.Join(dir, "reg.fa")
	regionRefFlag = namedRef
	regionSpecs = []string{"chr1:5-16", "chr2:1-8"}
	regionOutPath = regOut
	regionIdentity = piKey
	if err := runRegionRef(nil, nil); err != nil {
		t.Fatal(err)
	}
	regBytes, _ := os.ReadFile(regOut)
	if !strings.Contains(string(regBytes), "CCCCGGGGTTTT") || !strings.Contains(string(regBytes), "TGCATGCA") {
		t.Fatalf("unexpected region FASTA:\n%s", string(regBytes))
	}

	// 5. `genomehub blast --ref` streams encrypted vault into blastn.
	mockBlast := filepath.Join(dir, "mock-blastn.sh")
	if err := os.WriteFile(mockBlast, []byte("#!/bin/sh\nawk '/^>/{n=substr($0,2);next}/CCCCGGGGTTTT/{printf \"q1\\t%s\\t100.0\\t12\\t0\\t0\\t1\\t12\\t5\\t16\\t1e-12\\t42.0\\n\",n}'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	qPath := filepath.Join(dir, "q.fa")
	_ = os.WriteFile(qPath, []byte(">q1\nCCCCGGGGTTTT\n"), 0o644)
	blastOutPath := filepath.Join(dir, "hits.tsv")
	blastQuery = qPath
	blastBin = mockBlast
	blastRefs = []string{digestRef}
	blastOut = blastOutPath
	blastVaultIdentity = piKey
	if err := runBlast(nil, nil); err != nil {
		t.Fatal(err)
	}
	hits, _ := os.ReadFile(blastOutPath)
	wantPrefix := "blake3:" + parsedDigest.Digest[:12] + "\tq1\tchr1"
	if !strings.Contains(string(hits), wantPrefix) {
		t.Fatalf("expected digest-only BLAST hit starting with %q, got:\n%s", wantPrefix, string(hits))
	}

	// 6. Publish vault dataset to public catalog -> `genomehub ref` produces the
	//    EXACT SAME plaintext dataset digest as `genomehub vault ref`!
	pubCatalog := filepath.Join(dir, "manifests")
	vaultPubVault = "ref-moss"
	vaultPubAssembly = "Bryum_v1"
	vaultPubCatalog = pubCatalog
	vaultPubSignKey = ""
	vaultPubOverrideEmbargo = false
	vaultPubConfirmPublic = ""
	if err := runVaultPublish(nil, nil); err != nil {
		t.Fatal(err)
	}
	refManifestPath = ""
	pubRefStr := captureStdout(func() error { return runPublicRef(nil, []string{"Bryum_v1"}) })
	parsedPub, err := seqref.Parse(pubRefStr)
	if err != nil || parsedPub.Kind != seqref.KindPublic || parsedPub.Digest != parsedNamed.Digest {
		t.Fatalf("public ref %q digest must match vault ref digest %s (err=%v)", pubRefStr, parsedNamed.Digest, err)
	}

	// Verify public ref as well.
	verifyRefFlag = pubRefStr
	if out := captureStdout(func() error { return runVerify(nil, nil) }); !strings.Contains(out, "verified "+pubRefStr) {
		t.Fatalf("unexpected public verify output: %s", out)
	}
}
