package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
)

func TestNodeServesGenomeSummary(t *testing.T) {
	s := openStore(t)
	catDir := t.TempDir()
	makeGenome(t, s, catDir, "G1", "Testus", map[string][]byte{"chr1": []byte("ACGTACGT")})
	os.WriteFile(filepath.Join(catDir, "G1.manifest.json.sig"), []byte("sig"), 0o644)
	cat, err := httpapi.ScanCatalog(catDir)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(httpapi.NewHandler(s, cat, "", "", catDir, ""))
	defer srv.Close()

	var sum httpapi.GenomeSummary
	getJSON(t, srv.URL+"/genomes/G1/summary.json", &sum)
	if sum.Assembly != "G1" || sum.Organism != "Testus" || !sum.Signed || sum.Chromosomes != 1 {
		t.Fatalf("summary = %+v", sum.RegistryEntry)
	}
	if len(sum.Sequences) != 1 || sum.Sequences[0].Name != "chr1" || sum.Sequences[0].Length != 8 {
		t.Fatalf("sequences = %+v", sum.Sequences)
	}

	for _, path := range []string{"/registry", "/registry.json"} {
		var reg []httpapi.RegistryEntry
		getJSON(t, srv.URL+path, &reg)
		if len(reg) != 1 || !reg[0].Signed || reg[0].Chromosomes != 1 {
			t.Fatalf("%s = %+v", path, reg)
		}
	}

	resp, err := http.Get(srv.URL + "/genomes/missing/summary.json")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing genome: status %d, want 404", resp.StatusCode)
	}
}

// A tracked manifest's .sig arrives after the manifest is installed; the signed
// flag must follow the file, not whatever was true when the manifest was parsed.
func TestSignedFlagFollowsSigFileAfterCaching(t *testing.T) {
	s := openStore(t)
	catDir := t.TempDir()
	makeGenome(t, s, catDir, "G1", "Testus", map[string][]byte{"chr1": []byte("ACGTACGT")})
	cat, err := httpapi.ScanCatalog(catDir)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(httpapi.NewHandler(s, cat, "", "", catDir, ""))
	defer srv.Close()

	var sum httpapi.GenomeSummary
	getJSON(t, srv.URL+"/genomes/G1/summary.json", &sum) // parses and caches the manifest
	if sum.Signed {
		t.Fatal("no .sig yet, summary claims signed")
	}
	os.WriteFile(filepath.Join(catDir, "G1.manifest.json.sig"), []byte("sig"), 0o644)
	getJSON(t, srv.URL+"/genomes/G1/summary.json", &sum)
	var reg []httpapi.RegistryEntry
	getJSON(t, srv.URL+"/registry.json", &reg)
	if !sum.Signed || len(reg) != 1 || !reg[0].Signed {
		t.Fatalf("after .sig appeared: summary signed=%v registry=%+v", sum.Signed, reg)
	}
}
