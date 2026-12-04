package events

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"time"
)

type Op string

const (
	Import   Op = "import"
	Download Op = "download"
	Publish  Op = "publish"
)

type Event struct {
	Op       Op        `json:"op"`
	Assembly string    `json:"assembly"`
	Bytes    int64     `json:"bytes"`
	Segments int       `json:"segments"`
	Note     string    `json:"note,omitempty"`
	Time     time.Time `json:"time"`
}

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

const maxTailWindow = 256 << 10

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
