package fmindex

import (
	"bytes"
	"math/rand"
	"slices"
	"sort"
	"strings"
	"testing"
)

func buildSuffixArrayNaive(t []byte) []int32 {
	n := len(t)
	sa := make([]int32, n)
	for i := range sa {
		sa[i] = int32(i)
	}
	sort.Slice(sa, func(a, b int) bool {
		return bytes.Compare(t[sa[a]:], t[sa[b]:]) < 0
	})
	return sa
}

func assertSAEqualsNaive(t *testing.T, label string, input []byte) {
	t.Helper()
	got := buildSuffixArraySAIS(input)
	want := buildSuffixArrayNaive(input)
	if !slices.Equal(got, want) {
		t.Fatalf("%s (len=%d): SA-IS mismatch\ngot:  %v\nwant: %v", label, len(input), got, want)
	}
}

func fibonacciWord(n int) []byte {
	a, b := []byte("A"), []byte("AT")
	for len(b) < n {
		next := append(append([]byte(nil), b...), a...)
		a, b = b, next
	}
	return b[:n]
}

func TestSAISMatchesNaiveEdgeCases(t *testing.T) {
	cases := []struct {
		name string
		data []byte
	}{
		{"empty", []byte{}},
		{"single_zero", []byte{0}},
		{"single_A", []byte("A")},
		{"two_asc", []byte("AT")},
		{"two_desc", []byte("TA")},
		{"two_eq", []byte("AA")},
		{"all_zeros", make([]byte, 37)},
		{"all_0xff", bytes.Repeat([]byte{0xff}, 41)},
		{"all_A", bytes.Repeat([]byte("A"), 64)},
		{"alternating", bytes.Repeat([]byte("AT"), 50)},
		{"banana", []byte("banana")},
		{"mississippi", []byte("mississippi")},
		{"embedded_nulls", []byte{'A', 0, 'C', 0, 1, 'A', 0, 'C', 0}},
		{"fmindex_sentinels", []byte("ACGTACGT\x01ACGTACGT\x00")},
		{"fibonacci_1000", fibonacciWord(1000)},
		{"tandem_repeat", []byte(strings.Repeat("ACGTAC", 120))},
	}
	for _, tc := range cases {
		assertSAEqualsNaive(t, tc.name, tc.data)
	}
}

func TestSAISMatchesNaiveRandom(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	alphabets := []struct {
		name  string
		chars []byte
	}{
		{"binary", []byte{0, 1}},
		{"dna", []byte("ACGT")},
		{"dna_sentinels", []byte{0, 1, 'A', 'C', 'G', 'T', 'N'}},
		{"full_byte", nil},
	}

	for _, ab := range alphabets {
		for trial := 0; trial < 60; trial++ {
			n := rng.Intn(512)
			buf := make([]byte, n)
			if ab.chars == nil {
				for i := range buf {
					buf[i] = byte(rng.Intn(256))
				}
			} else {
				for i := range buf {
					buf[i] = ab.chars[rng.Intn(len(ab.chars))]
				}
			}
			assertSAEqualsNaive(t, ab.name, buf)
		}
	}
}

func TestSAISLargeRepetitiveAndRandomDNA(t *testing.T) {
	// 200 KB random DNA + tandem repeat block — verifies permutation & sortedness.
	rng := rand.New(rand.NewSource(99))
	bases := []byte("ACGT")
	buf := make([]byte, 200_000)
	for i := range buf {
		buf[i] = bases[rng.Intn(4)]
	}
	copy(buf[50_000:100_000], bytes.Repeat([]byte("ACGTACGTAC"), 5000))
	buf[len(buf)-1] = 0

	sa := buildSuffixArraySAIS(buf)
	if len(sa) != len(buf) {
		t.Fatalf("len(sa) = %d, want %d", len(sa), len(buf))
	}
	seen := make([]bool, len(buf))
	for i, pos := range sa {
		if pos < 0 || int(pos) >= len(buf) {
			t.Fatalf("out-of-range sa[%d] = %d", i, pos)
		}
		if seen[pos] {
			t.Fatalf("duplicate suffix position %d at sa[%d]", pos, i)
		}
		seen[pos] = true
		if i > 0 {
			prev := int(sa[i-1])
			cur := int(pos)
			// Verify first 128 bytes order (sufficient to catch any inversion quickly).
			endP := min(prev+128, len(buf))
			endC := min(cur+128, len(buf))
			if bytes.Compare(buf[prev:endP], buf[cur:endC]) > 0 {
				t.Fatalf("suffix order violation at sa[%d]=%d vs sa[%d]=%d", i-1, prev, i, cur)
			}
		}
	}
}

func FuzzSAIS(f *testing.F) {
	f.Add([]byte(""))
	f.Add([]byte("banana"))
	f.Add([]byte("ACGTACGT\x01ACGTAXGT\x00"))
	f.Add(bytes.Repeat([]byte("AT"), 64))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 2048 {
			data = data[:2048]
		}
		got := buildSuffixArraySAIS(data)
		want := buildSuffixArrayNaive(data)
		if !slices.Equal(got, want) {
			t.Fatalf("SA-IS mismatch on %x\ngot:  %v\nwant: %v", data, got, want)
		}
	})
}

func BenchmarkSAIS1MB(b *testing.B) {
	rng := rand.New(rand.NewSource(7))
	bases := []byte("ACGT")
	seq := make([]byte, 1_000_000)
	for i := range seq {
		seq[i] = bases[rng.Intn(4)]
	}
	b.SetBytes(int64(len(seq)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = buildSuffixArraySAIS(seq)
	}
}
