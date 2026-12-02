package tracker_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/tracker"
)

func TestValidateAddressBlocksSSRFVectors(t *testing.T) {
	bad := []string{
		"file:///etc/passwd",
		"gopher://127.0.0.1:6379",
		"http://169.254.169.254/latest/meta-data",
		"http://169.254.169.254:80",
		"http://[fe80::1]:8080",
		"http://0.0.0.0:8080",
		"http://user:pass@example.com:8080",
		"http://example.com:8080?x=1",
		"http://example.com:8080#frag",
		"http://example.com:8080/../admin",
	}
	for _, u := range bad {
		if err := tracker.ValidateAddress(u); err == nil {
			t.Errorf("ValidateAddress(%q) = nil, want error", u)
		}
	}
	good := []string{
		"https://peer.example.org:8443",
		"http://127.0.0.1:8080",
		"https://abc.trycloudflare.com",
	}
	for _, u := range good {
		if err := tracker.ValidateAddress(u); err != nil {
			t.Errorf("ValidateAddress(%q) = %v, want nil", u, err)
		}
	}
}

func TestVerifyAnnounceRejectsRedirectAndTraversalHashes(t *testing.T) {
	targetHit := false
	secretTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer secretTarget.Close()

	// Malicious peer redirects HEAD /segments/... to another internal server.
	redirPeer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, secretTarget.URL+"/secret", http.StatusFound)
	}))
	defer redirPeer.Close()

	reg := tracker.NewRegistry(30 * time.Second)
	reg.VerifyAnnounce = true
	srv := httptest.NewServer(reg.Handler())
	defer srv.Close()

	// 1) Redirect must not be followed and announce must fail.
	body, _ := json.Marshal(map[string]any{
		"node_id": "evil-redir",
		"address": redirPeer.URL,
		"hashes":  []string{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	})
	resp, err := http.Post(srv.URL+"/announce", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("redirect announce status = %d, want 422", resp.StatusCode)
	}
	if targetHit {
		t.Fatal("tracker followed HTTP redirect to internal target")
	}

	// 2) Traversal hash must be rejected before probing.
	body2, _ := json.Marshal(map[string]any{
		"node_id": "evil-hash",
		"address": redirPeer.URL,
		"hashes":  []string{"../../admin"},
	})
	resp2, err := http.Post(srv.URL+"/announce", "application/json", bytes.NewReader(body2))
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("traversal hash status = %d, want 422", resp2.StatusCode)
	}

	// 3) Cloud metadata IP must be rejected at announce with 400.
	body3, _ := json.Marshal(map[string]any{
		"node_id": "evil-imds",
		"address": "http://169.254.169.254",
		"hashes":  []string{},
	})
	resp3, err := http.Post(srv.URL+"/announce", "application/json", bytes.NewReader(body3))
	if err != nil {
		t.Fatal(err)
	}
	resp3.Body.Close()
	if resp3.StatusCode != http.StatusBadRequest {
		t.Fatalf("IMDS announce status = %d, want 400", resp3.StatusCode)
	}
}
