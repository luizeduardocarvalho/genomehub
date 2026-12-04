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
}
