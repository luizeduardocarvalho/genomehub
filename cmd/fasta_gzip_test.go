package cmd

import (
	"path/filepath"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
)

func TestDefaultAssemblyFromPathStripsGzip(t *testing.T) {
	cases := map[string]string{
		"/tmp/TAIR10.fna.gz":  "TAIR10",
		"Ler0.fasta.GZ":       "Ler0",
		"Cvi0.fa.bgz":         "Cvi0",
		"plain.fa":            "plain",
		"noext":               "noext",
	}
	for in, want := range cases {
		if got := defaultAssemblyFromPath(in); got != want {
			t.Errorf("defaultAssemblyFromPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestImportReconstructVerifyGzipFASTA(t *testing.T) {
	tmp := t.TempDir()
	origStore := storeDir
	t.Cleanup(func() {
		storeDir = origStore
		importFasta, importOrganism, importAssembly, importOutput = "", "", "", ""
		importMinChunk, importMaxChunk = 4096, 65536
		reconstructManifest, reconstructOutput = "", ""
		verifyOriginal, verifyReconstructed = "", ""
	})
	storeDir = filepath.Join(tmp, "store")

	inGZ := filepath.Join(tmp, "TAIR10.fna.gz")
	chroms := []fasta.Chromosome{{Name: "chr1", Sequence: synthSeq(11, 5000)}}
	if err := fasta.Write(inGZ, chroms); err != nil {
		t.Fatalf("write input .gz: %v", err)
	}

	outManifest := filepath.Join(tmp, "TAIR10.manifest.json")
	importFasta = inGZ
	importOrganism = "Arabidopsis thaliana"
	importAssembly = "" // test auto-derivation from .fna.gz
	importOutput = outManifest
	importMinChunk = 1024
	importMaxChunk = 4096
	if err := runImport(nil, nil); err != nil {
		t.Fatalf("runImport(.fna.gz): %v", err)
	}

	m, err := manifest.Read(outManifest)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if m.Assembly != "TAIR10" {
		t.Fatalf("derived assembly = %q, want TAIR10", m.Assembly)
	}

	outGZ := filepath.Join(tmp, "rebuilt.fa.gz")
	reconstructManifest = outManifest
	reconstructOutput = outGZ
	if err := runReconstruct(nil, nil); err != nil {
		t.Fatalf("runReconstruct(.fa.gz): %v", err)
	}

	verifyOriginal = inGZ
	verifyReconstructed = outGZ
	if err := runVerify(nil, nil); err != nil {
		t.Fatalf("runVerify(.gz vs .gz): %v", err)
	}
}
