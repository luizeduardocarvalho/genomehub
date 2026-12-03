package cmd

import (
	"strings"
	"testing"
)

func TestRootCommandHelpGroups(t *testing.T) {
	usage := rootCmd.UsageString()
	for _, want := range []string{
		"Researcher Commands:",
		"Node, Swarm & Operator Commands:",
		"Storage Plumbing & Advanced Commands:",
	} {
		if !strings.Contains(usage, want) {
			t.Errorf("rootCmd usage missing group heading %q", want)
		}
	}

	// Verify key researcher commands are in the Researcher group.
	for _, name := range []string{"download", "search", "import", "reconstruct", "viz", "ingest"} {
		cmd, _, err := rootCmd.Find([]string{name})
		if err != nil || cmd == nil {
			t.Fatalf("command %q not found: %v", name, err)
		}
		if cmd.GroupID != groupResearcher {
			t.Errorf("command %q has GroupID=%q, want %q", name, cmd.GroupID, groupResearcher)
		}
	}
}
