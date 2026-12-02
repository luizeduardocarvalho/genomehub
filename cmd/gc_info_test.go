package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/delta"
	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

func TestInfoAndGCWorkflow(t *testing.T) {
	tmp := t.TempDir()
	origStore := storeDir
	t.Cleanup(func() {
		storeDir = origStore
		importFasta, importOrganism, importAssembly, importOutput = "", "", "", ""
		importMinChunk, importMaxChunk = 4096, 65536
		infoJSON, infoManifestDir = false, ""
		gcDryRun, gcForce = false, false
		gcManifests, gcManifestDirs = nil, nil
		gcDiscardRatio = 0.5
	})

	storeDir = filepath.Join(tmp, "segments")
	if err := os.MkdirAll(manifestCacheDir(), 0o755); err != nil {
		t.Fatalf("mkdir manifests: %v", err)
	}

	// Import a genome with its manifest stored outside ~/.genomehub/manifests first
	// to test the GC safety guard.
	faA := writeTestFASTA(t, tmp, "A.fa", []fasta.Chromosome{
		{Name: "chr1", Sequence: synthSeq(31, 10000)},
	})
	externalManifest := filepath.Join(tmp, "A.manifest.json")
	importFasta = faA
	importOrganism = "Test plant"
	importAssembly = "GEN_A"
	importOutput = externalManifest
	importMinChunk = 2048
	importMaxChunk = 4096
	if err := runImport(nil, nil); err != nil {
		t.Fatalf("import GEN_A: %v", err)
	}

	// Also inject 2 orphan segments and 1 recipe chunk directly into the store.
	s, err := store.Open(storeDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	orphan1, err := s.Put([]byte("ORPHAN_SEGMENT_ONE_PAYLOAD"))
	if err != nil {
		t.Fatalf("put orphan1: %v", err)
	}
	orphan2, err := s.Put([]byte("ORPHAN_SEGMENT_TWO_PAYLOAD"))
	if err != nil {
		t.Fatalf("put orphan2: %v", err)
	}
	recipeChunk, err := s.Put([]byte("DELTA_RECIPE_LIVE_CHUNK"))
	if err != nil {
		t.Fatalf("put recipe chunk: %v", err)
	}
	s.Close()

	// 1. GC with zero known manifests and no --force must refuse safely.
	gcDryRun, gcForce = false, false
	gcManifests, gcManifestDirs = nil, nil
	if err := runGC(nil, nil); err == nil {
		t.Fatal("expected GC to refuse when no manifests exist and --force is false")
	}

	// Put the manifest and a delta recipe into manifestCacheDir().
	rawM, err := os.ReadFile(externalManifest)
	if err != nil {
		t.Fatalf("read external manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(manifestCacheDir(), "GEN_A.manifest.json"), rawM, 0o644); err != nil {
		t.Fatalf("copy manifest: %v", err)
	}
	rec := &delta.Recipe{
		Assembly:  "GEN_DELTA",
		Reference: "GEN_A",
		TotalSize: len("DELTA_RECIPE_LIVE_CHUNK"),
		Chunks:    []delta.Chunk{{Hash: recipeChunk, Length: len("DELTA_RECIPE_LIVE_CHUNK")}},
	}
	if err := rec.Write(filepath.Join(manifestCacheDir(), "GEN_DELTA.deltarecipe.json")); err != nil {
		t.Fatalf("write recipe: %v", err)
	}

	// 2. `genomehub info` (text and JSON) reports cached genomes + 2 unreferenced segments.
	infoJSON = false
	textOut, err := captureStdout(t, func() error { return runInfo(nil, nil) })
	if err != nil {
		t.Fatalf("runInfo(text): %v", err)
	}
	if !strings.Contains(textOut, "GEN_A") || !strings.Contains(textOut, "GEN_DELTA") || !strings.Contains(textOut, "unreferenced: 2") {
		t.Fatalf("unexpected info output:\n%s", textOut)
	}

	infoJSON = true
	jsonOut, err := captureStdout(t, func() error { return runInfo(nil, nil) })
	if err != nil {
		t.Fatalf("runInfo(json): %v", err)
	}
	var parsed storeInfo
	if err := json.Unmarshal([]byte(jsonOut), &parsed); err != nil {
		t.Fatalf("decode info json: %v", err)
	}
	if parsed.UnreferencedCount != 2 || len(parsed.Genomes) != 2 || parsed.Sketches != 1 {
		t.Fatalf("unexpected parsed storeInfo: %+v", parsed)
	}

	// 3. `genomehub gc --dry-run` reports 2 orphans without deleting them.
	gcDryRun = true
	dryOut, err := captureStdout(t, func() error { return runGC(nil, nil) })
	if err != nil {
		t.Fatalf("runGC(--dry-run): %v", err)
	}
	if !strings.Contains(dryOut, "delete: 2 segments") {
		t.Fatalf("unexpected dry-run output:\n%s", dryOut)
	}
	s, _ = store.Open(storeDir)
	if has, _ := s.Has(orphan1); !has {
		s.Close()
		t.Fatal("dry-run must not delete orphan segments")
	}
	s.Close()

	// 4. `genomehub gc` deletes the 2 orphans, preserves GEN_A segments + recipe chunk.
	gcDryRun = false
	gcOut, err := captureStdout(t, func() error { return runGC(nil, nil) })
	if err != nil {
		t.Fatalf("runGC: %v", err)
	}
	if !strings.Contains(gcOut, "deleted:   2 segments") {
		t.Fatalf("unexpected gc output:\n%s", gcOut)
	}

	s, _ = store.Open(storeDir)
	defer s.Close()
	if has, _ := s.Has(orphan1); has {
		t.Fatal("orphan1 should have been deleted by gc")
	}
	if has, _ := s.Has(orphan2); has {
		t.Fatal("orphan2 should have been deleted by gc")
	}
	if has, _ := s.Has(recipeChunk); !has {
		t.Fatal("live recipe chunk must be preserved by gc")
	}
}
