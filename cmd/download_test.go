package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/delta"
	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/sign"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

func buildSignedTestFixture(t *testing.T) (*sign.Signer, *store.Store, string, []byte) {
	t.Helper()
	signer, err := sign.Generate()
	if err != nil {
		t.Fatal(err)
	}
	originStore, err := store.Open(filepath.Join(t.TempDir(), "origin-store"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { originStore.Close() })

	refSeq := []byte("ACGTACGTACGTACGT")
	refHash, err := originStore.Put(refSeq)
	if err != nil {
		t.Fatal(err)
	}
	refChroms := []fasta.Chromosome{{Name: "chr1", Sequence: refSeq}}

	catDir := t.TempDir()
	refManifest := &manifest.Manifest{
		Version:  1,
		Assembly: "REF",
		Chromosomes: []manifest.Chromosome{{
			Name:     "chr1",
			Length:   len(refSeq),
			Hash:     "blake3:" + refHash,
			Segments: []manifest.Segment{{Hash: "blake3:" + refHash, Length: len(refSeq)}},
		}},
	}
	if err := refManifest.Write(filepath.Join(catDir, "REF.manifest.json")); err != nil {
		t.Fatal(err)
	}

	// Build a valid binary GHD1 delta for ALT against REF.
	altSeq := []byte("ACGTACGTAAAACCCC")
	d := delta.Build("ALT", "REF", refChroms, []fasta.Chromosome{{Name: "chr1", Sequence: altSeq}}, nil)
	tmpDelta := filepath.Join(t.TempDir(), "ALT.delta.ghd")
	if err := d.WriteBinary(tmpDelta); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(tmpDelta)
	if err != nil {
		t.Fatal(err)
	}
	return signer, originStore, catDir, raw
}

func TestVerifyKeyRejectsUnsignedDeltaBypass(t *testing.T) {
	signer, originStore, catDir, deltaBytes := buildSignedTestFixture(t)

	// Sign only the reference manifest; leave the delta unsigned.
	cat, err := httpapi.ScanCatalog(catDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := httpapi.SignCatalogManifests(cat, signer); err != nil {
		t.Fatal(err)
	}

	// Malicious mirror serves an unsigned crafted delta at /deltas/ALT.
	baseHandler := httpapi.NewHandler(originStore, cat, "", "", "", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/deltas/ALT" {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Write(deltaBytes)
			return
		}
		baseHandler.ServeHTTP(w, r)
	}))
	defer srv.Close()

	clientStore, err := store.Open(filepath.Join(t.TempDir(), "client-store"))
	if err != nil {
		t.Fatal(err)
	}
	defer clientStore.Close()
	prevStoreDir := storeDir
	storeDir = filepath.Join(t.TempDir(), "segments")
	t.Cleanup(func() { storeDir = prevStoreDir })

	dl := &downloader{
		server:    srv.URL,
		store:     clientStore,
		parallel:  2,
		verifyPub: signer.PublicHex(),
	}
	if _, err := dl.fetchGenome("ALT"); err == nil || !strings.Contains(err.Error(), "not signed") {
		t.Fatalf("expected unsigned delta rejection, got err=%v", err)
	}
}

