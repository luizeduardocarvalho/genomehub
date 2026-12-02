package fasta

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func TestGzipRoundTrip(t *testing.T) {
	want := []Chromosome{
		{Name: "chr1", Sequence: bytes.Repeat([]byte("ACGTACGT"), 25)},
		{Name: "chr2", Sequence: []byte("TTGGCCAAN")},
	}

	dir := t.TempDir()
	for _, name := range []string{"genome.fa.gz", "genome.fna.GZ", "genome.fa.bgz"} {
		p := filepath.Join(dir, name)
		if err := Write(p, want); err != nil {
			t.Fatalf("Write(%s): %v", name, err)
		}

		// Verify file on disk actually starts with gzip magic bytes.
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", name, err)
		}
		if len(raw) < 2 || raw[0] != 0x1f || raw[1] != 0x8b {
			t.Fatalf("%s is not gzip-compressed", name)
		}

		got, err := Read(p)
		if err != nil {
			t.Fatalf("Read(%s): %v", name, err)
		}
		if len(got) != len(want) {
			t.Fatalf("%s: got %d chroms, want %d", name, len(got), len(want))
		}
		for i := range want {
			if got[i].Name != want[i].Name || !bytes.Equal(got[i].Sequence, want[i].Sequence) {
				t.Fatalf("%s: chrom %d mismatch", name, i)
			}
		}
	}
}

func TestReadGzipMagicWithoutExtensionAndBGZFMultistream(t *testing.T) {
	// Concatenated two-member gzip stream (same multistream structure as BGZF),
	// saved under a plain .fa filename to verify magic-byte sniffing.
	var buf bytes.Buffer
	for _, chunk := range []string{">chr1 desc\nacgt\n", ">chr2\nGGCC\n"} {
		gw := gzip.NewWriter(&buf)
		if _, err := gw.Write([]byte(chunk)); err != nil {
			t.Fatalf("gzip write: %v", err)
		}
		if err := gw.Close(); err != nil {
			t.Fatalf("gzip close: %v", err)
		}
	}

	p := filepath.Join(t.TempDir(), "actually-gzipped.fa")
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	got, err := Read(p)
	if err != nil {
		t.Fatalf("Read multistream: %v", err)
	}
	if len(got) != 2 || got[0].Name != "chr1" || string(got[0].Sequence) != "ACGT" ||
		got[1].Name != "chr2" || string(got[1].Sequence) != "GGCC" {
		t.Fatalf("unexpected multistream result: %+v", got)
	}
}

func TestReadCorruptGzipReturnsError(t *testing.T) {
	p := filepath.Join(t.TempDir(), "corrupt.fa.gz")
	if err := os.WriteFile(p, []byte{0x1f, 0x8b, 0x08, 0x00, 0xff, 0xff}, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := Read(p); err == nil {
		t.Fatal("expected error reading corrupt gzip file")
	}
}
