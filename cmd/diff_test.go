package cmd

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

func TestComputeManifestDiffAndCLI(t *testing.T) {
	segShared1 := []byte(strings.Repeat("A", 1000))
	segShared2 := []byte(strings.Repeat("C", 500))
	segOnlyA := []byte(strings.Repeat("G", 400))
	segNewB := []byte(strings.Repeat("T", 600))
	segAdded := []byte(strings.Repeat("ACGT", 100))

	hS1 := "blake3:" + store.HashBytes(segShared1)
	hS2 := "blake3:" + store.HashBytes(segShared2)
	hA := "blake3:" + store.HashBytes(segOnlyA)
	hB := "blake3:" + store.HashBytes(segNewB)
	hAdd := "blake3:" + store.HashBytes(segAdded)

	ma := &manifest.Manifest{
		Version:  1,
		Assembly: "Moss_v1",
		Chromosomes: []manifest.Chromosome{
			{
				Name:   "chr1",
				Length: 1000,
				Hash:   hS1,
				Segments: []manifest.Segment{
					{Hash: hS1, Length: 1000},
				},
			},
			{
				Name:   "chr2",
				Length: 900,
				Hash:   "blake3:chr2_v1",
				Segments: []manifest.Segment{
					{Hash: hS2, Length: 500},
					{Hash: hA, Length: 400},
				},
			},
			{
				Name:   "chrOld",
				Length: 400,
				Hash:   hA,
				Segments: []manifest.Segment{
					{Hash: hA, Length: 400},
				},
			},
		},
	}

	mb := &manifest.Manifest{
		Version:  1,
		Assembly: "Moss_v2",
		Chromosomes: []manifest.Chromosome{
			{
				Name:   "chr1",
				Length: 1000,
				Hash:   hS1,
				Segments: []manifest.Segment{
					{Hash: hS1, Length: 1000},
				},
			},
			{
				Name:   "chr2",
				Length: 1100,
				Hash:   "blake3:chr2_v2",
				Segments: []manifest.Segment{
					{Hash: hS2, Length: 500},
					{Hash: hB, Length: 600},
				},
			},
			{
				Name:   "chrNew",
				Length: 400,
				Hash:   hAdd,
				Segments: []manifest.Segment{
					{Hash: hAdd, Length: 400},
				},
			},
		},
	}

	d := computeManifestDiff(ma, mb)
	if d.TotalBasesA != 2300 || d.TotalBasesB != 2500 || d.BaseDelta != 200 {
		t.Fatalf("unexpected base totals: A=%d B=%d delta=%d", d.TotalBasesA, d.TotalBasesB, d.BaseDelta)
	}
	if d.SharedSegs != 2 || d.NewSegsInB != 2 || d.DroppedSegsFromA != 1 {
		t.Fatalf("unexpected segment counts: shared=%d new=%d dropped=%d", d.SharedSegs, d.NewSegsInB, d.DroppedSegsFromA)
	}
	// Shared bytes = 1000 + 500 = 1500; Upgrade wire bytes = 600 + 400 = 1000; 1500/2500 = 60.0%.
	if d.SharedBytes != 1500 || d.UpgradeWireBytes != 1000 || d.DroppedBytes != 400 {
		t.Fatalf("unexpected bytes: shared=%d upgrade=%d dropped=%d", d.SharedBytes, d.UpgradeWireBytes, d.DroppedBytes)
	}
	if d.SharedPctOfB < 59.9 || d.SharedPctOfB > 60.1 {
		t.Fatalf("shared pct = %.2f, want 60.0", d.SharedPctOfB)
	}
	if d.UnchangedChroms != 1 || d.ModifiedChroms != 1 || d.AddedChroms != 1 || d.RemovedChroms != 1 {
		t.Fatalf("unexpected chrom summary: unchanged=%d mod=%d add=%d rem=%d",
			d.UnchangedChroms, d.ModifiedChroms, d.AddedChroms, d.RemovedChroms)
	}

	var buf bytes.Buffer
	writeManifestDiffText(&buf, d)
	text := buf.String()
	for _, want := range []string{"diff Moss_v1 → Moss_v2", "60.0%", "chr1", "chr2", "chrNew", "chrOld"} {
		if !strings.Contains(text, want) {
			t.Fatalf("diff text missing %q:\n%s", want, text)
		}
	}

	// Verify end-to-end CLI invocation reading from files (text + JSON).
	dir := t.TempDir()
	pa := filepath.Join(dir, "a.manifest.json")
	pb := filepath.Join(dir, "b.manifest.json")
	if err := ma.Write(pa); err != nil {
		t.Fatal(err)
	}
	if err := mb.Write(pb); err != nil {
		t.Fatal(err)
	}

	origJSON := diffJSON
	defer func() { diffJSON = origJSON }()
	diffJSON = false
	if err := runDiff(nil, []string{pa, pb}); err != nil {
		t.Fatalf("runDiff(text) failed: %v", err)
	}
	diffJSON = true
	if err := runDiff(nil, []string{pa, pb}); err != nil {
		t.Fatalf("runDiff(json) failed: %v", err)
	}
}
