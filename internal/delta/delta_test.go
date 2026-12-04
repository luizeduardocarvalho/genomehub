package delta

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/aligner"
	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
)

func roundTrip(t *testing.T, ref, query []fasta.Chromosome, blocks []aligner.Block) *Delta {
	t.Helper()
	d := Build("Q", "R", ref, query, blocks)
	got, err := Apply(d, ref)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if len(got) != len(query) {
		t.Fatalf("chrom count: got %d want %d", len(got), len(query))
	}
	for i := range query {
		if got[i].Name != query[i].Name {
			t.Errorf("chrom %d name: got %q want %q", i, got[i].Name, query[i].Name)
		}
		if !bytes.Equal(got[i].Sequence, query[i].Sequence) {
			t.Errorf("chrom %s sequence mismatch:\n got %s\nwant %s", query[i].Name, got[i].Sequence, query[i].Sequence)
		}
	}
	return d
}

func TestRoundTrip_SNP(t *testing.T) {
	ref := []fasta.Chromosome{{Name: "chr1", Sequence: []byte("AAAAACCCCCGGGGG")}}
	query := []fasta.Chromosome{{Name: "chr1", Sequence: []byte("AAAAATCCCCGGGGG")}}
	blocks := []aligner.Block{{
		QueryName: "chr1", QueryStart: 0, QueryEnd: 15,
		TargetName: "chr1", TargetStart: 0, TargetEnd: 15,
		Strand: "+", CIGAR: "5=1X9=",
	}}
	d := roundTrip(t, ref, query, blocks)
	if d.LiteralBases != 1 {
		t.Errorf("LiteralBases: got %d want 1 (one SNP base)", d.LiteralBases)
	}
}

func TestRoundTrip_InsertionAndDeletion(t *testing.T) {
	ref := []fasta.Chromosome{{Name: "chr1", Sequence: []byte("AAAAACCCCCGGGGGTTTTT")}}
	query := []fasta.Chromosome{{Name: "chr1", Sequence: []byte("AAAAANNCCCCCGGTTTTT")}}
	blocks := []aligner.Block{{
		QueryName: "chr1", QueryStart: 0, QueryEnd: 19,
		TargetName: "chr1", TargetStart: 0, TargetEnd: 20,
		Strand: "+", CIGAR: "5=2I5=3D7=",
	}}
	d := roundTrip(t, ref, query, blocks)
	if d.LiteralBases != 2 {
		t.Errorf("LiteralBases: got %d want 2 (insertion only)", d.LiteralBases)
	}
}

func TestRoundTrip_NovelHeadAndTail(t *testing.T) {
	ref := []fasta.Chromosome{{Name: "chr1", Sequence: []byte("CCCCCGGGGG")}}
	query := []fasta.Chromosome{{Name: "chr1", Sequence: []byte("TTCCCCCGGGGGAA")}}
	blocks := []aligner.Block{{
		QueryName: "chr1", QueryStart: 2, QueryEnd: 12,
		TargetName: "chr1", TargetStart: 0, TargetEnd: 10,
		Strand: "+", CIGAR: "10=",
	}}
	d := roundTrip(t, ref, query, blocks)
	if d.LiteralBases != 4 {
		t.Errorf("LiteralBases: got %d want 4", d.LiteralBases)
	}
}

func TestRoundTrip_Unaligned(t *testing.T) {
	ref := []fasta.Chromosome{{Name: "chr1", Sequence: []byte("CCCCCGGGGG")}}
	query := []fasta.Chromosome{{Name: "chr2", Sequence: []byte("ACGTACGTAC")}}
	d := roundTrip(t, ref, query, nil)
	if d.LiteralBases != 10 {
		t.Errorf("LiteralBases: got %d want 10 (all novel)", d.LiteralBases)
	}
}

func TestApply_ReferenceMismatch(t *testing.T) {
	ref := []fasta.Chromosome{{Name: "chr1", Sequence: []byte("AAAAA")}}
	query := []fasta.Chromosome{{Name: "chr1", Sequence: []byte("AAAAA")}}
	d := Build("Q", "R", ref, query, []aligner.Block{{
		QueryName: "chr1", QueryStart: 0, QueryEnd: 5,
		TargetName: "chr1", TargetStart: 0, TargetEnd: 5,
		Strand: "+", CIGAR: "5=",
	}})
	wrongRef := []fasta.Chromosome{{Name: "chr1", Sequence: []byte("TTTTT")}}
	if _, err := Apply(d, wrongRef); err == nil {
		t.Fatal("expected reference mismatch error, got nil")
	}
}

