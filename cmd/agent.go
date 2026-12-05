//go:build agent

package cmd

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/agent"
	"github.com/spf13/cobra"
)

var (
	agentAddr          string
	agentIdentity      string
	agentUseKeychain   bool
	agentUnlockTTL     time.Duration
	agentMaxConcurrent int
	agentCacheMax      string
	agentBlastBin      string

	agentVaultAddServer   string
	agentVaultAddAdminKey string
	agentVaultAddIdentity string
	agentVaultAddCacheMax string

	agentKeychainIdentity string
	agentSpikeAddr        string
	agentSpikePort        string
	agentLaunchTerminal   bool
)

var agentCmd = &cobra.Command{
	Use:     "agent",
	GroupID: groupResearcher,
	Short:   "Run the local loopback agent for LabFlux integration (beta)",
	Long: `Runs a loopback-only HTTP/SSE service (127.0.0.1 only) that executes typed
read-only actions (status, verify, region, blast) on behalf of paired browser
origins such as LabFlux without ever sharing vault keys or plaintext with the
web application's backend.

Gated behind the Go build tag 'agent' (-tags agent / beta prereleases).`,
	RunE: runAgentServe,
}

var agentPairsCmd = &cobra.Command{
	Use:   "pairs",
	Short: "List or revoke paired browser origins",
	RunE:  runAgentPairsList,
}

var agentPairsRevokeCmd = &cobra.Command{
	Use:   "revoke <pair-id-or-origin>",
	Short: "Revoke a paired browser origin token",
	Args:  cobra.ExactArgs(1),
	RunE:  runAgentPairsRevoke,
}

var agentVaultAddCmd = &cobra.Command{
	Use:   "vault-add <vault-id>",
	Short: "Register a local vault server URL in ~/.genomehub/vaults.json",
	Args:  cobra.ExactArgs(1),
	RunE:  runAgentVaultAdd,
}

var agentVaultListCmd = &cobra.Command{
	Use:   "vault-list",
	Short: "List configured local vaults in ~/.genomehub/vaults.json",
	RunE:  runAgentVaultList,
}

var agentVaultRmCmd = &cobra.Command{
	Use:   "vault-rm <vault-id>",
	Short: "Remove a vault entry from ~/.genomehub/vaults.json",
	Args:  cobra.ExactArgs(1),
	RunE:  runAgentVaultRm,
}

var agentKeychainSetCmd = &cobra.Command{
	Use:   "keychain-set",
	Short: "Store researcher key passphrase in the OS keychain (reads GENOMEHUB_VAULT_PASSPHRASE)",
	RunE:  runAgentKeychainSet,
}

var agentKeychainDelCmd = &cobra.Command{
	Use:   "keychain-delete",
	Short: "Delete researcher key passphrase from the OS keychain",
	RunE:  runAgentKeychainDel,
}

var agentOpenURLCmd = &cobra.Command{
	Use:   "open-url <genomehub://...>",
	Short: "Handle a genomehub:// URL (start, pair, open)",
	Args:  cobra.ExactArgs(1),
	RunE:  runAgentOpenURL,
}

var agentSpikePageCmd = &cobra.Command{
	Use:   "spike-page",
	Short: "Serve a throwaway local HTTPS LabFlux stand-in page for browser loopback testing",
	RunE:  runAgentSpikePage,
}

