package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
	trackerpkg "github.com/luizeduardocarvalho/genomehub/internal/tracker"
)

// multiSegMirror serves genome G made of five segments, and a peer holding the
// same segments. It returns the mirror URL, the peer URL, and the segment hashes.
func multiSegMirror(t *testing.T) (mirror, peer string, hashes []string) {
	t.Helper()
	open := func(name string) *store.Store {
		s, err := store.Open(filepath.Join(t.TempDir(), name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	origin, peerStore := open("origin"), open("peer")
	var seq []byte
	var segs []manifest.Segment
	for i := 0; i < 5; i++ {
		part := []byte(strings.Repeat(string("ACGT"[i%4]), 64) + fmt.Sprint(i))
		h, err := origin.Put(part)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := peerStore.Put(part); err != nil {
			t.Fatal(err)
		}
		hashes = append(hashes, h)
		segs = append(segs, manifest.Segment{Hash: "blake3:" + h, Length: len(part)})
		seq = append(seq, part...)
	}
	catDir := t.TempDir()
	m := &manifest.Manifest{Version: 1, Assembly: "G", Chromosomes: []manifest.Chromosome{{
		Name: "chr1", Length: len(seq), Hash: "blake3:" + store.HashBytes(seq), Segments: segs,
	}}}
	if err := m.Write(filepath.Join(catDir, "G.manifest.json")); err != nil {
		t.Fatal(err)
	}
	cat, err := httpapi.ScanCatalog(catDir)
	if err != nil {
		t.Fatal(err)
	}
	ms := httptest.NewServer(httpapi.NewHandler(origin, cat, "", "", "", ""))
	t.Cleanup(ms.Close)
	ps := httptest.NewServer(httpapi.NewHandler(peerStore, &httpapi.Catalog{}, "", "", "", ""))
	t.Cleanup(ps.Close)
	return ms.URL, ps.URL, hashes
}

type trackerCounts struct{ batch, single atomic.Int64 }

// fakeTracker answers POST /peers per batchStatus (200 = serve peers/online)
// and GET /peers/{hash} with peers, counting both.
func fakeTracker(t *testing.T, batchStatus int, peers []string, online int) (string, *trackerCounts) {
	t.Helper()
	c := &trackerCounts{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/peers":
			c.batch.Add(1)
			if batchStatus != http.StatusOK {
				http.Error(w, "nope", batchStatus)
				return
			}
			var req trackerpkg.BatchPeersRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			resp := trackerpkg.BatchPeersResponse{Peers: map[string][]string{}, Online: online}
			if len(peers) > 0 {
				for _, h := range req.Hashes {
					resp.Peers[h] = peers
				}
			}
			_ = json.NewEncoder(w).Encode(resp)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/peers/"):
			c.single.Add(1)
			_ = json.NewEncoder(w).Encode(map[string][]string{"peers": peers})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, c
}

func batchClient(t *testing.T, mirror, tracker string) *downloader {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "client"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	prev := storeDir
	storeDir = filepath.Join(t.TempDir(), "segments")
	t.Cleanup(func() { storeDir = prev })
	return &downloader{server: mirror, tracker: tracker, store: st, parallel: 3, quiet: true}
}

func TestDownloadBatchesTrackerLookups(t *testing.T) {
	mirror, peer, _ := multiSegMirror(t)
	tr, c := fakeTracker(t, http.StatusOK, []string{peer}, 1)
	d := batchClient(t, mirror, tr)
	if _, err := d.fetchGenome("G"); err != nil {
		t.Fatal(err)
	}
	if c.batch.Load() != 1 || c.single.Load() != 0 {
		t.Fatalf("tracker calls: batch=%d single=%d, want 1/0", c.batch.Load(), c.single.Load())
	}
	if d.fromPeer.Load() != 5 || d.fromOrigin.Load() != 0 {
		t.Fatalf("sources: peer=%d origin=%d, want 5/0", d.fromPeer.Load(), d.fromOrigin.Load())
	}
}

func TestDownloadSkipsTrackerWhenSwarmIsEmpty(t *testing.T) {
	mirror, _, _ := multiSegMirror(t)
	tr, c := fakeTracker(t, http.StatusOK, nil, 0)
	d := batchClient(t, mirror, tr)
	if _, err := d.fetchGenome("G"); err != nil {
		t.Fatal(err)
	}
	if c.batch.Load() != 1 || c.single.Load() != 0 || d.fromOrigin.Load() != 5 {
		t.Fatalf("batch=%d single=%d origin=%d, want 1/0/5", c.batch.Load(), c.single.Load(), d.fromOrigin.Load())
	}
}

func TestDownloadFallsBackToPerSegmentOnLegacyTracker(t *testing.T) {
	mirror, peer, _ := multiSegMirror(t)
	tr, c := fakeTracker(t, http.StatusNotFound, []string{peer}, 1)
	d := batchClient(t, mirror, tr)
	if _, err := d.fetchGenome("G"); err != nil {
		t.Fatal(err)
	}
	if c.batch.Load() != 1 || c.single.Load() != 5 || d.fromPeer.Load() != 5 {
		t.Fatalf("batch=%d single=%d peer=%d, want 1/5/5", c.batch.Load(), c.single.Load(), d.fromPeer.Load())
	}
}

func TestDownloadUsesMirrorWhenTrackerIsDown(t *testing.T) {
	mirror, _, _ := multiSegMirror(t)
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()
	d := batchClient(t, mirror, deadURL)
	start := time.Now()
	if _, err := d.fetchGenome("G"); err != nil {
		t.Fatal(err)
	}
	if d.fromOrigin.Load() != 5 {
		t.Fatalf("origin = %d, want 5", d.fromOrigin.Load())
	}
	if el := time.Since(start); el > 5*time.Second {
		t.Fatalf("a dead tracker stalled the download for %s", el)
	}
}

func TestDownloadAgainstRealTrackerBatch(t *testing.T) {
	mirror, peer, hashes := multiSegMirror(t)
	reg := trackerpkg.NewRegistry(time.Minute)
	trSrv := httptest.NewServer(reg.Handler())
	t.Cleanup(trSrv.Close)
	body, _ := json.Marshal(map[string]any{"node_id": "p1", "address": peer, "kind": "node", "hashes": hashes[:3]})
	resp, err := http.Post(trSrv.URL+"/announce", "application/json", bytes.NewReader(body))
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("announce: %v %v", resp, err)
	}
	d := batchClient(t, mirror, trSrv.URL)
	if _, err := d.fetchGenome("G"); err != nil {
		t.Fatal(err)
	}
	if d.fromPeer.Load() != 3 || d.fromOrigin.Load() != 2 {
		t.Fatalf("peer=%d origin=%d, want 3 from the peer, 2 from the mirror", d.fromPeer.Load(), d.fromOrigin.Load())
	}
}
