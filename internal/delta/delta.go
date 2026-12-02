// Package delta stores a genome as a patch against a reference genome, rather
// than as deduplicated segments. It is the right model for near-identical
// genomes (same-species accessions) where novelty is ~1% smeared across 100% of
// the sequence — see docs/adr/0001-delta-vs-segment-dedup-routing.md.
//
// A query chromosome is represented as an ordered list of operations:
//
//	copy(refChrom, a, b)  — take reference[refChrom][a:b] verbatim
//	literal(bytes)        — emit these bytes (divergent / novel sequence)
//
// Reconstruction concatenates the result of each op. Only literal bytes cost
// storage; shared sequence is referenced, not copied. Round-trip is exact.
package delta

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/aligner"
	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
	"github.com/zeebo/blake3"
)

// OpType is the kind of a reconstruction operation.
type OpType string

const (
	OpCopy    OpType = "copy"
	OpLiteral OpType = "literal"
)

// Op is one reconstruction instruction. For OpCopy, RefChrom/RefStart/RefEnd are
// set. For OpLiteral, Bytes is set (JSON-encoded as base64).
type Op struct {
	Type     OpType `json:"type"`
	RefChrom string `json:"ref_chrom,omitempty"`
	RefStart int    `json:"ref_start,omitempty"`
	RefEnd   int    `json:"ref_end,omitempty"`
	Bytes    []byte `json:"bytes,omitempty"`
}

// ChromDelta is the patch for a single query chromosome.
type ChromDelta struct {
	Name   string `json:"name"`
	Length int    `json:"length"`
	Hash   string `json:"hash"` // blake3 of the full query chromosome sequence
	Ops    []Op   `json:"ops"`
}

// Delta is the patch for a whole query genome against a reference genome.
type Delta struct {
	Version       int          `json:"version"`
	Assembly      string       `json:"assembly"`               // query assembly name
	Reference     string       `json:"reference"`              // reference assembly name
	ReferenceHash string       `json:"reference_hash"`         // blake3 of reference sequence (see ReferenceHash)
	RefManifest   string       `json:"ref_manifest,omitempty"` // optional: manifest that reconstructs the reference from the store
	TotalBases    int          `json:"total_bases"`            // total query bases
	LiteralBases  int          `json:"literal_bases"`          // bases stored as literals (the cost)
	CreatedAt     time.Time    `json:"created_at"`
	Chromosomes   []ChromDelta `json:"chromosomes"`
}

// ReferenceHash returns a content hash over reference chromosomes (name+sequence,
// in the given order), streamed directly into BLAKE3 without copying the genome
// into a single contiguous buffer.
func ReferenceHash(refChroms []fasta.Chromosome) string {
	h := blake3.New()
	var nul [1]byte
	for _, c := range refChroms {
		h.WriteString(c.Name)
		h.Write(nul[:])
		h.Write(c.Sequence)
		h.Write(nul[:])
	}
	return fmt.Sprintf("blake3:%x", h.Sum(nil))
}

// Build constructs a Delta for queryChroms against refChroms using alignment
// blocks (target = reference, query = the genome being encoded). Only +-strand
// blocks become copy ops; X/I operations, unaligned query regions and -strand
// blocks become literals. The result is always a correct round-trip; compression
// improves as more sequence is expressed as copy ops.
func Build(queryAssembly, refAssembly string, refChroms, queryChroms []fasta.Chromosome, blocks []aligner.Block) *Delta {
	refMap := chromMap(refChroms)

	// Group +-strand blocks by query chromosome.
	byQuery := map[string][]aligner.Block{}
	for _, b := range blocks {
		if b.Strand != "+" || b.CIGAR == "" {
			continue
		}
		if _, ok := refMap[b.TargetName]; !ok {
			continue
		}
		byQuery[b.QueryName] = append(byQuery[b.QueryName], b)
	}

	d := &Delta{
		Version:       1,
		Assembly:      queryAssembly,
		Reference:     refAssembly,
		ReferenceHash: ReferenceHash(refChroms),
		CreatedAt:     time.Now().UTC(),
	}

	for _, qc := range queryChroms {
		cd := buildChrom(qc, byQuery[qc.Name], refMap)
		d.Chromosomes = append(d.Chromosomes, cd)
		d.TotalBases += len(qc.Sequence)
		for _, op := range cd.Ops {
			if op.Type == OpLiteral {
				d.LiteralBases += len(op.Bytes)
			}
		}
	}
	return d
}

