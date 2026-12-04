package fasta

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func makeSeq(seed byte, n int) []byte {
	bases := []byte("ACGT")
	out := make([]byte, n)
	x := uint32(seed) + 1
	for i := range out {
		x = x*1664525 + 1013904223
		out[i] = bases[(x>>24)&3]
	}
	return out
}

func TestWriteBGZFWithFAIAndGZI(t *testing.T) {
	dir := t.TempDir()
	chroms := []Chromosome{
		{Name: "chr1", Sequence: makeSeq(1, 90000)},
		{Name: "chr2", Sequence: makeSeq(2, 85000)},
		{Name: "chrM", Sequence: []byte("ACGTACGT")},
	}

	bgzPath := filepath.Join(dir, "genome.fa.bgz")
	faiPath, err := WriteWithFAI(bgzPath, chroms)
	if err != nil {
		t.Fatalf("WriteWithFAI(.bgz) failed: %v", err)
	}
	if faiPath != bgzPath+".fai" {
		t.Fatalf("faiPath = %q, want %q", faiPath, bgzPath+".fai")
	}
	gziPath := bgzPath + ".gzi"

	rawBGZ, err := os.ReadFile(bgzPath)
	if err != nil {
		t.Fatalf("read bgz: %v", err)
	}

	var blockOffsets []uint64
	pos := 0
	for pos < len(rawBGZ) {
		if pos+18 > len(rawBGZ) {
			t.Fatalf("truncated BGZF header at offset %d", pos)
		}
		if rawBGZ[pos] != 0x1f || rawBGZ[pos+1] != 0x8b || rawBGZ[pos+2] != 0x08 || rawBGZ[pos+3] != 0x04 {
			t.Fatalf("invalid BGZF header magic/flags at offset %d: %x", pos, rawBGZ[pos:pos+4])
		}
		xlen := binary.LittleEndian.Uint16(rawBGZ[pos+10 : pos+12])
		if xlen != 6 || rawBGZ[pos+12] != 'B' || rawBGZ[pos+13] != 'C' || binary.LittleEndian.Uint16(rawBGZ[pos+14:pos+16]) != 2 {
			t.Fatalf("invalid BGZF BC subfield at offset %d", pos)
		}
		bsize := int(binary.LittleEndian.Uint16(rawBGZ[pos+16:pos+18])) + 1
		if pos+bsize > len(rawBGZ) {
			t.Fatalf("BGZF block at %d overflows file (bsize=%d, len=%d)", pos, bsize, len(rawBGZ))
		}
		blockOffsets = append(blockOffsets, uint64(pos))
		pos += bsize
	}
	if len(blockOffsets) < 4 {
		t.Fatalf("expected >= 3 data blocks + EOF block, got %d total blocks", len(blockOffsets))
	}
	eofStart := blockOffsets[len(blockOffsets)-1]
	if !bytes.Equal(rawBGZ[eofStart:], bgzfEOFBlock[:]) {
		t.Fatalf("final block is not the standard 28-byte BGZF EOF block")
	}

	gzi, err := ReadGZI(gziPath)
	if err != nil {
		t.Fatalf("ReadGZI failed: %v", err)
	}
	wantDataBlocks := len(blockOffsets) - 1
	if len(gzi) != wantDataBlocks-1 {
		t.Fatalf("gzi entries = %d, want %d (data blocks - 1)", len(gzi), wantDataBlocks-1)
	}

	gzr, err := gzip.NewReader(bytes.NewReader(rawBGZ))
	if err != nil {
		t.Fatalf("gzip.NewReader failed: %v", err)
	}
	fullUncomp, err := io.ReadAll(gzr)
	if err != nil {
		t.Fatalf("decompress full stream: %v", err)
	}
	_ = gzr.Close()

	for i, e := range gzi {
		if e.CompressedOffset != blockOffsets[i+1] {
			t.Fatalf("gzi[%d].CompressedOffset = %d, want %d", i, e.CompressedOffset, blockOffsets[i+1])
		}
		subReader, err := gzip.NewReader(bytes.NewReader(rawBGZ[e.CompressedOffset:]))
		if err != nil {
			t.Fatalf("gzip.NewReader at gzi[%d] offset %d: %v", i, e.CompressedOffset, err)
		}
		subReader.Multistream(false)
		blockData, err := io.ReadAll(subReader)
		_ = subReader.Close()
		if err != nil {
			t.Fatalf("read single BGZF block %d: %v", i+1, err)
		}
		wantSlice := fullUncomp[e.UncompressedOffset : e.UncompressedOffset+uint64(len(blockData))]
		if !bytes.Equal(blockData, wantSlice) {
			t.Fatalf("gzi[%d] decompressed block mismatch at uncompressed offset %d", i, e.UncompressedOffset)
		}
	}

	plainPath := filepath.Join(dir, "plain.fa")
	plainFAI, err := WriteWithFAI(plainPath, chroms)
	if err != nil {
		t.Fatalf("WriteWithFAI(plain) failed: %v", err)
	}
	gotFAIBytes, err := os.ReadFile(faiPath)
	if err != nil {
		t.Fatal(err)
	}
	wantFAIBytes, err := os.ReadFile(plainFAI)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotFAIBytes, wantFAIBytes) {
		t.Fatalf(".fai mismatch between BGZF and plain FASTA:\ngot:\n%s\nwant:\n%s", gotFAIBytes, wantFAIBytes)
	}

	roundTrip, err := Read(bgzPath)
	if err != nil {
		t.Fatalf("Read(.bgz) failed: %v", err)
	}
	if len(roundTrip) != len(chroms) {
		t.Fatalf("roundTrip len = %d, want %d", len(roundTrip), len(chroms))
	}
	for i := range chroms {
		if roundTrip[i].Name != chroms[i].Name || !bytes.Equal(roundTrip[i].Sequence, chroms[i].Sequence) {
			t.Fatalf("chromosome %d mismatch after BGZF round-trip", i)
		}
	}
}

func TestWriteWithFAIRejectsPlainGzip(t *testing.T) {
	dir := t.TempDir()
	_, err := WriteWithFAI(filepath.Join(dir, "genome.fa.gz"), []Chromosome{{Name: "chr1", Sequence: []byte("ACGT")}})
	if err == nil {
		t.Fatalf("expected error for plain .fa.gz with WriteWithFAI")
	}
}
