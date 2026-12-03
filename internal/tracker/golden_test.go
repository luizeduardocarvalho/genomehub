package tracker

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The Cloudflare Worker tracker (tracker-worker/) reimplements the signed
// announce digest, the canonical message and the Bloom filter in TypeScript.
// This test writes the cross-language contract from the Go implementation to
// tracker-worker/test/golden.json and fails when the checked-in copy drifts.
// Regenerate with: GOLDEN_UPDATE=1 go test ./internal/tracker -run TestWorkerGolden

type goldenSigned struct {
	Op        string        `json:"op"`
	NodeID    string        `json:"node_id"`
	Address   string        `json:"address"`
	Timestamp int64         `json:"ts"`
	Hashes    []string      `json:"hashes"`
	Bloom     *BloomPayload `json:"bloom,omitempty"`
	Digest    string        `json:"digest"`
	Message   string        `json:"message"`
	Signature string        `json:"sig"`
}

type goldenBloom struct {
	Payload BloomPayload `json:"payload"`
	Members []string     `json:"members"`
	Absent  []string     `json:"absent"`
}

type golden struct {
	HashesDigest map[string]string `json:"hashes_digest"` // JSON-encoded hash list -> digest
	Blooms       []goldenBloom     `json:"blooms"`
	Signed       []goldenSigned    `json:"signed"`
}

func buildGolden(t *testing.T) golden {
	t.Helper()
	g := golden{HashesDigest: map[string]string{}}
	for _, hs := range [][]string{{}, {"aa"}, {"bb", "aa", "cc"}, {"a\nb"}, {"blake3:ab12", "ff00"}} {
		k, _ := json.Marshal(hs)
		g.HashesDigest[string(k)] = HashesDigest(hs)
	}

	for _, n := range []int{3, 50} {
		bf := NewBloom(n, 0.01)
		var members []string
		for i := 0; i < n; i++ {
			h := hex.EncodeToString([]byte{byte(i), byte(i * 7), byte(n)})
			bf.Add(h)
			members = append(members, h)
		}
		var absent []string
		for i := 0; i < 200 && len(absent) < 20; i++ {
			h := hex.EncodeToString([]byte{0xee, byte(i), byte(n)})
			if !bf.MayContain(h) {
				absent = append(absent, h)
			}
		}
		g.Blooms = append(g.Blooms, goldenBloom{Payload: bf.Encode(), Members: members, Absent: absent})
	}

	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = byte(i + 1)
	}
	priv := ed25519.NewKeyFromSeed(seed)
	nodeID := hex.EncodeToString(priv.Public().(ed25519.PublicKey))
	bloom := g.Blooms[0].Payload
	cases := []goldenSigned{
		{Op: "announce", Address: "https://peer.example.org", Timestamp: 1765000000, Hashes: []string{"bb", "aa"}},
		{Op: "announce", Address: "http://203.0.113.7:8080", Timestamp: 1765000001, Bloom: &bloom},
		{Op: "heartbeat", Address: "", Timestamp: 1765000002},
		{Op: "leave", Address: "https://peer.example.org", Timestamp: 1765000003},
	}
	for _, c := range cases {
		c.NodeID = nodeID
		c.Digest = AnnounceDigest(c.Hashes, c.Bloom)
		msg := CanonicalMessage(c.Op, c.NodeID, c.Address, c.Timestamp, c.Digest)
		c.Message = string(msg)
		c.Signature = hex.EncodeToString(ed25519.Sign(priv, msg))
		if c.Hashes == nil {
			c.Hashes = []string{}
		}
		g.Signed = append(g.Signed, c)
	}
	return g
}

func TestWorkerGolden(t *testing.T) {
	want, err := json.MarshalIndent(buildGolden(t), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')
	path := filepath.Join("..", "..", "tracker-worker", "test", "golden.json")
	if os.Getenv("GOLDEN_UPDATE") != "" {
		if err := os.WriteFile(path, want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v (regenerate with GOLDEN_UPDATE=1)", path, err)
	}
	if string(got) != string(want) {
		t.Fatalf("%s is out of date with the Go tracker; regenerate with GOLDEN_UPDATE=1 go test ./internal/tracker -run TestWorkerGolden", path)
	}
}
