package cmd

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/dustin/go-humanize"
	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
	"github.com/luizeduardocarvalho/genomehub/internal/sign"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
	"github.com/spf13/cobra"
)

var (
	serveAddr         string
	serveCatalog      string
	serveRegistry     string
	serveTLSCert      string
	serveTLSKey       string
	serveSignKey      string
	serveRate         float64
	serveCacheMax     string
	serveMaxBandwidth string
	serveMaxCPU       string
)

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Serve segments, manifests and deltas over HTTP (origin or peer node)",
	Long: `Starts a read-only HTTP node over the local segment store and a catalog of
manifests/deltas. Clients fetch segments by content hash and re-verify them, so
an origin and a peer expose the identical API.

Endpoints:
  GET /segments/{hash}              raw content-addressed segment bytes
  GET /genomes/{assembly}/manifest  manifest JSON
  GET /deltas/{assembly}            delta blob
  GET /catalog                      what this node can serve
  GET /healthz`,
	RunE: runServe,
}

func init() {
	serveCmd.Flags().StringVar(&serveAddr, "addr", ":8080", "listen address")
	serveCmd.Flags().StringVar(&serveCatalog, "catalog", ".", "directory of *.manifest.json and *.delta.* files to serve")
	serveCmd.Flags().StringVar(&serveRegistry, "registry", "", "upstream registry URL for the /discover endpoint (default: self)")
	serveCmd.Flags().StringVar(&serveTLSCert, "tls-cert", "", "PEM certificate file; enables HTTPS when set with --tls-key")
	serveCmd.Flags().StringVar(&serveTLSKey, "tls-key", "", "PEM private key file; enables HTTPS when set with --tls-cert")
	serveCmd.Flags().StringVar(&serveSignKey, "sign-key", "", "ed25519 private key file (from `keygen`); signs served manifests")
	serveCmd.Flags().Float64Var(&serveRate, "rate", 0, "max requests/second per client IP (0 = unlimited)")
	serveCmd.Flags().StringVar(&serveCacheMax, "cache-max", "", "bounded LRU cache size, e.g. 50GB (empty = unbounded; do not set on an origin)")
	serveCmd.Flags().StringVar(&serveMaxBandwidth, "max-bandwidth", "", "aggregate upload bandwidth cap, e.g. 10MB/s (empty = unlimited)")
	serveCmd.Flags().StringVar(&serveMaxCPU, "max-cpu", "", "CPU cap as percent or core count, e.g. 50% or 2 (empty = unlimited)")
	rootCmd.AddCommand(serveCmd)
}

func runServe(_ *cobra.Command, _ []string) error {
	s, err := openStore(storeDir)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer s.Close()

	if err := applyCacheLimit(s, serveCacheMax); err != nil {
		return err
	}

	cat, err := httpapi.ScanCatalog(serveCatalog)
	if err != nil {
		return fmt.Errorf("scan catalog %s: %w", serveCatalog, err)
	}
	mergeManifestCache(cat)

	fmt.Fprintf(os.Stderr, "serving on %s\n", serveAddr)
	fmt.Fprintf(os.Stderr, "  store:   %s\n", storeDir)
	fmt.Fprintf(os.Stderr, "  catalog: %s (%d manifests, %d deltas)\n", serveCatalog, len(cat.ManifestPaths), len(cat.DeltaPaths))
	for a := range cat.ManifestPaths {
		fmt.Fprintf(os.Stderr, "    manifest: %s\n", a)
	}
	for a := range cat.DeltaPaths {
		fmt.Fprintf(os.Stderr, "    delta:    %s\n", a)
	}

	if _, err := applyCPULimit(serveMaxCPU); err != nil {
		return err
	}
	bwLimit, err := parseBandwidth(serveMaxBandwidth)
	if err != nil {
		return err
	}
	if bwLimit > 0 {
		fmt.Fprintf(os.Stderr, "  upload:  capped to %s/s\n", fmtBytes(bwLimit))
	}

	opts, err := signerOpts(cat, serveSignKey)
	if err != nil {
		return err
	}
	h := httpapi.RateLimit(serveRate, httpapi.CORS(httpapi.ControlAuth(authToken, httpapi.BandwidthLimit(bwLimit, httpapi.NewHandler(s, cat, eventsPath(), serveRegistry, manifestCacheDir(), "", opts...)))))
	warnIfControlPlaneOpen()
	return listenAndServe(&http.Server{Addr: serveAddr, Handler: h}, serveTLSCert, serveTLSKey)
}

func applyCacheLimit(s *store.Store, sizeStr string) error {
	if strings.TrimSpace(sizeStr) == "" {
		return nil
	}
	n, err := humanize.ParseBytes(sizeStr)
	if err != nil {
		return fmt.Errorf("parse --cache-max %q: %w", sizeStr, err)
	}
	if err := s.SetCacheLimit(int64(n)); err != nil {
		return fmt.Errorf("set cache limit: %w", err)
	}
	cur, max := s.CacheStats()
	fmt.Fprintf(os.Stderr, "  cache:   bounded to %s (currently %s)\n", humanize.Bytes(uint64(max)), humanize.Bytes(uint64(cur)))
	return nil
}

func signerOpts(cat *httpapi.Catalog, signKey string) ([]httpapi.Option, error) {
	if signKey == "" {
		return nil, nil
	}
	sg, err := sign.LoadSigner(signKey)
	if err != nil {
		return nil, fmt.Errorf("load sign key: %w", err)
	}
	n, err := httpapi.SignCatalogManifests(cat, sg)
	if err != nil {
		return nil, fmt.Errorf("sign catalog: %w", err)
	}
	fmt.Fprintf(os.Stderr, "  signing: enabled (pubkey %s); signed %d catalog manifest(s)\n", sg.PublicHex(), n)
	return []httpapi.Option{httpapi.WithSigner(sg)}, nil
}

func warnIfControlPlaneOpen() {
	if authToken == "" {
		fmt.Fprintln(os.Stderr, "  WARNING: control plane (/actions/*) is UNAUTHENTICATED; set --auth-token or GENOMEHUB_TOKEN")
	} else {
		fmt.Fprintln(os.Stderr, "  auth:    control plane requires bearer token")
	}
}

func listenAndServe(srv *http.Server, certFile, keyFile string) error {
	if srv.ReadHeaderTimeout == 0 {
		srv.ReadHeaderTimeout = 10 * time.Second
	}
	if srv.IdleTimeout == 0 {
		srv.IdleTimeout = 120 * time.Second
	}
	switch {
	case certFile != "" && keyFile != "":
		fmt.Fprintf(os.Stderr, "  TLS:     enabled (%s)\n", certFile)
		return srv.ListenAndServeTLS(certFile, keyFile)
	case certFile != "" || keyFile != "":
		return fmt.Errorf("--tls-cert and --tls-key must be set together")
	default:
		return srv.ListenAndServe()
	}
}

func mergeManifestCache(cat *httpapi.Catalog) {
	cached, err := httpapi.ScanCatalog(manifestCacheDir())
	if err != nil {
		return
	}
	for a, p := range cached.ManifestPaths {
		if _, ok := cat.ManifestPaths[a]; !ok {
			cat.ManifestPaths[a] = p
		}
	}
}
