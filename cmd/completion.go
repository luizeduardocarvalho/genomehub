package cmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

var completionCmd = &cobra.Command{
	Use:   "completion [bash|zsh|fish|powershell]",
	Short: "Generate shell completion scripts",
	Long: `Generate shell completion scripts for genomehub.

Bash:
  source <(genomehub completion bash)

  # Persist on Linux:
  genomehub completion bash > /etc/bash_completion.d/genomehub
  # Persist on macOS (Homebrew):
  genomehub completion bash > $(brew --prefix)/etc/bash_completion.d/genomehub

Zsh:
  # Enable compinit if not already enabled, then:
  genomehub completion zsh > "${fpath[1]}/_genomehub"

Fish:
  genomehub completion fish | source
  genomehub completion fish > ~/.config/fish/completions/genomehub.fish

PowerShell:
  genomehub completion powershell | Out-String | Invoke-Expression`,
	DisableFlagsInUseLine: true,
	ValidArgs:             []string{"bash", "zsh", "fish", "powershell"},
	Args:                  cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
	PersistentPreRun:      func(_ *cobra.Command, _ []string) {},
	PersistentPostRun:     func(_ *cobra.Command, _ []string) {},
	RunE: func(cmd *cobra.Command, args []string) error {
		return writeCompletion(cmd.Root(), args[0], cmd.OutOrStdout())
	},
}

func writeCompletion(root *cobra.Command, shell string, out io.Writer) error {
	switch shell {
	case "bash":
		return root.GenBashCompletionV2(out, true)
	case "zsh":
		return root.GenZshCompletion(out)
	case "fish":
		return root.GenFishCompletion(out, true)
	case "powershell":
		return root.GenPowerShellCompletionWithDesc(out)
	default:
		return fmt.Errorf("unsupported shell %q (expected bash, zsh, fish, or powershell)", shell)
	}
}

var (
	manOutDir  string
	manSection string
)

var manCmd = &cobra.Command{
	Use:   "man",
	Short: "Generate roff man pages for genomehub and all subcommands",
	Long: `Generate Unix man(1) pages for genomehub and every subcommand.

Example:
  genomehub man --dir /usr/local/share/man/man1
  man genomehub-download`,
	PersistentPreRun:  func(_ *cobra.Command, _ []string) {},
	PersistentPostRun: func(_ *cobra.Command, _ []string) {},
	RunE: func(cmd *cobra.Command, _ []string) error {
		n, err := generateManTree(cmd.Root(), manOutDir, manSection)
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "wrote %d man pages to %s\n", n, manOutDir)
		return nil
	},
}

func init() {
	manCmd.Flags().StringVar(&manOutDir, "dir", "./man", "output directory for generated man pages")
	manCmd.Flags().StringVar(&manSection, "section", "1", "man page section number")
	rootCmd.AddCommand(completionCmd)
	rootCmd.AddCommand(manCmd)
}

