package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCORS(t *testing.T) {
	called := 0
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called++
		w.WriteHeader(http.StatusOK)
	})
	h := CORS(inner)

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		called = 0
		req := httptest.NewRequest(method, "/registry", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", method, rec.Code)
		}
		if called != 1 {
			t.Fatalf("%s: inner handler called %d times, want 1", method, called)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
			t.Fatalf("%s: ACAO = %q, want *", method, got)
		}
		if got := rec.Header().Get("Access-Control-Allow-Methods"); got != "GET, HEAD, OPTIONS" {
			t.Fatalf("%s: ACAM = %q, want GET, HEAD, OPTIONS", method, got)
		}
	}

	// Preflight OPTIONS should short-circuit with 204 and not call inner.
	called = 0
	req := httptest.NewRequest(http.MethodOptions, "/registry", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("OPTIONS: status = %d, want 204", rec.Code)
	}
	if called != 0 {
		t.Fatalf("OPTIONS should not invoke inner handler, called = %d", called)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("OPTIONS: ACAO = %q, want *", got)
	}

	// Mutating methods must NOT receive permissive CORS headers.
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		called = 0
		req := httptest.NewRequest(method, "/actions/download", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || called != 1 {
			t.Fatalf("%s: unexpected status=%d called=%d", method, rec.Code, called)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("%s must not set ACAO, got %q", method, got)
		}
	}
}
