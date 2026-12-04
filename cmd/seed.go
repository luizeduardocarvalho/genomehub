package cmd

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/sign"
	"github.com/spf13/cobra"
)

// Reference network defaults (defaultTracker, defaultRegistry) live in config.go.

var (
	seedTracker        string
	seedRegistry       string
	seedAddr           string
	seedAdvertise      string
	seedDir            string
	seedTunnel         bool
	seedMaxBandwidth   string
	seedMaxCPU         string
	seedSchedule       string
	seedBloomThreshold int
)

var seedCmd = &cobra.Command{
	Use:   "seed",
	Short: "Become a seeder in one command (auto-setup + run a node)",
	Long: `Turns this machine into a seeder with a single command: it creates its data
directory and identity key if missing, then runs a node that announces to the
tracker and serves whatever segments it holds.

Reachability: peers fetch over HTTP, so a seeder must be reachable.
  - Public host (lab server/VPS): pass --advertise https://your-host:PORT
  - Behind NAT (laptop): pass --tunnel to auto-create a Cloudflare quick tunnel
    (requires 'cloudflared' on PATH) so you get a public URL automatically.

Without --advertise or --tunnel you still download/cache, but won't serve others.

Examples:
  genomehub seed --tunnel                          # laptop, auto public URL
  genomehub seed --advertise https://lab:8443      # public server`,
	RunE: runSeed,
}

func init() {
	home, _ := os.UserHomeDir()
	seedCmd.Flags().StringVar(&seedTracker, "tracker", defaultTracker, "tracker URL")
	seedCmd.Flags().StringVar(&seedRegistry, "registry", defaultRegistry, "origin/registry URL (for discovery)")
	seedCmd.Flags().StringVar(&seedAddr, "addr", ":8080", "local listen address")
	seedCmd.Flags().StringVar(&seedAdvertise, "advertise", "", "public URL peers use to reach you (omit when using --tunnel)")
	seedCmd.Flags().StringVar(&seedDir, "dir", filepath.Join(home, ".genomehub"), "data directory (store + catalog + identity)")
	seedCmd.Flags().BoolVar(&seedTunnel, "tunnel", false, "auto-create a Cloudflare quick tunnel for public reachability (needs cloudflared)")
	seedCmd.Flags().StringVar(&seedMaxBandwidth, "max-bandwidth", "", "aggregate upload bandwidth cap, e.g. 10MB/s (empty = unlimited)")
	seedCmd.Flags().StringVar(&seedMaxCPU, "max-cpu", "", "CPU cap as percent or core count, e.g. 50% or 2 (empty = unlimited)")
	seedCmd.Flags().StringVar(&seedSchedule, "schedule", "", "active local-time window, e.g. \"22:00-06:00\" or \"weekdays 22:00-06:00\" (empty = always)")
	seedCmd.Flags().IntVar(&seedBloomThreshold, "bloom-threshold", 5000, "switch to compact 1% FP Bloom filter announces above this many segments (0 = always send exact hash list)")
	rootCmd.AddCommand(seedCmd)
}

