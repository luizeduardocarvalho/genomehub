package delta

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func FuzzReadBinary(f *testing.F) {
	// Seed with a valid encoded GHD1 delta containing both copy and literal ops
	// (2-bit packed ACGT and raw literal with N).
	d := &Delta{
		Version:       1,
		Assembly:      "Q1",
		Reference:     "R1",
		ReferenceHash: "blake3:0000",
		TotalBases:    18,
		LiteralBases:  8,
		CreatedAt:     time.Unix(1700000000, 0).UTC(),
		Chromosomes: []ChromDelta{{
			Name:   "chr1",
			Length: 18,
			Hash:   "blake3:1111",
			Ops: []Op{
				{Type: OpCopy, RefChrom: "chr1", RefStart: 0, RefEnd: 10},
				{Type: OpLiteral, Bytes: []byte("ACGT")},
				{Type: OpLiteral, Bytes: []byte("ACNT")},
			},
		}},
	}
	p := filepath.Join(f.TempDir(), "seed.ghd")
	if err := d.WriteBinary(p); err == nil {
		if raw, err := os.ReadFile(p); err == nil {
			f.Add(raw)
		}
	}

	// Edge-case seeds: empty, bad magic, bad version, truncated header, huge counts.
	f.Add([]byte{})
	f.Add([]byte("GHD1"))
	f.Add([]byte("GHD1\x01"))
	f.Add([]byte("GHD1\x02"))
	f.Add([]byte("GHD1\x01\x02{}\xff\xff\xff\xff\x0f"))
	f.Add([]byte("NOT_GHD1_DATA"))

	f.Fuzz(func(t *testing.T, data []byte) {
		// Must never panic or OOM on arbitrary input.
		_, _ = readBinaryReader(bufio.NewReader(bytes.NewReader(data)))
	})
}

func FuzzParseRecipe(f *testing.F) {
	f.Add([]byte(`{"assembly":"A","reference":"R","total_size":10,"chunks":[{"hash":"abcd","length":10}]}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`not-json`))
	f.Add([]byte{})

	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = ParseRecipe(data)
	})
}
