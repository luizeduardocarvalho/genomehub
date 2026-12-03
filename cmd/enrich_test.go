package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/sign"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
	"github.com/spf13/cobra"
)

// fakeNCBI serves one assembly "ASM1v1" (1000 bp, taxid 42) plus its lineage,
// and counts requests so tests can assert skipped manifests cost nothing.
func fakeNCBI(t *testing.T, totalLength string) (string, *int) {
	t.Helper()
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		switch r.URL.Path {
		case "/genome/assembly_name/ASM1v1/dataset_report", "/genome/accession/GCF_000000001.1/dataset_report":
			w.Write([]byte(`{"reports":[{"accession":"GCF_000000001.1",
				"organism":{"tax_id":42,"organism_name":"Testus example NCBI"},
				"assembly_info":{"assembly_name":"ASM1v1","assembly_level":"Complete Genome"},
				"assembly_stats":{"total_sequence_length":"` + totalLength + `"}}]}`))
		case "/taxonomy/taxon/42/dataset_report":
			w.Write([]byte(`{"reports":[{"taxonomy":{"classification":{
				"domain":{"name":"Bacteria"},"phylum":{"name":"Testota"},
				"family":{"name":"Testaceae"},"genus":{"name":"Testus"},"species":{"name":"Testus example"}}}}]}`))
		default:
			w.Write([]byte(`{"messages":[{"error":{"message":"No genomes found"}}]}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &hits
}

func writeEnrichManifest(t *testing.T, dir, assembly, organism string, bases int) string {
	t.Helper()
	m := &manifest.Manifest{
		Version: 3, Assembly: assembly, Organism: organism, TotalBases: bases, License: "CC0-1.0",
		Chromosomes: []manifest.Chromosome{{Name: "chr1", Length: bases, Hash: "blake3:aa",
			Segments: []manifest.Segment{{Hash: "blake3:bb", Length: bases}}}},
	}
	p := filepath.Join(dir, assembly+".manifest.json")
	if err := m.Write(p); err != nil {
		t.Fatal(err)
	}
	return p
}

func runEnrichForTest(t *testing.T, catalog, api string, mutate func()) (string, error) {
	t.Helper()
	prev := struct {
		cat, api, key string
		asm, acc      []string
		force, dry    bool
	}{enrichCatalog, enrichNCBIAPI, enrichSignKey, enrichAssemblies, enrichAccessions, enrichForce, enrichDryRun}
	prevDelay := enrichDelay
	t.Cleanup(func() {
		enrichCatalog, enrichNCBIAPI, enrichSignKey = prev.cat, prev.api, prev.key
		enrichAssemblies, enrichAccessions, enrichForce, enrichDryRun = prev.asm, prev.acc, prev.force, prev.dry
		enrichDelay = prevDelay
	})
	enrichCatalog, enrichNCBIAPI, enrichSignKey = catalog, api, ""
	enrichAssemblies, enrichAccessions, enrichForce, enrichDryRun = nil, nil, false, false
	enrichDelay = 0
	if mutate != nil {
		mutate()
	}
	var buf strings.Builder
	c := &cobra.Command{}
	c.SetOut(&buf)
	err := runEnrich(c, nil)
	return buf.String(), err
}

func TestEnrichFillsMetadataAndRemovesStaleSignature(t *testing.T) {
	api, _ := fakeNCBI(t, "1000")
	dir := t.TempDir()
	p := writeEnrichManifest(t, dir, "ASM1v1", "Testus example curated", 1000)
	os.WriteFile(p+".sig", []byte("old signature"), 0o644)

	out, err := runEnrichForTest(t, dir, api, nil)
	if err != nil {
		t.Fatalf("enrich: %v\n%s", err, out)
	}
	m, err := manifest.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	if m.Accession != "GCF_000000001.1" || m.TaxonomyID != 42 || m.AssemblyLevel != "Complete Genome" || m.Source != "NCBI RefSeq" {
		t.Fatalf("metadata not filled: %+v", m)
	}
	if m.Lineage == nil || m.Lineage.Family != "Testaceae" || m.Lineage.Domain != "Bacteria" {
		t.Fatalf("lineage not filled: %+v", m.Lineage)
	}
	// Curated fields and content are untouched.
	if m.Organism != "Testus example curated" || m.License != "CC0-1.0" || m.Version != 3 || len(m.Chromosomes) != 1 {
		t.Fatalf("enrich changed curated fields or content: %+v", m)
	}
	if _, err := os.Stat(p + ".sig"); !os.IsNotExist(err) {
		t.Fatal("a signature over the old bytes must be removed, or mirror would publish a signature that fails verification")
	}
	if !strings.Contains(out, "re-sign") {
		t.Fatalf("output should tell the operator to re-sign:\n%s", out)
	}
}

func TestEnrichReSignsWithKey(t *testing.T) {
	api, _ := fakeNCBI(t, "1000")
	dir := t.TempDir()
	p := writeEnrichManifest(t, dir, "ASM1v1", "", 1000)
	signer, _ := sign.Generate()
	keyPath := filepath.Join(t.TempDir(), "origin.key")
	os.WriteFile(keyPath, []byte(signer.PrivateHex()+"\n"), 0o600)

	if out, err := runEnrichForTest(t, dir, api, func() { enrichSignKey = keyPath }); err != nil {
		t.Fatalf("enrich: %v\n%s", err, out)
	}
	raw, _ := os.ReadFile(p)
	sig, err := os.ReadFile(p + ".sig")
	if err != nil {
		t.Fatal("expected a fresh signature")
	}
	if ok, _ := sign.Verify(signer.PublicHex(), raw, sig); !ok {
		t.Fatal("re-signed manifest does not verify")
	}
	m, _ := manifest.Read(p)
	if m.Organism != "Testus example NCBI" {
		t.Fatalf("empty organism should be filled from NCBI, got %q", m.Organism)
	}
}

func TestEnrichRejectsLengthMismatch(t *testing.T) {
	api, _ := fakeNCBI(t, "5000") // NCBI's ASM1v1 is 5x larger than ours
	dir := t.TempDir()
	p := writeEnrichManifest(t, dir, "ASM1v1", "", 1000)
	before, _ := os.ReadFile(p)

	out, err := runEnrichForTest(t, dir, api, nil)
	if err == nil || !strings.Contains(out, "not the same genome") {
		t.Fatalf("expected a length-mismatch failure, err=%v\n%s", err, out)
	}
	after, _ := os.ReadFile(p)
	if string(before) != string(after) {
		t.Fatal("a rejected match must not modify the manifest")
	}
}

func TestEnrichDryRunWritesNothingAndCompleteManifestsAreSkipped(t *testing.T) {
	api, hits := fakeNCBI(t, "1000")
	dir := t.TempDir()
	p := writeEnrichManifest(t, dir, "ASM1v1", "", 1000)
	before, _ := os.ReadFile(p)

	out, err := runEnrichForTest(t, dir, api, func() { enrichDryRun = true })
	if err != nil || !strings.Contains(out, "1 would enrich") {
		t.Fatalf("dry run: err=%v\n%s", err, out)
	}
	if after, _ := os.ReadFile(p); string(before) != string(after) {
		t.Fatal("dry run modified the manifest")
	}

	if _, err := runEnrichForTest(t, dir, api, nil); err != nil {
		t.Fatal(err)
	}
	*hits = 0
	out, err = runEnrichForTest(t, dir, api, nil)
	if err != nil || !strings.Contains(out, "skipped") || *hits != 0 {
		t.Fatalf("complete manifest should be skipped without NCBI calls (hits=%d): %v\n%s", *hits, err, out)
	}
}

func TestEnrichRefusesMatchWithUnknownLength(t *testing.T) {
	api, _ := fakeNCBI(t, "") // NCBI omits total_sequence_length
	dir := t.TempDir()
	p := writeEnrichManifest(t, dir, "ASM1v1", "", 1000)
	before, _ := os.ReadFile(p)
	out, err := runEnrichForTest(t, dir, api, nil)
	if err == nil || !strings.Contains(out, "refusing an unverified match") {
		t.Fatalf("expected refusal, err=%v\n%s", err, out)
	}
	if after, _ := os.ReadFile(p); string(before) != string(after) {
		t.Fatal("an unverifiable match must not modify the manifest")
	}
}

func TestEnrichNeverLeavesASignatureBesideChangedBytes(t *testing.T) {
	api, _ := fakeNCBI(t, "1000")
	dir := t.TempDir()
	p := writeEnrichManifest(t, dir, "ASM1v1", "", 1000)
	// A .sig that cannot be removed (a non-empty directory) must stop enrich
	// before the manifest is rewritten.
	os.MkdirAll(filepath.Join(p+".sig", "x"), 0o755)
	before, _ := os.ReadFile(p)
	if _, err := runEnrichForTest(t, dir, api, nil); err == nil {
		t.Fatal("expected failure removing the old signature")
	}
	if after, _ := os.ReadFile(p); string(before) != string(after) {
		t.Fatal("manifest changed while its old signature is still in place")
	}
}

func TestEnrichUnknownNameSuggestsPin(t *testing.T) {
	api, _ := fakeNCBI(t, "1000")
	dir := t.TempDir()
	writeEnrichManifest(t, dir, "Phypa_V3", "", 1000)
	out, err := runEnrichForTest(t, dir, api, nil)
	if err == nil || !strings.Contains(out, "--accession Phypa_V3=") {
		t.Fatalf("expected a pin suggestion, err=%v\n%s", err, out)
	}
	// Pinning resolves it.
	if out, err := runEnrichForTest(t, dir, api, func() { enrichAccessions = []string{"Phypa_V3=GCF_000000001.1"} }); err != nil {
		t.Fatalf("pinned enrich: %v\n%s", err, out)
	}
}

func TestMirrorWritesGenomeSummaryAndSignedFlag(t *testing.T) {
	prevStore, prevCat, prevOut, prevKey := storeDir, mirrorCatalog, mirrorOut, mirrorSignKey
	t.Cleanup(func() { storeDir, mirrorCatalog, mirrorOut, mirrorSignKey = prevStore, prevCat, prevOut, prevKey })

	storeDir = filepath.Join(t.TempDir(), "segments")
	s, err := store.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	seq := []byte(strings.Repeat("ACGT", 50))
	h, err := s.Put(seq)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()

	mirrorCatalog = t.TempDir()
	m := &manifest.Manifest{
		Version: 1, Assembly: "G1", Organism: "Testus", Accession: "GCF_1.1", TaxonomyID: 42,
		AssemblyLevel: "Chromosome", Lineage: &manifest.Lineage{Domain: "Bacteria", Genus: "Testus"},
		TotalBases: len(seq) * 2,
		Chromosomes: []manifest.Chromosome{
			{Name: "chr1", Length: len(seq), Segments: []manifest.Segment{{Hash: "blake3:" + h, Length: len(seq)}}},
			{Name: "chr2", Length: len(seq), Segments: []manifest.Segment{{Hash: "blake3:" + h, Length: len(seq)}}},
		},
	}
	if err := m.Write(filepath.Join(mirrorCatalog, "G1.manifest.json")); err != nil {
		t.Fatal(err)
	}
	mirrorOut = t.TempDir()
	mirrorSignKey = ""
	if _, err := captureStdout(t, func() error { return runMirror(nil, nil) }); err != nil {
		t.Fatal(err)
	}

	var sum httpapi.GenomeSummary
	raw, err := os.ReadFile(filepath.Join(mirrorOut, "genomes", "G1", "summary.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &sum); err != nil {
		t.Fatal(err)
	}
	if len(sum.Sequences) != 2 || sum.Sequences[1].Name != "chr2" || sum.Sequences[0].Length != len(seq) {
		t.Fatalf("sequences = %+v", sum.Sequences)
	}
	if sum.Segments != 1 || sum.Chromosomes != 2 || sum.Lineage == nil || sum.Lineage.Genus != "Testus" || sum.Signed {
		t.Fatalf("summary entry = %+v", sum.RegistryEntry)
	}
	if strings.Contains(string(raw), "blake3:"+h) {
		t.Fatal("summary must not carry segment hashes")
	}

	var reg []httpapi.RegistryEntry
	raw, _ = os.ReadFile(filepath.Join(mirrorOut, "registry.json"))
	json.Unmarshal(raw, &reg)
	if len(reg) != 1 || reg[0].AssemblyLevel != "Chromosome" || reg[0].Chromosomes != 2 || reg[0].Signed {
		t.Fatalf("registry = %+v", reg)
	}

	// With a signing key the registry advertises the signature.
	signer, _ := sign.Generate()
	keyPath := filepath.Join(t.TempDir(), "origin.key")
	os.WriteFile(keyPath, []byte(signer.PrivateHex()+"\n"), 0o600)
	mirrorSignKey = keyPath
	if _, err := captureStdout(t, func() error { return runMirror(nil, nil) }); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(filepath.Join(mirrorOut, "registry.json"))
	reg = nil
	json.Unmarshal(raw, &reg)
	if len(reg) != 1 || !reg[0].Signed {
		t.Fatalf("signed mirror registry = %+v", reg)
	}
}

func TestMirrorMetadataOnlyNeedsNoStore(t *testing.T) {
	prevStore, prevCat, prevOut, prevKey, prevMeta := storeDir, mirrorCatalog, mirrorOut, mirrorSignKey, mirrorMetaOnly
	t.Cleanup(func() {
		storeDir, mirrorCatalog, mirrorOut, mirrorSignKey, mirrorMetaOnly = prevStore, prevCat, prevOut, prevKey, prevMeta
	})
	// The store does not exist: segments for this manifest were uploaded long ago.
	storeDir = filepath.Join(t.TempDir(), "missing-store")
	mirrorCatalog = t.TempDir()
	writeEnrichManifest(t, mirrorCatalog, "G1", "Testus", 1000)
	signer, _ := sign.Generate()
	keyPath := filepath.Join(t.TempDir(), "origin.key")
	os.WriteFile(keyPath, []byte(signer.PrivateHex()+"\n"), 0o600)
	mirrorOut, mirrorSignKey, mirrorMetaOnly = t.TempDir(), keyPath, true

	out, err := captureStdout(t, func() error { return runMirror(nil, nil) })
	if err != nil {
		t.Fatalf("metadata-only mirror: %v\n%s", err, out)
	}
	for _, key := range []string{"registry.json", "pubkey", "genomes/G1/manifest", "genomes/G1/manifest.sig", "genomes/G1/summary.json"} {
		if _, err := os.Stat(filepath.Join(mirrorOut, filepath.FromSlash(key))); err != nil {
			t.Errorf("missing %s: %v", key, err)
		}
	}
	if _, err := os.Stat(filepath.Join(mirrorOut, "segments")); !os.IsNotExist(err) {
		t.Error("metadata-only mirror must not write segments")
	}
	if _, err := os.Stat(storeDir); !os.IsNotExist(err) {
		t.Error("metadata-only mirror must not create the store")
	}
	raw, _ := os.ReadFile(filepath.Join(mirrorOut, "registry.json"))
	var reg []httpapi.RegistryEntry
	json.Unmarshal(raw, &reg)
	if len(reg) != 1 || !reg[0].Signed {
		t.Fatalf("registry = %+v", reg)
	}
}
