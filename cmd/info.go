package cmd

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/luizeduardocarvalho/genomehub/internal/delta"
	"github.com/luizeduardocarvalho/genomehub/internal/events"
	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
	"github.com/spf13/cobra"
)

var (
	infoJSON        bool
	infoManifestDir string
)

var infoCmd = &cobra.Command{
	Use:     "info",
	Aliases: []string{"ls", "inspect"},
	Short:   "Inspect local segment store, disk usage, and cached genomes offline",
	Long: `Summarises the local GenomeHub data directory (~/.genomehub by default, or
--store) without needing a running node: segment count, logical vs on-disk size,
cached manifests/deltas with coverage, unreferenced segments, sketches, and
recent activity.

Examples:
  genomehub info
  genomehub info --json
  genomehub info --manifest-dir ./catalog`,
	RunE: runInfo,
}

func init() {
	infoCmd.Flags().BoolVar(&infoJSON, "json", false, "output store summary as JSON")
	infoCmd.Flags().StringVar(&infoManifestDir, "manifest-dir", "", "additional directory of manifests/deltas to include")
	rootCmd.AddCommand(infoCmd)
}

type infoGenome struct {
	Assembly string `json:"assembly"`
	Organism string `json:"organism,omitempty"`
	Kind     string `json:"kind"`
	Version  int    `json:"version,omitempty"`
	Bases    int    `json:"bases,omitempty"`
	Have     int    `json:"have"`
	Total    int    `json:"total"`
}

type storeInfo struct {
	StoreDir            string         `json:"store_dir"`
	Segments            int            `json:"segments"`
	LogicalBytes        int64          `json:"logical_bytes"`
	StoreDiskBytes      int64          `json:"store_disk_bytes"`
	IndexDiskBytes      int64          `json:"index_disk_bytes"`
	ManifestsDiskBytes  int64          `json:"manifests_disk_bytes"`
	SketchesDiskBytes   int64          `json:"sketches_disk_bytes"`
	AlignCacheDiskBytes int64          `json:"aligncache_disk_bytes"`
	TotalDiskBytes      int64          `json:"total_disk_bytes"`
	UnreferencedCount   int            `json:"unreferenced_segments"`
	UnreferencedBytes   int64          `json:"unreferenced_bytes"`
	Sketches            int            `json:"sketches"`
	Genomes             []infoGenome   `json:"genomes"`
	RecentEvents        []events.Event `json:"recent_events"`
}

func openStoreFriendly(dir string) (*store.Store, error) {
	s, err := openStore(dir)
	if err != nil {
		if strings.Contains(err.Error(), "Cannot acquire directory lock") {
			return nil, fmt.Errorf("store %s is locked by a running node — stop the node or use 'genomehub status' / 'genomehub dash'", dir)
		}
		return nil, fmt.Errorf("open store: %w", err)
	}
	return s, nil
}

// dirSizeBytes is the disk space the files under dir occupy (allocated blocks,
// not apparent sizes: see allocatedBytes).
func dirSizeBytes(dir string) int64 {
	var total int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			total += allocatedBytes(fi)
		}
		return nil
	})
	return total
}

func countSketches(dir string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sketch.json") {
			n++
		}
	}
	return n
}

