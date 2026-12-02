package jobs

import (
	"bytes"
	"encoding/json"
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
	enqBody, _ := json.Marshal(map[string]any{"target": "T", "query": "Q", "tile": true})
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
