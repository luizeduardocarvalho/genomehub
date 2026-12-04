package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

func TestPeerHealthRankingAndCooldown(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	ht := newPeerHealthTracker()
	ht.now = func() time.Time { return now }

	ht.RecordSuccess("http://fast", 5*time.Millisecond)
	ht.RecordSuccess("http://slow", 200*time.Millisecond)

	ranked := ht.RankPeers([]string{"http://slow", "http://fast", "http://new"})
	if len(ranked) != 3 || ranked[0] != "http://fast" || ranked[1] != "http://new" || ranked[2] != "http://slow" {
		t.Fatalf("unexpected ranking: %v (want fast, new, slow)", ranked)
	}

	ht.RecordFailure("http://fast")
	ranked = ht.RankPeers([]string{"http://fast", "http://slow"})
	if len(ranked) != 1 || ranked[0] != "http://slow" {
		t.Fatalf("expected http://fast skipped during cooldown, got %v", ranked)
	}

	now = now.Add(peerBaseCooldown + time.Second)
	ranked = ht.RankPeers([]string{"http://fast", "http://slow"})
	if len(ranked) != 2 {
		t.Fatalf("expected http://fast back after cooldown, got %v", ranked)
	}

	ht.RecordNotFound("http://bloom-peer")
	ranked = ht.RankPeers([]string{"http://bloom-peer"})
	if len(ranked) != 1 {
		t.Fatalf("single Bloom 404 should not exclude peer, got %v", ranked)
	}

	for i := 1; i < peerMaxNotFoundStreak; i++ {
		ht.RecordNotFound("http://bloom-peer")
	}
	ranked = ht.RankPeers([]string{"http://bloom-peer"})
	if len(ranked) != 0 {
		t.Fatalf("expected peer in cooldown after %d consecutive 404s, got %v", peerMaxNotFoundStreak, ranked)
	}
}

func TestDownloadPeerHealthAndBloom404Fallback(t *testing.T) {
	origDir := t.TempDir()
	origStore, err := store.Open(filepath.Join(origDir, "segments"))
	if err != nil {
		t.Fatal(err)
	}
	defer origStore.Close()

	var segs []manifest.Segment
	var fullSeq []byte
	segData := map[string][]byte{}
	for i := 0; i < 8; i++ {
		chunk := []byte(fmt.Sprintf("ACGTACGT%08d", i))
		h, err := origStore.Put(chunk)
		if err != nil {
			t.Fatal(err)
		}
		segData[h] = chunk
		segs = append(segs, manifest.Segment{Hash: "blake3:" + h, Length: len(chunk)})
		fullSeq = append(fullSeq, chunk...)
	}

	catDir := filepath.Join(origDir, "catalog")
	if err := os.MkdirAll(catDir, 0o755); err != nil {
		t.Fatal(err)
	}
	m := manifest.Manifest{
		Version:  1,
		Assembly: "HEALTH1",
		Chromosomes: []manifest.Chromosome{{
			Name:     "chr1",
			Length:   len(fullSeq),
			Hash:     "blake3:" + store.HashBytes(fullSeq),
			Segments: segs,
		}},
	}
	if err := m.Write(filepath.Join(catDir, "HEALTH1.manifest.json")); err != nil {
		t.Fatal(err)
	}
	cat, err := httpapi.ScanCatalog(catDir)
	if err != nil {
		t.Fatal(err)
	}
	originSrv := httptest.NewServer(httpapi.NewHandler(origStore, cat, "", "", "", ""))
	defer originSrv.Close()

	var badHits atomic.Int64
	badPeer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		badHits.Add(1)
		http.Error(w, "internal error", http.StatusInternalServerError)
	}))
	defer badPeer.Close()

	var bloom404Hits atomic.Int64
	bloom404Peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bloom404Hits.Add(1)
		http.NotFound(w, nil)
	}))
	defer bloom404Peer.Close()

	var goodHits atomic.Int64
	goodPeer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		goodHits.Add(1)
		h := r.URL.Path[len("/segments/"):]
		if b, ok := segData[h]; ok {
			_, _ = w.Write(b)
			return
		}
		http.NotFound(w, r)
	}))
	defer goodPeer.Close()

	trackerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string][]string{
			"peers": {badPeer.URL, bloom404Peer.URL, goodPeer.URL},
		})
	}))
	defer trackerSrv.Close()

	clientDir := t.TempDir()
	clientStore, err := store.Open(filepath.Join(clientDir, "segments"))
	if err != nil {
		t.Fatal(err)
	}
	defer clientStore.Close()

	d := &downloader{
		server:   originSrv.URL,
		tracker:  trackerSrv.URL,
		store:    clientStore,
		parallel: 1,
		quiet:    true,
	}
	chroms, err := d.fetchGenome("HEALTH1")
	if err != nil {
		t.Fatalf("fetchGenome failed: %v", err)
	}
	if len(chroms) != 1 || string(chroms[0].Sequence) != string(fullSeq) {
		t.Fatalf("reconstructed sequence mismatch")
	}
	if d.fromPeer.Load() != 8 || d.fromOrigin.Load() != 0 {
		t.Fatalf("expected all 8 segments from healthy peer, got peer=%d origin=%d", d.fromPeer.Load(), d.fromOrigin.Load())
	}
	if badHits.Load() > 1 {
		t.Fatalf("expected broken 500 peer to be put in cooldown after 1 failure, got %d hits", badHits.Load())
	}

	bloomOnlyTracker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string][]string{
			"peers": {bloom404Peer.URL},
		})
	}))
	defer bloomOnlyTracker.Close()

	clientStore2, err := store.Open(filepath.Join(t.TempDir(), "segments"))
	if err != nil {
		t.Fatal(err)
	}
	defer clientStore2.Close()

	d2 := &downloader{
		server:   originSrv.URL,
		tracker:  bloomOnlyTracker.URL,
		store:    clientStore2,
		parallel: 1,
		quiet:    true,
	}
	chroms2, err := d2.fetchGenome("HEALTH1")
	if err != nil {
		t.Fatalf("Bloom 404 fallback to origin failed: %v", err)
	}
	if len(chroms2) != 1 || string(chroms2[0].Sequence) != string(fullSeq) {
		t.Fatalf("fallback reconstructed sequence mismatch")
	}
	if d2.fromOrigin.Load() != 8 {
		t.Fatalf("expected 8 segments from origin fallback, got %d", d2.fromOrigin.Load())
	}
	if d2.bloomMisses.Load() == 0 || d2.peerFallbacks.Load() == 0 {
		t.Fatalf("expected bloomMisses > 0 and peerFallbacks > 0, got bloom=%d fb=%d", d2.bloomMisses.Load(), d2.peerFallbacks.Load())
	}
	if d2.bloomMisses.Load() != peerMaxNotFoundStreak {
		t.Fatalf("expected cooldown after %d consecutive 404s, got %d bloom misses", peerMaxNotFoundStreak, d2.bloomMisses.Load())
	}
}
