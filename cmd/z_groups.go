package cmd

import "github.com/spf13/cobra"

const (
	groupResearcher = "researcher"
	groupInfra      = "infra"
	groupPlumbing   = "plumbing"
)

// assignCommandGroups organizes `genomehub --help` into clear user-facing
// sections so researchers immediately see the core commands instead of a flat
// 30-command wall. Kept in z_groups.go so its init() runs after all sibling
// command files have registered themselves on rootCmd.
func assignCommandGroups(root *cobra.Command) {
	root.AddGroup(
		&cobra.Group{ID: groupResearcher, Title: "Researcher Commands:"},
		&cobra.Group{ID: groupInfra, Title: "Node, Swarm & Operator Commands:"},
		&cobra.Group{ID: groupPlumbing, Title: "Storage Plumbing & Advanced Commands:"},
	)

	groups := map[string]string{
		// Core researcher workflow
		"download":    groupResearcher,
		"search":      groupResearcher,
		"import":      groupResearcher,
		"ingest":      groupResearcher,
		"reconstruct": groupResearcher,
		"verify":      groupResearcher,
		"diff":        groupResearcher,
		"viz":         groupResearcher,
		"info":        groupResearcher,
		"gc":          groupResearcher,
		"fsck":        groupResearcher,
		"config":      groupResearcher,
		"update":      groupResearcher,
		"version":     groupResearcher,
		"stream":      groupResearcher,
		"blast":       groupResearcher,
		"vault":       groupResearcher,

		// Nodes, seeding, mirrors, TUIs, compute workers
		"seed":        groupInfra,
		"node":        groupInfra,
		"serve":       groupInfra,
		"tracker":     groupInfra,
		"mirror":      groupInfra,
		"enrich":      groupInfra,
		"publish":     groupInfra,
		"dash":        groupInfra,
		"status":      groupInfra,
		"top":         groupInfra,
		"control":     groupInfra,
		"coordinator": groupInfra,
		"work":        groupInfra,
		"keygen":      groupInfra,

		// Low-level storage, alignment, and diagnostics plumbing
		"delta":             groupPlumbing,
		"reconstruct-delta": groupPlumbing,
		"delta-publish":     groupPlumbing,
		"align":             groupPlumbing,
		"reindex":           groupPlumbing,
		"sketch":            groupPlumbing,
		"similarity":        groupPlumbing,
		"similar":           groupPlumbing,
		"route":             groupPlumbing,
		"job-enqueue":       groupPlumbing,
		"jobs":              groupPlumbing,
		"benchmark":         groupPlumbing,
	}

	for _, c := range root.Commands() {
		if gid, ok := groups[c.Name()]; ok {
			c.GroupID = gid
		}
	}
}

func init() {
	assignCommandGroups(rootCmd)
}
