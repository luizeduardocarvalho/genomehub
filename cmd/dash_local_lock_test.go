package cmd

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

func TestSaveLocalWhileTheNodeHoldsTheStore(t *testing.T) {
	nodeDir := t.TempDir()
	nodeStorePath := filepath.Join(nodeDir, "segments")
	nodeStore, err := store.Open(nodeStorePath)
	if err != nil {
		t.Fatal(err)
	}
	defer nodeStore.Close()

	seq := []byte("ACGTACGTACGTACGTTTTTGGGGCCCCAAAA")
	h, err := nodeStore.Put(seq)
	if err != nil {
		t.Fatal(err)
	}
	catDir := filepath.Join(nodeDir, "catalog")
	if err := os.MkdirAll(catDir, 0o755); err != nil {
		t.Fatal(err)
	}
	m := manifest.Manifest{Assembly: "Held", Version: 1, Chromosomes: []manifest.Chromosome{{
		Name: "chr1", Length: len(seq), Hash: "blake3:" + store.HashBytes(seq),
		Segments: []manifest.Segment{{Hash: "blake3:" + h, Length: len(seq)}},
	}}}
	if err := m.Write(filepath.Join(catDir, "Held.manifest.json")); err != nil {
		t.Fatal(err)
	}
	cat, err := httpapi.ScanCatalog(catDir)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(httpapi.NewHandler(nodeStore, cat, "", "", "", ""))
	defer srv.Close()

	outDir := t.TempDir()
	start := time.Now()
	path, bases, _, _, err := saveLocalFASTA(srv.URL, "", "Held", outDir, nodeStorePath)
	if err != nil {
		t.Fatalf("save while the node holds the store: %v", err)
	}
	if el := time.Since(start); el > 5*time.Second {
		t.Fatalf("waited %s for a store the node never releases", el)
	}
	got, err := fasta.Read(path)
	if err != nil || len(got) != 1 || !bytes.Equal(got[0].Sequence, seq) || bases != int64(len(seq)) {
		t.Fatalf("saved FASTA = %+v, %d bases, %v", got, bases, err)
	}
}

func TestSaveLocalFetchesMissingPiecesFromTheMirror(t *testing.T) {
	partA, partB := []byte("ACGTACGTACGTACGTACGT"), []byte("TTTTGGGGCCCCAAAATTTT")
	open := func(name string) *store.Store {
		s, err := store.Open(filepath.Join(t.TempDir(), name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	nodeStore, mirrorStore := open("node"), open("mirror")
	hA, _ := nodeStore.Put(partA) // the node has only the first piece
	mirrorStore.Put(partA)
	hB, _ := mirrorStore.Put(partB)
	full := append(append([]byte{}, partA...), partB...)

	catDir := t.TempDir()
	m := manifest.Manifest{Assembly: "Partial", Version: 1, Chromosomes: []manifest.Chromosome{{
		Name: "chr1", Length: len(full), Hash: "blake3:" + store.HashBytes(full),
		Segments: []manifest.Segment{{Hash: "blake3:" + hA, Length: len(partA)}, {Hash: "blake3:" + hB, Length: len(partB)}},
	}}}
	if err := m.Write(filepath.Join(catDir, "Partial.manifest.json")); err != nil {
		t.Fatal(err)
	}
	cat, err := httpapi.ScanCatalog(catDir)
	if err != nil {
		t.Fatal(err)
	}
	node := httptest.NewServer(httpapi.NewHandler(nodeStore, cat, "", "", "", ""))
	defer node.Close()
	mirror := httptest.NewServer(httpapi.NewHandler(mirrorStore, cat, "", "", "", ""))
	defer mirror.Close()
	t.Setenv("GENOMEHUB_CONFIG", filepath.Join(t.TempDir(), "none.json"))
	t.Setenv("GENOMEHUB_SERVER", mirror.URL)

	path, _, fetched, _, err := saveLocalFASTA(node.URL, "", "Partial", t.TempDir(), filepath.Join(t.TempDir(), "segments"))
	if err != nil {
		t.Fatalf("save a partially seeded genome: %v", err)
	}
	got, err := fasta.Read(path)
	if err != nil || len(got) != 1 || !bytes.Equal(got[0].Sequence, full) || fetched != 2 {
		t.Fatalf("saved %+v (fetched %d), %v", got, fetched, err)
	}
}
