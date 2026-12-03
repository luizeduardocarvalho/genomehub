package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/sign"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
	trackerpkg "github.com/luizeduardocarvalho/genomehub/internal/tracker"
)

func TestBuildAnnounceBodyBloomThresholdAndSignedTrackerDiscovery(t *testing.T) {
	sg, err := sign.Generate()
	if err != nil {
		t.Fatal(err)
	}
	nodeID := sg.PublicHex()
	adv := "http://peer.example:8080"

	hashes := make([]string, 25)
	for i := range hashes {
		hashes[i] = store.HashBytes([]byte(fmt.Sprintf("segment-payload-%d", i)))
	}

	// Below threshold -> exact hashes, Bloom is nil.
	exact := buildAnnounceBody(nodeID, adv, "node", hashes, 100, sg)
	if exact.Bloom != nil {
		t.Fatalf("expected Bloom == nil below threshold, got %+v", exact.Bloom)
	}
	if len(exact.Hashes) != len(hashes) {
		t.Fatalf("expected %d exact hashes, got %d", len(hashes), len(exact.Hashes))
	}

	// Threshold 0 -> always exact hashes.
	alwaysExact := buildAnnounceBody(nodeID, adv, "node", hashes, 0, sg)
	if alwaysExact.Bloom != nil || len(alwaysExact.Hashes) != len(hashes) {
		t.Fatalf("threshold 0 must always send exact hashes")
	}

	// Above threshold -> compact Bloom payload, Hashes omitted, signed with AnnounceDigest.
	bloomBody := buildAnnounceBody(nodeID, adv, "node", hashes, 10, sg)
	if bloomBody.Bloom == nil {
		t.Fatalf("expected Bloom payload above threshold")
	}
	if len(bloomBody.Hashes) != 0 {
		t.Fatalf("expected Hashes omitted when Bloom is sent, got %d", len(bloomBody.Hashes))
	}
	if bloomBody.Bloom.Count != len(hashes) {
		t.Fatalf("bloom count = %d, want %d", bloomBody.Bloom.Count, len(hashes))
	}

	// End-to-end against a tracker with RequireIdentity = true.
	reg := trackerpkg.NewRegistry(time.Minute)
	reg.RequireIdentity = true
	ts := httptest.NewServer(reg.Handler())
	defer ts.Close()

	if err := trackerPost(ts.URL, "/announce", bloomBody); err != nil {
		t.Fatalf("signed Bloom announce rejected by tracker: %v", err)
	}

	// Every announced hash must be discoverable via GET /peers/{hash}.
	for _, h := range hashes {
		resp, err := http.Get(ts.URL + "/peers/" + h)
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			Peers []string `json:"peers"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			resp.Body.Close()
			t.Fatal(err)
		}
		resp.Body.Close()
		if len(out.Peers) != 1 || out.Peers[0] != adv {
			t.Fatalf("GET /peers/%s = %v, want [%s]", h, out.Peers, adv)
		}
	}

	// GET /nodes must report accurate Held count from the Bloom filter.
	resp, err := http.Get(ts.URL + "/nodes")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var nodesResp []struct {
		ID   string `json:"id"`
		Held int    `json:"held"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&nodesResp); err != nil {
		t.Fatal(err)
	}
	if len(nodesResp) != 1 || nodesResp[0].Held != len(hashes) {
		t.Fatalf("GET /nodes = %+v, want 1 node with held=%d", nodesResp, len(hashes))
	}
}
