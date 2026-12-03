package cmd

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseScheduleFlag(t *testing.T) {
	w, err := parseScheduleFlag("weekdays 22:00-06:00")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if w.AlwaysActive() {
		t.Fatalf("expected non-always window")
	}
	if _, err := parseScheduleFlag("nonsense"); err == nil {
		t.Fatalf("expected error for invalid schedule")
	}
}

func TestWaitForScheduleWindowCancelsCleanly(t *testing.T) {
	w, err := parseScheduleFlag("22:00-06:00")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var paused atomic.Bool
	// Fixed clock at 12:00 UTC (outside 22:00-06:00).
	noon := time.Date(2026, 6, 8, 12, 0, 0, 0, time.UTC)
	done := make(chan bool, 1)
	go func() {
		done <- waitForScheduleWindow(ctx, w, func() time.Time { return noon }, func(time.Duration) {
			paused.Store(true)
			cancel()
		})
	}()
	if got := <-done; got {
		t.Fatalf("expected false when cancelled while waiting")
	}
	if !paused.Load() {
		t.Fatalf("expected onPause callback to be invoked")
	}
}
