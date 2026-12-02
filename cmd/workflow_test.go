package cmd

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/aligner"
	"github.com/luizeduardocarvalho/genomehub/internal/delta"
	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/sign"
	"github.com/luizeduardocarvalho/genomehub/internal/sketch"
)

func synthSeq(seed int64, n int) []byte {
	rng := rand.New(rand.NewSource(seed))
	const bases = "ACGT"
	out := make([]byte, n)
	for i := range out {
		out[i] = bases[rng.Intn(4)]
	}
	return out
}

func writeTestFASTA(t *testing.T, dir, name string, chroms []fasta.Chromosome) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := fasta.Write(p, chroms); err != nil {
		t.Fatalf("write fasta %s: %v", name, err)
	}
	return p
}

func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stdout = w
	runErr := fn()
	w.Close()
	os.Stdout = old
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(r)
	r.Close()
	return buf.String(), runErr
}

func TestImportReconstructVerifyVizAndRouteWorkflow(t *testing.T) {
	tmp := t.TempDir()
	origStore := storeDir
	t.Cleanup(func() { storeDir = origStore })
	storeDir = filepath.Join(tmp, "store")

	// Build two related genomes (shared chr1 with minor SNPs, plus chr2) and one unrelated genome.
	chr1 := synthSeq(101, 20000)
	chr2 := synthSeq(202, 12000)
	chr1Mut := append([]byte{}, chr1...)
	for i := 500; i < len(chr1Mut); i += 4000 {
		if chr1Mut[i] == 'A' {
			chr1Mut[i] = 'T'
		} else {
			chr1Mut[i] = 'A'
		}
	}
	unrelated := synthSeq(999, 15000)

	faA := writeTestFASTA(t, tmp, "A.fa", []fasta.Chromosome{
		{Name: "chr1", Sequence: chr1},
		{Name: "chr2", Sequence: chr2},
	})
	faB := writeTestFASTA(t, tmp, "B.fa", []fasta.Chromosome{
		{Name: "chr1", Sequence: chr1Mut},
		{Name: "chr2", Sequence: chr2},
	})
	faC := writeTestFASTA(t, tmp, "C.fa", []fasta.Chromosome{
		{Name: "chr1", Sequence: unrelated},
	})

	manifestA := filepath.Join(tmp, "A.manifest.json")
	manifestB := filepath.Join(tmp, "B.manifest.json")

	// 1. Import genome A and genome B.
	t.Cleanup(func() {
		importFasta, importOrganism, importAssembly, importOutput = "", "", "", ""
		importMinChunk, importMaxChunk = 4096, 65536
	})
	importFasta = faA
	importOrganism = "Arabidopsis thaliana"
	importAssembly = "ASM_A"
	importOutput = manifestA
	importMinChunk = 2048
	importMaxChunk = 8192
	if err := runImport(nil, nil); err != nil {
		t.Fatalf("runImport(A): %v", err)
	}

	mA, err := manifest.Read(manifestA)
	if err != nil {
		t.Fatalf("read manifest A: %v", err)
	}
	if mA.Assembly != "ASM_A" || mA.TotalBases != len(chr1)+len(chr2) {
		t.Fatalf("unexpected manifest A: %+v", mA)
	}

	importFasta = faB
	importAssembly = "ASM_B"
	importOutput = manifestB
	if err := runImport(nil, nil); err != nil {
		t.Fatalf("runImport(B): %v", err)
	}

	// 2. Reconstruct genome A from store and verify byte-for-byte against original.
	t.Cleanup(func() {
		reconstructManifest, reconstructOutput = "", ""
		verifyOriginal, verifyReconstructed = "", ""
	})
	reconA := filepath.Join(tmp, "A.recon.fa")
	reconstructManifest = manifestA
	reconstructOutput = reconA
	if err := runReconstruct(nil, nil); err != nil {
		t.Fatalf("runReconstruct: %v", err)
	}

	verifyOriginal = faA
	verifyReconstructed = reconA
	if err := runVerify(nil, nil); err != nil {
		t.Fatalf("runVerify(match): %v", err)
	}

	// Mutating one base must fail verify.
	verifyReconstructed = faB
	if err := runVerify(nil, nil); err == nil {
		t.Fatal("expected runVerify to fail on mismatched FASTAs")
	}

	// 3. Viz (summary-only, bar chart, and verbose table).
	t.Cleanup(func() { vizVerbose, vizLimit = false, 200 })
	vizVerbose = false
	if _, err := captureStdout(t, func() error { return runViz(nil, nil) }); err != nil {
		t.Fatalf("runViz(no args): %v", err)
	}
	vizVerbose = true
	vizLimit = 5
	out, err := captureStdout(t, func() error { return runViz(nil, []string{manifestA, manifestB}) })
	if err != nil {
		t.Fatalf("runViz(verbose): %v", err)
	}
	if !strings.Contains(out, "ASM_A") || !strings.Contains(out, "ASM_B") {
		t.Fatalf("viz output missing assemblies:\n%s", out)
	}

	// 4. Sketch, similarity, similar, and route (dry-run decisions).
	t.Cleanup(func() {
		sketchFasta, sketchAssembly, sketchOutput = "", "", ""
		sketchKmer, sketchSize = sketch.DefaultKmer, sketch.DefaultSize
		simA, simB = "", ""
		similarAssembly, similarTop = "", 10
		routeQuery, routeCands = "", nil
		routeKmer, routeSize = sketch.DefaultKmer, sketch.DefaultSize
		routeDeltaThr, routeSkipThr, routePreset, routeExecute = 0.95, 0.50, "asm5", false
	})
	sketchOut := filepath.Join(tmp, "C.sketch.json")
	sketchFasta = faC
	sketchAssembly = "ASM_C"
	sketchOutput = sketchOut
	sketchKmer = sketch.DefaultKmer
	sketchSize = sketch.DefaultSize
	if err := runSketch(nil, nil); err != nil {
		t.Fatalf("runSketch: %v", err)
	}

	simA, simB = faA, faB
	simOut, err := captureStdout(t, func() error { return runSimilarity(nil, nil) })
	if err != nil {
		t.Fatalf("runSimilarity: %v", err)
	}
	if !strings.Contains(simOut, "similarity:") {
		t.Fatalf("unexpected similarity output: %s", simOut)
	}

	similarAssembly = "ASM_A"
	similarTop = 5
	nearOut, err := captureStdout(t, func() error { return runSimilar(nil, nil) })
	if err != nil {
		t.Fatalf("runSimilar: %v", err)
	}
	if !strings.Contains(nearOut, "ASM_B") {
		t.Fatalf("runSimilar missing ASM_B:\n%s", nearOut)
	}

	// High-similarity pair -> DELTA decision.
	routeQuery = "ASM_B:" + faB
	routeCands = []string{"ASM_A:" + faA, "ASM_C:" + faC}
	routeKmer = sketch.DefaultKmer
	routeSize = sketch.DefaultSize
	routeDeltaThr = 0.90
	routeSkipThr = 0.50
	routePreset = "asm5"
	routeExecute = false
	routeOut, err := captureStdout(t, func() error { return runRoute(nil, nil) })
	if err != nil {
		t.Fatalf("runRoute(delta): %v", err)
	}
	if !strings.Contains(routeOut, "DELTA against ASM_A") {
		t.Fatalf("expected DELTA decision, got:\n%s", routeOut)
	}

	// Unrelated query -> SKIP decision.
	routeQuery = "ASM_C:" + faC
	routeCands = []string{"ASM_A:" + faA}
	skipOut, err := captureStdout(t, func() error { return runRoute(nil, nil) })
	if err != nil {
		t.Fatalf("runRoute(skip): %v", err)
	}
	if !strings.Contains(skipOut, "SKIP") {
		t.Fatalf("expected SKIP decision, got:\n%s", skipOut)
	}
}

