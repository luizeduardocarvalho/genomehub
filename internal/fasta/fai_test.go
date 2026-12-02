package fasta

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteWithFAIRandomAccessVerification(t *testing.T) {
	chroms := []Chromosome{
		{Name: "chr1", Sequence: bytes.Repeat([]byte("ACGTN"), 27)}, // 135 bp (2 full 60-bp lines + 15 bp)
		{Name: "chr2", Sequence: bytes.Repeat([]byte("TGCA"), 15)},  // 60 bp (exact 1 line)
		{Name: "chr3", Sequence: []byte("GATTACA")},                 // 7 bp (< 60 bp)
		{Name: "chrEmpty", Sequence: nil},                           // 0 bp
		{Name: "chr4", Sequence: bytes.Repeat([]byte("CTAG"), 20)},  // 80 bp (after empty chrom)
	}

	faPath := filepath.Join(t.TempDir(), "test.fa")
	faiPath, err := WriteWithFAI(faPath, chroms)
	if err != nil {
		t.Fatalf("WriteWithFAI: %v", err)
	}
	if faiPath != faPath+".fai" {
		t.Fatalf("faiPath = %q, want %q", faiPath, faPath+".fai")
	}

	entries, err := ReadFAI(faiPath)
	if err != nil {
		t.Fatalf("ReadFAI: %v", err)
	}
	if len(entries) != len(chroms) {
		t.Fatalf("entries = %d, want %d", len(entries), len(chroms))
	}

	// Verify samtools faidx random-access byte math against the actual written FASTA file.
	raw, err := os.ReadFile(faPath)
	if err != nil {
		t.Fatalf("ReadFile(fa): %v", err)
	}
	for idx, c := range chroms {
		e := entries[idx]
		if e.Name != c.Name || e.Length != len(c.Sequence) {
			t.Fatalf("entry %d mismatch: got %+v, want name=%s len=%d", idx, e, c.Name, len(c.Sequence))
		}
		for pos := 0; pos < len(c.Sequence); pos++ {
			filePos := e.Offset + int64(pos/e.LineBases)*int64(e.LineWidth) + int64(pos%e.LineBases)
			if filePos < 0 || filePos >= int64(len(raw)) {
				t.Fatalf("%s pos %d -> out-of-bounds offset %d", c.Name, pos, filePos)
			}
			if raw[filePos] != c.Sequence[pos] {
				t.Fatalf("%s pos %d: file[%d]=%q, want %q", c.Name, pos, filePos, raw[filePos], c.Sequence[pos])
			}
		}
	}

	// Round-trip via fasta.Read still matches.
	got, err := Read(faPath)
	if err != nil || len(got) != len(chroms) {
		t.Fatalf("Read after WriteWithFAI: len=%d err=%v", len(got), err)
	}
}

func TestWriteWithFAIRejectsGzip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "out.fa.gz")
	if _, err := WriteWithFAI(p, []Chromosome{{Name: "chr1", Sequence: []byte("ACGT")}}); err == nil {
		t.Fatal("expected error writing .fai for gzipped output")
	}
}