func init() {
	agentCmd.Flags().StringVar(&agentAddr, "addr", agent.DefaultListenAddr, "loopback listen address (must be 127.0.0.1:<port>)")
	agentCmd.Flags().StringVar(&agentIdentity, "identity", "", "default researcher private key path (default: ~/.genomehub/researcher.key)")
	agentCmd.Flags().BoolVar(&agentUseKeychain, "keychain", true, "look up encrypted researcher key passphrase in OS keychain when needed")
	agentCmd.Flags().DurationVar(&agentUnlockTTL, "unlock-ttl", 30*time.Minute, "in-memory unlocked key cache TTL")
	agentCmd.Flags().IntVar(&agentMaxConcurrent, "max-concurrent", 2, "maximum concurrent jobs")
	agentCmd.Flags().StringVar(&agentCacheMax, "cache-max", "10GB", "default bounded encrypted segment cache limit")
	agentCmd.Flags().StringVar(&agentBlastBin, "blastn", "blastn", "path to blastn binary")

	agentVaultAddCmd.Flags().StringVar(&agentVaultAddServer, "server", "", "vault server URL (required, e.g. https://lab-nas:8444)")
	agentVaultAddCmd.Flags().StringVar(&agentVaultAddAdminKey, "admin-key", "", "expected vault admin Ed25519 sign_pub hex or researcher.pub path")
	agentVaultAddCmd.Flags().StringVar(&agentVaultAddIdentity, "identity", "", "optional researcher.key override for this vault")
	agentVaultAddCmd.Flags().StringVar(&agentVaultAddCacheMax, "cache-max", "", "optional cache cap override (e.g. 10GB)")
	_ = agentVaultAddCmd.MarkFlagRequired("server")

	agentKeychainSetCmd.Flags().StringVar(&agentKeychainIdentity, "identity", "", "researcher key path (default: ~/.genomehub/researcher.key)")
	agentKeychainDelCmd.Flags().StringVar(&agentKeychainIdentity, "identity", "", "researcher key path (default: ~/.genomehub/researcher.key)")

	agentOpenURLCmd.Flags().StringVar(&agentAddr, "addr", agent.DefaultListenAddr, "agent loopback address")
	agentOpenURLCmd.Flags().BoolVar(&agentLaunchTerminal, "launch-terminal", false, "open genomehub://open?run=<id> in macOS Terminal.app instead of only printing the command")

	agentSpikePageCmd.Flags().StringVar(&agentSpikeAddr, "addr", "127.0.0.1:18443", "HTTPS listen address for throwaway spike page")
	agentSpikePageCmd.Flags().StringVar(&agentSpikePort, "agent-port", "17444", "default genomehub agent port pre-filled in spike page")

	agentPairsCmd.AddCommand(agentPairsRevokeCmd)
	agentCmd.AddCommand(
		agentPairsCmd,
		agentVaultAddCmd,
		agentVaultListCmd,
		agentVaultRmCmd,
		agentKeychainSetCmd,
		agentKeychainDelCmd,
		agentOpenURLCmd,
		agentSpikePageCmd,
	)
	rootCmd.AddCommand(agentCmd)
}

func genomehubHomeDir() string {
	if storeDir != "" {
		return filepath.Dir(storeDir)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".genomehub")
}

func runAgentServe(_ *cobra.Command, _ []string) error {
	if _, _, err := agent.ValidateLoopbackAddr(agentAddr); err != nil {
		return err
	}

	ghDir := genomehubHomeDir()
	agentDir := filepath.Join(ghDir, "agent")
	vaultReg := agent.NewVaultRegistry(filepath.Join(ghDir, "vaults.json"))

	idPath := strings.TrimSpace(agentIdentity)
	if idPath == "" {
		idPath = filepath.Join(ghDir, "researcher.key")
	}
	km := agent.NewKeyManager(agent.KeyManagerOptions{
		DefaultPath: idPath,
		TTL:         agentUnlockTTL,
		UseKeychain: agentUseKeychain,
	})
	pairs, err := agent.NewPairStore(filepath.Join(agentDir, "pairs.json"))
	if err != nil {
		return err
	}
	journal, err := agent.NewRunJournal(agentDir)
	if err != nil {
		return err
	}

	exec := agent.NewExecutor(agent.ExecutorConfig{
		GenomeHubDir:  ghDir,
		VaultRegistry: vaultReg,
		KeyManager:    km,
		DefaultCache:  agentCacheMax,
		BlastBin:      agentBlastBin,
	})
	jobs := agent.NewJobManager(resolvedVersion(), agentMaxConcurrent, journal, exec.Run)

	srv, err := agent.NewServer(agent.ServerConfig{
		ListenAddr:    agentAddr,
		Version:       resolvedVersion(),
		Pairs:         pairs,
		Jobs:          jobs,
		Journal:       journal,
		Keys:          km,
		VaultRegistry: vaultReg,
	})
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", agentAddr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", agentAddr, err)
	}
	if _, port, err := net.SplitHostPort(ln.Addr().String()); err == nil {
		srv.SetPort(port)
	}

	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
	}()

	keyState, _, _ := km.State("")
	fmt.Fprintf(os.Stderr, "genomehub agent listening on http://%s (loopback only)\n", ln.Addr().String())
	fmt.Fprintf(os.Stderr, "  identity: %s (%s)\n", idPath, keyState)
	fmt.Fprintf(os.Stderr, "  vaults:   %s\n", vaultReg.Path())
	fmt.Fprintf(os.Stderr, "  pairs:    %d paired origin(s)\n", len(pairs.List()))

	if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func runAgentPairsList(_ *cobra.Command, _ []string) error {
	pairs, err := agent.NewPairStore(filepath.Join(genomehubHomeDir(), "agent", "pairs.json"))
	if err != nil {
		return err
	}
	list := pairs.List()
	if len(list) == 0 {
		fmt.Println("no paired origins")
		return nil
	}
	fmt.Printf("%-18s %-40s %s\n", "ID", "ORIGIN", "CREATED")
	for _, p := range list {
		fmt.Printf("%-18s %-40s %s\n", p.ID, p.Origin, p.CreatedAt.Format(time.RFC3339))
	}
	return nil
}