func TestKeygenAndConfigWorkflow(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)

	// 1. Keygen writes 0600 private key and 0644 public key that parse back cleanly.
	origKeygenOut := keygenOut
	t.Cleanup(func() { keygenOut = origKeygenOut })
	keygenOut = filepath.Join(tmp, "origin")
	if err := runKeygen(nil, nil); err != nil {
		t.Fatalf("runKeygen: %v", err)
	}
	fi, err := os.Stat(keygenOut + ".key")
	if err != nil {
		t.Fatalf("stat key: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("private key mode = %o, want 0600", fi.Mode().Perm())
	}
	signer, err := sign.LoadSigner(keygenOut + ".key")
	if err != nil {
		t.Fatalf("LoadSigner: %v", err)
	}
	pub, err := sign.ResolvePublic(keygenOut + ".pub")
	if err != nil {
		t.Fatalf("ResolvePublic: %v", err)
	}
	if pub != signer.PublicHex() {
		t.Fatalf("pub mismatch: %s != %s", pub, signer.PublicHex())
	}

	// 2. Config set/get/path, stdin reading ("-"), short vs long token masking, and 0600 mode.
	if err := configSetCmd.RunE(configSetCmd, []string{"auth-token", "short"}); err != nil {
		t.Fatalf("config set short: %v", err)
	}
	cfgFi, err := os.Stat(configPath())
	if err != nil {
		t.Fatalf("stat config: %v", err)
	}
	if cfgFi.Mode().Perm() != 0o600 {
		t.Fatalf("config mode = %o, want 0600", cfgFi.Mode().Perm())
	}
	shortOut, err := captureStdout(t, func() error { return configGetCmd.RunE(configGetCmd, []string{"auth-token"}) })
	if err != nil || strings.TrimSpace(shortOut) != "****" {
		t.Fatalf("short token mask = %q (err=%v), want ****", shortOut, err)
	}

	// Read long secret from stdin via "-".
	oldStdin := os.Stdin
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe stdin: %v", err)
	}
	_, _ = w.WriteString("super-secret-token-value\n")
	w.Close()
	os.Stdin = r
	err = configSetCmd.RunE(configSetCmd, []string{"auth-token", "-"})
	os.Stdin = oldStdin
	r.Close()
	if err != nil {
		t.Fatalf("config set stdin: %v", err)
	}

	longOut, err := captureStdout(t, func() error { return configGetCmd.RunE(configGetCmd, nil) })
	if err != nil {
		t.Fatalf("config get all: %v", err)
	}
	if !strings.Contains(longOut, "supe…") || strings.Contains(longOut, "super-secret") {
		t.Fatalf("unexpected masked output: %q", longOut)
	}

	if err := configSetCmd.RunE(configSetCmd, []string{"unknown-key", "val"}); err == nil {
		t.Fatal("expected error for unknown config key")
	}
	if err := configGetCmd.RunE(configGetCmd, []string{"unknown-key"}); err == nil {
		t.Fatal("expected error for unknown config key on get")
	}
}

