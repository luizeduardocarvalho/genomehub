package httpapi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestIPLimiterAllow(t *testing.T) {
	l := newIPLimiter(10, 2) // 10/s, burst 2
	now := time.Now()

	// Burst of 2 allowed immediately, 3rd denied.
	if !l.allow("1.1.1.1", now) || !l.allow("1.1.1.1", now) {
		t.Fatal("burst should allow first two")
	}
	if l.allow("1.1.1.1", now) {
		t.Fatal("third request in the same instant should be denied")
	}

	// A different IP has its own bucket.
	if !l.allow("2.2.2.2", now) {
		t.Fatal("separate IP should not be rate-limited by the first")
	}

	// After 0.1s, 1 token refills (10/s).
	if !l.allow("1.1.1.1", now.Add(100*time.Millisecond)) {
		t.Fatal("a token should have refilled after 100ms")
	}
}

func TestIPLimiterPrune(t *testing.T) {
	l := newIPLimiter(1, 1)
	now := time.Now()
	l.allow("1.1.1.1", now)
	l.prune(now.Add(time.Hour), 10*time.Minute)
	if len(l.buckets) != 0 {
		t.Fatalf("idle bucket should have been pruned, have %d", len(l.buckets))
	}
}

func TestIPLimiterCapEviction(t *testing.T) {
	l := newIPLimiter(1, 1)
	now := time.Now()

	// Fill up to maxLimiterBuckets with distinct IPs.
	for i := 0; i < maxLimiterBuckets; i++ {
		l.allow(fmt.Sprintf("10.0.%d.%d", i/256, i%256), now.Add(time.Duration(i)*time.Millisecond))
	}
	if len(l.buckets) != maxLimiterBuckets {
		t.Fatalf("buckets = %d, want %d", len(l.buckets), maxLimiterBuckets)
	}

	// Adding one more IP at the same timeframe must evict the oldest (10.0.0.0)
	// and keep the map bounded at maxLimiterBuckets.
	l.allow("203.0.113.1", now.Add(time.Duration(maxLimiterBuckets+1)*time.Millisecond))
	if len(l.buckets) > maxLimiterBuckets {
		t.Fatalf("buckets exceeded cap: %d > %d", len(l.buckets), maxLimiterBuckets)
	}
	if _, exists := l.buckets["10.0.0.0"]; exists {
		t.Fatal("oldest bucket 10.0.0.0 should have been evicted")
	}
	if _, exists := l.buckets["203.0.113.1"]; !exists {
		t.Fatal("new IP bucket 203.0.113.1 should be present")
	}

	// When entries are stale (>10m), hitting cap evicts all stale ones.
	l.allow("203.0.113.2", now.Add(30*time.Minute))
	if len(l.buckets) != 1 {
		t.Fatalf("expected stale entries evicted leaving 1 bucket, got %d", len(l.buckets))
	}
}

func TestRateLimitMiddleware(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// rps <= 0 disables rate limiting and passes requests through.
	disabled := RateLimit(0, inner)
	for i := 0; i < 5; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		req.RemoteAddr = "198.51.100.1:12345"
		disabled.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("disabled limiter returned %d", rec.Code)
		}
	}

	// rps=0.25 -> burst clamped to 1, so 1st request passes and 2nd immediately returns 429.
	limited := RateLimit(0.25, inner)
	req1 := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req1.RemoteAddr = "198.51.100.2:1111"
	rec1 := httptest.NewRecorder()
	limited.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("first request status = %d, want 200", rec1.Code)
	}

	req2 := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req2.RemoteAddr = "198.51.100.2:2222" // different port, same IP
	rec2 := httptest.NewRecorder()
	limited.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusTooManyRequests {
		t.Fatalf("second request status = %d, want 429", rec2.Code)
	}
	if rec2.Header().Get("Retry-After") != "1" {
		t.Fatalf("Retry-After = %q, want 1", rec2.Header().Get("Retry-After"))
	}
}

func TestClientIP(t *testing.T) {
	cases := []struct {
		remote string
		want   string
	}{
		{"192.0.2.1:54321", "192.0.2.1"},
		{"[2001:db8::1]:8080", "2001:db8::1"},
		{"192.0.2.9", "192.0.2.9"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = tc.remote
		if got := clientIP(req); got != tc.want {
			t.Errorf("clientIP(%q) = %q, want %q", tc.remote, got, tc.want)
		}
	}
}
