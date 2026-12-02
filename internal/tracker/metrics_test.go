package tracker

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTrackerMetricsEndpoint(t *testing.T) {
	r := NewRegistry(time.Minute)
	r.announce(announceReq{NodeID: "n1", Address: "http://127.0.0.1:8081", Kind: "node", Hashes: []string{"h1", "h2"}})
	r.announce(announceReq{NodeID: "n2", Address: "http://127.0.0.1:8082", Kind: "node", Hashes: []string{"h2", "h3"}})

	rec := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`genomehub_tracker_nodes{state="online"} 2`,
		`genomehub_tracker_nodes{state="offline"} 0`,
		"genomehub_tracker_hashes_indexed 3",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("tracker /metrics missing %q:\n%s", want, body)
		}
	}
}
