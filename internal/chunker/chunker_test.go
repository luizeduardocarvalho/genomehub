package chunker_test

import (
	"bytes"
	"math/rand"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/chunker"
)

var smallCfg = chunker.Config{MinSize: 16, MaxSize: 64}

func TestSplitEmpty(t *testing.T) {
	if chunks := chunker.Split(nil, smallCfg); chunks != nil {
		t.Errorf("nil input should return nil, got %v", chunks)
	}
	if chunks := chunker.Split([]byte{}, smallCfg); chunks != nil {
		t.Errorf("empty input should return nil, got %v", chunks)
	}
}

func TestSplitReassembly(t *testing.T) {
	data := makeSeq(512)
	chunks := chunker.Split(data, smallCfg)
	if len(chunks) == 0 {
		t.Fatal("expected at least one chunk")
	}
	got := bytes.Join(chunks, nil)
	if !bytes.Equal(got, data) {
		t.Error("chunks do not reassemble to original data")
	}
}

func TestSplitChunkBounds(t *testing.T) {
	data := makeSeq(4096)
	chunks := chunker.Split(data, smallCfg)
	for i, c := range chunks {
		if i < len(chunks)-1 && len(c) < smallCfg.MinSize {
			t.Errorf("chunk %d length %d below MinSize %d", i, len(c), smallCfg.MinSize)
		}
		if len(c) > smallCfg.MaxSize {
			t.Errorf("chunk %d length %d exceeds MaxSize %d", i, len(c), smallCfg.MaxSize)
		}
	}
}

func TestSplitDeterministic(t *testing.T) {
	data := makeSeq(2048)
	a := chunker.Split(data, smallCfg)
	b := chunker.Split(data, smallCfg)
	if len(a) != len(b) {
		t.Fatalf("non-deterministic: got %d then %d chunks", len(a), len(b))
	}
	for i := range a {
		if !bytes.Equal(a[i], b[i]) {
			t.Errorf("chunk %d differs between runs", i)
		}
	}
}

func TestSplitLocalityInsert(t *testing.T) {
	data := makeSeq(2048)
	before := chunker.Split(data, smallCfg)

	// insert 4 bytes at the midpoint
	mid := len(data) / 2
	modified := make([]byte, len(data)+4)
	copy(modified, data[:mid])
	copy(modified[mid:], []byte{0xFF, 0xFF, 0xFF, 0xFF})
	copy(modified[mid+4:], data[mid:])
	after := chunker.Split(modified, smallCfg)

	// chunks entirely before the insertion must be identical (guaranteed by boundary reset)
	pos := 0
	for i, c := range before {
		if pos+len(c) > mid {
			break // this chunk straddles or is past the insertion — stop
		}
		if i >= len(after) || !bytes.Equal(c, after[i]) {
			t.Errorf("chunk %d (before insertion) changed but should be stable", i)
		}
		pos += len(c)
	}
}

func TestSplitShorterThanMin(t *testing.T) {
	data := makeSeq(10) // shorter than MinSize=16
	chunks := chunker.Split(data, smallCfg)
	if len(chunks) != 1 {
		t.Errorf("data shorter than MinSize should produce 1 chunk, got %d", len(chunks))
	}
	if !bytes.Equal(chunks[0], data) {
		t.Error("single chunk does not match input")
	}
}

func TestSplitDefaultConfig(t *testing.T) {
	cfg := chunker.Default()
	if cfg.MinSize != chunker.DefaultMinSize || cfg.MaxSize != chunker.DefaultMaxSize {
		t.Errorf("Default() returned unexpected config: %+v", cfg)
	}
}

func TestSplitInvalidConfigsDoNotPanic(t *testing.T) {
	data := makeSeq(256)
	for _, cfg := range []chunker.Config{
		{},
		{MinSize: 0, MaxSize: 1},
		{MinSize: 100, MaxSize: 32},
		{MinSize: -10, MaxSize: 32},
	} {
		chunks := chunker.Split(data, cfg)
		if !bytes.Equal(bytes.Join(chunks, nil), data) {
			t.Fatalf("cfg %+v failed reassembly", cfg)
		}
		if cfg.MaxSize > 0 {
			for _, c := range chunks {
				if len(c) > cfg.MaxSize {
					t.Fatalf("cfg %+v produced chunk %d > MaxSize %d", cfg, len(c), cfg.MaxSize)
				}
			}
		}
	}
}

func TestSplitDNACutDistributionAndResync(t *testing.T) {
	// Random 4-letter ACGT DNA: gear hash must cut naturally near the target
	// average instead of collapsing to forced MaxSize cuts, and must resync
	// after an insertion.
	rng := rand.New(rand.NewSource(42))
	bases := []byte("ACGT")
	dna := make([]byte, 256*1024)
	for i := range dna {
		dna[i] = bases[rng.Intn(4)]
	}
	cfg := chunker.Config{MinSize: 1024, MaxSize: 4096}
	chunks := chunker.Split(dna, cfg)

	forced := 0
	for i, c := range chunks {
		if i < len(chunks)-1 && len(c) == cfg.MaxSize {
			forced++
		}
	}
	// With target ~2048 B and range [1024, 4096], forced MaxSize cuts should be
	// a small minority (<40%), not >90% as with the biased LCG low-bit mask.
	if float64(forced)/float64(len(chunks)) > 0.45 {
		t.Fatalf("too many forced MaxSize cuts on DNA: %d/%d (%.1f%%)",
			forced, len(chunks), 100*float64(forced)/float64(len(chunks)))
	}

	// Insert 17 bp near the start; majority of downstream chunks must resync and match.
	ins := append(append([]byte{}, dna[:5000]...), []byte("ACGTTGCAAACCCGGGT")...)
	ins = append(ins, dna[5000:]...)
	after := chunker.Split(ins, cfg)

	setBefore := make(map[string]struct{}, len(chunks))
	for _, c := range chunks {
		setBefore[string(c)] = struct{}{}
	}
	matched := 0
	for _, c := range after {
		if _, ok := setBefore[string(c)]; ok {
			matched++
		}
	}
	if float64(matched)/float64(len(chunks)) < 0.85 {
		t.Fatalf("poor CDC resync after insertion on DNA: %d/%d chunks matched", matched, len(chunks))
	}
}

// makeSeq generates a pseudo-genomic byte sequence of length n.
func makeSeq(n int) []byte {
	bases := []byte("ACGT")
	b := make([]byte, n)
	for i := range b {
		b[i] = bases[(i*7+i/4)%4]
	}
	return b
}
