package cmd

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCustomDomainDefaultsAndEnvConfig(t *testing.T) {
	// Save and restore package defaults.
	origReg, origTrk, origVK := defaultRegistry, defaultTracker, defaultVerifyKey
	defer func() {
		defaultRegistry, defaultTracker, defaultVerifyKey = origReg, origTrk, origVK
	}()

	// Simulate an -ldflags institutional build with a trailing slash on registry.
	defaultRegistry = "https://data.example.edu/"
	defaultTracker = "https://tracker.example.edu"
	defaultVerifyKey = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	tmpCfg := filepath.Join(t.TempDir(), "custom-config.json")
	t.Setenv("GENOMEHUB_CONFIG", tmpCfg)
	t.Setenv("GENOMEHUB_SERVER", "")
	t.Setenv("GENOMEHUB_TRACKER", "")
	t.Setenv("GENOMEHUB_VERIFY_KEY", "")

	if got := configPath(); got != tmpCfg {
		t.Fatalf("configPath() = %q, want %q", got, tmpCfg)
	}

	srv, trk, vk := resolveNetwork("", "", "", false)
	if srv != "https://data.example.edu" {
		t.Fatalf("server = %q, want https://data.example.edu", srv)
	}
	if trk != defaultTracker {
		t.Fatalf("tracker = %q, want %q", trk, defaultTracker)
	}
	if vk != defaultVerifyKey {
		t.Fatalf("verifyKey = %q, want %q", vk, defaultVerifyKey)
	}

	// Verify GENOMEHUB_CONFIG file overrides the compiled-in defaults.
	if err := os.WriteFile(tmpCfg, []byte(`{"server":"https://mirror2.example.edu","tracker":"none"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	srv, trk, vk = resolveNetwork("", "", "", false)
	if srv != "https://mirror2.example.edu" {
		t.Fatalf("server from GENOMEHUB_CONFIG = %q, want https://mirror2.example.edu", srv)
	}
	if trk != "" {
		t.Fatalf("expected empty tracker for 'none', got %q", trk)
	}
	if vk != "" {
		t.Fatalf("expected empty verifyKey when server != defaultRegistry, got %q", vk)
	}
}
