package cmd

import (
	"path/filepath"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
)

func TestReconstructWithFAIFlag(t *testing.T) {
	tmp := t.TempDir()
	origStore := storeDir
	t.Cleanup(func() {
		storeDir = origStore
		importFasta, importAssembly, importOutput = "", "", ""
		importMinChunk, importMaxChunk = 4096, 65536
		reconstructManifest, reconstructOutput, reconstructFAI = "", "", false
	})
	storeDir = filepath.Join(tmp, "segments")

	inFA := writeTestFASTA(t, tmp, "in.fa", []fasta.Chromosome{
		{Name: "chr1", Sequence: synthSeq(55, 130)},
		{Name: "chr2", Sequence: synthSeq(56, 45)},
	})
	manPath := filepath.Join(tmp, "G.manifest.json")
	importFasta = inFA
	importAssembly = "G"
	importOutput = manPath
	importMinChunk = 64
	importMaxChunk = 256
	if err := runImport(nil, nil); err != nil {
		t.Fatalf("runImport: %v", err)
	}

	outFA := filepath.Join(tmp, "out.fa")
	reconstructManifest = manPath
	reconstructOutput = outFA
	reconstructFAI = true
	if err := runReconstruct(nil, nil); err != nil {
		t.Fatalf("runReconstruct(--fai): %v", err)
	}

	entries, err := fasta.ReadFAI(outFA + ".fai")
	if err != nil {
		t.Fatalf("ReadFAI: %v", err)
	}
	if len(entries) != 2 || entries[0].Name != "chr1" || entries[0].Length != 130 ||
		entries[1].Name != "chr2" || entries[1].Length != 45 {
		t.Fatalf("unexpected .fai entries: %+v", entries)
	}
}