func TestBinaryCodecRoundTrip(t *testing.T) {
	ref := []fasta.Chromosome{
		{Name: "chr1", Sequence: []byte("AAAAACCCCCGGGGGTTTTTACGTACGTAC")},
		{Name: "chr2", Sequence: []byte("GGGGGCCCCCAAAAA")},
	}
	query := []fasta.Chromosome{
		{Name: "chr1", Sequence: []byte("AAAAATCCCCGGGGGNNNTTTTTACGTACGTAC")},
		{Name: "chr2", Sequence: []byte("GGGGGCCCCCAAAAA")},
	}
	blocks := []aligner.Block{
		{QueryName: "chr1", QueryStart: 0, QueryEnd: 33, TargetName: "chr1", TargetStart: 0, TargetEnd: 30, Strand: "+", CIGAR: "5=1X9=3I15="},
		{QueryName: "chr2", QueryStart: 0, QueryEnd: 15, TargetName: "chr2", TargetStart: 0, TargetEnd: 15, Strand: "+", CIGAR: "15="},
	}
	d := Build("Q", "R", ref, query, blocks)

	dir := t.TempDir()
	path := dir + "/x.ghd"
	if err := d.Write(path); err != nil {
		t.Fatalf("WriteBinary: %v", err)
	}
	got, err := Read(path)
	if err != nil {
		t.Fatalf("ReadBinary: %v", err)
	}

	chroms, err := Apply(got, ref)
	if err != nil {
		t.Fatalf("Apply after binary round-trip: %v", err)
	}
	for i := range query {
		if !bytes.Equal(chroms[i].Sequence, query[i].Sequence) {
			t.Errorf("chrom %s mismatch after binary round-trip", query[i].Name)
		}
	}
	if got.Assembly != d.Assembly || got.ReferenceHash != d.ReferenceHash || got.LiteralBases != d.LiteralBases {
		t.Errorf("metadata mismatch: got %+v", got)
	}
}

func TestPack2bit(t *testing.T) {
	seq := []byte("ACGTACGTA")
	packed, ok := pack2bit(seq)
	if !ok {
		t.Fatal("pack2bit returned ok=false for pure ACGT")
	}
	if got := unpack2bit(packed, len(seq)); !bytes.Equal(got, seq) {
		t.Errorf("unpack: got %s want %s", got, seq)
	}
	if _, ok := pack2bit([]byte("ACGTN")); ok {
		t.Error("pack2bit should reject N")
	}
}

func TestCopyMerge(t *testing.T) {
	ref := []fasta.Chromosome{{Name: "chr1", Sequence: []byte("AAAAACCCCC")}}
	query := []fasta.Chromosome{{Name: "chr1", Sequence: []byte("AAAAACCCCC")}}
	d := Build("Q", "R", ref, query, []aligner.Block{{
		QueryName: "chr1", QueryStart: 0, QueryEnd: 10,
		TargetName: "chr1", TargetStart: 0, TargetEnd: 10,
		Strand: "+", CIGAR: "5=5=",
	}})
	if n := len(d.Chromosomes[0].Ops); n != 1 {
		t.Errorf("expected 1 merged copy op, got %d", n)
	}
}

