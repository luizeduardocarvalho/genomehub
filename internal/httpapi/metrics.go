package httpapi

import (
	"fmt"
	"net/http"
	"time"
)

const promContentType = "text/plain; version=0.0.4; charset=utf-8"

// handleMetrics exposes node operational metrics in Prometheus text exposition
// format (zero external dependencies).
func (srv *server) handleMetrics(w http.ResponseWriter, _ *http.Request) {
	hashes, _ := srv.store.ListHashes()
	cur := srv.cur()
	deltaCount := len(cur.Recipes)
	for a := range cur.Deltas {
		if _, dup := cur.Recipes[a]; !dup {
			deltaCount++
		}
	}

	activeDls := 0
	for _, d := range srv.downloads() {
		if d.State == "running" || d.State == "paused" {
			activeDls++
		}
	}

	lsm, vlog := srv.store.DiskSize()
	cacheCur, cacheMax := srv.store.CacheStats()

	w.Header().Set("Content-Type", promContentType)
	fmt.Fprintf(w, "# HELP genomehub_uptime_seconds Seconds since the node started.\n")
	fmt.Fprintf(w, "# TYPE genomehub_uptime_seconds gauge\n")
	fmt.Fprintf(w, "genomehub_uptime_seconds %.3f\n", time.Since(srv.start).Seconds())

	fmt.Fprintf(w, "# HELP genomehub_requests_total Total HTTP requests served by this node.\n")
	fmt.Fprintf(w, "# TYPE genomehub_requests_total counter\n")
	fmt.Fprintf(w, "genomehub_requests_total %d\n", srv.reqs.Load())

	fmt.Fprintf(w, "# HELP genomehub_bytes_served_total Total response bytes served by this node.\n")
	fmt.Fprintf(w, "# TYPE genomehub_bytes_served_total counter\n")
	fmt.Fprintf(w, "genomehub_bytes_served_total %d\n", srv.bytes.Load())

	fmt.Fprintf(w, "# HELP genomehub_segments_held Number of content-addressed segments stored locally.\n")
	fmt.Fprintf(w, "# TYPE genomehub_segments_held gauge\n")
	fmt.Fprintf(w, "genomehub_segments_held %d\n", len(hashes))

	fmt.Fprintf(w, "# HELP genomehub_catalog_genomes Number of genomes in this node's catalog by kind.\n")
	fmt.Fprintf(w, "# TYPE genomehub_catalog_genomes gauge\n")
	fmt.Fprintf(w, "genomehub_catalog_genomes{kind=\"manifest\"} %d\n", len(cur.Manifests))
	fmt.Fprintf(w, "genomehub_catalog_genomes{kind=\"delta\"} %d\n", deltaCount)

	fmt.Fprintf(w, "# HELP genomehub_downloads_active Number of active (running or paused) in-node downloads.\n")
	fmt.Fprintf(w, "# TYPE genomehub_downloads_active gauge\n")
	fmt.Fprintf(w, "genomehub_downloads_active %d\n", activeDls)

	fmt.Fprintf(w, "# HELP genomehub_store_disk_bytes BadgerDB on-disk size in bytes by tier.\n")
	fmt.Fprintf(w, "# TYPE genomehub_store_disk_bytes gauge\n")
	fmt.Fprintf(w, "genomehub_store_disk_bytes{tier=\"lsm\"} %d\n", lsm)
	fmt.Fprintf(w, "genomehub_store_disk_bytes{tier=\"vlog\"} %d\n", vlog)

	fmt.Fprintf(w, "# HELP genomehub_cache_bytes Current LRU cache occupancy in bytes (0 when unbounded).\n")
	fmt.Fprintf(w, "# TYPE genomehub_cache_bytes gauge\n")
	fmt.Fprintf(w, "genomehub_cache_bytes %d\n", cacheCur)

	fmt.Fprintf(w, "# HELP genomehub_cache_limit_bytes Configured LRU cache limit in bytes (0 when unbounded).\n")
	fmt.Fprintf(w, "# TYPE genomehub_cache_limit_bytes gauge\n")
	fmt.Fprintf(w, "genomehub_cache_limit_bytes %d\n", cacheMax)
}
