package vault

import (
	"bytes"
	"compress/gzip"
	"strings"
	"testing"
)

func TestStripFASTQQualityPlainAndLongRead(t *testing.T) {
	longSeq := strings.Repeat("ACGT", 40_000) // 160 KB Nanopore read (> 64 KB scanner cap)
	longQual := strings.Repeat("I", len(longSeq))
	in := "@read1 run=moss1\nACGTACGT\n+\nIIIIIIII\n@read2 long_ont\n" + longSeq + "\n+\n" + longQual + "\n"

	var out bytes.Buffer
	stats, err := StripFASTQQuality(strings.NewReader(in), &out)
	if err != nil {
		t.Fatalf("StripFASTQQuality: %v", err)
	}
	if stats.Reads != 2 {
		t.Fatalf("reads = %d, want 2", stats.Reads)
	}
	if stats.Bases != int64(8+len(longSeq)) {
		t.Fatalf("bases = %d, want %d", stats.Bases, 8+len(longSeq))
	}
	want := ">read1 run=moss1\nACGTACGT\n>read2 long_ont\n" + longSeq + "\n"
	if out.String() != want {
		t.Fatalf("output mismatch (got %d bytes, want %d)", out.Len(), len(want))
	}
}

func TestStripFASTQQualityGzip(t *testing.T) {
	plain := "@r1\r\nTTTTGGGG\r\n+\r\nJJJJJJJJ\r\n"
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	if _, err := gw.Write([]byte(plain)); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	stats, err := StripFASTQQuality(&gzBuf, &out)
	if err != nil {
		t.Fatalf("StripFASTQQuality(gzip): %v", err)
	}
	if stats.Reads != 1 || out.String() != ">r1\nTTTTGGGG\n" {
		t.Fatalf("unexpected gzip result: stats=%+v out=%q", stats, out.String())
	}
}

func TestStripFASTQQualityRejectsInvalid(t *testing.T) {
	var out bytes.Buffer
	if _, err := StripFASTQQuality(strings.NewReader(">not_a_fastq\nACGT\n"), &out); err == nil {
		t.Fatalf("expected error on FASTA input")
	}
}
