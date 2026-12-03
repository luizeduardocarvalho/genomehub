package cmd

import (
	"encoding/json"
	"fmt"
	"html"
	"io"
	"os"
	"strings"

	"github.com/luizeduardocarvalho/genomehub/internal/index"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
)

var (
	vizMarkdown bool
	vizJSON     bool
	vizSVG      string
	vizCacheMax string
)

func init() {
	vizCmd.Flags().BoolVar(&vizMarkdown, "markdown", false, "output a Markdown comparison table (Naive vs. GenomeHub + BLAST disk)")
	vizCmd.Flags().BoolVar(&vizJSON, "json", false, "output structured JSON savings report")
	vizCmd.Flags().StringVar(&vizSVG, "svg", "", "write a vector SVG Naive-vs-GenomeHub comparison chart to this path")
	vizCmd.Flags().StringVar(&vizCacheMax, "cache-max", "10GB", "laptop streaming cache cap shown in the BLAST disk comparison")
}

// vizReport summarizes storage and laptop BLAST disk footprint across a set of
// genomes: naive FASTAs + makeblastdb vs. GenomeHub deduplicated store +
// deduplicated BLAST vs. bounded streaming cache.
type vizReport struct {
	Genomes                  []string `json:"genomes"`
	GenomeCount              int      `json:"genome_count"`
	NaiveFASTABytes          int64    `json:"naive_fasta_bytes"`
	NaiveBLASTDBBytes        int64    `json:"naive_blast_db_bytes"`
	NaiveTotalForBLASTBytes  int64    `json:"naive_total_for_blast_bytes"`
	StoredBytes              int64    `json:"stored_bytes"`
	DedupBLASTDBBytes        int64    `json:"dedup_blast_db_bytes"`
	GenomeHubDedupTotalBytes int64    `json:"genomehub_dedup_total_bytes"`
	StreamCacheCapBytes      int64    `json:"stream_cache_cap_bytes"`
	StreamPeakLaptopBytes    int64    `json:"stream_peak_laptop_bytes"`
	CoreBytes                int64    `json:"core_bytes"`
	PartialBytes             int64    `json:"partial_bytes"`
	UniqueBytes              int64    `json:"unique_bytes"`
	StorageSavedBytes        int64    `json:"storage_saved_bytes"`
	StorageSavedPct          float64  `json:"storage_saved_pct"`
	BLASTSavedBytes          int64    `json:"blast_saved_bytes"`
	BLASTSavedPct            float64  `json:"blast_saved_pct"`
}

// blastDBRatio estimates NCBI makeblastdb (-dbtype nucl) on-disk size: 2-bit
// packed bases (~0.25x) plus header/index tables (~0.03x) = ~0.28x FASTA bytes.
const blastDBRatio = 0.28

func buildVizReportFromManifests(paths []string, cacheCapBytes int64) (vizReport, error) {
	type segInfo struct {
		size int64
		refs map[int]struct{}
	}
	segs := map[string]*segInfo{}
	names := make([]string, 0, len(paths))
	var naiveBytes int64

	for i, p := range paths {
		m, err := manifest.Read(p)
		if err != nil {
			return vizReport{}, fmt.Errorf("read %s: %w", p, err)
		}
		name := m.Assembly
		if name == "" {
			name = p
		}
		names = append(names, name)
		for _, c := range m.Chromosomes {
			for _, seg := range c.Segments {
				sz := int64(seg.Length)
				naiveBytes += sz
				info, ok := segs[seg.Hash]
				if !ok {
					info = &segInfo{size: sz, refs: map[int]struct{}{}}
					segs[seg.Hash] = info
				}
				info.refs[i] = struct{}{}
			}
		}
	}

	n := len(paths)
	var stored, core, partial, unique int64
	for _, info := range segs {
		stored += info.size
		switch len(info.refs) {
		case n:
			core += info.size
		case 1:
			unique += info.size
		default:
			partial += info.size
		}
	}
	return finalizeVizReport(names, naiveBytes, stored, core, partial, unique, cacheCapBytes), nil
}

func buildVizReportFromIndex(s index.Stats, cacheCapBytes int64) vizReport {
	return finalizeVizReport(s.Genomes, s.NaiveBytes, s.StoredBytes, s.CoreBytes, s.PartialBytes, s.UniqueBytes, cacheCapBytes)
}

