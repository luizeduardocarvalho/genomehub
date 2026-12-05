//go:build !agent

package cmd

import (
	"strings"
	"testing"
)

func TestDefaultBuildExcludesAgentFeature(t *testing.T) {
	if got := versionString(); strings.Contains(got, "[beta:") {
		t.Fatalf("default build should not enable beta features, got %q", got)
	}
	for _, c := range rootCmd.Commands() {
		if c.Name() == "agent" {
			t.Fatalf("default build must not register 'agent' command")
		}
	}
}
