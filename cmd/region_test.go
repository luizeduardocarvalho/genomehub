package cmd

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

func TestDownloadRegionFetchesOnlyOverlappingSegments(t *testing.T) {
	// Build a 6-segment chr1 (each segment 10 bp = 60 bp total) and 2-segment chr2.
	srvDir := t.TempDir()
	srvStore, err := store.Open(filepath.Join(srvDir, "segments"))
	if err != nil {
		t.Fatal(err)
	}
	defer srvStore.Close()

	chr1Chunks := [][]byte{
		[]byte("AAAAAAAAAA"), // [0,10)   1-based 1-10
		[]byte("CCCCCCCCCC"), // [10,20)  1-based 11-20
		[]byte("GGGGGGGGGG"), // [20,30)  1-based 21-30
		[]byte("TTTTTTTTTT"), // [30,40)  1-based 31-40
		[]byte("ACGTACGTAC"), // [40,50)  1-based 41-50
		[]byte("TGCATGCATG"), // [50,60)  1-based 51-60
	}
	var chr1Full []byte
	var chr1Segs []manifest.Segment
	for _, ch := range chr1Chunks {
		h, err := srvStore.Put(ch)
		if err != nil {
			t.Fatal(err)
		}
		chr1Full = append(chr1Full, ch...)
		chr1Segs = append(chr1Segs, manifest.Segment{Hash: "blake3:" + h, Length: len(ch)})
	}

	chr2Seq := []byte("ATGCCCGGGTTT")
	h2, err := srvStore.Put(chr2Seq)
	if err != nil {
		t.Fatal(err)
	}

	m := manifest.Manifest{
		Version:  1,
		Assembly: "RegTest",
		Chromosomes: []manifest.Chromosome{
			{Name: "chr1", Length: len(chr1Full), Hash: "blake3:" + store.HashBytes(chr1Full), Segments: chr1Segs},
			{Name: "chr2", Length: len(chr2Seq), Hash: "blake3:" + store.HashBytes(chr2Seq), Segments: []manifest.Segment{{Hash: "blake3:" + h2, Length: len(chr2Seq)}}},
		},
	}
	catDir := filepath.Join(srvDir, "catalog")
	if err := os.MkdirAll(catDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(catDir, "RegTest.manifest.json")
	if err := m.Write(manifestPath); err != nil {
		t.Fatal(err)
	}
	cat, err := httpapi.ScanCatalog(catDir)
	if err != nil {
		t.Fatal(err)
	}

	var segRequests atomic.Int64
	baseHandler := httpapi.NewHandler(srvStore, cat, "", "", "", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/segments/") {
			segRequests.Add(1)
		}
		baseHandler.ServeHTTP(w, r)
	}))
	defer srv.Close()

	// Fresh client store: request ONLY chr1:26-35 (1-based inclusive -> 0-based [25, 35)).
	// That spans ONLY segments 2 ("GGGGGGGGGG") and 3 ("TTTTTTTTTT") -> "GGGGGTTTTT"!
	clientDir := t.TempDir()
	clientStore, err := store.Open(filepath.Join(clientDir, "segments"))
	if err != nil {
		t.Fatal(err)
	}
	defer clientStore.Close()

	origStore := storeDir
	storeDir = filepath.Join(clientDir, "segments")
	defer func() { storeDir = origStore }()

	regs, err := loadRegions([]string{"chr1:26-35"}, "")
	if err != nil {
		t.Fatal(err)
	}
	d := &downloader{
		server:   srv.URL,
		store:    clientStore,
		parallel: 4,
		regions:  regs,
		quiet:    true,
	}
	got, err := d.fetchGenome("RegTest")
	if err != nil {
		t.Fatalf("fetchGenome with region failed: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d records, want 1", len(got))
	}
	if got[0].Name != "chr1:26-35" || string(got[0].Sequence) != "GGGGGTTTTT" {
		t.Fatalf("got record %s=%q, want chr1:26-35=%q", got[0].Name, got[0].Sequence, "GGGGGTTTTT")
	}
	if reqs := segRequests.Load(); reqs != 2 {
		t.Fatalf("fetched %d segments over HTTP, want exactly 2 (out of 7 total)", reqs)
	}

	// Test BED extraction locally via reconstructRegionsFromManifest using the server store.
	bedPath := filepath.Join(clientDir, "targets.bed")
	if err := os.WriteFile(bedPath, []byte("chr1\t10\t15\tlocus1\nchr2\t3\t9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bedRegs, err := loadRegions(nil, bedPath)
	if err != nil {
		t.Fatal(err)
	}
	storeDir = filepath.Join(srvDir, "segments")
	// Close srvStore briefly so BadgerDB lock is free for reconstructRegionsFromManifest.
	srvStore.Close()
	rec, err := reconstructRegionsFromManifest(manifestPath, bedRegs)
	if err != nil {
		t.Fatalf("reconstructRegionsFromManifest failed: %v", err)
	}
	if len(rec) != 2 {
		t.Fatalf("got %d BED records, want 2", len(rec))
	}
	if rec[0].Name != "locus1" || !bytes.Equal(rec[0].Sequence, []byte("CCCCC")) {
		t.Fatalf("rec[0] = %s:%q, want locus1:CCCCC", rec[0].Name, rec[0].Sequence)
	}
	if rec[1].Name != "chr2:4-9" || !bytes.Equal(rec[1].Sequence, []byte("CCCGGG")) {
		t.Fatalf("rec[1] = %s:%q, want chr2:4-9:CCCGGG", rec[1].Name, rec[1].Sequence)
	}
}
