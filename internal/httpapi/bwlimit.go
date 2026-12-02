package httpapi

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"
)

// bwBucket is a shared token bucket governing outbound bytes/second across all
// concurrent content-serving HTTP responses on a node.
type bwBucket struct {
	mu     sync.Mutex
	rate   float64   // bytes per second
	burst  float64   // max token accumulation
	tokens float64   // available bytes right now
	last   time.Time // last refill timestamp
}

func newBWBucket(bytesPerSec int64) *bwBucket {
	// Cap burst to at most 250ms of traffic (min 16 KiB, max 256 KiB) so
	// throttling engages smoothly without giant initial spikes.
	burst := float64(bytesPerSec) / 4
	if burst < 16*1024 {
		burst = 16 * 1024
	}
	if burst > 256*1024 {
		burst = 256 * 1024
	}
	return &bwBucket{
		rate:   float64(bytesPerSec),
		burst:  burst,
		tokens: burst,
		last:   time.Now(),
	}
}

// take blocks until n bytes of bandwidth budget are available or ctx is done.
func (b *bwBucket) take(ctx context.Context, n int) error {
	if n <= 0 {
		return nil
	}
	for {
		b.mu.Lock()
		now := time.Now()
		if dt := now.Sub(b.last).Seconds(); dt > 0 {
			b.tokens += dt * b.rate
			if b.tokens > b.burst {
				b.tokens = b.burst
			}
			b.last = now
		}
		need := float64(n)
		if b.tokens >= need {
			b.tokens -= need
			b.mu.Unlock()
			return nil
		}
		deficit := need - b.tokens
		b.tokens = 0
		wait := time.Duration(deficit / b.rate * float64(time.Second))
		b.mu.Unlock()

		if wait <= 0 {
			continue
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}
}

type throttledWriter struct {
	http.ResponseWriter
	ctx    context.Context
	bucket *bwBucket
	chunk  int
}

func (tw *throttledWriter) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		n := len(p)
		if n > tw.chunk {
			n = tw.chunk
		}
		if err := tw.bucket.take(tw.ctx, n); err != nil {
			return written, err
		}
		k, err := tw.ResponseWriter.Write(p[:n])
		written += k
		if err != nil {
			return written, err
		}
		p = p[n:]
	}
	return written, nil
}

func (tw *throttledWriter) Unwrap() http.ResponseWriter {
	return tw.ResponseWriter
}

func isDataTransferPath(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	p := r.URL.Path
	return strings.HasPrefix(p, "/segments/") ||
		strings.HasPrefix(p, "/deltas/") ||
		strings.HasPrefix(p, "/genomes/")
}

// BandwidthLimit caps aggregate outbound transfer rate on data-serving GET
// endpoints (/segments/*, /deltas/*, /genomes/*) to bytesPerSec. Values <= 0
// disable throttling and return next unchanged. Control/status/health routes
// remain unthrottled so monitoring and TUI actions stay responsive.
func BandwidthLimit(bytesPerSec int64, next http.Handler) http.Handler {
	if bytesPerSec <= 0 {
		return next
	}
	bucket := newBWBucket(bytesPerSec)
	chunk := int(bucket.burst)
	if chunk > 32*1024 {
		chunk = 32 * 1024
	}
	if chunk < 1024 {
		chunk = 1024
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isDataTransferPath(r) {
			next.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(&throttledWriter{
			ResponseWriter: w,
			ctx:            r.Context(),
			bucket:         bucket,
			chunk:          chunk,
		}, r)
	})
}
