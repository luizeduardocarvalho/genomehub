package cmd

import (
	"bytes"
	"strings"
	"testing"
)

func TestWarnIfPlainHTTPVault(t *testing.T) {
	cases := []struct {
		url      string
		wantWarn bool
	}{
		{"http://127.0.0.1:8444", false},
		{"http://localhost:8444", false},
		{"http://[::1]:8444", false},
		{"https://lab-nas.example.edu:8444", false},
		{"http://192.168.1.50:8444", true},
		{"http://lab-nas.local:8444", true},
	}
	for _, tc := range cases {
		var buf bytes.Buffer
		got := warnIfPlainHTTPVault(&buf, tc.url)
		if got != tc.wantWarn {
			t.Fatalf("warnIfPlainHTTPVault(%q) = %v, want %v (out=%q)", tc.url, got, tc.wantWarn, buf.String())
		}
		if tc.wantWarn && !strings.Contains(buf.String(), "warning:") {
			t.Fatalf("expected warning output for %q, got %q", tc.url, buf.String())
		}
	}
}
