package httpapi

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/aligner"
	"github.com/luizeduardocarvalho/genomehub/internal/delta"
	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

func setupDeltaFixtures(t *testing.T) (*store.Store, string, []fasta.Chromosome, []fasta.Chromosome, *delta.Delta) {
	t.Helper()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { s.Close() })

	catDir := t.TempDir()
	refSeq := bytes.Repeat([]byte("ACGTACGTAC"), 20)
	querySeq := append([]byte{}, refSeq...)
	querySeq[50] = 'T'
	querySeq[120] = 'A'

	refChroms := []fasta.Chromosome{{Name: "chr1", Sequence: refSeq}}
	queryChroms := []fasta.Chromosome{{Name: "chr1", Sequence: querySeq}}

	h, err := s.Put(refSeq)
	if err != nil {
		t.Fatalf("put ref: %v", err)
	}
	refManifest := &manifest.Manifest{
		Version:    1,
		Assembly:   "REF",
		Organism:   "Test sp.",
		TotalBases: len(refSeq),
		Chromosomes: []manifest.Chromosome{{
			Name:     "chr1",
			Length:   len(refSeq),
			Hash:     "blake3:" + store.HashBytes(refSeq),
			Segments: []manifest.Segment{{Hash: "blake3:" + h, Length: len(refSeq)}},
		}},
	}
	if err := refManifest.Write(filepath.Join(catDir, "REF.manifest.json")); err != nil {
		t.Fatalf("write ref manifest: %v", err)
	}

	blocks := []aligner.Block{{
		QueryName: "chr1", QueryStart: 0, QueryEnd: len(querySeq),
		TargetName: "chr1", TargetStart: 0, TargetEnd: len(refSeq),
		Strand: "+", CIGAR: "50=1X69=1X79=",
	}}
	d := delta.Build("QRY", "REF", refChroms, queryChroms, blocks)
	return s, catDir, refChroms, queryChroms, d
}

func TestReconstructDeltaRawAndRecipe(t *testing.T) {
	s, catDir, _, queryChroms, d := setupDeltaFixtures(t)

	// 1. Raw .delta.ghd delta reconstruction.
	ghdPath := filepath.Join(catDir, "QRY.delta.ghd")
	if err := d.WriteBinary(ghdPath); err != nil {
		t.Fatalf("WriteBinary: %v", err)
	}
	cat, err := ScanCatalog(catDir)
	if err != nil {
		t.Fatalf("ScanCatalog: %v", err)
	}
	srv := &server{store: s, manifestDir: catDir}
	srv.catalog.Store(cat)

	got, err := srv.reconstructGenome("QRY")
	if err != nil {
		t.Fatalf("reconstructGenome(raw ghd): %v", err)
	}
	if len(got) != 1 || !bytes.Equal(got[0].Sequence, queryChroms[0].Sequence) {
		t.Fatalf("raw delta reconstruction mismatch")
	}

	// 2. Chunked recipe (.delta.json) reconstruction.
	rawBytes, err := os.ReadFile(ghdPath)
	if err != nil {
		t.Fatalf("read ghd: %v", err)
	}
	mid := len(rawBytes) / 2
	h1, err := s.Put(rawBytes[:mid])
	if err != nil {
		t.Fatalf("put chunk1: %v", err)
	}
	h2, err := s.Put(rawBytes[mid:])
	if err != nil {
		t.Fatalf("put chunk2: %v", err)
	}
	if err := os.Remove(ghdPath); err != nil {
		t.Fatalf("remove ghd: %v", err)
	}
	rec := &delta.Recipe{
		Assembly:  "QRY",
		Reference: "REF",
		TotalSize: len(rawBytes),
		Chunks: []delta.Chunk{
			{Hash: h1, Length: mid},
			{Hash: h2, Length: len(rawBytes) - mid},
		},
	}
	if err := rec.Write(filepath.Join(catDir, "QRY.deltarecipe.json")); err != nil {
		t.Fatalf("write recipe: %v", err)
	}
	cat2, err := ScanCatalog(catDir)
	if err != nil {
		t.Fatalf("ScanCatalog(recipe): %v", err)
	}
	srv.catalog.Store(cat2)

	got2, err := srv.reconstructGenome("QRY")
	if err != nil {
		t.Fatalf("reconstructGenome(recipe): %v", err)
	}
	if len(got2) != 1 || !bytes.Equal(got2[0].Sequence, queryChroms[0].Sequence) {
		t.Fatalf("recipe delta reconstruction mismatch")
	}

	// 3. Missing assembly returns an error.
	if _, err := srv.reconstructGenome("MISSING"); err == nil {
		t.Fatal("expected error for missing assembly")
	}

	// 4. Missing reference returns an error.
	if err := os.Remove(filepath.Join(catDir, "REF.manifest.json")); err != nil {
		t.Fatalf("remove ref manifest: %v", err)
	}
	cat3, err := ScanCatalog(catDir)
	if err != nil {
		t.Fatalf("ScanCatalog(no ref): %v", err)
	}
	srv.catalog.Store(cat3)
	if _, err := srv.reconstructGenome("QRY"); err == nil {
		t.Fatal("expected error when reference manifest is missing")
	}
}

func TestReconstructManifestIntegrityAndErrors(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { s.Close() })

	dir := t.TempDir()
	seq := []byte("ACGTACGT")
	h, err := s.Put(seq)
	if err != nil {
		t.Fatalf("put: %v", err)
	}

	// Corrupted chromosome hash must fail integrity check.
	badHashPath := filepath.Join(dir, "bad.manifest.json")
	m := &manifest.Manifest{
		Version:  1,
		Assembly: "BAD",
		Chromosomes: []manifest.Chromosome{{
			Name:     "chr1",
			Length:   len(seq),
			Hash:     "blake3:0000000000000000",
			Segments: []manifest.Segment{{Hash: "blake3:" + h, Length: len(seq)}},
		}},
	}
	if err := m.Write(badHashPath); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := reconstructManifest(s, badHashPath); err == nil {
		t.Fatal("expected integrity check failure for wrong chromosome hash")
	}

	// Negative chromosome length must be rejected.
	negLenPath := filepath.Join(dir, "neg.manifest.json")
	m.Chromosomes[0].Length = -5
	if err := m.Write(negLenPath); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := reconstructManifest(s, negLenPath); err == nil {
		t.Fatal("expected error for negative chromosome length")
	}
}

func TestReconstructPathEdgeCases(t *testing.T) {
	// Empty manifestDir must return an error.
	srvNoDir := &server{}
	if _, err := srvNoDir.reconstructPath("GEN", ""); err == nil {
		t.Fatal("expected error when manifestDir is empty")
	}

	base := t.TempDir()
	srv := &server{manifestDir: filepath.Join(base, "manifests")}

	// Default output filename uses assembly + ".fa".
	got, err := srv.reconstructPath("TAIR10", "")
	if err != nil {
		t.Fatalf("reconstructPath default: %v", err)
	}
	want := filepath.Join(base, "reconstructed", "TAIR10.fa")
	if got != want {
		t.Fatalf("reconstructPath default = %q, want %q", got, want)
	}

	// Unsafe assembly name rejected when output is empty.
	if _, err := srv.reconstructPath("../escape", ""); err == nil {
		t.Fatal("expected error for unsafe assembly name")
	}
}