func TestVerifyKeyAcceptsSignedDeltaAndRejectsTamperedSig(t *testing.T) {
	signer, originStore, catDir, deltaBytes := buildSignedTestFixture(t)

	// Put delta in catalog and sign everything (manifest + delta).
	deltaPath := filepath.Join(catDir, "ALT.delta.ghd")
	if err := os.WriteFile(deltaPath, deltaBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	cat, err := httpapi.ScanCatalog(catDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := httpapi.SignCatalogManifests(cat, signer); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(httpapi.NewHandler(originStore, cat, "", "", "", ""))
	defer srv.Close()

	clientStore, err := store.Open(filepath.Join(t.TempDir(), "client-store"))
	if err != nil {
		t.Fatal(err)
	}
	defer clientStore.Close()
	prevStoreDir := storeDir
	storeDir = filepath.Join(t.TempDir(), "segments")
	t.Cleanup(func() { storeDir = prevStoreDir })

	dl := &downloader{
		server:    srv.URL,
		store:     clientStore,
		parallel:  2,
		verifyPub: signer.PublicHex(),
	}
	chroms, err := dl.fetchGenome("ALT")
	if err != nil {
		t.Fatalf("signed delta failed verification: %v", err)
	}
	if len(chroms) != 1 || string(chroms[0].Sequence) != "ACGTACGTAAAACCCC" {
		t.Fatalf("unexpected reconstructed delta: %+v", chroms)
	}

	// Wrong public key must fail.
	other, _ := sign.Generate()
	dl.verifyPub = other.PublicHex()
	if _, err := dl.fetchGenome("ALT"); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("expected signature mismatch error, got err=%v", err)
	}
}

func TestVerifyKeyRejectsManifestAssemblySubstitution(t *testing.T) {
	signer, originStore, catDir, _ := buildSignedTestFixture(t)
	cat, err := httpapi.ScanCatalog(catDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := httpapi.SignCatalogManifests(cat, signer); err != nil {
		t.Fatal(err)
	}

	// Malicious peer replays validly signed REF manifest & sig when client asks for VICTIM.
	baseHandler := httpapi.NewHandler(originStore, cat, "", "", "", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/genomes/VICTIM/manifest":
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/genomes/REF/manifest"
			baseHandler.ServeHTTP(w, r2)
			return
		case "/genomes/VICTIM/manifest.sig":
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/genomes/REF/manifest.sig"
			baseHandler.ServeHTTP(w, r2)
			return
		}
		baseHandler.ServeHTTP(w, r)
	}))
	defer srv.Close()

	clientStore, err := store.Open(filepath.Join(t.TempDir(), "client-store"))
	if err != nil {
		t.Fatal(err)
	}
	defer clientStore.Close()
	prevStoreDir := storeDir
	storeDir = filepath.Join(t.TempDir(), "segments")
	t.Cleanup(func() { storeDir = prevStoreDir })

	dl := &downloader{
		server:    srv.URL,
		store:     clientStore,
		parallel:  2,
		verifyPub: signer.PublicHex(),
	}
	if _, err := dl.fetchGenome("VICTIM"); err == nil || !strings.Contains(err.Error(), "does not match requested") {
		t.Fatalf("expected assembly mismatch error, got err=%v", err)
	}
}

func TestVerifyKeySignedDeltaRecipeAndMismatch(t *testing.T) {
	signer, originStore, catDir, deltaBytes := buildSignedTestFixture(t)

	// Store delta as a single chunk and write recipe.
	chunkHash, err := originStore.Put(deltaBytes)
	if err != nil {
		t.Fatal(err)
	}
	recipe := &delta.Recipe{
		Assembly:  "ALT",
		Reference: "REF",
		TotalSize: len(deltaBytes),
		Chunks:    []delta.Chunk{{Hash: chunkHash, Length: len(deltaBytes)}},
	}
	if err := recipe.Write(filepath.Join(catDir, "ALT.deltarecipe.json")); err != nil {
		t.Fatal(err)
	}

	cat, err := httpapi.ScanCatalog(catDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := httpapi.SignCatalogManifests(cat, signer); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(httpapi.NewHandler(originStore, cat, "", "", "", ""))
	defer srv.Close()

	clientStore, err := store.Open(filepath.Join(t.TempDir(), "client-store"))
	if err != nil {
		t.Fatal(err)
	}
	defer clientStore.Close()
	prevStoreDir := storeDir
	storeDir = filepath.Join(t.TempDir(), "segments")
	t.Cleanup(func() { storeDir = prevStoreDir })

	dl := &downloader{
		server:    srv.URL,
		store:     clientStore,
		parallel:  2,
		verifyPub: signer.PublicHex(),
	}
	chroms, err := dl.fetchGenome("ALT")
	if err != nil {
		t.Fatalf("signed recipe delta failed: %v", err)
	}
	if len(chroms) != 1 || string(chroms[0].Sequence) != "ACGTACGTAAAACCCC" {
		t.Fatalf("unexpected reconstructed recipe delta: %+v", chroms)
	}

	// Ensure recipe assembly mismatch is also rejected even if signed.
	badRecipe := *recipe
	badRecipe.Assembly = "OTHER"
	rawBad, _ := json.Marshal(&badRecipe)
	badSig := signer.Sign(rawBad)
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/deltas/ALT":
			w.Write(rawBad)
		case "/deltas/ALT.sig":
			w.Write(badSig)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv2.Close()
	dl.server = srv2.URL
	if _, err := dl.fetchGenome("ALT"); err == nil || !strings.Contains(err.Error(), "does not match requested") {
		t.Fatalf("expected recipe assembly mismatch error, got err=%v", err)
	}
}
