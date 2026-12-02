package httpapi

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestBandwidthLimitThrottlesDataAndSkipsHealth(t *testing.T) {
	payload := bytes.Repeat([]byte("A"), 96*1024) // 96 KiB
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			_, _ = w.Write([]byte("ok\n"))
			return
		}
		_, _ = w.Write(payload)
	})

	// Disabled (0) passes immediately.
	disabled := BandwidthLimit(0, inner)
	rec0 := httptest.NewRecorder()
	disabled.ServeHTTP(rec0, httptest.NewRequest(http.MethodGet, "/segments/abc", nil))
	if rec0.Body.Len() != len(payload) {
		t.Fatalf("disabled body len = %d, want %d", rec0.Body.Len(), len(payload))
	}

	// Rate = 256 KiB/s (burst = 64 KiB). Writing 96 KiB needs >= 32 KiB after burst -> ~125ms.
	limited := BandwidthLimit(256*1024, inner)
	start := time.Now()
	rec := httptest.NewRecorder()
	limited.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/segments/abc", nil))
	elapsed := time.Since(start)
	if rec.Body.Len() != len(payload) {
		t.Fatalf("throttled body len = %d, want %d", rec.Body.Len(), len(payload))
	}
	if elapsed < 80*time.Millisecond {
		t.Fatalf("expected throttling delay >= 80ms, completed in %s", elapsed)
	}

	// /healthz stays unthrottled even immediately after draining the bucket.
	hStart := time.Now()
	hRec := httptest.NewRecorder()
	limited.ServeHTTP(hRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if hRec.Body.String() != "ok\n" || time.Since(hStart) > 50*time.Millisecond {
		t.Fatalf("/healthz should not be throttled: body=%q elapsed=%s", hRec.Body.String(), time.Since(hStart))
	}
}

func TestBandwidthLimitRespectsCancelledContext(t *testing.T) {
	// Very slow rate so the second chunk would otherwise sleep for seconds.
	bucket := newBWBucket(1024) // 1 KiB/s, burst 16 KiB
	if err := bucket.take(context.Background(), 16*1024); err != nil {
		t.Fatalf("drain burst: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := bucket.take(ctx, 16*1024)
	if err == nil {
		t.Fatal("expected context deadline error when bucket is empty")
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("take did not abort promptly on context cancel: %s", time.Since(start))
	}
}
