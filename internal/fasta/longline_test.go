package fasta_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
)

func TestReadUnwrappedLongChromosome(t *testing.T) {
	seq := bytes.Repeat([]byte("acgt"), 400_000) // 1.6 MiB single unwrapped line
	p := filepath.Join(t.TempDir(), "unwrapped.fa")
	if err := os.WriteFile(p, append([]byte(">chr1 desc\n"), seq...), 0o644); err != nil {
		t.Fatal(err)
	}
	chroms, err := fasta.Read(p)
	if err != nil {
		t.Fatalf("Read failed on >1 MiB unwrapped line: %v", err)
	}
	if len(chroms) != 1 || chroms[0].Name != "chr1" || len(chroms[0].Sequence) != len(seq) {
		t.Fatalf("got %d chroms len=%d, want 1 chrom len=%d", len(chroms), len(chroms[0].Sequence), len(seq))
	}
	if !bytes.Equal(chroms[0].Sequence[:4], []byte("ACGT")) {
		t.Fatalf("expected uppercase normalization, got %q", chroms[0].Sequence[:4])
	}
}
