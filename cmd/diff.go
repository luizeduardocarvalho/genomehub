package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/spf13/cobra"
)

var diffJSON bool

var diffCmd = &cobra.Command{
	Use:   "diff <manifest-a> <manifest-b>",
	Short: "Compare two genome manifests (chromosomes, shared segments, and upgrade transfer bytes)",
	Long: `Compares two GenomeHub manifest JSON files (A -> B) and reports:
  - Added, removed, modified, and unchanged chromosomes with bp deltas
  - Unique segments shared vs. new vs. dropped
  - Exact wire bytes a peer holding A must transfer to upgrade to B

Examples:
  genomehub diff TAIR10.manifest.json Ler0.manifest.json
  genomehub diff v1.manifest.json v2.manifest.json --json`,
	Args: cobra.ExactArgs(2),
	RunE: runDiff,
}

func init() {
	diffCmd.Flags().BoolVar(&diffJSON, "json", false, "output diff report as JSON")
	rootCmd.AddCommand(diffCmd)
}

type chromStatus string

const (
	chromUnchanged chromStatus = "unchanged"
	chromModified  chromStatus = "modified"
	chromAdded     chromStatus = "added"
	chromRemoved   chromStatus = "removed"
)

type ChromDiff struct {
	Name         string      `json:"name"`
	Status       chromStatus `json:"status"`
	LengthA      int64       `json:"length_a"`
	LengthB      int64       `json:"length_b"`
	DeltaBP      int64       `json:"delta_bp"`
	SharedSegs   int         `json:"shared_segments"`
	NewSegs      int         `json:"new_segments"`
	UpgradeBytes int64       `json:"upgrade_bytes"`
}

type ManifestDiff struct {
	AssemblyA        string      `json:"assembly_a"`
	AssemblyB        string      `json:"assembly_b"`
	TotalBasesA      int64       `json:"total_bases_a"`
	TotalBasesB      int64       `json:"total_bases_b"`
	BaseDelta        int64       `json:"base_delta"`
	UniqueSegsA      int         `json:"unique_segments_a"`
	UniqueSegsB      int         `json:"unique_segments_b"`
	SharedSegs       int         `json:"shared_segments"`
	NewSegsInB       int         `json:"new_segments_in_b"`
	DroppedSegsFromA int         `json:"dropped_segments_from_a"`
	SharedBytes      int64       `json:"shared_bytes"`
	UpgradeWireBytes int64       `json:"upgrade_wire_bytes"`
	DroppedBytes     int64       `json:"dropped_bytes"`
	SharedPctOfB     float64     `json:"shared_pct_of_b"`
	UnchangedChroms  int         `json:"unchanged_chromosomes"`
	ModifiedChroms   int         `json:"modified_chromosomes"`
	AddedChroms      int         `json:"added_chromosomes"`
	RemovedChroms    int         `json:"removed_chromosomes"`
	Chromosomes      []ChromDiff `json:"chromosomes"`
}