func generateManTree(root *cobra.Command, dir, section string) (int, error) {
	if section == "" {
		section = "1"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, fmt.Errorf("create man dir: %w", err)
	}
	date := time.Now().UTC().Format("2006-01-02")
	count := 0
	var walk func(c *cobra.Command) error
	walk = func(c *cobra.Command) error {
		if c.Hidden || !c.IsAvailableCommand() && c != root {
			return nil
		}
		fileName := strings.ReplaceAll(c.CommandPath(), " ", "-") + "." + section
		content := renderManPage(c, section, date)
		if err := os.WriteFile(filepath.Join(dir, fileName), []byte(content), 0o644); err != nil {
			return err
		}
		count++
		for _, sub := range c.Commands() {
			if err := walk(sub); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(root); err != nil {
		return count, err
	}
	return count, nil
}

func renderManPage(c *cobra.Command, section, date string) string {
	var sb strings.Builder
	title := strings.ToUpper(strings.ReplaceAll(c.CommandPath(), " ", "-"))
	fmt.Fprintf(&sb, ".TH %q %q %q %q %q\n", title, section, date, "GenomeHub", "GenomeHub Manual")

	sb.WriteString(".SH NAME\n")
	fmt.Fprintf(&sb, "%s \\- %s\n", escapeRoff(strings.ReplaceAll(c.CommandPath(), " ", "-")), escapeRoff(c.Short))

	sb.WriteString(".SH SYNOPSIS\n")
	fmt.Fprintf(&sb, ".B %s\n", escapeRoff(c.UseLine()))

	desc := strings.TrimSpace(c.Long)
	if desc == "" {
		desc = strings.TrimSpace(c.Short)
	}
	if desc != "" {
		sb.WriteString(".SH DESCRIPTION\n")
		sb.WriteString(formatRoffParagraphs(desc))
	}

	if subs := visibleSubcommands(c); len(subs) > 0 {
		sb.WriteString(".SH COMMANDS\n")
		for _, sub := range subs {
			sb.WriteString(".TP\n")
			fmt.Fprintf(&sb, ".B %s\n", escapeRoff(sub.Name()))
			fmt.Fprintf(&sb, "%s\n", escapeRoff(sub.Short))
		}
	}

	if flags := collectFlags(c.NonInheritedFlags()); len(flags) > 0 {
		sb.WriteString(".SH OPTIONS\n")
		writeRoffFlags(&sb, flags)
	}

	if inherited := collectFlags(c.InheritedFlags()); len(inherited) > 0 {
		sb.WriteString(".SH GLOBAL OPTIONS\n")
		writeRoffFlags(&sb, inherited)
	}

	var seeAlso []string
	if c.HasParent() {
		seeAlso = append(seeAlso, fmt.Sprintf(".BR %s (%s)", escapeRoff(strings.ReplaceAll(c.Parent().CommandPath(), " ", "-")), section))
	}
	for _, sub := range visibleSubcommands(c) {
		seeAlso = append(seeAlso, fmt.Sprintf(".BR %s (%s)", escapeRoff(strings.ReplaceAll(sub.CommandPath(), " ", "-")), section))
	}
	if len(seeAlso) > 0 {
		sb.WriteString(".SH SEE ALSO\n")
		for i, ref := range seeAlso {
			if i < len(seeAlso)-1 {
				sb.WriteString(ref + ",\n")
			} else {
				sb.WriteString(ref + "\n")
			}
		}
	}

	return sb.String()
}

func visibleSubcommands(c *cobra.Command) []*cobra.Command {
	var subs []*cobra.Command
	for _, sub := range c.Commands() {
		if sub.IsAvailableCommand() && !sub.Hidden {
			subs = append(subs, sub)
		}
	}
	sort.Slice(subs, func(i, j int) bool { return subs[i].Name() < subs[j].Name() })
	return subs
}

func collectFlags(fs *pflag.FlagSet) []*pflag.Flag {
	var out []*pflag.Flag
	fs.VisitAll(func(f *pflag.Flag) {
		if !f.Hidden {
			out = append(out, f)
		}
	})
	return out
}

func writeRoffFlags(sb *strings.Builder, flags []*pflag.Flag) {
	for _, f := range flags {
		sb.WriteString(".TP\n")
		spec := "--" + f.Name
		if f.Shorthand != "" {
			spec = "-" + f.Shorthand + ", " + spec
		}
		if f.Value.Type() != "bool" {
			spec += " " + f.Value.Type()
		}
		fmt.Fprintf(sb, ".B %s\n", escapeRoff(spec))
		usage := f.Usage
		if f.DefValue != "" && f.DefValue != "false" && f.DefValue != "0" && f.DefValue != "[]" {
			usage += fmt.Sprintf(" (default %q)", f.DefValue)
		}
		fmt.Fprintf(sb, "%s\n", escapeRoff(usage))
	}
}

func formatRoffParagraphs(text string) string {
	var sb strings.Builder
	lines := strings.Split(text, "\n")
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			sb.WriteString(".PP\n")
			continue
		}
		escaped := escapeRoff(line)
		if strings.HasPrefix(escaped, ".") || strings.HasPrefix(escaped, "'") {
			escaped = `\&` + escaped
		}
		sb.WriteString(escaped + "\n")
	}
	return sb.String()
}

func escapeRoff(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `-`, `\-`)
	return s
}
