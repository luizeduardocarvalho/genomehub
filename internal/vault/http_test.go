package vault

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

func TestVaultHTTPPrivateAuthAndImmediateRevocation(t *testing.T) {
	dir := t.TempDir()
	admin, _ := GenerateIdentity("PI")
	member, _ := GenerateIdentity("Postdoc")
	outsider, _ := GenerateIdentity("Outsider")

	r, vKey, err := InitRoster("moss-private", "MossLab", ModePrivate, admin)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AddMember(admin, vKey, member.Public(), RoleMember); err != nil {
		t.Fatal(err)
	}
	if err := SaveRoster(filepath.Join(dir, "vault.json"), r); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "manifests"), 0o700); err != nil {
		t.Fatal(err)
	}

	vs, err := store.Open(filepath.Join(dir, "segments"))
	if err != nil {
		t.Fatal(err)
	}
	defer vs.Close()

	blob, cHash, _, err := SealSegment(vKey, []byte("ACGTACGT"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vs.Put(blob); err != nil {
		t.Fatal(err)
	}

	srvImpl, err := NewServer(dir, vs)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(srvImpl.Handler())
	defer srv.Close()

	// 1. Unauthenticated request to private vault is rejected (401).
	resp, err := http.Get(srv.URL + "/segments/" + cHash)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated private segment status = %d, want 401", resp.StatusCode)
	}

	// 2. Outsider signed request is rejected (401).
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/segments/"+cHash, nil)
	SignRequest(req, outsider)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("outsider signed request status = %d, want 401", resp.StatusCode)
	}

	// 3. Member signed request succeeds (200) and /status returns strictly opaque metadata.
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/status", nil)
	SignRequest(req, member)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var st VaultStatus
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || st.Label != "🔒 opaque" || st.EncryptedSegments != 1 {
		t.Fatalf("unexpected vault status: code=%d %+v", resp.StatusCode, st)
	}

	// 4. Revoke member on disk -> immediately rejected without restarting server!
	if _, err := r.RemoveMemberAndRotate(admin, member.Public().SignPub); err != nil {
		t.Fatal(err)
	}
	if err := SaveRoster(filepath.Join(dir, "vault.json"), r); err != nil {
		t.Fatal(err)
	}
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/segments/"+cHash, nil)
	SignRequest(req, member)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked member status = %d, want 401", resp.StatusCode)
	}
}

func TestVaultHTTPRelayModeAllowsOpaqueReads(t *testing.T) {
	dir := t.TempDir()
	admin, _ := GenerateIdentity("PI")
	r, _, err := InitRoster("moss-relay", "MossLab", ModeRelay, admin)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveRoster(filepath.Join(dir, "vault.json"), r); err != nil {
		t.Fatal(err)
	}
	vs, err := store.Open(filepath.Join(dir, "segments"))
	if err != nil {
		t.Fatal(err)
	}
	defer vs.Close()

	srvImpl, err := NewServer(dir, vs)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(srvImpl.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/status")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("relay mode /status code = %d, want 200", resp.StatusCode)
	}
	var st VaultStatus
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	if st.Mode != ModeRelay || st.Label != "🔒 opaque" {
		t.Fatalf("unexpected relay status: %+v", st)
	}
}

func TestVaultHTTPAuthFailureThrottling(t *testing.T) {
	dir := t.TempDir()
	admin, _ := GenerateIdentity("PI")
	r, _, err := InitRoster("moss-throttle", "MossLab", ModePrivate, admin)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveRoster(filepath.Join(dir, "vault.json"), r); err != nil {
		t.Fatal(err)
	}
	vs, err := store.Open(filepath.Join(dir, "segments"))
	if err != nil {
		t.Fatal(err)
	}
	defer vs.Close()

	srvImpl, err := NewServer(dir, vs)
	if err != nil {
		t.Fatal(err)
	}
	srvImpl.maxAuthFails = 3
	srv := httptest.NewServer(srvImpl.Handler())
	defer srv.Close()

	for i := 0; i < 3; i++ {
		resp, err := http.Get(srv.URL + "/status")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status = %d, want 401", i+1, resp.StatusCode)
		}
	}

	// 4th attempt from same IP must be throttled with 429 + Retry-After.
	resp, err := http.Get(srv.URL + "/status")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("throttled attempt status = %d, want 429", resp.StatusCode)
	}
	if resp.Header.Get("Retry-After") == "" {
		t.Fatalf("expected Retry-After header on 429 response")
	}
}
