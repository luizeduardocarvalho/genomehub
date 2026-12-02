package cmd

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

func TestInterruptedDownloadCachesManifestEarly(t *testing.T) {
	tmp := t.TempDir()
	origStore := storeDir
	t.Cleanup(func() { storeDir = origStore })
	storeDir = filepath.Join(tmp, "segments")

	seg1 := []byte("FIRST_SEGMENT_OK")
	seg2 := []byte("SECOND_SEGMENT_FAILS")
	h1 := store.HashBytes(seg1)
	h2 := store.HashBytes(seg2)

	m := &manifest.Manifest{
		Version:    1,
		Assembly:   "PARTIAL",
		Organism:   "Test sp.",
		TotalBases: len(seg1) + len(seg2),
		Chromosomes: []manifest.Chromosome{{
			Name:   "chr1",
			Length: len(seg1) + len(seg2),
			Hash:   "blake3:" + store.HashBytes(append(append([]byte{}, seg1...), seg2...)),
			Segments: []manifest.Segment{
				{Hash: "blake3:" + h1, Length: len(seg1)},
				{Hash: "blake3:" + h2, Length: len(seg2)},
			},
		}},
	}
	mPath := filepath.Join(tmp, "m.json")
	if err := m.Write(mPath); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	mBytes, _ := os.ReadFile(mPath)

	// Server serves the manifest and seg1, but fails on seg2 (simulating mid-download interruption).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/genomes/PARTIAL/manifest":
			w.Write(mBytes)
		case "/segments/" + h1:
			w.Write(seg1)
		default:
			http.Error(w, "simulated network drop", http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()

	s, err := store.Open(storeDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()

	d := &downloader{server: srv.URL, store: s, parallel: 1}
	if _, err := d.fromManifest("PARTIAL"); err == nil {
		t.Fatal("expected partial download error when seg2 fails")
	}

	// Manifest must already be cached so info/dash shows PARTIAL at 1/2 coverage.
	cachedPath := filepath.Join(manifestCacheDir(), "PARTIAL.manifest.json")
	if _, err := os.Stat(cachedPath); err != nil {
		t.Fatalf("expected manifest cached early at %s: %v", cachedPath, err)
	}
	if has, _ := s.Has(h1); !has {
		t.Fatal("expected seg1 to be stored before failure")
	}
}

func TestFormatProgressLineAndETA(t *testing.T) {
	line := formatProgressLine("TAIR10", 50, 100, 10<<20, 40, 10, 2*time.Second)
	for _, want := range []string{"TAIR10", "50/100 (50%)", "5.0 MB/s", "ETA 2s", "peers 80%"} {
		if !strings.Contains(line, want) {
			t.Errorf("progress line missing %q: %s", want, line)
		}
	}

	if got := formatETA(90 * time.Second); got != "1m30s" {
		t.Errorf("formatETA(90s) = %q, want 1m30s", got)
	}
	if got := formatETA(2*time.Hour + 5*time.Minute); got != "2h05m" {
		t.Errorf("formatETA(2h5m) = %q, want 2h05m", got)
	}
}
