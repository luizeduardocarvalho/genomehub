package schedule

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func at(weekday time.Weekday, hour, min int) time.Time {
	// 2026-06-07 is a Sunday.
	base := time.Date(2026, 6, 7+int(weekday), hour, min, 0, 0, time.UTC)
	return base
}

func TestParseAndActive(t *testing.T) {
	tests := []struct {
		name   string
		spec   string
		checks []struct {
			at     time.Time
			active bool
		}
	}{
		{
			name: "empty is always",
			spec: "",
			checks: []struct {
				at     time.Time
				active bool
			}{
				{at(time.Monday, 12, 0), true},
				{at(time.Sunday, 3, 0), true},
			},
		},
		{
			name: "always keyword",
			spec: "always",
			checks: []struct {
				at     time.Time
				active bool
			}{
				{at(time.Wednesday, 15, 30), true},
			},
		},
		{
			name: "daytime window",
			spec: "08:00-18:00",
			checks: []struct {
				at     time.Time
				active bool
			}{
				{at(time.Monday, 7, 59), false},
				{at(time.Monday, 8, 0), true},
				{at(time.Monday, 17, 59), true},
				{at(time.Monday, 18, 0), false},
			},
		},
		{
			name: "overnight window",
			spec: "22:00-06:00",
			checks: []struct {
				at     time.Time
				active bool
			}{
				{at(time.Tuesday, 21, 59), false},
				{at(time.Tuesday, 22, 0), true},
				{at(time.Wednesday, 0, 0), true},
				{at(time.Wednesday, 5, 59), true},
				{at(time.Wednesday, 6, 0), false},
				{at(time.Wednesday, 12, 0), false},
			},
		},
		{
			name: "weekdays overnight wraps into Saturday morning",
			spec: "weekdays 22:00-06:00",
			checks: []struct {
				at     time.Time
				active bool
			}{
				{at(time.Monday, 2, 0), false},   // Sunday night was not a weekday
				{at(time.Monday, 22, 0), true},   // Monday night
				{at(time.Tuesday, 3, 0), true},   // continuation of Monday night
				{at(time.Friday, 23, 30), true},  // Friday night
				{at(time.Saturday, 4, 0), true},  // continuation of Friday night
				{at(time.Saturday, 6, 0), false}, // Saturday morning ends
				{at(time.Saturday, 23, 0), false},
				{at(time.Sunday, 2, 0), false},
			},
		},
		{
			name: "weekends full day",
			spec: "weekends 00:00-24:00",
			checks: []struct {
				at     time.Time
				active bool
			}{
				{at(time.Friday, 23, 59), false},
				{at(time.Saturday, 0, 0), true},
				{at(time.Sunday, 23, 59), true},
				{at(time.Monday, 0, 0), false},
			},
		},
		{
			name: "explicit day list",
			spec: "mon,wed,fri 19:30-23:00",
			checks: []struct {
				at     time.Time
				active bool
			}{
				{at(time.Monday, 20, 0), true},
				{at(time.Tuesday, 20, 0), false},
				{at(time.Wednesday, 20, 0), true},
				{at(time.Thursday, 20, 0), false},
				{at(time.Friday, 22, 59), true},
				{at(time.Friday, 23, 0), false},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w, err := Parse(tc.spec)
			if err != nil {
				t.Fatalf("Parse(%q) failed: %v", tc.spec, err)
			}
			for _, ch := range tc.checks {
				if got := w.Active(ch.at); got != ch.active {
					t.Errorf("Parse(%q).Active(%v) = %v, want %v", tc.spec, ch.at.Format("Mon 15:04"), got, ch.active)
				}
			}
		})
	}
}

func TestParseErrors(t *testing.T) {
	bad := []string{
		"25:00-06:00",
		"22:60-06:00",
		"22:00",
		"22:00-06:00-08:00",
		"funday 22:00-06:00",
		"mon, 22:00-06:00",
		"too many fields here",
	}
	for _, s := range bad {
		if _, err := Parse(s); err == nil {
			t.Errorf("Parse(%q) expected error, got nil", s)
		}
	}
}

func TestNextChange(t *testing.T) {
	w, err := Parse("weekdays 22:00-06:00")
	if err != nil {
		t.Fatal(err)
	}

	// Monday 20:00 -> active in 2h (Monday 22:00).
	now := at(time.Monday, 20, 0)
	if got := w.NextChange(now); got != 2*time.Hour {
		t.Fatalf("NextChange(Mon 20:00) = %v, want 2h", got)
	}

	// Monday 23:00 -> inactive in 7h (Tuesday 06:00).
	now = at(time.Monday, 23, 0)
	if got := w.NextChange(now); got != 7*time.Hour {
		t.Fatalf("NextChange(Mon 23:00) = %v, want 7h", got)
	}

	// Saturday 06:00 -> active again on Monday 22:00 (2d 16h = 64h).
	now = at(time.Saturday, 6, 0)
	if got := w.NextChange(now); got != 64*time.Hour {
		t.Fatalf("NextChange(Sat 06:00) = %v, want 64h", got)
	}
}

func TestGateMiddleware(t *testing.T) {
	w, err := Parse("22:00-06:00")
	if err != nil {
		t.Fatal(err)
	}
	inner := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.WriteHeader(http.StatusOK)
		_, _ = rw.Write([]byte("ok"))
	})

	// Outside window (14:00): data routes return 503 with Retry-After, /healthz stays 200.
	paused := Gate(w, func() time.Time { return at(time.Monday, 14, 0) }, inner)

	rec := httptest.NewRecorder()
	paused.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/segments/abc", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 outside window, got %d", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatalf("expected Retry-After header")
	}

	for _, p := range []string{"/healthz", "/status", "/metrics", "/events"} {
		rec = httptest.NewRecorder()
		paused.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("expected %s to remain 200 while paused, got %d", p, rec.Code)
		}
	}

	// Inside window (23:00): data routes succeed.
	active := Gate(w, func() time.Time { return at(time.Monday, 23, 0) }, inner)
	rec = httptest.NewRecorder()
	active.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/segments/abc", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 inside window, got %d", rec.Code)
	}
}
