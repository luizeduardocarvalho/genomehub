package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

func counter(t *testing.T, known map[string]bool) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/genomes/") && !strings.HasPrefix(r.URL.Path, "/deltas/") {
			http.NotFound(w, r)
			return
		}
		n.Add(1)
		a := strings.Split(strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/genomes/"), "/deltas/"), "/")[0]
		if strings.HasSuffix(r.URL.Path, "/manifest") && known[a] {
			_ = json.NewEncoder(w).Encode(manifest.Manifest{Assembly: a, Version: 1, Chromosomes: []manifest.Chromosome{{
				Name: "c", Length: 4, Segments: []manifest.Segment{{Hash: "blake3:ab", Length: 4}},
			}}})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func TestCoverageLookupAsksTheMirrorFirstAndNeverItself(t *testing.T) {
	mirror, mirrorHits := counter(t, map[string]bool{"Public": true})
	peer, peerHits := counter(t, map[string]bool{"PeerOnly": true})

	var selfHits atomic.Int64
	var node http.Handler
	self := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/genomes/") || strings.HasPrefix(r.URL.Path, "/deltas/") {
			selfHits.Add(1)
		}
		node.ServeHTTP(w, r)
	}))
	defer self.Close()
	tracker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{{"address": self.URL, "online": true}, {"address": peer.URL, "online": true}})
	}))
	defer tracker.Close()

	s, err := store.Open(filepath.Join(t.TempDir(), "segments"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	node = NewHandler(s, &Catalog{}, "", mirror.URL, "", tracker.URL, WithSelfURL(self.URL))

	coverage := func(a string) DiscoverEntry {
		t.Helper()
		resp, err := http.Get(self.URL + "/coverage/" + a)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var e DiscoverEntry
		_ = json.NewDecoder(resp.Body).Decode(&e)
		return e
	}

	if e := coverage("Public"); e.Total != 1 {
		t.Fatalf("Public coverage = %+v", e)
	}
	if peerHits.Load() != 0 || selfHits.Load() != 0 {
		t.Fatalf("a mirror genome queried peers (%d) or the node itself (%d)", peerHits.Load(), selfHits.Load())
	}
	if e := coverage("PeerOnly"); e.Total != 1 {
		t.Fatalf("a genome only a peer has was not found: %+v", e)
	}
	if selfHits.Load() != 0 {
		t.Fatalf("the node asked itself %d times", selfHits.Load())
	}

	before := mirrorHits.Load() + peerHits.Load()
	coverage("Nowhere")
	afterFirst := mirrorHits.Load() + peerHits.Load()
	if afterFirst == before {
		t.Fatal("an unknown genome was not looked up at all")
	}
	coverage("Nowhere")
	coverage("Nowhere")
	if got := mirrorHits.Load() + peerHits.Load(); got != afterFirst {
		t.Fatalf("a known miss was looked up again (%d more requests)", got-afterFirst)
	}
}
