package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

// Reference network defaults so `genomehub download <assembly>`, `search`, and
// `seed` work out of the box with no flags. These are vars (not consts) so
// institutional or custom-domain builds can override them at compile time via
// -ldflags (see Makefile and docs/custom-domain.md). Users can also override
// any of them via CLI flags, GENOMEHUB_* env vars, or `genomehub config set`.
var (
	defaultTracker  = "https://genomehub-tracker.genomehub-tracker-worker.workers.dev"
	defaultRegistry = "https://pub-0d606518eb99438ea971b92f0721f593.r2.dev"
	// The public mirror's origin key, then an offline backup key. Trusting the
	// backup in every release means a lost origin key is recovered by signing
	// with the backup, with no client update (docs/custom-domain.md).
	defaultVerifyKey = "96ce13dea10cac4446b5ce45222186f76cda7254b45f0f400cf2eb233728764a," +
		"65e6372c3568e6202a4b8e55a93ab46be3efbe97482a91276d2b442bb57bab70"
)

// cliConfig is the persisted user config (~/.genomehub/config.json). It supplies
// fallbacks for values otherwise passed by flag/env.
type cliConfig struct {
	AuthToken string `json:"auth_token,omitempty"`
	Server    string `json:"server,omitempty"`
	Tracker   string `json:"tracker,omitempty"`
	VerifyKey string `json:"verify_key,omitempty"`
}

func configPath() string {
	if p := strings.TrimSpace(os.Getenv("GENOMEHUB_CONFIG")); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".genomehub", "config.json")
}

func loadCLIConfig() cliConfig {
	var c cliConfig
	p := configPath()
	if p == "" {
		return c
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return c // missing/unreadable config is just empty
	}
	_ = json.Unmarshal(data, &c)
	return c
}

