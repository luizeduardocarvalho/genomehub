package sketch

import (
	"math"
	"testing"
)

func TestJaccardSmallUnequalSketchesAndKmerMismatch(t *testing.T) {
	a := Sketch{Kmer: 21, Size: 100, Hashes: []uint64{1, 2, 3}}
	b := Sketch{Kmer: 21, Size: 100, Hashes: []uint64{1, 2, 4}}
	if got := Jaccard(a, b); math.Abs(got-0.5) > 1e-9 {
		t.Fatalf("Jaccard({1,2,3}, {1,2,4}) = %v, want 0.5", got)
	}

	sub := Sketch{Kmer: 21, Size: 100, Hashes: []uint64{1, 2}}
	big := Sketch{Kmer: 21, Size: 100, Hashes: []uint64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}}
	if got := Jaccard(sub, big); math.Abs(got-0.2) > 1e-9 {
		t.Fatalf("subset Jaccard = %v, want 0.2 (not 1.0 containment)", got)
	}

	mismatch := Sketch{Kmer: 31, Size: 100, Hashes: []uint64{1, 2, 3}}
	if got := Jaccard(a, mismatch); got != 0 {
		t.Fatalf("mismatched kmer Jaccard = %v, want 0", got)
	}
	if got := Similarity(Sketch{Kmer: 0, Size: 10, Hashes: []uint64{1}}, Sketch{Kmer: 0, Size: 10, Hashes: []uint64{1}}); got != 0 {
		t.Fatalf("zero kmer Similarity = %v, want 0", got)
	}
}
