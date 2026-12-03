package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
)

func TestVizSavingsReport10Genomes(t *testing.T) {
	dir := t.TempDir()
	// Simulate 10 related assemblies (25 MB each = 250 MB naive) sharing 90% core segments.
	var paths []string
	for i := 0; i < 10; i++ {
		m := manifest.Manifest{
			Version:  1,
			Assembly: "Strain_" + string(rune('A'+i)),
			Chromosomes: []manifest.Chromosome{{
				Name:   "chr1",
				Length: 25 * 1024 * 1024,
				Segments: []manifest.Segment{
					{Hash: "blake3:core0001", Length: 22 * 1024 * 1024},
					{Hash: "blake3:uniq_" + string(rune('a'+i)), Length: 3 * 1024 * 1024},
				},
			}},
		}
		p := filepath.Join(dir, m.Assembly+".manifest.json")
		if err := m.Write(p); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}

	rep, err := buildVizReportFromManifests(paths, 10*1024*1024) // 10 MB cap
	if err != nil {
		t.Fatalf("buildVizReportFromManifests failed: %v", err)
	}
	if rep.GenomeCount != 10 {
		t.Fatalf("GenomeCount = %d, want 10", rep.GenomeCount)
	}
	wantNaive := int64(250 * 1024 * 1024)
	wantStored := int64((22 + 30) * 1024 * 1024) // 22 MB core + 10*3 MB unique = 52 MB
	if rep.NaiveFASTABytes != wantNaive || rep.StoredBytes != wantStored {
		t.Fatalf("got naive=%d stored=%d, want naive=%d stored=%d", rep.NaiveFASTABytes, rep.StoredBytes, wantNaive, wantStored)
	}
	if rep.StorageSavedPct < 78 || rep.StorageSavedPct > 80 {
		t.Fatalf("StorageSavedPct = %.2f, want ~79.2%%", rep.StorageSavedPct)
	}
	if rep.StreamPeakLaptopBytes != 10*1024*1024 {
		t.Fatalf("StreamPeakLaptopBytes = %d, want 10 MiB cap", rep.StreamPeakLaptopBytes)
	}

	// Markdown export
	var md bytes.Buffer
	writeVizMarkdown(&md, rep)
	if !strings.Contains(md.String(), "Naive") || !strings.Contains(md.String(), "BLAST DB") {
		t.Fatalf("markdown report missing expected rows:\n%s", md.String())
	}

	// JSON export
	var js bytes.Buffer
	if err := writeVizJSON(&js, rep); err != nil {
		t.Fatal(err)
	}
	var decoded vizReport
	if err := json.Unmarshal(js.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid JSON output: %v", err)
	}
	if decoded.StoredBytes != wantStored {
		t.Fatalf("decoded StoredBytes = %d, want %d", decoded.StoredBytes, wantStored)
	}

	// SVG export
	svgPath := filepath.Join(dir, "savings.svg")
	if err := writeVizSVGFile(svgPath, rep); err != nil {
		t.Fatal(err)
	}
	svgBytes, err := os.ReadFile(svgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(svgBytes), "<svg ") || !strings.Contains(string(svgBytes), "GenomeHub") {
		t.Fatalf("unexpected SVG content")
	}
}