func finalizeVizReport(genomes []string, naiveBytes, storedBytes, coreBytes, partialBytes, uniqueBytes, cacheCapBytes int64) vizReport {
	naiveBLAST := int64(float64(naiveBytes) * blastDBRatio)
	naiveTotal := naiveBytes + naiveBLAST

	dedupBLAST := int64(float64(storedBytes) * blastDBRatio)
	dedupTotal := storedBytes + dedupBLAST

	streamPeak := storedBytes
	if cacheCapBytes > 0 && streamPeak > cacheCapBytes {
		streamPeak = cacheCapBytes
	}

	storageSaved := naiveBytes - storedBytes
	var storageSavedPct float64
	if naiveBytes > 0 {
		storageSavedPct = float64(storageSaved) * 100 / float64(naiveBytes)
	}

	blastSaved := naiveTotal - dedupTotal
	var blastSavedPct float64
	if naiveTotal > 0 {
		blastSavedPct = float64(blastSaved) * 100 / float64(naiveTotal)
	}

	return vizReport{
		Genomes:                  genomes,
		GenomeCount:              len(genomes),
		NaiveFASTABytes:          naiveBytes,
		NaiveBLASTDBBytes:        naiveBLAST,
		NaiveTotalForBLASTBytes:  naiveTotal,
		StoredBytes:              storedBytes,
		DedupBLASTDBBytes:        dedupBLAST,
		GenomeHubDedupTotalBytes: dedupTotal,
		StreamCacheCapBytes:      cacheCapBytes,
		StreamPeakLaptopBytes:    streamPeak,
		CoreBytes:                coreBytes,
		PartialBytes:             partialBytes,
		UniqueBytes:              uniqueBytes,
		StorageSavedBytes:        storageSaved,
		StorageSavedPct:          storageSavedPct,
		BLASTSavedBytes:          blastSaved,
		BLASTSavedPct:            blastSavedPct,
	}
}

func printBLASTComparison(w io.Writer, r vizReport) {
	if r.GenomeCount == 0 || r.NaiveFASTABytes == 0 {
		return
	}
	fmt.Fprintf(w, "  Naive vs. GenomeHub (%d genomes, including BLAST disk footprint):\n", r.GenomeCount)
	fmt.Fprintf(w, "    Naive FASTAs + BLAST DB:          %10s  (%s FASTAs + ~%s BLAST DB)\n",
		fmtBytes(r.NaiveTotalForBLASTBytes), fmtBytes(r.NaiveFASTABytes), fmtBytes(r.NaiveBLASTDBBytes))
	fmt.Fprintf(w, "    GenomeHub dedup + dedup BLAST DB: %10s  (%s store + ~%s BLAST DB, %.0f%% saved)\n",
		fmtBytes(r.GenomeHubDedupTotalBytes), fmtBytes(r.StoredBytes), fmtBytes(r.DedupBLASTDBBytes), r.BLASTSavedPct)
	if r.StreamCacheCapBytes > 0 {
		fmt.Fprintf(w, "    GenomeHub streamed (--cache-max): %10s  (peak laptop disk, cap %s)\n",
			fmtBytes(r.StreamPeakLaptopBytes), fmtBytes(r.StreamCacheCapBytes))
	}
	fmt.Fprintln(w)
}

