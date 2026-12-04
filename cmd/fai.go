package cmd

import (
	"fmt"
	"io"
	"os"

	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
)

var (
	downloadFAI    bool
	reconstructFAI bool
	rdFAI          bool

	fastaStdout io.Writer = os.Stdout
)

func init() {
	downloadCmd.Flags().BoolVar(&downloadFAI, "fai", false, "also write a samtools faidx-compatible <output>.fai index (plus <output>.gzi for .bgz)")
	reconstructCmd.Flags().BoolVar(&reconstructFAI, "fai", false, "also write a samtools faidx-compatible <output>.fai index (plus <output>.gzi for .bgz)")
	reconstructDeltaCmd.Flags().BoolVar(&rdFAI, "fai", false, "also write a samtools faidx-compatible <output>.fai index (plus <output>.gzi for .bgz)")
}

func isStdoutPath(path string) bool {
	return path == "-"
}

func statusOut(outPath string) io.Writer {
	if isStdoutPath(outPath) {
		return os.Stderr
	}
	return os.Stdout
}

func writeFASTAOutput(path string, chroms []fasta.Chromosome, withFAI bool) (string, error) {
	if isStdoutPath(path) {
		if withFAI {
			return "", fmt.Errorf("cannot write .fai index when streaming FASTA to stdout (--output -)")
		}
		return "", fasta.WriteTo(fastaStdout, chroms)
	}
	if withFAI {
		return fasta.WriteWithFAI(path, chroms)
	}
	return "", fasta.Write(path, chroms)
}
