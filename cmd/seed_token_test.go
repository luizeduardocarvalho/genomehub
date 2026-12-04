package cmd

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestControlTokenIsCreatedOnceAndReused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "control.token")
	first, err := loadOrCreateControlToken(path)
	if err != nil || len(first) != 32 {
		t.Fatalf("first token %q, %v", first, err)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
			t.Fatalf("token file mode %v, want 0600", fi.Mode().Perm())
		}
	}
	again, err := loadOrCreateControlToken(path)
	if err != nil || again != first {
		t.Fatalf("restart got %q, want the saved %q", again, first)
	}
}

func TestDashHintHelpers(t *testing.T) {
	if got := localDashAddr(":8080"); got != "127.0.0.1:8080" {
		t.Errorf("localDashAddr(:8080) = %q", got)
	}
	if got := localDashAddr("10.0.0.2:9000"); got != "10.0.0.2:9000" {
		t.Errorf("localDashAddr kept host = %q", got)
	}
	for in, want := range map[string]string{
		"/tmp/gh/control.token":          "/tmp/gh/control.token",
		"/Users/a b/control.token":       "'/Users/a b/control.token'",
		"/tmp/it's/control.token":        `'/tmp/it'\''s/control.token'`,
		"C:/Users/me/.genomehub/x.token": "'C:/Users/me/.genomehub/x.token'",
	} {
		if got := shellQuoteArg(in); got != want {
			t.Errorf("shellQuoteArg(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTrackerErrorShowsTheReason(t *testing.T) {
	e := &trackerError{path: "/announce", status: 422, reason: "node does not serve announced segment ab (status 404)"}
	if got := e.Error(); got != "/announce: status 422: node does not serve announced segment ab (status 404)" {
		t.Errorf("Error() = %q", got)
	}
	if got := (&trackerError{path: "/announce", status: 502}).Error(); got != "/announce: status 502" {
		t.Errorf("no-reason Error() = %q", got)
	}
}
