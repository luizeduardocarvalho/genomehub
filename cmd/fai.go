package cmd

import "github.com/luizeduardocarvalho/genomehub/internal/fasta"

var (
	downloadFAI    bool
	reconstructFAI bool
	rdFAI          bool
)

func init() {
	downloadCmd.Flags().BoolVar(&downloadFAI, "fai", false, "also write a samtools faidx-compatible <output>.fai index (plus <output>.gzi for .bgz)")
	reconstructCmd.Flags().BoolVar(&reconstructFAI, "fai", false, "also write a samtools faidx-compatible <output>.fai index (plus <output>.gzi for .bgz)")
	reconstructDeltaCmd.Flags().BoolVar(&rdFAI, "fai", false, "also write a samtools faidx-compatible <output>.fai index (plus <output>.gzi for .bgz)")
}

func writeFASTAOutput(path string, chroms []fasta.Chromosome, withFAI bool) (string, error) {
	if withFAI {
		return fasta.WriteWithFAI(path, chroms)
	}
	return "", fasta.Write(path, chroms)
}
