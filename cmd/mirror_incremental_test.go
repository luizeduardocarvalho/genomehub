package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
)

func TestMirrorIncrementalSkipRepairAndPrune(t *testing.T) {
	tmp := t.TempDir()
	origStore := storeDir
	t.Cleanup(func() {
		storeDir = origStore
		importFasta, importAssembly, importOutput = "", "", ""
		importMinChunk, importMaxChunk = 4096, 65536
		mirrorCatalog, mirrorOut, mirrorSignKey = "", "", ""
		mirrorPrune, mirrorForce = false, false
	})

	storeDir = filepath.Join(tmp, "segments")
	catDir := filepath.Join(tmp, "catalog")
	outDir := filepath.Join(tmp, "mirror")
	if err := os.MkdirAll(catDir, 0o755); err != nil {
		t.Fatalf("mkdir catalog: %v", err)
	}

	// Import genome A and genome B.
	faA := writeTestFASTA(t, tmp, "A.fa", []fasta.Chromosome{{Name: "chr1", Sequence: synthSeq(10, 5000)}})
	faB := writeTestFASTA(t, tmp, "B.fa", []fasta.Chromosome{{Name: "chr1", Sequence: synthSeq(20, 5000)}})

	manA := filepath.Join(catDir, "ASM_A.manifest.json")
	manB := filepath.Join(catDir, "ASM_B.manifest.json")

	importMinChunk, importMaxChunk = 1024, 4096
	importFasta, importAssembly, importOutput = faA, "ASM_A", manA
	if err := runImport(nil, nil); err != nil {
		t.Fatalf("import A: %v", err)
	}
	importFasta, importAssembly, importOutput = faB, "ASM_B", manB
	if err := runImport(nil, nil); err != nil {
		t.Fatalf("import B: %v", err)
	}

	mA, err := manifest.Read(manA)
	if err != nil {
		t.Fatalf("read A manifest: %v", err)
	}
	segA := strings.TrimPrefix(mA.Chromosomes[0].Segments[0].Hash, "blake3:")

	// 1. First mirror writes all segments.
	mirrorCatalog = catDir
	mirrorOut = outDir
	mirrorSignKey = ""
	mirrorPrune, mirrorForce = false, false
	out1, err := captureStdout(t, func() error { return runMirror(nil, nil) })
	if err != nil {
		t.Fatalf("first mirror: %v", err)
	}
	if strings.Contains(out1, "skipped") {
		t.Fatalf("first mirror should write fresh segments, got:\n%s", out1)
	}

	// Backdate a segment and registry.json mtime to verify second mirror does not rewrite them.
	segAPath := filepath.Join(outDir, "segments", segA)
	regPath := filepath.Join(outDir, "registry.json")
	oldTime := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(segAPath, oldTime, oldTime); err != nil {
		t.Fatalf("chtimes segA: %v", err)
	}
	if err := os.Chtimes(regPath, oldTime, oldTime); err != nil {
		t.Fatalf("chtimes registry: %v", err)
	}

	// 2. Second mirror skips all unchanged segments and leaves mtimes untouched.
	out2, err := captureStdout(t, func() error { return runMirror(nil, nil) })
	if err != nil {
		t.Fatalf("second mirror: %v", err)
	}
	if !strings.Contains(out2, "0 written") || !strings.Contains(out2, "unchanged") {
		t.Fatalf("expected second mirror to skip all segments, got:\n%s", out2)
	}
	if fi, _ := os.Stat(segAPath); !fi.ModTime().Equal(oldTime) {
		t.Fatalf("unchanged segment mtime was modified: got %v, want %v", fi.ModTime(), oldTime)
	}
	if fi, _ := os.Stat(regPath); !fi.ModTime().Equal(oldTime) {
		t.Fatalf("unchanged registry.json mtime was modified: got %v, want %v", fi.ModTime(), oldTime)
	}

	// 3. Truncating an existing segment triggers automatic rewrite.
	if err := os.WriteFile(segAPath, []byte("short"), 0o644); err != nil {
		t.Fatalf("truncate segA: %v", err)
	}
	if _, err := captureStdout(t, func() error { return runMirror(nil, nil) }); err != nil {
		t.Fatalf("repair mirror: %v", err)
	}
	if fi, _ := os.Stat(segAPath); fi.Size() != int64(mA.Chromosomes[0].Segments[0].Length) {
		t.Fatalf("truncated segment not repaired: size=%d want=%d", fi.Size(), mA.Chromosomes[0].Segments[0].Length)
	}

	// 4. Removing ASM_B from catalog + running with --prune deletes ASM_B's manifest & segments.
	if err := os.Remove(manB); err != nil {
		t.Fatalf("remove manB: %v", err)
	}
	mirrorPrune = true
	outPrune, err := captureStdout(t, func() error { return runMirror(nil, nil) })
	if err != nil {
		t.Fatalf("prune mirror: %v", err)
	}
	if !strings.Contains(outPrune, "pruned ") {
		t.Fatalf("expected pruned report, got:\n%s", outPrune)
	}
	if _, err := os.Stat(filepath.Join(outDir, "genomes", "ASM_B")); !os.IsNotExist(err) {
		t.Fatalf("expected ASM_B directory pruned, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, "genomes", "ASM_A", "manifest")); err != nil {
		t.Fatalf("live ASM_A manifest should survive prune: %v", err)
	}
}
