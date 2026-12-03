package cmd

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/schedule"
)

func parseScheduleFlag(spec string) (schedule.Window, error) {
	w, err := schedule.Parse(spec)
	if err != nil {
		return schedule.Window{}, fmt.Errorf("invalid --schedule: %w", err)
	}
	return w, nil
}

// waitForScheduleWindow blocks until w is active or ctx is cancelled.
// Returns true if the window is active, false if ctx ended first.
func waitForScheduleWindow(ctx context.Context, w schedule.Window, now func() time.Time, onPause func(wait time.Duration)) bool {
	if w.AlwaysActive() {
		return true
	}
	if now == nil {
		now = time.Now
	}
	for {
		cur := now()
		if w.Active(cur) {
			return true
		}
		wait := w.NextChange(cur)
		if wait <= 0 {
			wait = time.Minute
		}
		if onPause != nil {
			onPause(wait)
		}
		// Cap each sleep to 1 minute so wall-clock jumps/DST changes are noticed promptly.
		sleep := wait
		if sleep > time.Minute {
			sleep = time.Minute
		}
		timer := time.NewTimer(sleep)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
}

func formatScheduleWait(d time.Duration) string {
	d = d.Round(time.Second)
	if d < time.Second {
		return "1s"
	}
	return d.String()
}

// logScheduleWindow prints the active schedule banner when a non-default window is set.
func logScheduleWindow(w schedule.Window) {
	if w.AlwaysActive() {
		return
	}
	if w.Active(time.Now()) {
		fmt.Fprintf(os.Stderr, "  schedule: %s (active now; pauses in %s)\n", w.String(), formatScheduleWait(w.NextChange(time.Now())))
	} else {
		fmt.Fprintf(os.Stderr, "  schedule: %s (paused; resumes in %s)\n", w.String(), formatScheduleWait(w.NextChange(time.Now())))
	}
}
