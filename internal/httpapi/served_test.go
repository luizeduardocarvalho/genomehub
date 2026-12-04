package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

func TestServedCountsContentNotDashboardPolling(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "segments"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h, err := s.Put([]byte("ACGTACGTACGT"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(NewHandler(s, &Catalog{}, "", "", "", ""))
	defer srv.Close()

	for _, p := range []string{"/registry", "/discover", "/status", "/registry", "/segments/" + h} {
		resp, err := http.Get(srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	resp, err := http.Get(srv.URL + "/status")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var st Status
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	if len(st.Served) != 1 || st.Served[0].Path != "/segments/"+h {
		t.Fatalf("served feed = %+v, want only the segment", st.Served)
	}
	if st.BytesServed != 12 {
		t.Fatalf("bytes served = %d, want 12 (the segment only)", st.BytesServed)
	}
}