func runSeed(cmd *cobra.Command, args []string) error {
	// Use the standard layout (segments/ + sibling manifests/, per the global
	// --store default) so seed reuses anything already imported/downloaded on
	// this machine instead of spinning up an empty parallel store. Respect an
	// explicit --store flag if the caller passed one.
	store := filepath.Join(seedDir, "segments")
	catalog := filepath.Join(seedDir, "manifests")
	if cmd.Flags().Changed("store") {
		store = storeDir
		catalog = manifestCacheDir()
	}
	for _, d := range []string{store, catalog} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return fmt.Errorf("create %s: %w", d, err)
		}
	}

	// Identity: generate once, reuse thereafter (stable node id).
	idPath := filepath.Join(seedDir, "id.key")
	if _, err := os.Stat(idPath); os.IsNotExist(err) {
		s, err := sign.Generate()
		if err != nil {
			return err
		}
		if err := os.WriteFile(idPath, []byte(s.PrivateHex()+"\n"), 0o600); err != nil {
			return err
		}
		_ = os.WriteFile(filepath.Join(seedDir, "id.pub"), []byte(s.PublicHex()+"\n"), 0o644)
		fmt.Fprintf(os.Stderr, "generated identity: %s\n", idPath)
	}

	advertise := seedAdvertise
	if seedTunnel {
		url, stop, err := startQuickTunnel(seedAddr)
		if err != nil {
			return err
		}
		defer stop()
		advertise = url
		fmt.Fprintf(os.Stderr, "tunnel: serving publicly at %s\n", url)
	}
	if advertise == "" {
		fmt.Fprintln(os.Stderr, "warning: no --advertise and no --tunnel — you'll cache genomes but can't serve peers. Use --tunnel (laptop) or --advertise https://your-host (public server).")
	}

	// Lock the control plane (/actions/*: download, delete, stop seeding) behind a
	// token, since a tunneled node is internet-reachable. Reads stay open. The
	// token lives in the data directory so it survives restarts and the TUI
	// (`genomehub dash`) can use it.
	tokenPath := filepath.Join(seedDir, "control.token")
	if authToken == "" {
		tok, err := loadOrCreateControlToken(tokenPath)
		if err != nil {
			return err
		}
		authToken = tok
		fmt.Fprintf(os.Stderr, "control token: %s\n", tokenPath)
		fmt.Fprintf(os.Stderr, "  open the TUI: GENOMEHUB_TOKEN=$(cat %s) genomehub dash --server http://%s --tracker %s\n",
			shellQuoteArg(tokenPath), localDashAddr(seedAddr), seedTracker)
	}
	nodeNewTunnel = seedTunnel

	// Drive the existing node runner via its globals. Only announce to the
	// tracker when we actually have a reachable public URL (--tunnel or --advertise),
	// so unadvertised local runs don't pollute the public tracker with localhost.
	storeDir = store
	if advertise != "" {
		nodeTracker = seedTracker
	} else {
		nodeTracker = ""
	}
	nodeRegistry = seedRegistry
	nodeAddr = seedAddr
	nodeAdvertise = advertise
	nodeCatalog = catalog
	nodeIdentity = idPath
	nodeMaxBandwidth = seedMaxBandwidth
	nodeMaxCPU = seedMaxCPU
	nodeSchedule = seedSchedule
	nodeBloomThreshold = seedBloomThreshold
	return runNode(cmd, args)
}

// loadOrCreateControlToken returns the token stored at path, creating a random
// one (0600) the first time.
func loadOrCreateControlToken(path string) (string, error) {
	if b, err := os.ReadFile(path); err == nil {
		if tok := strings.TrimSpace(string(b)); tok != "" {
			return tok, nil
		}
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	tok := hex.EncodeToString(b)
	if err := os.WriteFile(path, []byte(tok+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("write control token: %w", err)
	}
	return tok, nil
}

// localDashAddr turns a listen address into one the TUI can dial (":8080" ->
// "127.0.0.1:8080").
func localDashAddr(addr string) string {
	if strings.HasPrefix(addr, ":") {
		return "127.0.0.1" + addr
	}
	return addr
}

// shellQuoteArg quotes a path for a copy-pasteable shell command when needed.
func shellQuoteArg(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r == '/' || r == '.' || r == '-' || r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// startQuickTunnel launches a Cloudflare quick tunnel pointing at the local node
// and returns the public https URL once cloudflared prints it. The returned stop
// function tears the tunnel down.
func startQuickTunnel(addr string) (string, func(), error) {
	if _, err := exec.LookPath("cloudflared"); err != nil {
		return "", nil, fmt.Errorf("cloudflared not found in PATH; install it (https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/) or use --advertise with a public host")
	}
	local := addr
	if strings.HasPrefix(local, ":") {
		local = "127.0.0.1" + local
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := exec.CommandContext(ctx, "cloudflared", "tunnel", "--url", "http://"+local, "--no-autoupdate")
	stderr, err := c.StderrPipe()
	if err != nil {
		cancel()
		return "", nil, err
	}
	if err := c.Start(); err != nil {
		cancel()
		return "", nil, err
	}

	re := regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`)
	urlCh := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stderr)
		sent := false
		for sc.Scan() { // keep draining so cloudflared doesn't block on a full pipe
			if !sent {
				if m := re.FindString(sc.Text()); m != "" {
					urlCh <- m
					sent = true
				}
			}
		}
	}()

	select {
	case u := <-urlCh:
		return u, func() { cancel() }, nil
	case <-time.After(30 * time.Second):
		cancel()
		return "", nil, fmt.Errorf("timed out waiting for the cloudflared tunnel URL")
	}
}
