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

func TestWriteFASTAOutputStdout(t *testing.T) {
	chroms := []fasta.Chromosome{
		{Name: "chr1", Sequence: bytes.Repeat([]byte("ACGT"), 20)},
		{Name: "chr2", Sequence: []byte("TTTTGGGG")},
	}

	var buf bytes.Buffer
	orig := fastaStdout
	fastaStdout = &buf
	defer func() { fastaStdout = orig }()

	faiPath, err := writeFASTAOutput("-", chroms, false)
	if err != nil {
		t.Fatalf("writeFASTAOutput(-) failed: %v", err)
	}
	if faiPath != "" {
		t.Fatalf("expected empty faiPath for stdout, got %q", faiPath)
	}

	parsed, err := fasta.ReadFrom(&buf)
	if err != nil {
		t.Fatalf("fasta.ReadFrom(stdout) failed: %v", err)
	}
	if len(parsed) != 2 || parsed[0].Name != "chr1" || !bytes.Equal(parsed[0].Sequence, chroms[0].Sequence) || parsed[1].Name != "chr2" || !bytes.Equal(parsed[1].Sequence, chroms[1].Sequence) {
		t.Fatalf("stdout FASTA round-trip mismatch: %+v", parsed)
	}

	// Combining --output - with --fai must return a clear error.
	if _, err := writeFASTAOutput("-", chroms, true); err == nil {
		t.Fatalf("expected error when combining --output - with --fai")
	}

	if statusOut("-") != os.Stderr {
		t.Fatalf("expected statusOut('-') to return os.Stderr")
	}
	if statusOut("genome.fa") != os.Stdout {
		t.Fatalf("expected statusOut('genome.fa') to return os.Stdout")
	}
}

func TestReconstructToStdoutIsPureFASTA(t *testing.T) {
	dir := t.TempDir()
	origStore := storeDir
	storeDir = filepath.Join(dir, "segments")
	defer func() { storeDir = origStore }()

	s, err := store.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	seq := []byte("ACGTACGTACGTACGT")
	h, err := s.Put(seq)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()

	m := manifest.Manifest{
		Version:  1,
		Assembly: "PipeTest",
		Chromosomes: []manifest.Chromosome{{
			Name:     "chr1",
			Length:   len(seq),
			Hash:     "blake3:" + store.HashBytes(seq),
			Segments: []manifest.Segment{{Hash: "blake3:" + h, Length: len(seq)}},
		}},
	}
	mPath := filepath.Join(dir, "PipeTest.manifest.json")
	if err := m.Write(mPath); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	origOut := fastaStdout
	fastaStdout = &buf
	defer func() { fastaStdout = origOut }()

	origM, origO, origF := reconstructManifest, reconstructOutput, reconstructFAI
	defer func() { reconstructManifest, reconstructOutput, reconstructFAI = origM, origO, origF }()
	reconstructManifest = mPath
	reconstructOutput = "-"
	reconstructFAI = false

	if err := runReconstruct(nil, nil); err != nil {
		t.Fatalf("runReconstruct(--output -) failed: %v", err)
	}
	want := ">chr1\nACGTACGTACGTACGT\n"
	if buf.String() != want {
		t.Fatalf("stdout = %q, want %q", buf.String(), want)
	}
}
