package cmd

import (
	"strings"
	"testing"
)

func TestRootCommandHelpGroups(t *testing.T) {
	assignCommandGroups(rootCmd)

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

	for _, name := range []string{"download", "search", "import", "reconstruct", "viz", "ingest"} {
		cmd, _, err := rootCmd.Find([]string{name})
		if err != nil || cmd == nil {
			t.Fatalf("command %q not found: %v", name, err)
		}
		if cmd.GroupID != groupResearcher {
			t.Errorf("command %q has GroupID=%q, want %q", name, cmd.GroupID, groupResearcher)
		}
	}

	ungrouped := map[string]bool{"help": true, "completion": true, "man": true}
	for _, c := range rootCmd.Commands() {
		if c.Hidden || ungrouped[c.Name()] {
			continue
		}
		if c.GroupID == "" {
			t.Errorf("command %q has no help group; add it to assignCommandGroups", c.Name())
		}
	}
}
