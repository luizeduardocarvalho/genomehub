package logging

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"
	"time"
)

func TestConfigureJSONAndLogHTTPRequest(t *testing.T) {
	prev := slog.Default()
	prevJSON := IsJSON()
	t.Cleanup(func() {
		slog.SetDefault(prev)
		jsonMode.Store(prevJSON)
	})

	var buf bytes.Buffer
	if _, err := Configure(&buf, true, "debug"); err != nil {
		t.Fatalf("Configure(json): %v", err)
	}
	if !IsJSON() {
		t.Fatal("expected IsJSON() == true")
	}

	LogHTTPRequest("GET", "/segments/abc", 200, 4096, "4.0KB", 15*time.Millisecond)

	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatalf("expected valid JSON log line, got %q: %v", buf.String(), err)
	}
	if rec["msg"] != "http_request" || rec["method"] != "GET" || rec["path"] != "/segments/abc" {
		t.Fatalf("unexpected log fields: %+v", rec)
	}
	if rec["status"] != float64(200) || rec["bytes"] != float64(4096) || rec["duration_ms"] != float64(15) {
		t.Fatalf("unexpected numeric fields: %+v", rec)
	}
}

func TestParseLevel(t *testing.T) {
	for _, valid := range []string{"", "debug", "INFO", "warn", "warning", "error"} {
		if _, err := ParseLevel(valid); err != nil {
			t.Errorf("ParseLevel(%q) unexpected error: %v", valid, err)
		}
	}
	if _, err := ParseLevel("trace"); err == nil {
		t.Fatal("expected error for invalid log level")
	}
}
