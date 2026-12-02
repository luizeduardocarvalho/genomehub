package httpapi_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
)

func TestNodeMetricsEndpoint(t *testing.T) {
	s := openStore(t)
	catDir := t.TempDir()
	makeGenome(t, s, catDir, "G1", "Test sp.", map[string][]byte{"chr1": []byte("ACGTACGT")})
	cat, err := httpapi.ScanCatalog(catDir)
	if err != nil {
		t.Fatalf("ScanCatalog: %v", err)
	}
	srv := httptest.NewServer(httpapi.NewHandler(s, cat, "", "", catDir, ""))
	defer srv.Close()

	// Trigger one request first so requests_total > 0.
	r0, _ := http.Get(srv.URL + "/healthz")
	if r0 != nil {
		r0.Body.Close()
	}

	resp, err := http.Get(srv.URL + "/metrics")
	if err != nil {
		t.Fatalf("GET /metrics: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/plain") {
		t.Fatalf("unexpected Content-Type: %q", ct)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	body := string(bodyBytes)
	for _, want := range []string{
		"genomehub_uptime_seconds ",
		"genomehub_requests_total ",
		"genomehub_bytes_served_total ",
		"genomehub_segments_held 1",
		`genomehub_catalog_genomes{kind="manifest"} 1`,
		`genomehub_catalog_genomes{kind="delta"} 0`,
		"genomehub_downloads_active 0",
		`genomehub_store_disk_bytes{tier="lsm"} `,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/metrics missing %q:\n%s", want, body)
		}
	}
}
