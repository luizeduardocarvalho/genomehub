package jobs

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCoordinatorMetricsEndpoint(t *testing.T) {
	q := NewQueue(time.Minute)
	j1 := q.Enqueue("T", "Q", "chr1", "asm5", 100)
	_ = q.Enqueue("T", "Q", "chr2", "asm5", 100)
	_, _ = q.Claim("w1")
	q.Complete(j1.ID, "w1", 12, 9)

	c := NewCoordinator(q, nil, t.TempDir())
	rec := httptest.NewRecorder()
	c.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`genomehub_coordinator_jobs{state="pending"} 1`,
		`genomehub_coordinator_jobs{state="claimed"} 0`,
		`genomehub_coordinator_jobs{state="done"} 1`,
		"genomehub_coordinator_mems_submitted_total 12",
		"genomehub_coordinator_mems_valid_total 9",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("coordinator /metrics missing %q:\n%s", want, body)
		}
	}
}
