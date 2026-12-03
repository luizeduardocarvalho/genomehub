package ncbi

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

func report(entries ...string) string {
	out := `{"reports":[`
	for i, e := range entries {
		if i > 0 {
			out += ","
		}
		out += e
	}
	return out + `]}`
}

func entry(acc, name string, taxid int, length string) string {
	return pairedEntry(acc, "", name, taxid, length)
}

func pairedEntry(acc, paired, name string, taxid int, length string) string {
	return `{"accession":"` + acc + `","paired_accession":"` + paired + `","organism":{"tax_id":` + strconv.Itoa(taxid) + `,"organism_name":"Org"},` +
		`"assembly_info":{"assembly_name":"` + name + `","assembly_level":"Chromosome"},` +
		`"assembly_stats":{"total_sequence_length":"` + length + `"}}`
}

func serve(t *testing.T, routes map[string]string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := routes[r.URL.Path]
		if !ok {
			// NCBI answers unknown names with 200 and an error message, no reports.
			w.Write([]byte(`{"messages":[{"error":{"message":"No genomes found"}}]}`))
			return
		}
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL)
}

func TestAssemblyByNamePrefersRefSeqCopy(t *testing.T) {
	c := serve(t, map[string]string{
		"/genome/assembly_name/ASM1v1/dataset_report": report(
			// Real NCBI data: the twins' versions differ, only paired_accession links them.
			pairedEntry("GCA_000011425.1", "GCF_000011425.2", "ASM1v1", 227321, "29828291"),
			pairedEntry("GCF_000011425.2", "GCA_000011425.1", "ASM1v1", 227321, "29828291"),
		),
	})
	a, err := c.AssemblyByName("ASM1v1")
	if err != nil {
		t.Fatal(err)
	}
	if a.Accession != "GCF_000011425.2" || a.Source() != "NCBI RefSeq" {
		t.Fatalf("got %s (%s), want the RefSeq copy", a.Accession, a.Source())
	}
	if a.TotalLength != 29828291 || a.TaxonomyID != 227321 || a.AssemblyLevel != "Chromosome" {
		t.Fatalf("fields not decoded: %+v", a)
	}
}

func TestAssemblyLengthDecodingIsTolerant(t *testing.T) {
	for raw, want := range map[string]int64{`"123"`: 123, `456`: 456, `""`: 0, `null`: 0, `"n/a"`: 0} {
		c := serve(t, map[string]string{
			"/genome/accession/GCF_1.1/dataset_report": `{"reports":[{"accession":"GCF_1.1","assembly_info":{"assembly_name":"a"},"assembly_stats":{"total_sequence_length":` + raw + `}}]}`,
		})
		a, err := c.AssemblyByAccession("GCF_1.1")
		if err != nil || a.TotalLength != want {
			t.Errorf("length %s: got %d, %v; want %d", raw, a.TotalLength, err, want)
		}
	}
}

func TestAssemblyByNameRejectsDistinctGenomesSharingAName(t *testing.T) {
	c := serve(t, map[string]string{
		"/genome/assembly_name/v1/dataset_report": report(
			entry("GCA_000000001.1", "v1", 1, "100"),
			entry("GCA_000000002.1", "v1", 2, "200"),
		),
	})
	if _, err := c.AssemblyByName("v1"); err == nil {
		t.Fatal("two different assemblies named v1 must be reported as ambiguous")
	}
}

func TestAssemblyByNameIgnoresInexactMatches(t *testing.T) {
	c := serve(t, map[string]string{
		"/genome/assembly_name/TAIR10/dataset_report": report(entry("GCF_1.1", "TAIR10.1", 3702, "1")),
	})
	if _, err := c.AssemblyByName("TAIR10"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestAssemblyByNameUnknownIsNotFound(t *testing.T) {
	c := serve(t, nil)
	if _, err := c.AssemblyByName("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestLineage(t *testing.T) {
	c := serve(t, map[string]string{
		"/taxonomy/taxon/227321/dataset_report": `{"reports":[{"taxonomy":{"classification":{
			"domain":{"name":"Eukaryota","id":2759},"kingdom":{"name":"Fungi","id":4751},
			"family":{"name":"Aspergillaceae","id":1},"genus":{"name":"Aspergillus","id":2},
			"species":{"name":"Aspergillus nidulans","id":3}}}}]}`,
	})
	l, err := c.Lineage(227321)
	if err != nil {
		t.Fatal(err)
	}
	if l.Domain != "Eukaryota" || l.Kingdom != "Fungi" || l.Species != "Aspergillus nidulans" || l.Phylum != "" {
		t.Fatalf("unexpected lineage: %+v", *l)
	}
	if _, err := c.Lineage(1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown taxid: err = %v, want ErrNotFound", err)
	}
}

func TestLineageVirusUsesAcellularRoot(t *testing.T) {
	c := serve(t, map[string]string{
		"/taxonomy/taxon/2697049/dataset_report": `{"reports":[{"taxonomy":{"classification":{
			"kingdom":{"name":"Orthornavirae"},"family":{"name":"Coronaviridae"},
			"realm":{"name":"Riboviria"},"acellular_root":{"name":"Viruses"}}}}]}`,
	})
	l, err := c.Lineage(2697049)
	if err != nil {
		t.Fatal(err)
	}
	if l.Domain != "Viruses" || l.Kingdom != "Orthornavirae" {
		t.Fatalf("virus lineage = %+v, want domain Viruses", *l)
	}
}