func saveCLIConfig(c cliConfig) error {
	p := configPath()
	if p == "" {
		return fmt.Errorf("cannot determine home directory for config file")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(p, data, 0o600); err != nil {
		return err
	}
	return os.Chmod(p, 0o600) // tighten mode even if the file previously existed with looser perms
}

// resolveNetwork resolves server, tracker, and verify-key with precedence:
//
//	CLI flag > GENOMEHUB_* env var > ~/.genomehub/config.json > built-in defaults
//
// Built-in tracker and verify-key defaults apply only when the resolved server
// is the official defaultRegistry so pointing --server at a local/private node
// never fails verification against the public R2 signing key or leaks lookups
// to the public tracker. Passing "none" explicitly disables tracker/verify-key.
func resolveNetwork(flagServer, flagTracker, flagVerifyKey string, noVerify bool) (server, tracker, verifyKey string) {
	cfg := loadCLIConfig()

	normDefaultReg := strings.TrimRight(strings.TrimSpace(defaultRegistry), "/")
	server = firstNonEmpty(flagServer, os.Getenv("GENOMEHUB_SERVER"), cfg.Server, normDefaultReg)
	server = strings.TrimRight(strings.TrimSpace(server), "/")
	usingDefault := server == normDefaultReg

	defaultTr := ""
	defaultVK := ""
	if usingDefault {
		defaultTr = defaultTracker
		defaultVK = defaultVerifyKey
	}

	tracker = firstNonEmpty(flagTracker, os.Getenv("GENOMEHUB_TRACKER"), cfg.Tracker, defaultTr)
	if strings.EqualFold(strings.TrimSpace(tracker), "none") {
		tracker = ""
	}
	tracker = strings.TrimRight(strings.TrimSpace(tracker), "/")

	if !noVerify {
		verifyKey = firstNonEmpty(flagVerifyKey, os.Getenv("GENOMEHUB_VERIFY_KEY"), cfg.VerifyKey, defaultVK)
		if strings.EqualFold(strings.TrimSpace(verifyKey), "none") {
			verifyKey = ""
		}
		verifyKey = strings.TrimSpace(verifyKey)
	}
	return server, tracker, verifyKey
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func maskSecret(s string) string {
	if s == "" {
		return ""
	}
	if len(s) <= 8 {
		return "****"
	}
	return s[:4] + "…"
}

var configCmd = &cobra.Command{
	Use:   "config",
	Short: "Get/set persisted settings (server, tracker, verify-key, auth-token)",
	Long: `Stores settings in ~/.genomehub/config.json so you don't repeat flags.

  genomehub config set server https://data.example.org
  genomehub config set tracker https://tracker.example.org:9000
  genomehub config set verify-key <PUBKEY_HEX_OR_PATH>
  genomehub config set auth-token <TOKEN>   # or '-' to read from stdin
  genomehub config unset server
  genomehub config get [key]
  genomehub config defaults
  genomehub config path

Resolution order: CLI flag > GENOMEHUB_* env var > config file > built-in defaults.`,
}

var configSetCmd = &cobra.Command{
	Use:   "set <key> <value|->",
	Short: "Set a config value (keys: auth-token, server, tracker, verify-key; '-' reads stdin)",
	Args:  cobra.ExactArgs(2),
	RunE: func(_ *cobra.Command, args []string) error {
		val := args[1]
		if val == "-" {
			b, err := io.ReadAll(io.LimitReader(os.Stdin, 4096))
			if err != nil {
				return fmt.Errorf("read stdin: %w", err)
			}
			val = strings.TrimSpace(string(b))
		}
		c := loadCLIConfig()
		switch args[0] {
		case "auth-token":
			c.AuthToken = val
		case "server":
			c.Server = strings.TrimRight(strings.TrimSpace(val), "/")
		case "tracker":
			c.Tracker = strings.TrimRight(strings.TrimSpace(val), "/")
		case "verify-key":
			c.VerifyKey = strings.TrimSpace(val)
		default:
			return fmt.Errorf("unknown key %q (supported: auth-token, server, tracker, verify-key)", args[0])
		}
		if err := saveCLIConfig(c); err != nil {
			return err
		}
		fmt.Printf("saved %s to %s\n", args[0], configPath())
		return nil
	},
}

var configUnsetCmd = &cobra.Command{
	Use:   "unset <key>",
	Short: "Clear a saved config value (falls back to env or built-in defaults)",
	Args:  cobra.ExactArgs(1),
	RunE: func(_ *cobra.Command, args []string) error {
		c := loadCLIConfig()
		switch args[0] {
		case "auth-token":
			c.AuthToken = ""
		case "server":
			c.Server = ""
		case "tracker":
			c.Tracker = ""
		case "verify-key":
			c.VerifyKey = ""
		default:
			return fmt.Errorf("unknown key %q (supported: auth-token, server, tracker, verify-key)", args[0])
		}
		if err := saveCLIConfig(c); err != nil {
			return err
		}
		fmt.Printf("cleared %s in %s\n", args[0], configPath())
		return nil
	},
}

var configGetCmd = &cobra.Command{
	Use:   "get [key]",
	Short: "Print a saved config value (or all)",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(_ *cobra.Command, args []string) error {
		c := loadCLIConfig()
		masked := maskSecret(c.AuthToken)
		if len(args) == 0 {
			fmt.Printf("auth-token: %s\n", masked)
			fmt.Printf("server:     %s\n", c.Server)
			fmt.Printf("tracker:    %s\n", c.Tracker)
			fmt.Printf("verify-key: %s\n", c.VerifyKey)
			return nil
		}
		switch args[0] {
		case "auth-token":
			fmt.Println(masked)
		case "server":
			fmt.Println(c.Server)
		case "tracker":
			fmt.Println(c.Tracker)
		case "verify-key":
			fmt.Println(c.VerifyKey)
		default:
			return fmt.Errorf("unknown key %q", args[0])
		}
		return nil
	},
}

var configDefaultsCmd = &cobra.Command{
	Use:   "defaults",
	Short: "Print effective resolved network settings (config + env + built-in defaults)",
	Run: func(_ *cobra.Command, _ []string) {
		srv, tr, vk := resolveNetwork("", "", "", false)
		fmt.Printf("server:     %s\n", srv)
		fmt.Printf("tracker:    %s\n", tr)
		fmt.Printf("verify-key: %s\n", vk)
	},
}

var configPathCmd = &cobra.Command{
	Use:   "path",
	Short: "Print the config file path",
	Run:   func(_ *cobra.Command, _ []string) { fmt.Println(configPath()) },
}

func init() {
	configCmd.AddCommand(configSetCmd, configUnsetCmd, configGetCmd, configDefaultsCmd, configPathCmd)
	rootCmd.AddCommand(configCmd)
}
