package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/luizeduardocarvalho/genomehub/internal/delta"
	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
	"github.com/luizeduardocarvalho/genomehub/internal/index"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/spf13/cobra"
)

var (
	gcDryRun       bool
	gcForce        bool
	gcManifests    []string
	gcManifestDirs []string
	gcDiscardRatio float64
)

var gcCmd = &cobra.Command{
	Use:   "gc",
	Short: "Garbage-collect unreferenced segments and compact the local store",
	Long: `Scans cached manifests and delta recipes to identify live segment hashes,
removes segments not referenced by any known genome, rebuilds the local segment
index if present, and compacts BadgerDB value logs to reclaim disk space.

Safety: if no manifests or delta recipes are found in ~/.genomehub/manifests
(or via --manifest / --manifest-dir), gc refuses to wipe the store unless
--force is passed.

Examples:
  genomehub gc --dry-run
  genomehub gc --manifest ./TAIR10.manifest.json
  genomehub gc --manifest-dir ./catalog`,
	RunE: runGC,
}

func init() {
	gcCmd.Flags().BoolVar(&gcDryRun, "dry-run", false, "show what would be deleted without modifying the store")
	gcCmd.Flags().BoolVar(&gcForce, "force", false, "allow deleting all segments even when no live manifests are found")
	gcCmd.Flags().StringArrayVar(&gcManifests, "manifest", nil, "additional manifest or delta recipe file to preserve (repeatable)")
	gcCmd.Flags().StringArrayVar(&gcManifestDirs, "manifest-dir", nil, "additional directory of manifests/recipes to preserve (repeatable)")
	gcCmd.Flags().Float64Var(&gcDiscardRatio, "discard-ratio", 0.5, "BadgerDB value-log GC discard ratio (0..1)")
	rootCmd.AddCommand(gcCmd)
}

// collectLiveHashes gathers every segment hash referenced by manifests or
// delta recipes in the given directories and explicit files, plus the list of
// manifest paths for optional index rebuild.
func collectLiveHashes(dirs, files []string) (live map[string]struct{}, manifestPaths []string, sources int, err error) {
	live = map[string]struct{}{}
	seenManifest := map[string]struct{}{}

	addManifest := func(p string) error {
		abs, _ := filepath.Abs(p)
		if _, dup := seenManifest[abs]; dup {
			return nil
		}
		m, err := manifest.Read(p)
		if err != nil {
			return err
		}
		seenManifest[abs] = struct{}{}
		manifestPaths = append(manifestPaths, p)
		sources++
		for _, c := range m.Chromosomes {
			for _, seg := range c.Segments {
				live[strings.TrimPrefix(seg.Hash, "blake3:")] = struct{}{}
			}
		}
		return nil
	}

	addRecipe := func(p string) error {
		r, err := delta.ReadRecipe(p)
		if err != nil {
			return err
		}
		sources++
		for _, c := range r.Chunks {
			live[strings.TrimPrefix(c.Hash, "blake3:")] = struct{}{}
		}
		return nil
	}

	for _, dir := range dirs {
		cat, scanErr := httpapi.ScanCatalog(dir)
		if scanErr != nil {
			return nil, nil, 0, fmt.Errorf("scan %s: %w", dir, scanErr)
		}
		for _, p := range cat.Manifests {
			if err := addManifest(p); err != nil {
				return nil, nil, 0, fmt.Errorf("read manifest %s: %w", p, err)
			}
		}
		for _, p := range cat.Recipes {
			if err := addRecipe(p); err != nil {
				return nil, nil, 0, fmt.Errorf("read recipe %s: %w", p, err)
			}
		}
	}

	for _, f := range files {
		if strings.HasSuffix(f, ".deltarecipe.json") {
			if err := addRecipe(f); err != nil {
				return nil, nil, 0, fmt.Errorf("read recipe %s: %w", f, err)
			}
			continue
		}
		if err := addManifest(f); err != nil {
			// Fall back to delta recipe parsing if caller passed a recipe with another name.
			if rerr := addRecipe(f); rerr != nil {
				return nil, nil, 0, fmt.Errorf("read %s: %w", f, err)
			}
		}
	}

	return live, manifestPaths, sources, nil
}

func runGC(_ *cobra.Command, _ []string) error {
	dirs := append([]string{manifestCacheDir()}, gcManifestDirs...)
	live, manifestPaths, sources, err := collectLiveHashes(dirs, gcManifests)
	if err != nil {
		return err
	}

	s, err := openStoreFriendly(storeDir)
	if err != nil {
		return err
	}
	defer s.Close()

	sizes, err := s.SegmentSizes()
	if err != nil {
		return fmt.Errorf("scan store: %w", err)
	}
	if len(sizes) == 0 {
		fmt.Println("store is already empty (0 segments)")
		return nil
	}

	if sources == 0 && !gcForce {
		return fmt.Errorf("no manifests or delta recipes found in %s — pass --manifest / --manifest-dir to protect live genomes, or --force to remove all %d segments",
			manifestCacheDir(), len(sizes))
	}

	var orphans []string
	var orphanBytes, keptBytes int64
	kept := 0
	for h, sz := range sizes {
		if _, ok := live[h]; ok {
			kept++
			keptBytes += sz
		} else {
			orphans = append(orphans, h)
			orphanBytes += sz
		}
	}

	if gcDryRun {
		fmt.Printf("dry-run (%d live manifest/recipe source(s)):\n", sources)
		fmt.Printf("  keep:   %d segments (%s)\n", kept, fmtBytes(keptBytes))
		fmt.Printf("  delete: %d segments (%s)\n", len(orphans), fmtBytes(orphanBytes))
		return nil
	}

	beforeDisk := dirSizeBytes(storeDir)
	for _, h := range orphans {
		if err := s.Delete(h); err != nil {
			return fmt.Errorf("delete segment %s: %w", h, err)
		}
	}
	rewrites, err := s.GC(gcDiscardRatio)
	if err != nil {
		return fmt.Errorf("compact store: %w", err)
	}
	afterDisk := dirSizeBytes(storeDir)

	// Keep the local segment index consistent if one exists.
	if len(orphans) > 0 {
		if _, statErr := os.Stat(indexDir()); statErr == nil {
			if idx, ierr := index.Open(indexDir()); ierr == nil {
				if rerr := idx.Rebuild(manifestPaths); rerr != nil {
					fmt.Fprintf(os.Stderr, "warning: index rebuild failed: %v\n", rerr)
				}
				_ = idx.Close()
			}
		}
	}

	fmt.Printf("gc complete (%d live manifest/recipe source(s)):\n", sources)
	fmt.Printf("  kept:      %d segments (%s)\n", kept, fmtBytes(keptBytes))
	fmt.Printf("  deleted:   %d segments (%s logical)\n", len(orphans), fmtBytes(orphanBytes))
	fmt.Printf("  compacted: %d value-log file(s) (%s → %s on disk)\n",
		rewrites, fmtBytes(beforeDisk), fmtBytes(afterDisk))
	return nil
}
