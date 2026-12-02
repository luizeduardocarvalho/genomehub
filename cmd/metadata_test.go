package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

func TestManifestBiologicalMetadataEndToEnd(t *testing.T) {
	tmp := t.TempDir()
	origStore := storeDir
	t.Cleanup(func() {
		storeDir = origStore
		importFasta, importOrganism, importAssembly, importOutput = "", "", "", ""
		importAccession, importTaxonomyID, importSource = "", 0, ""
		importLicense, importAnnotationURL, importNotes = "", "", ""
		importMinChunk, importMaxChunk = 4096, 65536
		mirrorCatalog, mirrorOut, mirrorSignKey = "", "", ""
	})

	storeDir = filepath.Join(tmp, "segments")
	catDir := filepath.Join(tmp, "catalog")
	if err := os.MkdirAll(catDir, 0o755); err != nil {
		t.Fatalf("mkdir catalog: %v", err)
	}

	fa := writeTestFASTA(t, tmp, "TAIR10.fa", []fasta.Chromosome{
		{Name: "chr1", Sequence: synthSeq(91, 6000)},
	})
	manifestPath := filepath.Join(catDir, "TAIR10.manifest.json")

	// 1. Import with biological metadata flags.
	importFasta = fa
	importOrganism = "Arabidopsis thaliana"
	importAssembly = "TAIR10"
	importAccession = "GCF_000001735.4"
	importTaxonomyID = 3702
	importSource = "NCBI RefSeq"
	importLicense = "CC0-1.0"
	importAnnotationURL = "https://example.org/TAIR10.gff3.gz"
	importNotes = "Reference chromosome-level assembly"
	importOutput = manifestPath
	importMinChunk = 1024
	importMaxChunk = 4096
	if err := runImport(nil, nil); err != nil {
		t.Fatalf("runImport: %v", err)
	}

	// Verify manifest JSON round-trip preserves all metadata.
	m, err := manifest.Read(manifestPath)
	if err != nil {
		t.Fatalf("manifest.Read: %v", err)
	}
	if m.Accession != "GCF_000001735.4" || m.TaxonomyID != 3702 ||
		m.Source != "NCBI RefSeq" || m.License != "CC0-1.0" ||
		m.AnnotationURL != "https://example.org/TAIR10.gff3.gz" ||
		m.Notes != "Reference chromosome-level assembly" {
		t.Fatalf("manifest metadata mismatch: %+v", m)
	}

	// 2. Verify httpapi GET /registry exposes biological metadata.
	s, err := store.Open(storeDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	cat, err := httpapi.ScanCatalog(catDir)
	if err != nil {
		s.Close()
		t.Fatalf("ScanCatalog: %v", err)
	}
	srv := httptest.NewServer(httpapi.NewHandler(s, cat, "", "", catDir, ""))
	resp, err := http.Get(srv.URL + "/registry")
	if err != nil {
		srv.Close()
		s.Close()
		t.Fatalf("GET /registry: %v", err)
	}
	var reg []httpapi.RegistryEntry
	if err := json.NewDecoder(resp.Body).Decode(&reg); err != nil {
		resp.Body.Close()
		srv.Close()
		s.Close()
		t.Fatalf("decode /registry: %v", err)
	}
	resp.Body.Close()
	srv.Close()
	s.Close()

	if len(reg) != 1 || reg[0].Accession != "GCF_000001735.4" ||
		reg[0].TaxonomyID != 3702 || reg[0].Source != "NCBI RefSeq" ||
		reg[0].License != "CC0-1.0" || reg[0].AnnotationURL != "https://example.org/TAIR10.gff3.gz" {
		t.Fatalf("GET /registry metadata mismatch: %+v", reg)
	}

	// 3. Verify `genomehub mirror` writes the same biological metadata to registry.json.
	outDir := filepath.Join(tmp, "mirror")
	mirrorCatalog = catDir
	mirrorOut = outDir
	mirrorSignKey = ""
	if err := runMirror(nil, nil); err != nil {
		t.Fatalf("runMirror: %v", err)
	}
	regRaw, err := os.ReadFile(filepath.Join(outDir, "registry.json"))
	if err != nil {
		t.Fatalf("read mirror registry.json: %v", err)
	}
	var mirrorReg []httpapi.RegistryEntry
	if err := json.Unmarshal(regRaw, &mirrorReg); err != nil {
		t.Fatalf("decode mirror registry.json: %v", err)
	}
	if len(mirrorReg) != 1 || mirrorReg[0].Accession != "GCF_000001735.4" ||
		mirrorReg[0].TaxonomyID != 3702 || mirrorReg[0].Source != "NCBI RefSeq" {
		t.Fatalf("mirror registry.json metadata mismatch: %+v", mirrorReg)
	}

	// 4. Legacy manifests without new fields still parse cleanly with zero values.
	legacy, err := manifest.Parse([]byte(`{"version":1,"assembly":"LEGACY","organism":"Test","total_bases":4,"chromosomes":[]}`))
	if err != nil {
		t.Fatalf("parse legacy manifest: %v", err)
	}
	if legacy.Accession != "" || legacy.TaxonomyID != 0 {
		t.Fatalf("unexpected non-zero metadata on legacy manifest: %+v", legacy)
	}
}
