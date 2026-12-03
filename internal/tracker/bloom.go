package tracker

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"strings"

	"github.com/zeebo/blake3"
)

const (
	// MaxBloomBits caps an incoming Bloom filter to 4 MiB (33,554,432 bits),
	// enough for > 3M segments at ~1% false-positive rate while bounding memory.
	MaxBloomBits uint64 = 32 * 1024 * 1024
	// MaxBloomK bounds probe count per lookup to prevent CPU amplification.
	MaxBloomK uint8 = 16
)

// BloomPayload is the compact JSON wire representation of a node's held-segment
// Bloom filter in POST /announce.
type BloomPayload struct {
	Bits  string `json:"bits"`            // standard base64-encoded bitset
	M     uint64 `json:"m"`               // number of bits in the filter
	K     uint8  `json:"k"`               // number of hash probes per item
	Count int    `json:"count,omitempty"` // number of segments inserted
}

// BloomFilter is a compact probabilistic set of content-addressed segment hashes.
// It guarantees zero false negatives and a bounded false-positive rate.
type BloomFilter struct {
	m     uint64
	k     uint8
	bits  []byte
	count int
}

// NewBloom creates a BloomFilter sized for expectedItems at target false-positive
// rate fpRate (e.g. 0.01 for 1%).
func NewBloom(expectedItems int, fpRate float64) *BloomFilter {
	if expectedItems < 1 {
		expectedItems = 1
	}
	if fpRate <= 0 || fpRate >= 1 {
		fpRate = 0.01
	}
	ln2 := math.Ln2
	mFloat := math.Ceil(-float64(expectedItems) * math.Log(fpRate) / (ln2 * ln2))
	m := uint64(mFloat)
	if m < 64 {
		m = 64
	}
	if m > MaxBloomBits {
		m = MaxBloomBits
	}
	// Round up to a whole byte boundary.
	m = ((m + 7) / 8) * 8

	kFloat := math.Round((float64(m) / float64(expectedItems)) * ln2)
	k := int(kFloat)
	if k < 1 {
		k = 1
	}
	if k > int(MaxBloomK) {
		k = int(MaxBloomK)
	}
	return &BloomFilter{
		m:    m,
		k:    uint8(k),
		bits: make([]byte, m/8),
	}
}

func bloomProbes(hash string) (uint64, uint64) {
	norm := strings.TrimPrefix(hash, "blake3:")
	sum := blake3.Sum256([]byte(norm))
	h1 := binary.LittleEndian.Uint64(sum[0:8])
	h2 := binary.LittleEndian.Uint64(sum[8:16]) | 1 // odd stride avoids degenerate cycles
	return h1, h2
}

// Add inserts hash into the Bloom filter.
func (b *BloomFilter) Add(hash string) {
	h1, h2 := bloomProbes(hash)
	for i := uint64(0); i < uint64(b.k); i++ {
		idx := (h1 + i*h2) % b.m
		b.bits[idx/8] |= 1 << (idx % 8)
	}
	b.count++
}

// MayContain reports whether hash may be in the filter (false positives are
// possible at the configured rate; false negatives are impossible).
func (b *BloomFilter) MayContain(hash string) bool {
	if b == nil || b.m == 0 || len(b.bits) == 0 {
		return false
	}
	h1, h2 := bloomProbes(hash)
	for i := uint64(0); i < uint64(b.k); i++ {
		idx := (h1 + i*h2) % b.m
		if b.bits[idx/8]&(1<<(idx%8)) == 0 {
			return false
		}
	}
	return true
}

// Encode serializes the Bloom filter into its compact JSON payload.
func (b *BloomFilter) Encode() BloomPayload {
	return BloomPayload{
		Bits:  base64.StdEncoding.EncodeToString(b.bits),
		M:     b.m,
		K:     b.k,
		Count: b.count,
	}
}

// DecodeBloom validates and decodes a wire BloomPayload into a BloomFilter.
func DecodeBloom(p *BloomPayload) (*BloomFilter, error) {
	if p == nil {
		return nil, nil
	}
	if p.M < 8 || p.M > MaxBloomBits {
		return nil, fmt.Errorf("bloom m=%d out of range [8, %d]", p.M, MaxBloomBits)
	}
	if p.K < 1 || p.K > MaxBloomK {
		return nil, fmt.Errorf("bloom k=%d out of range [1, %d]", p.K, MaxBloomK)
	}
	if p.Count < 0 {
		return nil, fmt.Errorf("bloom count=%d must be non-negative", p.Count)
	}
	raw, err := base64.StdEncoding.DecodeString(p.Bits)
	if err != nil {
		return nil, fmt.Errorf("decode bloom bits: %w", err)
	}
	wantBytes := int((p.M + 7) / 8)
	if len(raw) != wantBytes {
		return nil, fmt.Errorf("bloom bits length %d does not match m=%d (want %d bytes)", len(raw), p.M, wantBytes)
	}
	return &BloomFilter{
		m:     p.M,
		k:     p.K,
		bits:  raw,
		count: p.Count,
	}, nil
}

// AnnounceDigest computes the signed content digest for an announce/leave body.
// When bloom is nil, it returns HashesDigest(hashes) verbatim for 100% backward
// compatibility with existing signed nodes.
func AnnounceDigest(hashes []string, bloom *BloomPayload) string {
	hd := HashesDigest(hashes)
	if bloom == nil {
		return hd
	}
	h := blake3.New()
	fmt.Fprintf(h, "hashes:%s\x00bloom:%d:%d:%d:%s", hd, bloom.M, bloom.K, bloom.Count, bloom.Bits)
	return hex.EncodeToString(h.Sum(nil))
}
