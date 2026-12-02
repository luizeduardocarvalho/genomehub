package cmd

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/aligner"
	"github.com/luizeduardocarvalho/genomehub/internal/delta"
	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

func TestDownloadChromSubsetManifestOnlyFetchesSelectedSegments(t *testing.T) {
	tmp := t.TempDir()
	origStore := storeDir
	t.Cleanup(func() {
		storeDir = origStore
		downloadServer, downloadTracker, downloadAssembly, downloadOutput = "", "", "", ""
		downloadVerifyKey, downloadNoVerify, downloadParallel = "", false, 8
		downloadChroms = nil
	})

	originStore, err := store.Open(filepath.Join(tmp, "origin-store"))
	if err != nil {
		t.Fatalf("open origin store: %v", err)
	}
	defer originStore.Close()

	seq1 := bytes.Repeat([]byte("A"), 200)
	seq2 := bytes.Repeat([]byte("C"), 200)
	seq3 := bytes.Repeat([]byte("G"), 200)
	h1, _ := originStore.Put(seq1)
	h2, _ := originStore.Put(seq2)
	h3, _ := originStore.Put(seq3)

	catDir := filepath.Join(tmp, "origin-cat")
	_ = os.MkdirAll(catDir, 0o755)
	m := &manifest.Manifest{
		Version:    1,
		Assembly:   "GEN3",
		Organism:   "Test sp.",
		TotalBases: 600,
		Chromosomes: []manifest.Chromosome{
			{Name: "chr1", Length: len(seq1), Hash: "blake3:" + h1, Segments: []manifest.Segment{{Hash: "blake3:" + h1, Length: len(seq1)}}},
			{Name: "chr2", Length: len(seq2), Hash: "blake3:" + h2, Segments: []manifest.Segment{{Hash: "blake3:" + h2, Length: len(seq2)}}},
			{Name: "chr3", Length: len(seq3), Hash: "blake3:" + h3, Segments: []manifest.Segment{{Hash: "blake3:" + h3, Length: len(seq3)}}},
		},
	}
	if err := m.Write(filepath.Join(catDir, "GEN3.manifest.json")); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	cat, _ := httpapi.ScanCatalog(catDir)
	inner := httpapi.NewHandler(originStore, cat, "", "", catDir, "")

	var mu sync.Mutex
	requested := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requested[r.URL.Path] = true
		mu.Unlock()
		inner.ServeHTTP(w, r)
	}))
	defer srv.Close()

	storeDir = filepath.Join(tmp, "client-store")
	outFA := filepath.Join(tmp, "chr2.fa")
	downloadServer = srv.URL
	downloadAssembly = "GEN3"
	downloadOutput = outFA
	downloadChroms = []string{"chr2"}
	if err := runDownload(nil, nil); err != nil {
		t.Fatalf("runDownload(--chrom chr2): %v", err)
	}

	// Verify only chr2 was written.
	got, err := fasta.Read(outFA)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	if len(got) != 1 || got[0].Name != "chr2" || !bytes.Equal(got[0].Sequence, seq2) {
		t.Fatalf("unexpected chromosomes: %+v", got)
	}

	// Verify chr1 and chr3 segments were NEVER requested over the network.
	if requested["/segments/"+h1] || requested["/segments/"+h3] {
		t.Fatalf("unselected chromosome segments were fetched over HTTP: %v", requested)
	}
	if !requested["/segments/"+h2] {
		t.Fatalf("expected chr2 segment %s to be fetched", h2)
	}

	// Unknown chromosome name must return a clear error listing available chromosomes.
	downloadChroms = []string{"chr99"}
	err = runDownload(nil, nil)
	if err == nil || !strings.Contains(err.Error(), "chr99") || !strings.Contains(err.Error(), "chr2") {
		t.Fatalf("expected informative missing-chrom error, got: %v", err)
	}
}

func TestDownloadChromSubsetDeltaGenome(t *testing.T) {
	tmp := t.TempDir()
	origStore := storeDir
	t.Cleanup(func() {
		storeDir = origStore
		downloadServer, downloadTracker, downloadAssembly, downloadOutput = "", "", "", ""
		downloadVerifyKey, downloadNoVerify, downloadParallel = "", false, 8
		downloadChroms = nil
	})

	originStore, err := store.Open(filepath.Join(tmp, "origin-store"))
	if err != nil {
		t.Fatalf("open origin store: %v", err)
	}
	defer originStore.Close()

	refC1 := bytes.Repeat([]byte("ACGT"), 25)
	refC2 := bytes.Repeat([]byte("TGCA"), 25)
	qryC1 := append([]byte{}, refC1...)
	qryC2 := append([]byte{}, refC2...)
	qryC2[10] = 'A'

	h1, _ := originStore.Put(refC1)
	h2, _ := originStore.Put(refC2)
	catDir := filepath.Join(tmp, "origin-cat")
	_ = os.MkdirAll(catDir, 0o755)
	refM := &manifest.Manifest{
		Version:    1,
		Assembly:   "REF",
		TotalBases: len(refC1) + len(refC2),
		Chromosomes: []manifest.Chromosome{
			{Name: "chr1", Length: len(refC1), Hash: "blake3:" + h1, Segments: []manifest.Segment{{Hash: "blake3:" + h1, Length: len(refC1)}}},
			{Name: "chr2", Length: len(refC2), Hash: "blake3:" + h2, Segments: []manifest.Segment{{Hash: "blake3:" + h2, Length: len(refC2)}}},
		},
	}
	_ = refM.Write(filepath.Join(catDir, "REF.manifest.json"))

	d := delta.Build(
		"QRY", "REF",
		[]fasta.Chromosome{{Name: "chr1", Sequence: refC1}, {Name: "chr2", Sequence: refC2}},
		[]fasta.Chromosome{{Name: "chr1", Sequence: qryC1}, {Name: "chr2", Sequence: qryC2}},
		[]aligner.Block{
			{QueryName: "chr1", QueryStart: 0, QueryEnd: len(qryC1), TargetName: "chr1", TargetStart: 0, TargetEnd: len(refC1), Strand: "+", CIGAR: "100="},
			{QueryName: "chr2", QueryStart: 0, QueryEnd: len(qryC2), TargetName: "chr2", TargetStart: 0, TargetEnd: len(refC2), Strand: "+", CIGAR: "10=1X89="},
		},
	)
	if err := d.WriteBinary(filepath.Join(catDir, "QRY.delta.ghd")); err != nil {
		t.Fatalf("WriteBinary: %v", err)
	}
	cat, _ := httpapi.ScanCatalog(catDir)
	srv := httptest.NewServer(httpapi.NewHandler(originStore, cat, "", "", catDir, ""))
	defer srv.Close()

	storeDir = filepath.Join(tmp, "client-store")
	outFA := filepath.Join(tmp, "qry-chr2.fa")
	downloadServer = srv.URL
	downloadAssembly = "QRY"
	downloadOutput = outFA
	downloadChroms = []string{"chr2"}
	if err := runDownload(nil, nil); err != nil {
		t.Fatalf("runDownload delta --chrom chr2: %v", err)
	}

	got, err := fasta.Read(outFA)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	if len(got) != 1 || got[0].Name != "chr2" || !bytes.Equal(got[0].Sequence, qryC2) {
		t.Fatalf("unexpected delta subset chromosomes: %+v", got)
	}
}
