package index_test

import (
	"strings"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/index"
)

func TestIndexRemoveGenomeExactMatchAndNonDestructiveRebuild(t *testing.T) {
	idx, err := index.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()

	h := strings.Repeat("a", 64)
	// Put with "blake3:" prefix must normalize identically to raw hex.
	if err := idx.Put("blake3:"+h, 100, "A"); err != nil {
		t.Fatal(err)
	}
	if err := idx.Put(h, 100, "org:A"); err != nil {
		t.Fatal(err)
	}

	// Removing "A" must NOT remove "org:A".
	if err := idx.RemoveGenome("A"); err != nil {
		t.Fatal(err)
	}
	refs, err := idx.ReferencedBy("blake3:" + h)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 1 || refs[0] != "org:A" {
		t.Fatalf("ReferencedBy after RemoveGenome(A) = %v, want [org:A]", refs)
	}

	// Rebuild with a nonexistent manifest must fail WITHOUT wiping existing index.
	if err := idx.Rebuild([]string{"/nonexistent/bad.manifest.json"}); err == nil {
		t.Fatal("expected Rebuild error for missing manifest")
	}
	rc, err := idx.RefCount(h)
	if err != nil || rc != 1 {
		t.Fatalf("failed Rebuild wiped index: rc=%d err=%v, want 1", rc, err)
	}
}