func computeManifestDiff(a, b *manifest.Manifest) *ManifestDiff {
	segsA := map[string]int64{}
	var basesA int64
	chromA := map[string]manifest.Chromosome{}
	for _, c := range a.Chromosomes {
		chromA[c.Name] = c
		basesA += int64(c.Length)
		for _, s := range c.Segments {
			h := strings.TrimPrefix(s.Hash, "blake3:")
			segsA[h] = int64(s.Length)
		}
	}

	segsB := map[string]int64{}
	var basesB int64
	chromB := map[string]manifest.Chromosome{}
	for _, c := range b.Chromosomes {
		chromB[c.Name] = c
		basesB += int64(c.Length)
		for _, s := range c.Segments {
			h := strings.TrimPrefix(s.Hash, "blake3:")
			segsB[h] = int64(s.Length)
		}
	}

	d := &ManifestDiff{
		AssemblyA:   a.Assembly,
		AssemblyB:   b.Assembly,
		TotalBasesA: basesA,
		TotalBasesB: basesB,
		BaseDelta:   basesB - basesA,
		UniqueSegsA: len(segsA),
		UniqueSegsB: len(segsB),
	}

	var totalUniqueBytesB int64
	for h, sz := range segsB {
		totalUniqueBytesB += sz
		if _, ok := segsA[h]; ok {
			d.SharedSegs++
			d.SharedBytes += sz
		} else {
			d.NewSegsInB++
			d.UpgradeWireBytes += sz
		}
	}
	for h, sz := range segsA {
		if _, ok := segsB[h]; !ok {
			d.DroppedSegsFromA++
			d.DroppedBytes += sz
		}
	}
	if totalUniqueBytesB > 0 {
		d.SharedPctOfB = float64(d.SharedBytes) * 100 / float64(totalUniqueBytesB)
	}

	nameSet := map[string]struct{}{}
	for name := range chromA {
		nameSet[name] = struct{}{}
	}
	for name := range chromB {
		nameSet[name] = struct{}{}
	}
	names := make([]string, 0, len(nameSet))
	for name := range nameSet {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		ca, inA := chromA[name]
		cb, inB := chromB[name]
		cd := ChromDiff{Name: name}
		switch {
		case inA && !inB:
			cd.Status = chromRemoved
			cd.LengthA = int64(ca.Length)
			cd.DeltaBP = -int64(ca.Length)
			d.RemovedChroms++
		case !inA && inB:
			cd.Status = chromAdded
			cd.LengthB = int64(cb.Length)
			cd.DeltaBP = int64(cb.Length)
			d.AddedChroms++
			seen := map[string]struct{}{}
			for _, s := range cb.Segments {
				h := strings.TrimPrefix(s.Hash, "blake3:")
				if _, dup := seen[h]; dup {
					continue
				}
				seen[h] = struct{}{}
				if _, ok := segsA[h]; ok {
					cd.SharedSegs++
				} else {
					cd.NewSegs++
					cd.UpgradeBytes += int64(s.Length)
				}
			}
		default:
			cd.LengthA = int64(ca.Length)
			cd.LengthB = int64(cb.Length)
			cd.DeltaBP = int64(cb.Length) - int64(ca.Length)
			if ca.Hash == cb.Hash && ca.Length == cb.Length {
				cd.Status = chromUnchanged
				d.UnchangedChroms++
			} else {
				cd.Status = chromModified
				d.ModifiedChroms++
			}
			seen := map[string]struct{}{}
			for _, s := range cb.Segments {
				h := strings.TrimPrefix(s.Hash, "blake3:")
				if _, dup := seen[h]; dup {
					continue
				}
				seen[h] = struct{}{}
				if _, ok := segsA[h]; ok {
					cd.SharedSegs++
				} else {
					cd.NewSegs++
					cd.UpgradeBytes += int64(s.Length)
				}
			}
		}
		d.Chromosomes = append(d.Chromosomes, cd)
	}
	return d
}

func writeManifestDiffText(w io.Writer, d *ManifestDiff) {
	fmt.Fprintf(w, "diff %s → %s\n", d.AssemblyA, d.AssemblyB)
	fmt.Fprintf(w, "  bases:       %d bp → %d bp (%+d bp)\n", d.TotalBasesA, d.TotalBasesB, d.BaseDelta)
	fmt.Fprintf(w, "  segments:    %d shared, %d new in %s, %d dropped from %s\n",
		d.SharedSegs, d.NewSegsInB, d.AssemblyB, d.DroppedSegsFromA, d.AssemblyA)
	fmt.Fprintf(w, "  upgrade A→B: %s over the wire (%.1f%% already held in %s; %s saved)\n",
		fmtBytes(d.UpgradeWireBytes), d.SharedPctOfB, d.AssemblyA, fmtBytes(d.SharedBytes))
	fmt.Fprintf(w, "  chromosomes: %d unchanged, %d modified, %d added, %d removed\n\n",
		d.UnchangedChroms, d.ModifiedChroms, d.AddedChroms, d.RemovedChroms)

	fmt.Fprintf(w, "  %-2s %-20s %12s %12s %12s %12s\n", "ST", "CHROMOSOME", "A (bp)", "B (bp)", "DELTA", "UPGRADE")
	for _, c := range d.Chromosomes {
		sym := "="
		switch c.Status {
		case chromModified:
			sym = "~"
		case chromAdded:
			sym = "+"
		case chromRemoved:
			sym = "-"
		}
		fmt.Fprintf(w, "  %-2s %-20s %12d %12d %+12d %12s\n",
			sym, c.Name, c.LengthA, c.LengthB, c.DeltaBP, fmtBytes(c.UpgradeBytes))
	}
}

func runDiff(_ *cobra.Command, args []string) error {
	ma, err := manifest.Read(args[0])
	if err != nil {
		return fmt.Errorf("read manifest A (%s): %w", args[0], err)
	}
	mb, err := manifest.Read(args[1])
	if err != nil {
		return fmt.Errorf("read manifest B (%s): %w", args[1], err)
	}

	diff := computeManifestDiff(ma, mb)
	if diffJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(diff)
	}
	writeManifestDiffText(os.Stdout, diff)
	return nil
}
