package tracker

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/sign"
)

func TestBloomZeroFalseNegativesAndLowFPRate(t *testing.T) {
	const n = 2000
	bf := NewBloom(n, 0.01)
	for i := 0; i < n; i++ {
		bf.Add(fmt.Sprintf("blake3:%064x", i))
	}

	// Zero false negatives (both with and without blake3: prefix).
	for i := 0; i < n; i++ {
		h := fmt.Sprintf("%064x", i)
		if !bf.MayContain(h) || !bf.MayContain("blake3:"+h) {
			t.Fatalf("false negative for item %d", i)
		}
	}

	// Round-trip through JSON payload.
	payload := bf.Encode()
	dec, err := DecodeBloom(&payload)
	if err != nil {
		t.Fatalf("DecodeBloom failed: %v", err)
	}
	for i := 0; i < n; i++ {
		if !dec.MayContain(fmt.Sprintf("%064x", i)) {
			t.Fatalf("false negative after wire decode for item %d", i)
		}
	}

	// Empirical false-positive rate over 2000 absent items should stay well below 3%.
	fps := 0
	for i := n; i < 2*n; i++ {
		if dec.MayContain(fmt.Sprintf("%064x", i)) {
			fps++
		}
	}
	fpRate := float64(fps) / float64(n)
	if fpRate > 0.03 {
		t.Fatalf("false-positive rate too high: %.4f (%d/%d)", fpRate, fps, n)
	}
}

func TestDecodeBloomValidation(t *testing.T) {
	bad := []BloomPayload{
		{M: 0, K: 5, Bits: ""},
		{M: MaxBloomBits + 8, K: 5, Bits: "AA=="},
		{M: 64, K: 0, Bits: "AAAAAAAAAAA="},
		{M: 64, K: MaxBloomK + 1, Bits: "AAAAAAAAAAA="},
		{M: 64, K: 3, Bits: "not-valid-base64!!!"},
		{M: 64, K: 3, Bits: "AA=="}, // wrong byte length for 64 bits
		{M: 64, K: 3, Count: -1, Bits: "AAAAAAAAAAA="},
	}
	for i, tc := range bad {
		if _, err := DecodeBloom(&tc); err == nil {
			t.Errorf("case %d (%+v): expected error, got nil", i, tc)
		}
	}
}

func TestTrackerBloomAndExactMixedAnnounce(t *testing.T) {
	reg := NewRegistry(time.Minute)
	reg.RequireIdentity = true
	srv := httptest.NewServer(reg.Handler())
	defer srv.Close()

	// Node 1: exact hash list (backward-compatible legacy announce).
	s1, err := sign.Generate()
	if err != nil {
		t.Fatal(err)
	}
	hShared := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	hBloomOnly := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	hAbsent := "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"

	ts := time.Now().Unix()
	a1 := announceReq{
		NodeID:    s1.PublicHex(),
		Address:   "http://peer1.example:8080",
		Kind:      "node",
		Hashes:    []string{hShared},
		Timestamp: ts,
	}
	a1.Signature = hex.EncodeToString(s1.Sign(CanonicalMessage("announce", a1.NodeID, a1.Address, a1.Timestamp, HashesDigest(a1.Hashes))))
	postAnnounce(t, srv.URL, a1, http.StatusNoContent)

	// Node 2: compact Bloom filter announce holding hShared and hBloomOnly.
	s2, err := sign.Generate()
	if err != nil {
		t.Fatal(err)
	}
	bf := NewBloom(100, 0.001)
	bf.Add(hShared)
	bf.Add(hBloomOnly)
	bp := bf.Encode()

	a2 := announceReq{
		NodeID:    s2.PublicHex(),
		Address:   "http://peer2.example:8080",
		Kind:      "node",
		Bloom:     &bp,
		Timestamp: ts,
	}
	a2.Signature = hex.EncodeToString(s2.Sign(CanonicalMessage("announce", a2.NodeID, a2.Address, a2.Timestamp, AnnounceDigest(a2.Hashes, a2.Bloom))))
	postAnnounce(t, srv.URL, a2, http.StatusNoContent)

	// Tampered Bloom payload must fail signature verification.
	tampered := a2
	badBP := bp
	badBP.Count = 999
	tampered.Bloom = &badBP
	postAnnounce(t, srv.URL, tampered, http.StatusUnauthorized)

	// Query hShared -> both exact peer1 and bloom peer2 returned.
	gotShared := getPeers(t, srv.URL, hShared)
	if len(gotShared) != 2 || gotShared[0] != "http://peer1.example:8080" || gotShared[1] != "http://peer2.example:8080" {
		t.Fatalf("peers(%s) = %v, want [peer1, peer2]", hShared, gotShared)
	}

	// Query hBloomOnly -> bloom peer2 returned.
	gotBloom := getPeers(t, srv.URL, hBloomOnly)
	if len(gotBloom) != 1 || gotBloom[0] != "http://peer2.example:8080" {
		t.Fatalf("peers(%s) = %v, want [peer2]", hBloomOnly, gotBloom)
	}

	// Query hAbsent -> no peers (with 100-slot 0.1% filter for 2 items, FP is negligible).
	if gotAbsent := getPeers(t, srv.URL, hAbsent); len(gotAbsent) != 0 {
		t.Fatalf("peers(%s) = %v, want empty", hAbsent, gotAbsent)
	}

	// Verify /nodes reports Held=2 for the Bloom-announcing node.
	resp, err := http.Get(srv.URL + "/nodes")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var views []NodeView
	if err := json.NewDecoder(resp.Body).Decode(&views); err != nil {
		t.Fatal(err)
	}
	foundBloomNode := false
	for _, v := range views {
		if v.NodeID == s2.PublicHex() {
			foundBloomNode = true
			if v.Held != 2 {
				t.Fatalf("bloom node Held = %d, want 2", v.Held)
			}
		}
	}
	if !foundBloomNode {
		t.Fatalf("bloom node missing from /nodes")
	}
}

func postAnnounce(t *testing.T, base string, body announceReq, wantStatus int) {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(base+"/announce", "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != wantStatus {
		t.Fatalf("POST /announce status = %d, want %d", resp.StatusCode, wantStatus)
	}
}

func getPeers(t *testing.T, base, hash string) []string {
	t.Helper()
	resp, err := http.Get(base + "/peers/" + hash)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Peers []string `json:"peers"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out.Peers
}
