package jobs

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTiledJobsPersistSeparateMEMFiles(t *testing.T) {
	seqs := map[string]map[string][]byte{
		"T": {"chr1": []byte("AAAAACCCCC"), "chr2": []byte("GGGGGTTTTT")},
		"Q": {"chr1": []byte("AAAAACCCCC"), "chr2": []byte("GGGGGTTTTT")},
	}
	resolve := func(a string) (map[string][]byte, error) { return seqs[a], nil }

	memDir := t.TempDir()
	c := NewCoordinator(NewQueue(time.Minute), resolve, memDir)
	srv := httptest.NewServer(c.Handler())
	defer srv.Close()

	// Enqueue tiled jobs -> creates 2 jobs (chr1, chr2).
	enqBody, _ := json.Marshal(map[string]any{"target": "T", "query": "Q", "tile": true, "min_exact": 5})
	resp, err := http.Post(srv.URL+"/jobs/enqueue", "application/json", bytes.NewReader(enqBody))
	if err != nil {
		t.Fatal(err)
	}
	var created []Job
	json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	if len(created) != 2 {
		t.Fatalf("enqueued %d tiled jobs, want 2", len(created))
	}

	// Claim and submit both tiles.
	for i := 0; i < 2; i++ {
		claimBody, _ := json.Marshal(map[string]string{"worker": "w1"})
		cr, err := http.Post(srv.URL+"/jobs/claim", "application/json", bytes.NewReader(claimBody))
		if err != nil {
			t.Fatal(err)
		}
		var j Job
		json.NewDecoder(cr.Body).Decode(&j)
		cr.Body.Close()

		subBody, _ := json.Marshal(map[string]any{
			"job_id": j.ID,
			"worker": "w1",
			"mems": []MEM{{
				TargetChrom: j.QueryChrom, TargetStart: 0,
				QueryChrom: j.QueryChrom, QueryStart: 0,
				Length: 10, Strand: "+",
			}},
		})
		sr, err := http.Post(srv.URL+"/jobs/submit", "application/json", bytes.NewReader(subBody))
		if err != nil {
			t.Fatal(err)
		}
		sr.Body.Close()
		if sr.StatusCode != http.StatusOK {
			t.Fatalf("submit tile %s status = %d", j.QueryChrom, sr.StatusCode)
		}
	}

	// Both tile outputs must exist independently on disk.
	for _, ch := range []string{"chr1", "chr2"} {
		p := filepath.Join(memDir, "T_Q_"+ch+".mems.json")
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("missing tile output %s: %v", p, err)
		}
		var mems []MEM
		if err := json.Unmarshal(raw, &mems); err != nil || len(mems) != 1 || mems[0].QueryChrom != ch {
			t.Fatalf("tile %s contents = %s, want 1 MEM for %s", ch, raw, ch)
		}
	}
}

func TestJobHeartbeatAndVerifyHardening(t *testing.T) {
	seqs := map[string]map[string][]byte{
		"T": {"chr1": []byte("AAAAACCCCC")},
		"Q": {"chr1": []byte("AAAAACCCCC")},
	}
	resolve := func(a string) (map[string][]byte, error) { return seqs[a], nil }
	c := NewCoordinator(NewQueue(time.Minute), resolve, t.TempDir())
	srv := httptest.NewServer(c.Handler())
	defer srv.Close()

	// Enqueue with min_exact=5 and claim.
	enqBody, _ := json.Marshal(map[string]any{"target": "T", "query": "Q", "min_exact": 5})
	r1, _ := http.Post(srv.URL+"/jobs/enqueue", "application/json", bytes.NewReader(enqBody))
	r1.Body.Close()

	claimBody, _ := json.Marshal(map[string]string{"worker": "w1"})
	cr, _ := http.Post(srv.URL+"/jobs/claim", "application/json", bytes.NewReader(claimBody))
	var j Job
	json.NewDecoder(cr.Body).Decode(&j)
	cr.Body.Close()

	// Spec-compliant {"job_id": ..., "worker": ...} heartbeat must succeed (204).
	hbBody, _ := json.Marshal(map[string]string{"job_id": j.ID, "worker": "w1"})
	hbr, _ := http.Post(srv.URL+"/jobs/heartbeat", "application/json", bytes.NewReader(hbBody))
	hbr.Body.Close()
	if hbr.StatusCode != http.StatusNoContent {
		t.Fatalf("heartbeat status = %d, want 204", hbr.StatusCode)
	}

	// Wrong worker must be rejected before verification with 409.
	badSub, _ := json.Marshal(map[string]any{"job_id": j.ID, "worker": "other", "mems": []MEM{}})
	bsr, _ := http.Post(srv.URL+"/jobs/submit", "application/json", bytes.NewReader(badSub))
	bsr.Body.Close()
	if bsr.StatusCode != http.StatusConflict {
		t.Fatalf("wrong-worker submit status = %d, want 409", bsr.StatusCode)
	}

	// Submit mix of: valid MEM, duplicate valid MEM, too-short MEM, bad strand, int-overflow MEM.
	mems := []MEM{
		{TargetChrom: "chr1", TargetStart: 0, QueryChrom: "chr1", QueryStart: 0, Length: 10, Strand: "+"},
		{TargetChrom: "chr1", TargetStart: 0, QueryChrom: "chr1", QueryStart: 0, Length: 10, Strand: "+"}, // dup
		{TargetChrom: "chr1", TargetStart: 0, QueryChrom: "chr1", QueryStart: 0, Length: 3, Strand: "+"},  // < MinExact
		{TargetChrom: "chr1", TargetStart: 0, QueryChrom: "chr1", QueryStart: 0, Length: 10, Strand: "?"}, // bad strand
		{TargetChrom: "chr1", TargetStart: 1, QueryChrom: "chr1", QueryStart: 0, Length: math.MaxInt, Strand: "+"},
	}
	subBody, _ := json.Marshal(map[string]any{"job_id": j.ID, "worker": "w1", "mems": mems})
	sr, _ := http.Post(srv.URL+"/jobs/submit", "application/json", bytes.NewReader(subBody))
	var res map[string]int
	json.NewDecoder(sr.Body).Decode(&res)
	sr.Body.Close()
	if sr.StatusCode != http.StatusOK || res["valid"] != 1 {
		t.Fatalf("submit status=%d res=%v, want 200 with valid=1", sr.StatusCode, res)
	}
}
