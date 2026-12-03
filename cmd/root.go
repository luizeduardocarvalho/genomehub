package cmd

import (
	"crypto/tls"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/logging"
	"github.com/spf13/cobra"
)

var storeDir string
var cmdStart time.Time
var logJSON bool
var logLevel string

// insecureTLS, when set, makes every outbound HTTPS request skip certificate
// verification. It exists for self-signed certs in development/testing; never
// use it against a real origin. Because it patches the default transport, all
// commands that use http.Get/http.Post/http.DefaultClient inherit it without
// per-call wiring.
var insecureTLS bool

// authToken gates the mutating control plane (/actions/*). Resolved from the
// --auth-token flag or the GENOMEHUB_TOKEN env var (env preferred — flags are
// visible in `ps`). On serve/node it is the token enforced; on client commands
// it is the token sent. Empty means auth disabled.
var authToken string

// bearerTransport attaches the configured token ONLY to outbound cmdHTTP
// requests whose scheme+host has been explicitly registered via allowAuthFor.
// This prevents a saved control-plane token from leaking to third-party
// trackers, coordinators, or peer nodes.
type bearerTransport struct {
	rt      http.RoundTripper
	token   string
	mu      sync.RWMutex
	allowed map[string]struct{}
}

func normalizeOrigin(rawURL string) (string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", false
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host), true
}

func (b *bearerTransport) allow(baseURL string) {
	if origin, ok := normalizeOrigin(baseURL); ok {
		b.mu.Lock()
		if b.allowed == nil {
			b.allowed = map[string]struct{}{}
		}
		b.allowed[origin] = struct{}{}
		b.mu.Unlock()
	}
}

func (b *bearerTransport) isAllowed(u *url.URL) bool {
	if u == nil {
		return false
	}
	origin := strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
	b.mu.RLock()
	_, ok := b.allowed[origin]
	b.mu.RUnlock()
	return ok
}

func (b *bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Header.Get("Authorization") == "" && b.isAllowed(r.URL) {
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", "Bearer "+b.token)
	}
	return b.rt.RoundTrip(r)
}

// allowAuthFor permits cmdHTTP to send authToken to baseURL's origin.
func allowAuthFor(baseURL string) {
	if bt, ok := cmdHTTP.Transport.(*bearerTransport); ok {
		bt.allow(baseURL)
	}
}

var rootCmd = &cobra.Command{
	Use:   "genomehub",
	Short: "Content-addressable genomic data protocol",
	PersistentPreRun: func(cmd *cobra.Command, _ []string) {
		// Flags parsed fine; from here a failure is an operational error, and
		// reprinting the whole usage text would bury the actual message.
		cmd.SilenceUsage = true
		cmdStart = time.Now()
		startReleaseCheck(cmd.Name())
		useJSON := logJSON || os.Getenv("GENOMEHUB_LOG_JSON") == "1" || strings.EqualFold(os.Getenv("GENOMEHUB_LOG_JSON"), "true")
		if _, err := logging.Configure(os.Stderr, useJSON, logLevel); err != nil {
			fmt.Fprintf(os.Stderr, "warning: %v (using info)\n", err)
			_, _ = logging.Configure(os.Stderr, useJSON, "info")
		}
		if insecureTLS {
			if t, ok := http.DefaultTransport.(*http.Transport); ok {
				if t.TLSClientConfig == nil {
					t.TLSClientConfig = &tls.Config{}
				}
				t.TLSClientConfig.InsecureSkipVerify = true
			}
			if logging.IsJSON() {
				slog.Warn("tls_verification_disabled", "flag", "--insecure")
			} else {
				fmt.Fprintln(os.Stderr, "warning: --insecure set, TLS certificate verification disabled")
			}
		}
		if authToken == "" {
			authToken = os.Getenv("GENOMEHUB_TOKEN")
		}
		if authToken == "" {
			authToken = loadCLIConfig().AuthToken // persisted fallback
		}
		if authToken != "" {
			cmdHTTP.Transport = &bearerTransport{rt: http.DefaultTransport, token: authToken}
		}
	},
	PersistentPostRun: func(cmd *cobra.Command, _ []string) {
		dur := time.Since(cmdStart).Round(time.Millisecond)
		if logging.IsJSON() {
			slog.Info("command_complete", "command", cmd.Name(), "duration_ms", dur.Milliseconds())
			return
		}
		fmt.Fprintf(os.Stderr, "elapsed: %s\n", dur)
	},
}

func Execute() {
	c, err := rootCmd.ExecuteC()
	switch {
	case outdatedFor != nil:
		// The mirror already said this binary is too old; one message is enough.
		if err != nil && !strings.Contains(err.Error(), upgradeCommand()) {
			printCompatFailureHint()
		}
	case c != nil:
		printReleaseNotice(c.Name())
	}
	if err != nil {
		os.Exit(1)
	}
}

func indexDir() string {
	return filepath.Join(filepath.Dir(storeDir), "index")
}

func alnCacheDir() string {
	return filepath.Join(filepath.Dir(storeDir), "aligncache")
}

func sketchDir() string {
	return filepath.Join(filepath.Dir(storeDir), "sketches")
}

// eventsPath is the local activity log (import/download history) kept beside the
// store, tailed by a running node into its /status.
func eventsPath() string {
	return filepath.Join(filepath.Dir(storeDir), "events.jsonl")
}

// manifestCacheDir holds manifests fetched by `download`, kept beside the store.
// A node merges these into its catalog so a pure cache peer can name (and show
// coverage for) the genomes whose segments it holds — answering "am I seeding X?"
// even when it was started with an empty catalog.
func manifestCacheDir() string {
	return filepath.Join(filepath.Dir(storeDir), "manifests")
}

func init() {
	home, _ := os.UserHomeDir()
	defaultStore := filepath.Join(home, ".genomehub", "segments")
	rootCmd.PersistentFlags().StringVar(&storeDir, "store", defaultStore, "segment store directory")
	rootCmd.PersistentFlags().BoolVar(&insecureTLS, "insecure", false, "skip TLS certificate verification for outbound requests (self-signed certs only)")
	rootCmd.PersistentFlags().StringVar(&authToken, "auth-token", "", "bearer token for the control plane; enforced by serve/node, sent by clients (env GENOMEHUB_TOKEN preferred)")
	rootCmd.PersistentFlags().BoolVar(&logJSON, "log-json", false, "emit structured JSON logs via log/slog (also GENOMEHUB_LOG_JSON=1)")
	rootCmd.PersistentFlags().StringVar(&logLevel, "log-level", "info", "log level: debug, info, warn, error")
}
