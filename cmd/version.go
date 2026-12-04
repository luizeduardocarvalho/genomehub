package cmd

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"

	"github.com/spf13/cobra"
)

var (
	version         = "dev"
	commit          = "none"
	date            = "unknown"
	enabledFeatures []string
)

func resolvedVersion() string {
	v := version
	if info, ok := debug.ReadBuildInfo(); ok {
		if v == "dev" && info.Main.Version != "" && info.Main.Version != "(devel)" {
			v = info.Main.Version
		}
	}
	return v
}

func versionString() string {
	v, c, d := resolvedVersion(), commit, date
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				if c == "none" && s.Value != "" {
					c = s.Value
					if len(c) > 12 {
						c = c[:12]
					}
				}
			case "vcs.time":
				if d == "unknown" && s.Value != "" {
					d = s.Value
				}
			}
		}
	}
	base := fmt.Sprintf("genomehub %s (commit %s, built %s, %s)", v, c, d, runtime.Version())
	if len(enabledFeatures) == 0 {
		return base
	}
	feats := append([]string(nil), enabledFeatures...)
	sort.Strings(feats)
	return fmt.Sprintf("%s [beta: %s]", base, strings.Join(feats, ","))
}

var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "Print version, build commit, and date",
	Run: func(_ *cobra.Command, _ []string) {
		fmt.Println(versionString())
	},
}

func init() {
	rootCmd.AddCommand(versionCmd)
	rootCmd.Version = versionString()
	rootCmd.SetVersionTemplate("{{.Version}}\n")
}