func runAgentPairsRevoke(_ *cobra.Command, args []string) error {
	pairs, err := agent.NewPairStore(filepath.Join(genomehubHomeDir(), "agent", "pairs.json"))
	if err != nil {
		return err
	}
	n, err := pairs.Revoke(args[0])
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("no paired origin matching %q", args[0])
	}
	fmt.Printf("revoked %d pair(s) matching %s\n", n, args[0])
	return nil
}

func runAgentVaultAdd(_ *cobra.Command, args []string) error {
	reg := agent.NewVaultRegistry(filepath.Join(genomehubHomeDir(), "vaults.json"))
	cfg := agent.VaultConfig{
		ServerURL:    agentVaultAddServer,
		AdminKey:     agentVaultAddAdminKey,
		IdentityPath: agentVaultAddIdentity,
		CacheMax:     agentVaultAddCacheMax,
	}
	if err := reg.Set(args[0], cfg); err != nil {
		return err
	}
	fmt.Printf("configured vault %s -> %s in %s\n", args[0], cfg.ServerURL, reg.Path())
	return nil
}

func runAgentVaultList(_ *cobra.Command, _ []string) error {
	reg := agent.NewVaultRegistry(filepath.Join(genomehubHomeDir(), "vaults.json"))
	f, err := reg.Load()
	if err != nil {
		return err
	}
	if len(f.Vaults) == 0 {
		fmt.Printf("no vaults configured in %s\n", reg.Path())
		return nil
	}
	ids, _ := reg.ListIDs()
	fmt.Printf("%-26s %-36s %s\n", "VAULT", "SERVER", "ADMIN KEY")
	for _, id := range ids {
		c := f.Vaults[id]
		ak := c.AdminKey
		if len(ak) > 12 {
			ak = ak[:12] + "..."
		}
		if ak == "" {
			ak = "(TOFU trust.json)"
		}
		fmt.Printf("%-26s %-36s %s\n", id, c.ServerURL, ak)
	}
	return nil
}

func runAgentVaultRm(_ *cobra.Command, args []string) error {
	reg := agent.NewVaultRegistry(filepath.Join(genomehubHomeDir(), "vaults.json"))
	ok, err := reg.Remove(args[0])
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("vault %q not found in %s", args[0], reg.Path())
	}
	fmt.Printf("removed vault %s from %s\n", args[0], reg.Path())
	return nil
}

func runAgentKeychainSet(_ *cobra.Command, _ []string) error {
	pass := os.Getenv("GENOMEHUB_VAULT_PASSPHRASE")
	if pass == "" {
		return fmt.Errorf("set GENOMEHUB_VAULT_PASSPHRASE in the environment before running keychain-set")
	}
	idPath := strings.TrimSpace(agentKeychainIdentity)
	if idPath == "" {
		idPath = filepath.Join(genomehubHomeDir(), "researcher.key")
	}
	abs, err := filepath.Abs(idPath)
	if err != nil {
		return err
	}
	if err := (agent.OSKeychain{}).Set(abs, pass); err != nil {
		return err
	}
	fmt.Printf("saved passphrase for %s in OS keychain\n", abs)
	return nil
}

func runAgentKeychainDel(_ *cobra.Command, _ []string) error {
	idPath := strings.TrimSpace(agentKeychainIdentity)
	if idPath == "" {
		idPath = filepath.Join(genomehubHomeDir(), "researcher.key")
	}
	abs, err := filepath.Abs(idPath)
	if err != nil {
		return err
	}
	if err := (agent.OSKeychain{}).Delete(abs); err != nil {
		return err
	}
	fmt.Printf("removed passphrase for %s from OS keychain\n", abs)
	return nil
}

