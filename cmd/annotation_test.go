package cmd

import (
	"archive/zip"
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
)

func TestDefaultAnnotationPath(t *testing.T) {
	tests := []struct {
		assembly, fastaOut, annURL, want string
	}{
		{"TAIR10", "TAIR10.fa", "https://example.org/genes.gff3", "TAIR10.gff3"},
		{"TAIR10", "/tmp/ref.fa.gz", "https://example.org/genes.gtf.gz", "/tmp/ref.gtf.gz"},
		{"TAIR10", "/tmp/ref.fa.bgz", "https://api.ncbi.nlm.nih.gov/datasets/v2/genome/accession/GCF_000001735.4/download?include_annotation_type=GENOME_GFF", "/tmp/ref.gff3"},
		{"TAIR10", "-", "https://example.org/genes.gtf", "TAIR10.gtf"},
	}
	for _, tc := range tests {
		if got := defaultAnnotationPath(tc.assembly, tc.fastaOut, tc.annURL); got != tc.want {
			t.Errorf("defaultAnnotationPath(%q,%q,%q) = %q, want %q", tc.assembly, tc.fastaOut, tc.annURL, got, tc.want)
		}
	}
}

func TestIngestAndDownloadPairedAnnotations(t *testing.T) {
	gffContent := "##gff-version 3\nchr1\tRefSeq\tgene\t1\t16\t.\t+\t.\tID=gene1\n"

	// Build mock NCBI ZIPs: combined FASTA+GFF for ingest, GFF-only for download.
	makeZip := func(files map[string]string) []byte {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for name, body := range files {
			f, err := zw.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = f.Write([]byte(body))
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}

	combinedZip := makeZip(map[string]string{
		"ncbi_dataset/data/GCF_000001735.4/GCF_000001735.4_TAIR10.1_genomic.fna": ">chr1\nACGTACGTACGTACGT\n",
		"ncbi_dataset/data/GCF_000001735.4/genomic.gff":                          gffContent,
	})
	gffZip := makeZip(map[string]string{
		"ncbi_dataset/data/GCF_000001735.4/genomic.gff": gffContent,
	})

	ncbi := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/genome/accession/GCF_000001735.4/dataset_report":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"reports":[{"accession":"GCF_000001735.4","organism":{"tax_id":3702,"organism_name":"Arabidopsis thaliana"},"assembly_info":{"assembly_name":"TAIR10.1"}}]}`))
		case "/genome/accession/GCF_000001735.4/download":
			if r.URL.Query().Get("include_annotation_type") == "GENOME_GFF" {
				_, _ = w.Write(gffZip)
				return
			}
			_, _ = w.Write(combinedZip)
		case "/direct.gtf":
			_, _ = w.Write([]byte("chr1\tref\texon\t1\t10\t.\t+\t.\tgene_id \"g1\";\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ncbi.Close()

	dir := t.TempDir()
	origStore := storeDir
	storeDir = filepath.Join(dir, "segments")
	defer func() { storeDir = origStore }()

	// Save and restore globals.
	origAcc, origURL, origAPI, origCat := ingestAccession, ingestURL, ingestNCBIAPI, ingestCatalog
	origAsm, origAnnURL, origWithAnn := ingestAssembly, ingestAnnotationURL, ingestWithAnnotation
	origSign, origMir := ingestSignKey, ingestMirrorOut
	defer func() {
		ingestAccession, ingestURL, ingestNCBIAPI, ingestCatalog = origAcc, origURL, origAPI, origCat
		ingestAssembly, ingestAnnotationURL, ingestWithAnnotation = origAsm, origAnnURL, origWithAnn
		ingestSignKey, ingestMirrorOut = origSign, origMir
	}()

	catDir := filepath.Join(dir, "catalog")
	ingestAccession = "GCF_000001735.4"
	ingestURL = ""
	ingestNCBIAPI = ncbi.URL
	ingestCatalog = catDir
	ingestAssembly = ""
	ingestAnnotationURL = ""
	ingestWithAnnotation = true
	ingestSignKey = ""
	ingestMirrorOut = ""

	if err := runIngest(nil, nil); err != nil {
		t.Fatalf("runIngest(--with-annotation) failed: %v", err)
	}

	m, err := manifest.Read(filepath.Join(catDir, "TAIR10.1.manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.AnnotationURL, "include_annotation_type=GENOME_GFF") {
		t.Fatalf("expected auto-populated NCBI GENOME_GFF annotation_url, got %q", m.AnnotationURL)
	}
	gotCatalogGFF, err := os.ReadFile(filepath.Join(catDir, "TAIR10.1.gff3"))
	if err != nil {
		t.Fatalf("expected extracted catalog GFF3: %v", err)
	}
	if string(gotCatalogGFF) != gffContent {
		t.Fatalf("catalog GFF3 content mismatch: %q", gotCatalogGFF)
	}

	// Test downloadPairedAnnotation on both NCBI ZIP URL and direct GTF URL.
	outDir := filepath.Join(dir, "dl")
	savedZipGFF, n, err := downloadPairedAnnotation("TAIR10.1", filepath.Join(outDir, "TAIR10.1.fa"), "", m.AnnotationURL)
	if err != nil {
		t.Fatalf("downloadPairedAnnotation(zip) failed: %v", err)
	}
	if savedZipGFF != filepath.Join(outDir, "TAIR10.1.gff3") || n != int64(len(gffContent)) {
		t.Fatalf("got (%q, %d), want (%q, %d)", savedZipGFF, n, filepath.Join(outDir, "TAIR10.1.gff3"), len(gffContent))
	}
	b, err := os.ReadFile(savedZipGFF)
	if err != nil || string(b) != gffContent {
		t.Fatalf("downloaded ZIP GFF3 content mismatch: %q (err=%v)", b, err)
	}

	savedGTF, _, err := downloadPairedAnnotation("TAIR10.1", filepath.Join(outDir, "TAIR10.1.fa"), "", ncbi.URL+"/direct.gtf")
	if err != nil {
		t.Fatalf("downloadPairedAnnotation(gtf) failed: %v", err)
	}
	if !strings.HasSuffix(savedGTF, ".gtf") {
		t.Fatalf("expected .gtf suffix, got %q", savedGTF)
	}

	// Reject non-HTTP schemes.
	if _, _, err := downloadPairedAnnotation("TAIR10.1", filepath.Join(outDir, "TAIR10.1.fa"), "", "file:///etc/passwd"); err == nil {
		t.Fatalf("expected error for file:// annotation_url")
	}
}
