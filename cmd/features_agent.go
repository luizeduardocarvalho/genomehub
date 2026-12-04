//go:build agent

package cmd

func init() {
	enabledFeatures = append(enabledFeatures, "agent")
}