func runAgentOpenURL(_ *cobra.Command, args []string) error {
	u, err := url.Parse(strings.TrimSpace(args[0]))
	if err != nil || !strings.EqualFold(u.Scheme, "genomehub") {
		return fmt.Errorf("expected genomehub:// URL, got %q", args[0])
	}

	if _, _, err := agent.ValidateLoopbackAddr(agentAddr); err != nil {
		return err
	}
	base := "http://" + agentAddr

	switch strings.ToLower(u.Host) {
	case "start":
		if isAgentHealthy(base) {
			fmt.Printf("genomehub agent already running on %s\n", base)
			return nil
		}
		if err := spawnAgentBackground(agentAddr); err != nil {
			return err
		}
		fmt.Printf("started genomehub agent on %s\n", base)
		return nil

	case "pair":
		if !isAgentHealthy(base) {
			if err := spawnAgentBackground(agentAddr); err != nil {
				return err
			}
		}
		origin := strings.TrimSpace(u.Query().Get("origin"))
		code := strings.TrimSpace(u.Query().Get("code"))
		payload, _ := json.Marshal(map[string]string{"origin": origin, "code": code})
		resp, err := http.Post(base+"/v1/pair/start", "application/json", bytes.NewReader(payload))
		if err != nil {
			return fmt.Errorf("contact local agent: %w", err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusCreated {
			return fmt.Errorf("start pairing failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		var out struct {
			ApprovalURL string `json:"approval_url"`
		}
		if err := json.Unmarshal(body, &out); err != nil || out.ApprovalURL == "" {
			return fmt.Errorf("unexpected pairing response: %s", string(body))
		}
		return openBrowserURL(out.ApprovalURL)

	case "open":
		runID := strings.TrimSpace(u.Query().Get("run"))
		if runID == "" {
			return fmt.Errorf("genomehub://open requires ?run=<id>")
		}
		journal, err := agent.NewRunJournal(filepath.Join(genomehubHomeDir(), "agent"))
		if err != nil {
			return err
		}
		rec, ok := journal.Get(runID)
		if !ok {
			return fmt.Errorf("run %q not found in local journal", runID)
		}
		if agentLaunchTerminal && runtime.GOOS == "darwin" {
			return openInMacTerminal(rec.Command)
		}
		fmt.Println(rec.Command)
		return nil

	default:
		return fmt.Errorf("unsupported genomehub:// action %q (supported: start, pair, open)", u.Host)
	}
}

func isAgentHealthy(base string) bool {
	c := &http.Client{Timeout: 800 * time.Millisecond}
	resp, err := c.Get(base + "/healthz")
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func spawnAgentBackground(addr string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "agent", "--addr", addr)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start genomehub agent: %w", err)
	}
	_ = cmd.Process.Release()
	base := "http://" + addr
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if isAgentHealthy(base) {
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return fmt.Errorf("agent started but did not answer /healthz on %s within 4s", base)
}

func openBrowserURL(target string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", target).Start()
	case "linux":
		return exec.Command("xdg-open", target).Start()
	default:
		fmt.Println(target)
		return nil
	}
}

func openInMacTerminal(command string) error {
	// Show the canonical reference-based command safely in a new Terminal.app
	// window via argv + AppleScript `quoted form of` (never interpolating into
	// AppleScript or auto-executing shell input).
	return exec.Command(
		"osascript",
		"-e", "on run argv",
		"-e", `tell application "Terminal"`,
		"-e", "activate",
		"-e", `do script "printf '%s\\n' " & quoted form of item 1 of argv`,
		"-e", "end tell",
		"-e", "end run",
		"--", command,
	).Start()
}

func runAgentSpikePage(_ *cobra.Command, _ []string) error {
	cert, err := agent.SelfSignedLocalhostTLS()
	if err != nil {
		return fmt.Errorf("generate self-signed cert: %w", err)
	}
	srv := &http.Server{
		Addr:              agentSpikeAddr,
		Handler:           agent.SpikePageHandler(agentSpikePort),
		ReadHeaderTimeout: 10 * time.Second,
		TLSConfig: &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{cert},
		},
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	ln, err := net.Listen("tcp", agentSpikeAddr)
	if err != nil {
		return err
	}
	tlsLn := tls.NewListener(ln, srv.TLSConfig)
	fmt.Fprintf(os.Stderr, "throwaway LabFlux HTTPS spike page listening on:\n")
	fmt.Fprintf(os.Stderr, "  https://%s\n", ln.Addr().String())
	if _, port, err := net.SplitHostPort(ln.Addr().String()); err == nil {
		fmt.Fprintf(os.Stderr, "  https://localhost:%s\n", port)
	}
	fmt.Fprintf(os.Stderr, "(self-signed cert: accept browser warning, then test 127.0.0.1 vs localhost in Chrome, Firefox & Safari)\n")
	if err := srv.Serve(tlsLn); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}
