package cmd

import (
	"fmt"
	"os"
	"strings"

	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
	"github.com/spf13/cobra"
)

var reconstructCmd = &cobra.Command{
	Use:   "reconstruct",
	Short: "Reconstruct a FASTA from a manifest and the local segment store",
	RunE:  runReconstruct,
}

var (
	reconstructManifest string
	reconstructOutput   string
)

func init() {
	reconstructCmd.Flags().StringVar(&reconstructManifest, "manifest", "", "manifest JSON file (required)")
	reconstructCmd.Flags().StringVar(&reconstructOutput, "output", "", "output FASTA file (required; '-' streams to stdout)")
	reconstructCmd.MarkFlagRequired("manifest")
	reconstructCmd.MarkFlagRequired("output")
	rootCmd.AddCommand(reconstructCmd)
}

func runReconstruct(_ *cobra.Command, _ []string) error {
	regions, err := loadRegions(reconstructRegions, reconstructBED)
	if err != nil {
		return err
	}
	var chroms []fasta.Chromosome
	if len(regions) > 0 {
		chroms, err = reconstructRegionsFromManifest(reconstructManifest, regions)
	} else {
		chroms, err = reconstructFromManifest(reconstructManifest, true)
	}
	if err != nil {
		return err
	}
	faiPath, err := writeFASTAOutput(reconstructOutput, chroms, reconstructFAI)
	if err != nil {
		return fmt.Errorf("write fasta: %w", err)
	}
	out := statusOut(reconstructOutput)
	fmt.Fprintf(out, "wrote %s\n", reconstructOutput)
	if faiPath != "" {
		fmt.Fprintf(out, "wrote %s\n", faiPath)
	}
	return nil
}

// reconstructFromManifest rebuilds chromosomes from a manifest using the local
// segment store, verifying each chromosome's integrity hash. Shared by
// `reconstruct` and the delta reference-from-store path.
func reconstructFromManifest(manifestPath string, verbose bool) ([]fasta.Chromosome, error) {
	m, err := manifest.Read(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}

	s, err := store.Open(storeDir)
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	defer s.Close()

	const maxPreallocBytes = 16 << 20
	var chroms []fasta.Chromosome
	for _, c := range m.Chromosomes {
		if c.Length < 0 {
			return nil, fmt.Errorf("chromosome %s: invalid negative length %d", c.Name, c.Length)
		}
		seq := make([]byte, 0, min(c.Length, maxPreallocBytes))
		for _, seg := range c.Segments {
			hash := strings.TrimPrefix(seg.Hash, "blake3:")
			data, err := s.Get(hash)
			if err != nil {
				return nil, fmt.Errorf("fetch segment %s: %w", seg.Hash, err)
			}
			seq = append(seq, data...)
		}

		got := "blake3:" + store.HashBytes(seq)
		if got != c.Hash {
			return nil, fmt.Errorf("chromosome %s: integrity check failed\n  got  %s\n  want %s", c.Name, got, c.Hash)
		}

		chroms = append(chroms, fasta.Chromosome{Name: c.Name, Sequence: seq})
		if verbose {
			fmt.Fprintf(os.Stderr, "reconstructed %s (%d bp)\n", c.Name, len(seq))
		}
	}
	return chroms, nil
}
