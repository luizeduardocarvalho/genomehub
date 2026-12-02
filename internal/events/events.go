// Package events is a tiny append-only activity log for a participant's box. The
// one-shot CLI commands (import, download) append a line each; a running node
// tails it into its /status so the TUI can show "last import / last download"
// even though those operations happened in separate processes. It is local,
// best-effort observability — never load-bearing, so every call swallows errors
// rather than failing the operation it is recording.
package events

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"time"
)

// Op is the kind of local operation recorded.
type Op string

const (
	Import   Op = "import"
	Download Op = "download"
	Publish  Op = "publish"
)

// Event is one local operation: what happened, to which assembly, how big.
type Event struct {
	Op       Op        `json:"op"`
	Assembly string    `json:"assembly"`
	Bytes    int64     `json:"bytes"`
	Segments int       `json:"segments"`
	Note     string    `json:"note,omitempty"` // e.g. "delta vs TAIR10", "from peers"
	Time     time.Time `json:"time"`
}

// Append writes one event as a JSON line to path, creating it if needed. Errors
// are swallowed: a failed log write must never fail the import/download itself.
func Append(path string, ev Event) {
	if path == "" {
		return
	}
	if ev.Time.IsZero() {
		ev.Time = time.Now().UTC()
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	if data, err := json.Marshal(ev); err == nil {
		f.Write(append(data, '\n'))
	}
}

// maxTailWindow bounds how much of events.jsonl Tail reads from the end of the
// file so GET /status stays O(1) even if events.jsonl grows to gigabytes.
const maxTailWindow = 256 << 10 // 256 KiB

// Tail returns the last n events in chronological order (oldest first). A missing
// or unreadable log yields nil, no error — the caller treats "no history" the
// same as "log not there yet".
func Tail(path string, n int) []Event {
	if path == "" || n <= 0 {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	var seeked bool
	if fi, err := f.Stat(); err == nil && fi.Size() > maxTailWindow {
		if _, err := f.Seek(fi.Size()-maxTailWindow, io.SeekStart); err == nil {
			seeked = true
		}
	}

	buf := make([]Event, 0, n)
	r := bufio.NewReaderSize(f, 64*1024)
	if seeked {
		// Discard the likely-partial first line when starting mid-file.
		_, _ = r.ReadBytes('\n')
	}
	for {
		line, rerr := r.ReadBytes('\n')
		line = bytes.TrimSpace(line)
		if len(line) > 0 {
			var ev Event
			if json.Unmarshal(line, &ev) == nil {
				if len(buf) < n {
					buf = append(buf, ev)
				} else {
					copy(buf, buf[1:])
					buf[n-1] = ev
				}
			}
		}
		if rerr != nil {
			break
		}
	}
	return buf
}
