package tracker

import (
	"fmt"
	"net/http"
	"time"
)

const promContentType = "text/plain; version=0.0.4; charset=utf-8"

// handleMetrics exposes tracker swarm counts in Prometheus text format.
func (r *Registry) handleMetrics(w http.ResponseWriter, _ *http.Request) {
	r.mu.RLock()
	online, offline := 0, 0
	for _, n := range r.nodes {
		if time.Since(n.LastSeen) <= r.timeout {
			online++
		} else {
			offline++
		}
	}
	hashes := len(r.content)
	r.mu.RUnlock()

	w.Header().Set("Content-Type", promContentType)
	fmt.Fprintf(w, "# HELP genomehub_tracker_nodes Number of registered peer nodes by online state.\n")
	fmt.Fprintf(w, "# TYPE genomehub_tracker_nodes gauge\n")
	fmt.Fprintf(w, "genomehub_tracker_nodes{state=\"online\"} %d\n", online)
	fmt.Fprintf(w, "genomehub_tracker_nodes{state=\"offline\"} %d\n", offline)

	fmt.Fprintf(w, "# HELP genomehub_tracker_hashes_indexed Distinct content hashes indexed across all peers.\n")
	fmt.Fprintf(w, "# TYPE genomehub_tracker_hashes_indexed gauge\n")
	fmt.Fprintf(w, "genomehub_tracker_hashes_indexed %d\n", hashes)
}
