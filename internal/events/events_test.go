package events_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/events"
)

func TestTailLargeFileReadsRecentEvents(t *testing.T) {
	p := filepath.Join(t.TempDir(), "events.jsonl")
	pad := strings.Repeat("x", 1024)
	// Write >300 KiB so Tail exercises the seek-from-end path.
	for i := 0; i < 320; i++ {
		events.Append(p, events.Event{
			Op:       events.Download,
			Assembly: "ASM",
			Segments: i,
			Note:     pad,
		})
	}
	got := events.Tail(p, 5)
	if len(got) != 5 {
		t.Fatalf("Tail returned %d events, want 5", len(got))
	}
	for i, ev := range got {
		want := 315 + i
		if ev.Segments != want {
			t.Errorf("got[%d].Segments = %d, want %d", i, ev.Segments, want)
		}
	}
}