func TestReconstructDeltaCLIWorkflow(t *testing.T) {
	tmp := t.TempDir()
	origStore := storeDir
	t.Cleanup(func() {
		storeDir = origStore
		importFasta, importAssembly, importOutput = "", "", ""
		rdReference, rdRefManifest, rdDelta, rdOutput = "", "", "", ""
		verifyOriginal, verifyReconstructed = "", ""
	})
	storeDir = filepath.Join(tmp, "store")

	refSeq := synthSeq(77, 4000)
	qrySeq := append([]byte{}, refSeq...)
	qrySeq[100] = 'C'
	if refSeq[100] == 'C' {
		qrySeq[100] = 'G'
	}

	refChroms := []fasta.Chromosome{{Name: "chr1", Sequence: refSeq}}
	qryChroms := []fasta.Chromosome{{Name: "chr1", Sequence: qrySeq}}
	refFA := writeTestFASTA(t, tmp, "REF.fa", refChroms)
	qryFA := writeTestFASTA(t, tmp, "QRY.fa", qryChroms)

	// Import REF so we can also test --reference-manifest from the store.
	refManifest := filepath.Join(tmp, "REF.manifest.json")
	importFasta = refFA
	importAssembly = "REF"
	importOutput = refManifest
	importMinChunk = 1024
	importMaxChunk = 4096
	if err := runImport(nil, nil); err != nil {
		t.Fatalf("import REF: %v", err)
	}

	blocks := []aligner.Block{{
		QueryName: "chr1", QueryStart: 0, QueryEnd: len(qrySeq),
		TargetName: "chr1", TargetStart: 0, TargetEnd: len(refSeq),
		Strand: "+", CIGAR: "100=1X3899=",
	}}
	d := delta.Build("QRY", "REF", refChroms, qryChroms, blocks)
	d.RefManifest = refManifest
	deltaPath := filepath.Join(tmp, "QRY.delta.ghd")
	if err := d.WriteBinary(deltaPath); err != nil {
		t.Fatalf("WriteBinary: %v", err)
	}

	// 1. Reconstruct via --reference FASTA.
	outFA1 := filepath.Join(tmp, "out1.fa")
	rdReference = "REF:" + refFA
	rdRefManifest = ""
	rdDelta = deltaPath
	rdOutput = outFA1
	if err := runReconstructDelta(nil, nil); err != nil {
		t.Fatalf("runReconstructDelta(fasta): %v", err)
	}
	verifyOriginal, verifyReconstructed = qryFA, outFA1
	if err := runVerify(nil, nil); err != nil {
		t.Fatalf("verify delta fasta: %v", err)
	}

	// 2. Reconstruct via --reference-manifest from local store.
	outFA2 := filepath.Join(tmp, "out2.fa")
	rdReference = ""
	rdRefManifest = refManifest
	rdOutput = outFA2
	if err := runReconstructDelta(nil, nil); err != nil {
		t.Fatalf("runReconstructDelta(manifest): %v", err)
	}
	verifyOriginal, verifyReconstructed = qryFA, outFA2
	if err := runVerify(nil, nil); err != nil {
		t.Fatalf("verify delta manifest: %v", err)
	}
}

