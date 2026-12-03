package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShellCompletions(t *testing.T) {
	shells := []struct {
		name   string
		marker string
	}{
		{"bash", "__start_genomehub"},
		{"zsh", "#compdef genomehub"},
		{"fish", "__genomehub_"},
		{"powershell", "Register-ArgumentCompleter"},
	}
	for _, tc := range shells {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := writeCompletion(rootCmd, tc.name, &buf); err != nil {
				t.Fatalf("writeCompletion(%q) failed: %v", tc.name, err)
			}
			got := buf.String()
			if len(got) < 100 || !strings.Contains(got, tc.marker) {
				t.Fatalf("completion for %q missing expected marker %q (len=%d)", tc.name, tc.marker, len(got))
			}
		})
	}

	var buf bytes.Buffer
	if err := writeCompletion(rootCmd, "csh", &buf); err == nil {
		t.Fatalf("expected error for unsupported shell")
	}
}

func TestGenerateManTree(t *testing.T) {
	dir := t.TempDir()
	n, err := generateManTree(rootCmd, dir, "1")
	if err != nil {
		t.Fatalf("generateManTree failed: %v", err)
	}
	if n < 5 {
		t.Fatalf("expected at least 5 man pages, got %d", n)
	}

	rootMan, err := os.ReadFile(filepath.Join(dir, "genomehub.1"))
	if err != nil {
		t.Fatalf("read genomehub.1: %v", err)
	}
	text := string(rootMan)
	for _, want := range []string{`.TH "GENOMEHUB" "1"`, `.SH NAME`, `.SH SYNOPSIS`, `.SH COMMANDS`, `.SH OPTIONS`, `.SH SEE ALSO`} {
		if !strings.Contains(text, want) {
			t.Errorf("genomehub.1 missing section %q", want)
		}
	}

	dlMan, err := os.ReadFile(filepath.Join(dir, "genomehub-download.1"))
	if err != nil {
		t.Fatalf("read genomehub-download.1: %v", err)
	}
	if !strings.Contains(string(dlMan), `.TH "GENOMEHUB-DOWNLOAD" "1"`) {
		t.Errorf("genomehub-download.1 missing expected .TH header")
	}
}
