package jobs

import (
	"fmt"
	"net/http"
)

const promContentType = "text/plain; version=0.0.4; charset=utf-8"

// handleMetrics exposes coordinator queue & MEM verification counters in
// Prometheus text format.
func (c *Coordinator) handleMetrics(w http.ResponseWriter, _ *http.Request) {
	var pending, claimed, done, foundTotal, validTotal int
	for _, j := range c.q.List() {
		switch j.State {
		case Pending:
			pending++
		case Claimed:
			claimed++
		case Done:
			done++
		}
		foundTotal += j.Found
		validTotal += j.Valid
	}

	w.Header().Set("Content-Type", promContentType)
	fmt.Fprintf(w, "# HELP genomehub_coordinator_jobs Number of alignment jobs by state.\n")
	fmt.Fprintf(w, "# TYPE genomehub_coordinator_jobs gauge\n")
	fmt.Fprintf(w, "genomehub_coordinator_jobs{state=\"pending\"} %d\n", pending)
	fmt.Fprintf(w, "genomehub_coordinator_jobs{state=\"claimed\"} %d\n", claimed)
	fmt.Fprintf(w, "genomehub_coordinator_jobs{state=\"done\"} %d\n", done)

	fmt.Fprintf(w, "# HELP genomehub_coordinator_mems_submitted_total Total MEMs submitted by workers.\n")
	fmt.Fprintf(w, "# TYPE genomehub_coordinator_mems_submitted_total counter\n")
	fmt.Fprintf(w, "genomehub_coordinator_mems_submitted_total %d\n", foundTotal)

	fmt.Fprintf(w, "# HELP genomehub_coordinator_mems_valid_total Total MEMs verified by the coordinator.\n")
	fmt.Fprintf(w, "# TYPE genomehub_coordinator_mems_valid_total counter\n")
	fmt.Fprintf(w, "genomehub_coordinator_mems_valid_total %d\n", validTotal)
}
