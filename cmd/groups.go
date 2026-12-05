package cmd

import "github.com/spf13/cobra"

const (
	groupResearcher = "researcher"
	groupInfra      = "infra"
	groupPlumbing   = "plumbing"
)

func assignCommandGroups(root *cobra.Command) {
	root.AddGroup(
		&cobra.Group{ID: groupResearcher, Title: "Researcher Commands:"},
		&cobra.Group{ID: groupInfra, Title: "Node, Swarm & Operator Commands:"},
		&cobra.Group{ID: groupPlumbing, Title: "Storage Plumbing & Advanced Commands:"},
	)

	groups := map[string]string{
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
		"ref":         groupResearcher,
		"region":      groupResearcher,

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