func buildChrom(qc fasta.Chromosome, blocks []aligner.Block, refMap map[string][]byte) ChromDelta {
	seq := qc.Sequence
	cd := ChromDelta{
		Name:   qc.Name,
		Length: len(seq),
		Hash:   "blake3:" + store.HashBytes(seq),
	}

	// Greedily select non-overlapping blocks (by query coords), longest first so
	// a long alignment wins over a short overlapping one, then walk in query order.
	selected := selectLongestNonOverlapping(blocks, len(seq))

	var b stringBuilderOps
	qpos := 0
	for _, blk := range selected {
		if blk.QueryStart < qpos {
			continue
		}
		if blk.QueryStart > qpos {
			b.literal(seq[qpos:blk.QueryStart])
		}
		qpos = walkBlock(&b, blk, seq, refMap)
	}
	if qpos < len(seq) {
		b.literal(seq[qpos:])
	}
	cd.Ops = b.ops
	return cd
}

// selectLongestNonOverlapping filters valid blocks, greedily picks longest
// query-span blocks that do not overlap any already-selected block, and returns
// the winners sorted ascending by QueryStart.
func selectLongestNonOverlapping(blocks []aligner.Block, seqLen int) []aligner.Block {
	valid := make([]aligner.Block, 0, len(blocks))
	for _, blk := range blocks {
		if blk.QueryStart < 0 || blk.TargetStart < 0 || blk.QueryEnd <= blk.QueryStart || blk.QueryEnd > seqLen {
			continue
		}
		valid = append(valid, blk)
	}
	// Sort descending by query length (tie-break by earlier QueryStart).
	for i := 1; i < len(valid); i++ {
		for j := i; j > 0; j-- {
			li := valid[j-1].QueryEnd - valid[j-1].QueryStart
			lj := valid[j].QueryEnd - valid[j].QueryStart
			if li < lj || (li == lj && valid[j-1].QueryStart > valid[j].QueryStart) {
				valid[j-1], valid[j] = valid[j], valid[j-1]
			} else {
				break
			}
		}
	}
	var chosen []aligner.Block
	for _, blk := range valid {
		overlap := false
		for _, c := range chosen {
			if blk.QueryStart < c.QueryEnd && c.QueryStart < blk.QueryEnd {
				overlap = true
				break
			}
		}
		if !overlap {
			chosen = append(chosen, blk)
		}
	}
	sortBlocksByQueryStart(chosen)
	return chosen
}

// walkBlock translates one +-strand alignment block's CIGAR into copy/literal
// ops and returns the final query offset consumed.
func walkBlock(b *stringBuilderOps, blk aligner.Block, seq []byte, refMap map[string][]byte) int {
	ref := refMap[blk.TargetName]
	tpos := blk.TargetStart
	qp := blk.QueryStart
	for _, op := range aligner.ParseCIGAR(blk.CIGAR) {
		if op.Len <= 0 {
			continue
		}
		switch op.Op {
		case '=':
			if qp+op.Len > len(seq) {
				break
			}
			end := tpos + op.Len
			if tpos >= 0 && end <= len(ref) {
				b.copy(blk.TargetName, tpos, end)
			} else {
				b.literal(seq[qp : qp+op.Len])
			}
			tpos += op.Len
			qp += op.Len
		case 'M':
			// 'M' in SAM/PAF CIGAR is alignment match (may contain SNPs):
			// compare base-by-base so identical runs copy and mismatches emit literals.
			if qp+op.Len > len(seq) {
				break
			}
			if tpos < 0 || tpos+op.Len > len(ref) {
				b.literal(seq[qp : qp+op.Len])
				tpos += op.Len
				qp += op.Len
				continue
			}
			runStart := 0
			matching := ref[tpos] == seq[qp]
			for k := 1; k <= op.Len; k++ {
				same := k < op.Len && ref[tpos+k] == seq[qp+k]
				if k == op.Len || same != matching {
					if matching {
						b.copy(blk.TargetName, tpos+runStart, tpos+k)
					} else {
						b.literal(seq[qp+runStart : qp+k])
					}
					runStart = k
					matching = same
				}
			}
			tpos += op.Len
			qp += op.Len
		case 'X':
			if qp+op.Len > len(seq) {
				break
			}
			b.literal(seq[qp : qp+op.Len])
			tpos += op.Len
			qp += op.Len
		case 'I':
			if qp+op.Len > len(seq) {
				break
			}
			b.literal(seq[qp : qp+op.Len])
			qp += op.Len
		case 'S':
			// PAF QueryStart..QueryEnd excludes soft-clips; do not advance qp
			// past the aligned span (unaligned flanks are emitted by buildChrom).
		case 'D', 'N':
			tpos += op.Len
		case 'H':
			// hard clip: no query/ref consumption
		}
	}
	return qp
}

