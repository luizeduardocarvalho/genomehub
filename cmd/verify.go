package cmd

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/spf13/cobra"
)

var verifyCmd = &cobra.Command{
	Use:   "verify",
	Short: "Verify two FASTA files or a digest-pinned Sequence Reference",
	RunE:  runVerify,
}

var (
	verifyOriginal      string
	verifyReconstructed string
	verifyRefFlag       string
	verifyIdentity      string
)

func init() {
	verifyCmd.Flags().StringVar(&verifyOriginal, "original", "", "original FASTA file")
	verifyCmd.Flags().StringVar(&verifyReconstructed, "reconstructed", "", "reconstructed FASTA file")
	verifyCmd.Flags().StringVar(&verifyRefFlag, "ref", "", "GenomeHub Sequence Reference to verify (genomehub:vault/... or genomehub:public/...)")
	verifyCmd.Flags().StringVar(&verifyIdentity, "identity", "", "researcher private key override for vault --ref")
	rootCmd.AddCommand(verifyCmd)
}

func runVerify(_ *cobra.Command, _ []string) error {
	if strings.TrimSpace(verifyRefFlag) != "" {
		return verifyRef(verifyRefFlag, verifyIdentity)
	}
	if strings.TrimSpace(verifyOriginal) == "" || strings.TrimSpace(verifyReconstructed) == "" {
		return fmt.Errorf("pass either --ref <ref> or both --original and --reconstructed")
	}
	orig, err := fasta.Read(verifyOriginal)
	if err != nil {
		return fmt.Errorf("read original: %w", err)
	}
	recon, err := fasta.Read(verifyReconstructed)
	if err != nil {
		return fmt.Errorf("read reconstructed: %w", err)
	}

	if len(orig) != len(recon) {
		return fmt.Errorf("chromosome count mismatch: original=%d reconstructed=%d", len(orig), len(recon))
	}

	allOK := true
	for i := range orig {
		if orig[i].Name != recon[i].Name {
			fmt.Printf("FAIL  chr %d: name mismatch (%q vs %q)\n", i, orig[i].Name, recon[i].Name)
			allOK = false
			continue
		}
		if !bytes.Equal(orig[i].Sequence, recon[i].Sequence) {
			fmt.Printf("FAIL  %s: sequence mismatch (original=%d bp, reconstructed=%d bp)\n",
				orig[i].Name, len(orig[i].Sequence), len(recon[i].Sequence))
			allOK = false
		} else {
			fmt.Printf("OK    %s (%d bp)\n", orig[i].Name, len(orig[i].Sequence))
		}
	}

	if !allOK {
		return fmt.Errorf("verification failed")
	}
	fmt.Println("all chromosomes verified OK")
	return nil
}