func appendUvarint(b []byte, v uint64) []byte {
	var tmp [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(tmp[:], v)
	return append(b, tmp[:n]...)
}

func buildCraftedGHD1(meta string, body []byte) []byte {
	var b []byte
	b = append(b, "GHD1"...)
	b = append(b, formatVersion)
	b = appendUvarint(b, uint64(len(meta)))
	b = append(b, meta...)
	b = append(b, body...)
	return b
}

func TestReadBinary_RejectsUntrustedAllocationsAndOverflows(t *testing.T) {
	dir := t.TempDir()
	meta := `{"version":1,"assembly":"Q","reference":"R"}`

	cases := []struct {
		name string
		data []byte
	}{
		{
			name: "huge_meta_len",
			data: append(append([]byte("GHD1"), formatVersion), appendUvarint(nil, 1<<50)...),
		},
		{
			name: "huge_nRef",
			data: buildCraftedGHD1(meta, appendUvarint(nil, 1<<50)),
		},
		{
			name: "truncated_nRef_within_cap",
			data: buildCraftedGHD1(meta, appendUvarint(nil, 500_000)),
		},
		{
			name: "huge_nChrom",
			data: func() []byte {
				var body []byte
				body = appendUvarint(body, 0)
				body = appendUvarint(body, 1<<50)
				return buildCraftedGHD1(meta, body)
			}(),
		},
		{
			name: "huge_nOps",
			data: func() []byte {
				var body []byte
				body = appendUvarint(body, 0)
				body = appendUvarint(body, 1)
				body = appendUvarint(body, 4)
				body = append(body, "chr1"...)
				body = appendUvarint(body, 10)
				body = appendUvarint(body, 0)
				body = appendUvarint(body, 1<<50)
				return buildCraftedGHD1(meta, body)
			}(),
		},
		{
			name: "2bit_uint64_overflow",
			data: func() []byte {
				var body []byte
				body = appendUvarint(body, 0)
				body = appendUvarint(body, 1)
				body = appendUvarint(body, 4)
				body = append(body, "chr1"...)
				body = appendUvarint(body, 10)
				body = appendUvarint(body, 0)
				body = appendUvarint(body, 1)
				body = append(body, opTagLiteral)
				body = appendUvarint(body, math.MaxUint64)
				body = append(body, literal2BitPacked)
				return buildCraftedGHD1(meta, body)
			}(),
		},
		{
			name: "truncated_raw_literal",
			data: func() []byte {
				var body []byte
				body = appendUvarint(body, 0)
				body = appendUvarint(body, 1)
				body = appendUvarint(body, 4)
				body = append(body, "chr1"...)
				body = appendUvarint(body, 10)
				body = appendUvarint(body, 0)
				body = appendUvarint(body, 1)
				body = append(body, opTagLiteral)
				body = appendUvarint(body, 100<<20)
				body = append(body, literalRaw)
				return buildCraftedGHD1(meta, body)
			}(),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, tc.name+".ghd")
			if err := os.WriteFile(p, tc.data, 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := ReadBinary(p); err == nil {
				t.Fatalf("%s: expected error, got nil", tc.name)
			}
		})
	}
}

func TestApply_RejectsInvalidChromLength(t *testing.T) {
	ref := []fasta.Chromosome{{Name: "chr1", Sequence: []byte("ACGT")}}
	refHash := ReferenceHash(ref)

	neg := &Delta{
		Assembly:      "Q",
		Reference:     "R",
		ReferenceHash: refHash,
		Chromosomes:   []ChromDelta{{Name: "chr1", Length: -1, Hash: "blake3:bad"}},
	}
	if _, err := Apply(neg, ref); err == nil {
		t.Fatal("expected error for negative chromosome length")
	}

	huge := &Delta{
		Assembly:      "Q",
		Reference:     "R",
		ReferenceHash: refHash,
		Chromosomes:   []ChromDelta{{Name: "chr1", Length: 1 << 50, Hash: "blake3:bad"}},
	}
	if _, err := Apply(huge, ref); err == nil {
		t.Fatal("expected hash mismatch error without OOM for huge declared length")
	}
}

func TestRoundTrip_CigarMWithSNPsAndLongestOverlapSelection(t *testing.T) {
	ref := []fasta.Chromosome{{Name: "chr1", Sequence: []byte("AAAAACCCCCGGGGGTTTTT")}}
	query := []fasta.Chromosome{{Name: "chr1", Sequence: []byte("AAAAATCCCCGGGGGAATTT")}}
	blocks := []aligner.Block{
		{QueryName: "chr1", QueryStart: 0, QueryEnd: 4, TargetName: "chr1", TargetStart: 0, TargetEnd: 4, Strand: "+", CIGAR: "4M"},
		{QueryName: "chr1", QueryStart: 0, QueryEnd: 20, TargetName: "chr1", TargetStart: 0, TargetEnd: 20, Strand: "+", CIGAR: "20M"},
	}
	d := roundTrip(t, ref, query, blocks)
	if d.LiteralBases != 3 {
		t.Fatalf("LiteralBases = %d, want 3 (only SNP mismatches should be literal)", d.LiteralBases)
	}
}

func TestRoundTrip_SoftClippedCIGAR(t *testing.T) {
	ref := []fasta.Chromosome{{Name: "chr1", Sequence: []byte("CCCCCGGGGG")}}
	query := []fasta.Chromosome{{Name: "chr1", Sequence: []byte("TTCCCCCGGGGGAA")}}
	blocks := []aligner.Block{{
		QueryName: "chr1", QueryStart: 2, QueryEnd: 12,
		TargetName: "chr1", TargetStart: 0, TargetEnd: 10,
		Strand: "+", CIGAR: "2S10=2S",
	}}
	d := roundTrip(t, ref, query, blocks)
	if d.LiteralBases != 4 {
		t.Fatalf("LiteralBases = %d, want 4", d.LiteralBases)
	}
}