func writeVizMarkdown(w io.Writer, r vizReport) {
	fmt.Fprintf(w, "### GenomeHub Storage & Laptop BLAST Comparison (%d genomes)\n\n", r.GenomeCount)
	fmt.Fprintf(w, "| Workflow | Sequence Data | BLAST DB (~28%%) | Total Laptop Disk | Savings vs. Naive |\n")
	fmt.Fprintf(w, "| --- | ---: | ---: | ---: | ---: |\n")
	fmt.Fprintf(w, "| **Naive** (%d separate FASTAs) | %s | %s | **%s** | — |\n",
		r.GenomeCount, fmtBytes(r.NaiveFASTABytes), fmtBytes(r.NaiveBLASTDBBytes), fmtBytes(r.NaiveTotalForBLASTBytes))
	fmt.Fprintf(w, "| **GenomeHub** (dedup store + dedup BLAST) | %s | %s | **%s** | **%.1f%%** (-%s) |\n",
		fmtBytes(r.StoredBytes), fmtBytes(r.DedupBLASTDBBytes), fmtBytes(r.GenomeHubDedupTotalBytes), r.BLASTSavedPct, fmtBytes(r.BLASTSavedBytes))
	if r.StreamCacheCapBytes > 0 {
		streamSavedPct := 0.0
		if r.NaiveTotalForBLASTBytes > 0 {
			streamSavedPct = float64(r.NaiveTotalForBLASTBytes-r.StreamPeakLaptopBytes) * 100 / float64(r.NaiveTotalForBLASTBytes)
		}
		fmt.Fprintf(w, "| **GenomeHub** (streamed `--cache-max %s`) | ≤ %s | 0 B (piped) | **≤ %s** | **%.1f%%** |\n",
			fmtBytes(r.StreamCacheCapBytes), fmtBytes(r.StreamPeakLaptopBytes), fmtBytes(r.StreamPeakLaptopBytes), streamSavedPct)
	}
}

func writeVizJSON(w io.Writer, r vizReport) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

func renderVizSVG(r vizReport) string {
	maxVal := r.NaiveTotalForBLASTBytes
	if maxVal <= 0 {
		maxVal = 1
	}
	barW := func(v int64) int {
		w := int(float64(v) / float64(maxVal) * 460)
		if v > 0 && w < 6 {
			w = 6
		}
		return w
	}

	title := fmt.Sprintf("Storage &amp; Laptop BLAST Footprint (%d Genomes)", r.GenomeCount)
	naiveW := barW(r.NaiveTotalForBLASTBytes)
	dedupW := barW(r.GenomeHubDedupTotalBytes)
	streamW := barW(r.StreamPeakLaptopBytes)

	var sb strings.Builder
	sb.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" width="760" height="230" viewBox="0 0 760 230" role="img" aria-label="GenomeHub storage comparison">` + "\n")
	sb.WriteString(`  <rect width="760" height="230" rx="12" fill="#0f172a"/>` + "\n")
	fmt.Fprintf(&sb, `  <text x="28" y="38" fill="#f8fafc" font-family="ui-sans-serif,system-ui,sans-serif" font-size="18" font-weight="700">%s</text>`+"\n", title)
	fmt.Fprintf(&sb, `  <text x="28" y="58" fill="#94a3b8" font-family="ui-sans-serif,system-ui,sans-serif" font-size="12">Deduplicated storage saves %.1f%% (%s) vs. naive FASTAs + BLAST DB</text>`+"\n",
		r.BLASTSavedPct, html.EscapeString(fmtBytes(r.BLASTSavedBytes)))

	rows := []struct {
		y     int
		label string
		val   string
		w     int
		fill  string
	}{
		{90, "Naive (FASTAs + BLAST DB)", fmtBytes(r.NaiveTotalForBLASTBytes), naiveW, "#ef4444"},
		{136, "GenomeHub (Dedup + BLAST)", fmtBytes(r.GenomeHubDedupTotalBytes), dedupW, "#22c55e"},
		{182, "GenomeHub (Streamed Laptop)", fmtBytes(r.StreamPeakLaptopBytes), streamW, "#38bdf8"},
	}
	for _, row := range rows {
		fmt.Fprintf(&sb, `  <text x="28" y="%d" fill="#cbd5e1" font-family="ui-sans-serif,system-ui,sans-serif" font-size="13">%s</text>`+"\n", row.y, html.EscapeString(row.label))
		fmt.Fprintf(&sb, `  <rect x="240" y="%d" width="460" height="20" rx="5" fill="#1e293b"/>`+"\n", row.y-15)
		fmt.Fprintf(&sb, `  <rect x="240" y="%d" width="%d" height="20" rx="5" fill="%s"/>`+"\n", row.y-15, row.w, row.fill)
		fmt.Fprintf(&sb, `  <text x="710" y="%d" fill="#f8fafc" font-family="ui-monospace,monospace" font-size="12" text-anchor="end">%s</text>`+"\n", row.y, html.EscapeString(row.val))
	}
	sb.WriteString(`</svg>` + "\n")
	return sb.String()
}

func writeVizSVGFile(path string, r vizReport) error {
	return os.WriteFile(path, []byte(renderVizSVG(r)), 0o644)
}
