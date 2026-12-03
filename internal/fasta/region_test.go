package fasta

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseRegion(t *testing.T) {
	tests := []struct {
		spec  string
		chrom string
		start int
		end   int
	}{
		{"chr1:1-10", "chr1", 0, 10},
		{"chr1:100-200", "chr1", 99, 200},
		{"chr2:1,000-2,500", "chr2", 999, 2500},
		{"chr3:50-", "chr3", 49, -1},
		{"chr4:42", "chr4", 41, 42},
		{"chr5", "chr5", 0, -1},
		{"scaffold:1:10-20", "scaffold:1", 9, 20},
	}
	for _, tc := range tests {
		r, err := ParseRegion(tc.spec)
		if err != nil {
			t.Fatalf("ParseRegion(%q) error: %v", tc.spec, err)
		}
		if r.Chrom != tc.chrom || r.Start != tc.start || r.End != tc.end {
			t.Errorf("ParseRegion(%q) = %+v, want {%s %d %d}", tc.spec, r, tc.chrom, tc.start, tc.end)
		}
	}

	bad := []string{"", ":1-10", "chr1:0-10", "chr1:20-10", "chr1:abc-10", "chr1:1-2-3"}
	for _, s := range bad {
		if _, err := ParseRegion(s); err == nil {
			t.Errorf("ParseRegion(%q) expected error, got nil", s)
		}
	}
}

func TestReadBED(t *testing.T) {
	p := filepath.Join(t.TempDir(), "targets.bed")
	content := `# comment
track name="targets"
browser position chr1:1-100

chr1	0	10	geneA
chr2	5	15	.
chr2	20	30
`
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	regs, err := ReadBED(p)
	if err != nil {
		t.Fatalf("ReadBED failed: %v", err)
	}
	if len(regs) != 3 {
		t.Fatalf("got %d regions, want 3", len(regs))
	}
	if regs[0] != (Region{Chrom: "chr1", Start: 0, End: 10, Label: "geneA"}) {
		t.Errorf("regs[0] = %+v", regs[0])
	}
	if regs[1] != (Region{Chrom: "chr2", Start: 5, End: 15, Label: ""}) {
		t.Errorf("regs[1] = %+v", regs[1])
	}
	if regs[2] != (Region{Chrom: "chr2", Start: 20, End: 30, Label: ""}) {
		t.Errorf("regs[2] = %+v", regs[2])
	}
}

func TestOverlappingSegments(t *testing.T) {
	// Segments: [0,10), [10,25), [25,40), [40,50)
	lens := []int{10, 15, 15, 10}

	// Strictly inside segment 1: [12, 20) -> only seg 1 needed!
	fi, li, ss, se, err := OverlappingSegments(lens, 12, 20)
	if err != nil {
		t.Fatal(err)
	}
	if fi != 1 || li != 1 || ss != 2 || se != 10 {
		t.Fatalf("got (%d,%d,%d,%d), want (1,1,2,10)", fi, li, ss, se)
	}

	// Spanning boundary between seg 1 and seg 2: [22, 30) -> segs [1..2]
	fi, li, ss, se, err = OverlappingSegments(lens, 22, 30)
	if err != nil {
		t.Fatal(err)
	}
	if fi != 1 || li != 2 || ss != 12 || se != 20 {
		t.Fatalf("got (%d,%d,%d,%d), want (1,2,12,20)", fi, li, ss, se)
	}

	// Out of bounds
	if _, _, _, _, err := OverlappingSegments(lens, 45, 55); err == nil {
		t.Fatalf("expected out of bounds error")
	}
}