// Apply reconstructs the query genome from a Delta and the reference chromosomes.
// It verifies each chromosome's hash and returns an error on mismatch.
func Apply(d *Delta, refChroms []fasta.Chromosome) ([]fasta.Chromosome, error) {
	refMap := chromMap(refChroms)
	if got := ReferenceHash(refChroms); got != d.ReferenceHash {
		return nil, fmt.Errorf("reference mismatch: delta built against %s, got %s", d.ReferenceHash, got)
	}

	const maxPreallocBytes = 16 << 20
	out := make([]fasta.Chromosome, 0, len(d.Chromosomes))
	for _, cd := range d.Chromosomes {
		if cd.Length < 0 {
			return nil, fmt.Errorf("chrom %s: invalid negative length %d", cd.Name, cd.Length)
		}
		seq := make([]byte, 0, min(cd.Length, maxPreallocBytes))
		for _, op := range cd.Ops {
			switch op.Type {
			case OpCopy:
				ref, ok := refMap[op.RefChrom]
				if !ok {
					return nil, fmt.Errorf("chrom %s: copy from unknown reference chromosome %q", cd.Name, op.RefChrom)
				}
				if op.RefStart < 0 || op.RefEnd > len(ref) || op.RefStart > op.RefEnd {
					return nil, fmt.Errorf("chrom %s: copy range [%d:%d] out of bounds for %s (len %d)",
						cd.Name, op.RefStart, op.RefEnd, op.RefChrom, len(ref))
				}
				seq = append(seq, ref[op.RefStart:op.RefEnd]...)
			case OpLiteral:
				seq = append(seq, op.Bytes...)
			default:
				return nil, fmt.Errorf("chrom %s: unknown op type %q", cd.Name, op.Type)
			}
		}
		if got := "blake3:" + store.HashBytes(seq); got != cd.Hash {
			return nil, fmt.Errorf("chrom %s: reconstruction hash mismatch (got %s, want %s)", cd.Name, got, cd.Hash)
		}
		out = append(out, fasta.Chromosome{Name: cd.Name, Sequence: seq})
	}
	return out, nil
}

// Write serialises the delta to disk in the compact binary format.
func (d *Delta) Write(path string) error { return d.WriteBinary(path) }

// Read loads a delta from disk, auto-detecting the binary ("GHD1") or JSON form.
func Read(path string) (*Delta, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	hdr := make([]byte, 4)
	n, _ := io.ReadFull(f, hdr)
	f.Close()
	if n == 4 && string(hdr) == string(magic) {
		return ReadBinary(path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var d Delta
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, fmt.Errorf("delta is neither GHD1 binary nor valid JSON: %w", err)
	}
	return &d, nil
}

// WriteJSON serialises the delta to an indented JSON file (debug/inspection).
func (d *Delta) WriteJSON(path string) error {
	data, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// ── helpers ───────────────────────────────────────────────────────────────────

func chromMap(chroms []fasta.Chromosome) map[string][]byte {
	m := make(map[string][]byte, len(chroms))
	for _, c := range chroms {
		m[c.Name] = c.Sequence
	}
	return m
}

func sortBlocksByQueryStart(blocks []aligner.Block) {
	// insertion-free simple sort (small N per chromosome typically)
	for i := 1; i < len(blocks); i++ {
		for j := i; j > 0 && blocks[j-1].QueryStart > blocks[j].QueryStart; j-- {
			blocks[j-1], blocks[j] = blocks[j], blocks[j-1]
		}
	}
}

// stringBuilderOps accumulates ops, merging adjacent literals and adjacent
// contiguous copies from the same reference chromosome to keep the op list small.
type stringBuilderOps struct {
	ops []Op
}

func (b *stringBuilderOps) literal(p []byte) {
	if len(p) == 0 {
		return
	}
	if n := len(b.ops); n > 0 && b.ops[n-1].Type == OpLiteral {
		b.ops[n-1].Bytes = append(b.ops[n-1].Bytes, p...)
		return
	}
	cp := make([]byte, len(p))
	copy(cp, p)
	b.ops = append(b.ops, Op{Type: OpLiteral, Bytes: cp})
}

func (b *stringBuilderOps) copy(refChrom string, start, end int) {
	if start >= end {
		return
	}
	if n := len(b.ops); n > 0 {
		last := &b.ops[n-1]
		if last.Type == OpCopy && last.RefChrom == refChrom && last.RefEnd == start {
			last.RefEnd = end
			return
		}
	}
	b.ops = append(b.ops, Op{Type: OpCopy, RefChrom: refChrom, RefStart: start, RefEnd: end})
}