func TestUpdateArchiveChecksumAndReplaceHelpers(t *testing.T) {
	wantBin := []byte("#!/bin/sh\necho genomehub-v2\n")

	// 1. tar.gz extraction (skips directory & unrelated file).
	var tgzBuf bytes.Buffer
	gzw := gzip.NewWriter(&tgzBuf)
	tw := tar.NewWriter(gzw)
	_ = tw.WriteHeader(&tar.Header{Name: "bin/", Typeflag: tar.TypeDir, Mode: 0o755})
	_ = tw.WriteHeader(&tar.Header{Name: "README.md", Typeflag: tar.TypeReg, Size: 5, Mode: 0o644})
	_, _ = tw.Write([]byte("hello"))
	_ = tw.WriteHeader(&tar.Header{Name: "bin/genomehub", Typeflag: tar.TypeReg, Size: int64(len(wantBin)), Mode: 0o755})
	_, _ = tw.Write(wantBin)
	_ = tw.Close()
	_ = gzw.Close()

	gotUnix, err := extractBinary(tgzBuf.Bytes(), "tar.gz", "linux")
	if err != nil {
		t.Fatalf("extractBinary(tar.gz): %v", err)
	}
	if !bytes.Equal(gotUnix, wantBin) {
		t.Fatalf("tar.gz binary mismatch")
	}

	// 2. zip extraction (windows genomehub.exe).
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	fw, err := zw.Create("pkg/genomehub.exe")
	if err != nil {
		t.Fatalf("zip create: %v", err)
	}
	_, _ = fw.Write(wantBin)
	_ = zw.Close()

	gotWin, err := extractBinary(zipBuf.Bytes(), "zip", "windows")
	if err != nil {
		t.Fatalf("extractBinary(zip): %v", err)
	}
	if !bytes.Equal(gotWin, wantBin) {
		t.Fatalf("zip binary mismatch")
	}

	// Missing binary inside archive fails.
	if _, err := extractBinary(zipBuf.Bytes(), "zip", "linux"); err == nil {
		t.Fatal("expected error when binary name not found in zip")
	}

	// 3. lookupChecksum & verifySHA256.
	sum := sha256.Sum256(tgzBuf.Bytes())
	hexSum := hex.EncodeToString(sum[:])
	checksums := []byte("deadbeef  other.tar.gz\n" + hexSum + "  *genomehub_1.0.0_linux_amd64.tar.gz\n")
	found, err := lookupChecksum(checksums, "genomehub_1.0.0_linux_amd64.tar.gz")
	if err != nil || found != hexSum {
		t.Fatalf("lookupChecksum = %q, %v; want %q", found, err, hexSum)
	}
	if err := verifySHA256(tgzBuf.Bytes(), found); err != nil {
		t.Fatalf("verifySHA256 valid: %v", err)
	}
	if err := verifySHA256([]byte("tampered"), found); err == nil {
		t.Fatal("expected verifySHA256 to fail on tampered bytes")
	}

	// 4. replaceExecutable swaps file atomically and sets 0755.
	exePath := filepath.Join(t.TempDir(), "genomehub")
	if err := os.WriteFile(exePath, []byte("old-binary"), 0o755); err != nil {
		t.Fatalf("write old exe: %v", err)
	}
	if err := replaceExecutable(exePath, wantBin); err != nil {
		t.Fatalf("replaceExecutable: %v", err)
	}
	gotOnDisk, err := os.ReadFile(exePath)
	if err != nil || !bytes.Equal(gotOnDisk, wantBin) {
		t.Fatalf("replaced exe content mismatch (err=%v)", err)
	}

	// 5. fetchBytes against httptest server (200 and 404).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ok" {
			_, _ = w.Write([]byte("payload"))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	b, err := fetchBytes(srv.Client(), srv.URL+"/ok")
	if err != nil || string(b) != "payload" {
		t.Fatalf("fetchBytes(/ok) = %q, %v", b, err)
	}
	if _, err := fetchBytes(srv.Client(), srv.URL+"/missing"); err == nil {
		t.Fatal("expected error for 404 fetchBytes")
	}
}
