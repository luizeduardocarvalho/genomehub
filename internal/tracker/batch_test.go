package tracker

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPeersManyExactBloomAndExpiry(t *testing.T) {
	r := NewRegistry(time.Minute)
	r.announce(announceReq{NodeID: "n1", Address: "http://a", Hashes: []string{"aa", "bb"}})
	r.announce(announceReq{NodeID: "n2", Address: "http://b", Hashes: []string{"bb"}})
	bf := NewBloom(10, 0.01)
	bf.Add("cc")
	payload := bf.Encode()
	r.announceWithBloom(announceReq{NodeID: "n3", Address: "http://c", Bloom: &payload}, bf)
	r.announce(announceReq{NodeID: "stale", Address: "http://stale", Hashes: []string{"aa"}})
	r.nodes["stale"].LastSeen = time.Now().Add(-time.Hour)

	got := r.peersMany([]string{"aa", "bb", "cc", "dd", "aa"})
	if got.Online != 3 {
		t.Errorf("online = %d, want 3 (stale node excluded)", got.Online)
	}
	want := map[string][]string{"aa": {"http://a"}, "bb": {"http://a", "http://b"}, "cc": {"http://c"}}
	if fmt.Sprint(got.Peers) != fmt.Sprint(want) {
		t.Errorf("peers = %v, want %v (hashes without holders omitted)", got.Peers, want)
	}
	// Same answers as the per-hash route.
	for h, p := range want {
		if fmt.Sprint(r.peers(h)) != fmt.Sprint(p) {
			t.Errorf("peers(%s) = %v, batch = %v", h, r.peers(h), p)
		}
	}
}

func TestPeersManyEmptySwarm(t *testing.T) {
	got := NewRegistry(time.Minute).peersMany([]string{"aa"})
	if got.Online != 0 || len(got.Peers) != 0 {
		t.Fatalf("empty swarm = %+v", got)
	}
	raw, _ := json.Marshal(got)
	if string(raw) != `{"peers":{},"online":0}` {
		t.Fatalf("wire form = %s", raw)
	}
}

func TestBatchPeersHTTP(t *testing.T) {
	r := NewRegistry(time.Minute)
	r.announce(announceReq{NodeID: "n1", Address: "http://a", Hashes: []string{"ab12"}})
	srv := httptest.NewServer(r.Handler())
	defer srv.Close()
	post := func(body string) (*http.Response, string) {
		t.Helper()
		resp, err := http.Post(srv.URL+"/peers", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var b bytes.Buffer
		_, _ = b.ReadFrom(resp.Body)
		return resp, b.String()
	}

	resp, body := post(`{"hashes":["ab12","cd34"]}`)
	if resp.StatusCode != 200 || !strings.Contains(body, `"ab12":["http://a"]`) || !strings.Contains(body, `"online":1`) || strings.Contains(body, "cd34") {
		t.Fatalf("batch = %d %s", resp.StatusCode, body)
	}
	if resp, body := post(`{"hashes":["not-hex"]}`); resp.StatusCode != 400 {
		t.Errorf("invalid hash: %d %s", resp.StatusCode, body)
	}
	if resp, _ := post(`{`); resp.StatusCode != 400 {
		t.Errorf("bad json: %d", resp.StatusCode)
	}
	many := make([]string, MaxBatchHashes+1)
	for i := range many {
		many[i] = fmt.Sprintf("%064x", i)
	}
	raw, _ := json.Marshal(BatchPeersRequest{Hashes: many})
	if resp, _ := post(string(raw)); resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("over limit: %d", resp.StatusCode)
	}
}
