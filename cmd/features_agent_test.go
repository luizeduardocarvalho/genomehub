//go:build agent

package cmd

import (
	"strings"
	"testing"
)

func TestAgentBuildIncludesAgentFeature(t *testing.T) {
	if got := versionString(); !strings.Contains(got, "[beta: agent]") {
		t.Fatalf("agent build should report [beta: agent], got %q", got)
	}
}
