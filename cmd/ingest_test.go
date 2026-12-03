package cmd

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/sign"
)

func TestIngestFromNCBIAccessionWithSignAndMirror(t *testing.T) {
	// Build a mock NCBI Datasets v2 ZIP containing *_genomic.fna and a decoy cds file.
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	f1, err := zw.Create("ncbi_dataset/data/GCF_000001735.4/cds_from_genomic.fna")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f1.Write([]byte(">decoy\nAAAA\n"))
	f2, err := zw.Create("ncbi_dataset/data/GCF_000001735.4/GCF_000001735.4_TAIR10.1_genomic.fna")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f2.Write([]byte(">chr1\nACGTACGTACGTACGTACGTACGT\n>chr2\nTTTTGGGGCCCCAAAA\n"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	ncbi := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/genome/accession/GCF_000001735.4/dataset_report":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"reports": [{
					"accession": "GCF_000001735.4",
					"organism": {"tax_id": 3702, "organism_name": "Arabidopsis thaliana"},
					"assembly_info": {"assembly_name": "TAIR10.1", "assembly_level": "Chromosome", "submitter": "TAIR"}
				}]
			}`))
		case "/genome/accession/GCF_000001735.4/download":
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(zipBuf.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	defer ncbi.Close()

	dir := t.TempDir()
	origStore := storeDir
	storeDir = filepath.Join(dir, "segments")
	defer func() { storeDir = origStore }()

	signer, err := sign.Generate()
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "origin.key")
	if err := os.WriteFile(keyPath, []byte(signer.PrivateHex()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	catDir := filepath.Join(dir, "catalog")
	mirDir := filepath.Join(dir, "mirror")

	// Save and restore package-level ingest flags.
	origAcc, origURL, origAPI, origCat := ingestAccession, ingestURL, ingestNCBIAPI, ingestCatalog
	origAsm, origOrg, origTax, origSrc := ingestAssembly, ingestOrganism, ingestTaxonomyID, ingestSource
	origNotes, origSign, origMir := ingestNotes, ingestSignKey, ingestMirrorOut
	defer func() {
		ingestAccession, ingestURL, ingestNCBIAPI, ingestCatalog = origAcc, origURL, origAPI, origCat
		ingestAssembly, ingestOrganism, ingestTaxonomyID, ingestSource = origAsm, origOrg, origTax, origSrc
		ingestNotes, ingestSignKey, ingestMirrorOut = origNotes, origSign, origMir
	}()

	ingestAccession = ""
	ingestURL = ""
	ingestNCBIAPI = ncbi.URL
	ingestCatalog = catDir
	ingestAssembly = ""
	ingestOrganism = ""
	ingestTaxonomyID = 0
	ingestSource = ""
	ingestNotes = ""
	ingestSignKey = keyPath
	ingestMirrorOut = mirDir

	if err := runIngest(nil, []string{"GCF_000001735.4"}); err != nil {
		t.Fatalf("runIngest failed: %v", err)
	}

	mPath := filepath.Join(catDir, "TAIR10.1.manifest.json")
	m, err := manifest.Read(mPath)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if m.Assembly != "TAIR10.1" || m.Organism != "Arabidopsis thaliana" || m.TaxonomyID != 3702 || m.Accession != "GCF_000001735.4" || m.Source != "NCBI RefSeq" {
		t.Fatalf("unexpected manifest metadata: %+v", m)
	}
	if len(m.Chromosomes) != 2 || m.TotalBases != 40 {
		t.Fatalf("unexpected chromosomes/bases: %d chroms, %d bp", len(m.Chromosomes), m.TotalBases)
	}

	// Verify signature on manifest.
	raw, err := os.ReadFile(mPath)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := os.ReadFile(mPath + ".sig")
	if err != nil {
		t.Fatalf("missing signature file: %v", err)
	}
	ok, err := sign.Verify(signer.PublicHex(), raw, sig)
	if err != nil || !ok {
		t.Fatalf("manifest signature did not verify (ok=%v, err=%v)", ok, err)
	}

	// Verify static mirror output was populated too.
	if _, err := os.Stat(filepath.Join(mirDir, "genomes", "TAIR10.1", "manifest")); err != nil {
		t.Fatalf("mirror manifest missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(mirDir, "genomes", "TAIR10.1", "manifest.sig")); err != nil {
		t.Fatalf("mirror manifest.sig missing: %v", err)
	}
}

func TestIngestFromGzipURL(t *testing.T) {
	var gzBuf bytes.Buffer
	gzw := gzip.NewWriter(&gzBuf)
	_, _ = gzw.Write([]byte(">contig1\nGGGGCCCCAAAATTTT\n"))
	_ = gzw.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(gzBuf.Bytes())
	}))
	defer srv.Close()

	dir := t.TempDir()
	origStore := storeDir
	storeDir = filepath.Join(dir, "segments")
	defer func() { storeDir = origStore }()

	origAcc, origURL, origCat, origAsm, origOrg, origSign, origMir := ingestAccession, ingestURL, ingestCatalog, ingestAssembly, ingestOrganism, ingestSignKey, ingestMirrorOut
	defer func() {
		ingestAccession, ingestURL, ingestCatalog, ingestAssembly, ingestOrganism, ingestSignKey, ingestMirrorOut = origAcc, origURL, origCat, origAsm, origOrg, origSign, origMir
	}()

	ingestAccession = ""
	ingestURL = srv.URL + "/sample_strain.fa.gz"
	ingestCatalog = filepath.Join(dir, "catalog")
	ingestAssembly = ""
	ingestOrganism = "Escherichia coli"
	ingestSignKey = ""
	ingestMirrorOut = ""

	if err := runIngest(nil, nil); err != nil {
		t.Fatalf("runIngest(--url) failed: %v", err)
	}

	m, err := manifest.Read(filepath.Join(ingestCatalog, "sample_strain.manifest.json"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if m.Assembly != "sample_strain" || m.Organism != "Escherichia coli" || m.TotalBases != 16 {
		t.Fatalf("unexpected manifest: %+v", m)
	}
}
