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

// cliConfig is the persisted user config (~/.genomehub/config.json). It supplies
// fallbacks for values otherwise passed by flag/env — today the publish token,
// extensible to server/tracker/verify-key later.
type cliConfig struct {
	AuthToken string `json:"auth_token,omitempty"`
}

func configPath() string {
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

var configCmd = &cobra.Command{
	Use:   "config",
	Short: "Get/set persisted settings (e.g. the publish token)",
	Long: `Stores settings in ~/.genomehub/config.json so you don't repeat flags.

  genomehub config set auth-token <TOKEN>   # save the publish token (owner-only file)
  genomehub config get auth-token
  genomehub config path

Resolution order for the token: --auth-token flag, then GENOMEHUB_TOKEN env,
then this config file.`,
}

var configSetCmd = &cobra.Command{
	Use:   "set <key> <value|->",
	Short: "Set a config value (keys: auth-token; pass '-' to read secret from stdin)",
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
		default:
			return fmt.Errorf("unknown key %q (supported: auth-token)", args[0])
		}
		if err := saveCLIConfig(c); err != nil {
			return err
		}
		fmt.Printf("saved %s to %s\n", args[0], configPath())
		return nil
	},
}

var configGetCmd = &cobra.Command{
	Use:   "get [key]",
	Short: "Print a config value (or all)",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(_ *cobra.Command, args []string) error {
		c := loadCLIConfig()
		masked := c.AuthToken
		if masked != "" {
			if len(masked) <= 8 {
				masked = "****"
			} else {
				masked = masked[:4] + "…"
			}
		}
		if len(args) == 0 {
			fmt.Printf("auth-token: %s\n", masked)
			return nil
		}
		switch args[0] {
		case "auth-token":
			fmt.Println(masked)
		default:
			return fmt.Errorf("unknown key %q", args[0])
		}
		return nil
	},
}

var configPathCmd = &cobra.Command{
	Use:   "path",
	Short: "Print the config file path",
	Run:   func(_ *cobra.Command, _ []string) { fmt.Println(configPath()) },
}

func init() {
	configCmd.AddCommand(configSetCmd, configGetCmd, configPathCmd)
	rootCmd.AddCommand(configCmd)
}
