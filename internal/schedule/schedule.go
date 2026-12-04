package schedule

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type Window struct {
	raw      string
	always   bool
	days     [7]bool
	startMin int
	endMin   int
}

func Always() Window {
	return Window{always: true, raw: "always"}
}

func Parse(spec string) (Window, error) {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" || strings.EqualFold(trimmed, "always") {
		return Always(), nil
	}

	fields := strings.Fields(trimmed)
	var daySpec, timeSpec string
	switch len(fields) {
	case 1:
		daySpec = "daily"
		timeSpec = fields[0]
	case 2:
		daySpec = fields[0]
		timeSpec = fields[1]
	default:
		return Window{}, fmt.Errorf("invalid schedule %q: expected \"HH:MM-HH:MM\" or \"<days> HH:MM-HH:MM\"", spec)
	}

	days, err := parseDays(daySpec)
	if err != nil {
		return Window{}, fmt.Errorf("invalid schedule %q: %w", spec, err)
	}

	parts := strings.Split(timeSpec, "-")
	if len(parts) != 2 {
		return Window{}, fmt.Errorf("invalid schedule %q: expected HH:MM-HH:MM", spec)
	}
	startMin, err := parseClock(parts[0], false)
	if err != nil {
		return Window{}, fmt.Errorf("invalid schedule %q start time: %w", spec, err)
	}
	endMin, err := parseClock(parts[1], true)
	if err != nil {
		return Window{}, fmt.Errorf("invalid schedule %q end time: %w", spec, err)
	}

	return Window{
		raw:      trimmed,
		days:     days,
		startMin: startMin,
		endMin:   endMin,
	}, nil
}

func parseDays(s string) ([7]bool, error) {
	var days [7]bool
	lower := strings.ToLower(strings.TrimSpace(s))
	switch lower {
	case "daily", "everyday", "*":
		for i := range days {
			days[i] = true
		}
		return days, nil
	case "weekdays", "weekday":
		for d := time.Monday; d <= time.Friday; d++ {
			days[d] = true
		}
		return days, nil
	case "weekends", "weekend":
		days[time.Saturday] = true
		days[time.Sunday] = true
		return days, nil
	}

	any := false
	for _, tok := range strings.Split(lower, ",") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			return days, fmt.Errorf("empty day token in %q", s)
		}
		d, ok := parseWeekday(tok)
		if !ok {
			return days, fmt.Errorf("unknown day %q", tok)
		}
		days[d] = true
		any = true
	}
	if !any {
		return days, fmt.Errorf("no days specified")
	}
	return days, nil
}

func parseWeekday(s string) (time.Weekday, bool) {
	switch s {
	case "sun", "sunday":
		return time.Sunday, true
	case "mon", "monday":
		return time.Monday, true
	case "tue", "tues", "tuesday":
		return time.Tuesday, true
	case "wed", "wednesday":
		return time.Wednesday, true
	case "thu", "thur", "thurs", "thursday":
		return time.Thursday, true
	case "fri", "friday":
		return time.Friday, true
	case "sat", "saturday":
		return time.Saturday, true
	default:
		return 0, false
	}
}

func parseClock(s string, allow24 bool) (int, error) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 || len(parts[0]) == 0 || len(parts[1]) != 2 {
		return 0, fmt.Errorf("expected HH:MM, got %q", s)
	}
	h, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, fmt.Errorf("invalid hour in %q", s)
	}
	m, err := strconv.Atoi(parts[1])
	if err != nil || m < 0 || m > 59 {
		return 0, fmt.Errorf("invalid minute in %q", s)
	}
	if h == 24 && m == 0 && allow24 {
		return 24 * 60, nil
	}
	if h < 0 || h > 23 {
		return 0, fmt.Errorf("hour out of range in %q", s)
	}
	return h*60 + m, nil
}

func (w Window) AlwaysActive() bool {
	if w.always {
		return true
	}
	if w.raw == "" {
		return true
	}
	allDays := true
	for _, ok := range w.days {
		if !ok {
			allDays = false
			break
		}
	}
	return allDays && ((w.startMin == 0 && w.endMin == 24*60) || w.startMin == w.endMin)
}

func (w Window) String() string {
	if w.raw == "" {
		return "always"
	}
	return w.raw
}

func (w Window) Active(t time.Time) bool {
	if w.AlwaysActive() {
		return true
	}
	min := t.Hour()*60 + t.Minute()
	wd := t.Weekday()

	if w.startMin == w.endMin {
		return w.days[wd]
	}
	if w.startMin < w.endMin {
		return w.days[wd] && min >= w.startMin && min < w.endMin
	}
	prev := (wd + 6) % 7
	return (w.days[wd] && min >= w.startMin) || (w.days[prev] && min < w.endMin)
}

func (w Window) NextChange(t time.Time) time.Duration {
	if w.AlwaysActive() {
		return 0
	}
	cur := w.Active(t)
	loc := t.Location()
	baseYear, baseMonth, baseDay := t.Date()

	var best time.Time
	consider := func(cand time.Time) {
		if !cand.After(t) {
			return
		}
		if w.Active(cand) == cur {
			return
		}
		if best.IsZero() || cand.Before(best) {
			best = cand
		}
	}

	for dayOffset := 0; dayOffset <= 8; dayOffset++ {
		day := time.Date(baseYear, baseMonth, baseDay+dayOffset, 0, 0, 0, 0, loc)
		consider(day)
		consider(clockOnDay(day, w.startMin))
		consider(clockOnDay(day, w.endMin))
	}
	if best.IsZero() {
		return 0
	}
	return best.Sub(t)
}

func clockOnDay(midnight time.Time, mins int) time.Time {
	y, m, d := midnight.Date()
	return time.Date(y, m, d, mins/60, mins%60, 0, 0, midnight.Location())
}

func Gate(w Window, now func() time.Time, next http.Handler) http.Handler {
	if w.AlwaysActive() {
		return next
	}
	if now == nil {
		now = time.Now
	}
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if isControlOrHealthPath(r.URL.Path) || w.Active(now()) {
			next.ServeHTTP(rw, r)
			return
		}
		wait := w.NextChange(now())
		retrySecs := int(math.Ceil(wait.Seconds()))
		if retrySecs < 1 {
			retrySecs = 60
		}
		rw.Header().Set("Retry-After", strconv.Itoa(retrySecs))
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(rw).Encode(map[string]any{
			"error":       "node paused outside active schedule window",
			"schedule":    w.String(),
			"retry_after": retrySecs,
		})
	})
}

func isControlOrHealthPath(path string) bool {
	switch path {
	case "/healthz", "/status", "/metrics", "/events":
		return true
	default:
		return false
	}
}