func runInfo(_ *cobra.Command, _ []string) error {
	s, err := openStoreFriendly(storeDir)
	if err != nil {
		return err
	}
	defer s.Close()

	sizes, err := s.SegmentSizes()
	if err != nil {
		return fmt.Errorf("scan store: %w", err)
	}
	var logical int64
	for _, sz := range sizes {
		logical += sz
	}

	dirs := []string{manifestCacheDir()}
	if infoManifestDir != "" {
		dirs = append(dirs, infoManifestDir)
	}

	referenced := map[string]struct{}{}
	genomesByAsm := map[string]infoGenome{}
	for _, dir := range dirs {
		cat, err := httpapi.ScanCatalog(dir)
		if err != nil {
			continue
		}
		for asm, p := range cat.Manifests {
			m, err := manifest.Read(p)
			if err != nil {
				continue
			}
			uniq := map[string]struct{}{}
			have := 0
			for _, c := range m.Chromosomes {
				for _, seg := range c.Segments {
					h := strings.TrimPrefix(seg.Hash, "blake3:")
					if _, dup := uniq[h]; dup {
						continue
					}
					uniq[h] = struct{}{}
					referenced[h] = struct{}{}
					if _, ok := sizes[h]; ok {
						have++
					}
				}
			}
			genomesByAsm[asm] = infoGenome{
				Assembly: asm,
				Organism: m.Organism,
				Kind:     "manifest",
				Version:  m.Version,
				Bases:    m.TotalBases,
				Have:     have,
				Total:    len(uniq),
			}
		}
		for asm, p := range cat.Recipes {
			r, err := delta.ReadRecipe(p)
			if err != nil {
				continue
			}
			have := 0
			for _, c := range r.Chunks {
				h := strings.TrimPrefix(c.Hash, "blake3:")
				referenced[h] = struct{}{}
				if _, ok := sizes[h]; ok {
					have++
				}
			}
			genomesByAsm[asm] = infoGenome{
				Assembly: asm,
				Kind:     "delta",
				Have:     have,
				Total:    len(r.Chunks),
			}
		}
		for asm := range cat.Deltas {
			if _, exists := genomesByAsm[asm]; !exists {
				genomesByAsm[asm] = infoGenome{
					Assembly: asm,
					Kind:     "delta",
					Have:     1,
					Total:    1,
				}
			}
		}
	}

	genomes := make([]infoGenome, 0, len(genomesByAsm))
	for _, g := range genomesByAsm {
		genomes = append(genomes, g)
	}
	sort.Slice(genomes, func(i, j int) bool { return genomes[i].Assembly < genomes[j].Assembly })

	unreferencedCount := 0
	var unreferencedBytes int64
	for h, sz := range sizes {
		if _, ok := referenced[h]; !ok {
			unreferencedCount++
			unreferencedBytes += sz
		}
	}

	storeDisk := dirSizeBytes(storeDir)
	indexDisk := dirSizeBytes(indexDir())
	manifestsDisk := dirSizeBytes(manifestCacheDir())
	sketchesDisk := dirSizeBytes(sketchDir())
	alignDisk := dirSizeBytes(alnCacheDir())

	recent := events.Tail(eventsPath(), 5)
	if recent == nil {
		recent = []events.Event{}
	}

	out := storeInfo{
		StoreDir:            storeDir,
		Segments:            len(sizes),
		LogicalBytes:        logical,
		StoreDiskBytes:      storeDisk,
		IndexDiskBytes:      indexDisk,
		ManifestsDiskBytes:  manifestsDisk,
		SketchesDiskBytes:   sketchesDisk,
		AlignCacheDiskBytes: alignDisk,
		TotalDiskBytes:      storeDisk + indexDisk + manifestsDisk + sketchesDisk + alignDisk,
		UnreferencedCount:   unreferencedCount,
		UnreferencedBytes:   unreferencedBytes,
		Sketches:            countSketches(sketchDir()),
		Genomes:             genomes,
		RecentEvents:        recent,
	}

	if infoJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}

	fmt.Printf("store:        %s\n", out.StoreDir)
	fmt.Printf("segments:     %d (%s logical, %s on disk)\n",
		out.Segments, fmtBytes(out.LogicalBytes), fmtBytes(out.StoreDiskBytes))
	fmt.Printf("total disk:   %s (index %s, manifests %s, sketches %s, aligncache %s)\n",
		fmtBytes(out.TotalDiskBytes),
		fmtBytes(out.IndexDiskBytes),
		fmtBytes(out.ManifestsDiskBytes),
		fmtBytes(out.SketchesDiskBytes),
		fmtBytes(out.AlignCacheDiskBytes))
	fmt.Printf("sketches:     %d\n", out.Sketches)
	if out.UnreferencedCount > 0 {
		fmt.Printf("unreferenced: %d segments (%s) — run 'genomehub gc --dry-run' to inspect\n",
			out.UnreferencedCount, fmtBytes(out.UnreferencedBytes))
	}

	if len(out.Genomes) > 0 {
		fmt.Println("\ncached genomes:")
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "  ASSEMBLY\tKIND\tCOVERAGE\tBASES\tORGANISM")
		for _, g := range out.Genomes {
			org := g.Organism
			if org == "" {
				org = "-"
			}
			bases := "-"
			if g.Bases > 0 {
				bases = fmtBytes(int64(g.Bases))
			}
			fmt.Fprintf(tw, "  %s\t%s\t%d/%d\t%s\t%s\n",
				g.Assembly, g.Kind, g.Have, g.Total, bases, org)
		}
		tw.Flush()
	} else {
		fmt.Println("\ncached genomes: none (pass --manifest-dir if manifests live outside ~/.genomehub/manifests)")
	}
	return nil
}
