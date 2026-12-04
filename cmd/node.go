package cmd

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
	"github.com/luizeduardocarvalho/genomehub/internal/schedule"
	"github.com/luizeduardocarvalho/genomehub/internal/sign"
	trackerpkg "github.com/luizeduardocarvalho/genomehub/internal/tracker"
	"github.com/spf13/cobra"
)

var (
	nodeTracker        string
	nodeAddr           string
	nodeAdvertise      string
	nodeCatalog        string
	nodeID             string
	nodeHeartbeat      time.Duration
	nodeRegistry       string
	nodeTLSCert        string
	nodeTLSKey         string
	nodeSignKey        string
	nodeRate           float64
	nodeCacheMax       string
	nodeIdentity       string
	nodeMaxBandwidth   string
	nodeMaxCPU         string
	nodeSchedule       string
	nodeBloomThreshold int

	nodeNewTunnel bool
)

const nodeFirstAnnounceRetry = 10 * time.Second

var nodeCmd = &cobra.Command{
	Use:   "node",
	Short: "Run a long-lived peer node: serve blobs, announce to the tracker, heartbeat",
	Long: `Starts a participating node (ADR 0003): serves segments/manifests/deltas like
'serve', announces what it holds to the tracker, and heartbeats to stay in peer
lists. On shutdown it deregisters cleanly. This is the unit of participation - a
researcher's opt-in session or an always-on institutional seeder.

Example:
  genomehub node --tracker http://tracker:9000 --addr :8080 \
    --advertise http://my-node:8080 --catalog ./catalog`,
	RunE: runNode,
}

func init() {
	nodeCmd.Flags().StringVar(&nodeTracker, "tracker", "", "tracker base URL (required)")
	nodeCmd.Flags().StringVar(&nodeAddr, "addr", ":8080", "listen address")
	nodeCmd.Flags().StringVar(&nodeAdvertise, "advertise", "", "URL peers use to reach this node (default http://localhost<addr>)")
	nodeCmd.Flags().StringVar(&nodeCatalog, "catalog", ".", "directory of manifests/deltas to serve")
	nodeCmd.Flags().StringVar(&nodeID, "id", "", "node id (default: advertised URL)")
	nodeCmd.Flags().DurationVar(&nodeHeartbeat, "heartbeat", 30*time.Second, "heartbeat interval")
	nodeCmd.Flags().StringVar(&nodeRegistry, "registry", "", "upstream registry URL (origin) for the /discover endpoint")
	nodeCmd.Flags().StringVar(&nodeTLSCert, "tls-cert", "", "PEM certificate file; enables HTTPS when set with --tls-key")
	nodeCmd.Flags().StringVar(&nodeTLSKey, "tls-key", "", "PEM private key file; enables HTTPS when set with --tls-cert")
	nodeCmd.Flags().StringVar(&nodeSignKey, "sign-key", "", "ed25519 private key file (from `keygen`); signs served manifests")
	nodeCmd.Flags().Float64Var(&nodeRate, "rate", 0, "max requests/second per client IP (0 = unlimited)")
	nodeCmd.Flags().StringVar(&nodeCacheMax, "cache-max", "", "bounded LRU cache size, e.g. 50GB (empty = unbounded)")
	nodeCmd.Flags().StringVar(&nodeIdentity, "identity", "", "ed25519 private key file (from `keygen`); node id becomes its public key and announces are signed")
	nodeCmd.Flags().StringVar(&nodeMaxBandwidth, "max-bandwidth", "", "aggregate upload bandwidth cap, e.g. 10MB/s (empty = unlimited)")
	nodeCmd.Flags().StringVar(&nodeMaxCPU, "max-cpu", "", "CPU cap as percent or core count, e.g. 50% or 2 (empty = unlimited)")
	nodeCmd.Flags().StringVar(&nodeSchedule, "schedule", "", "active local-time window, e.g. \"22:00-06:00\" or \"weekdays 22:00-06:00\" (empty = always)")
	nodeCmd.Flags().IntVar(&nodeBloomThreshold, "bloom-threshold", 5000, "switch to compact 1% FP Bloom filter announces above this many segments (0 = always send exact hash list)")
	nodeCmd.MarkFlagRequired("tracker")
	rootCmd.AddCommand(nodeCmd)
}

func runNode(_ *cobra.Command, _ []string) error {
	if (nodeTLSCert == "") != (nodeTLSKey == "") {
		return fmt.Errorf("--tls-cert and --tls-key must be set together")
	}
	tlsOn := nodeTLSCert != "" && nodeTLSKey != ""

	advertise := nodeAdvertise
	if advertise == "" {
		scheme := "http"
		if tlsOn {
			scheme = "https"
		}
		if strings.HasPrefix(nodeAddr, ":") {
			advertise = scheme + "://localhost" + nodeAddr
		} else {
			advertise = scheme + "://" + nodeAddr
		}
	}
	id := nodeID
	if id == "" {
		id = advertise
	}

	var idSigner *sign.Signer
	if nodeIdentity != "" {
		sg, lerr := sign.LoadSigner(nodeIdentity)
		if lerr != nil {
			return fmt.Errorf("load identity: %w", lerr)
		}
		idSigner = sg
		if nodeID != "" {
			fmt.Fprintln(os.Stderr, "  note: --identity overrides --id")
		}
		id = sg.PublicHex()
		fmt.Fprintf(os.Stderr, "  identity: %s\n", id)
	}
	tracker := strings.TrimRight(nodeTracker, "/")

	s, err := openStore(storeDir)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer s.Close()

	if err := applyCacheLimit(s, nodeCacheMax); err != nil {
		return err
	}

	cat, err := httpapi.ScanCatalog(nodeCatalog)
	if err != nil {
		return fmt.Errorf("scan catalog: %w", err)
	}
	mergeManifestCache(cat)

	if _, err := applyCPULimit(nodeMaxCPU); err != nil {
		return err
	}
	bwLimit, err := parseBandwidth(nodeMaxBandwidth)
	if err != nil {
		return err
	}
	if bwLimit > 0 {
		fmt.Fprintf(os.Stderr, "  upload:  capped to %s/s\n", fmtBytes(bwLimit))
	}
	schedWin, err := parseScheduleFlag(nodeSchedule)
	if err != nil {
		return err
	}
	logScheduleWindow(schedWin)

	opts, err := signerOpts(cat, nodeSignKey)
	if err != nil {
		return err
	}
	if advertise != "" {
		opts = append(opts, httpapi.WithSelfURL(advertise))
	}
	h := httpapi.RateLimit(nodeRate, httpapi.CORS(httpapi.ControlAuth(authToken, schedule.Gate(schedWin, time.Now, httpapi.BandwidthLimit(bwLimit, httpapi.NewHandler(s, cat, eventsPath(), nodeRegistry, manifestCacheDir(), tracker, opts...))))))
	warnIfControlPlaneOpen()
	srv := &http.Server{Addr: nodeAddr, Handler: h}
	go func() {
		if err := listenAndServe(srv, nodeTLSCert, nodeTLSKey); err != nil && err != http.ErrServerClosed {
			fmt.Fprintf(os.Stderr, "serve error: %v\n", err)
		}
	}()
	fmt.Fprintf(os.Stderr, "node %s serving %s, tracker %s\n", id, advertise, tracker)

	prevHeld := -1
	announced := false
	everAnnounced := false
	waitingSince := time.Time{}
	var retryCh <-chan time.Time
	announce := func() {
		hashes, err := s.ListHashes()
		if err != nil {
			fmt.Fprintf(os.Stderr, "list hashes: %v\n", err)
			return
		}
		body := buildAnnounceBody(id, advertise, "node", hashes, nodeBloomThreshold, idSigner)
		if err := trackerPost(tracker, "/announce", body); err != nil {
			var te *trackerError
			if !everAnnounced {
				retryCh = time.After(nodeFirstAnnounceRetry)
			}
			switch {
			case !everAnnounced && nodeNewTunnel && errors.As(err, &te) && te.status == http.StatusUnprocessableEntity:
				if waitingSince.IsZero() {
					waitingSince = time.Now()
					fmt.Fprintf(os.Stderr, "waiting for the tracker to reach %s: new Cloudflare tunnels usually take 1-2 minutes to become reachable; retrying every %s\n", advertise, nodeFirstAnnounceRetry)
				}
			default:
				fmt.Fprintf(os.Stderr, "announce failed: %v\n", err)
			}
			return
		}
		if !everAnnounced && !waitingSince.IsZero() {
			fmt.Fprintf(os.Stderr, "tracker reached %s after %s\n", advertise, time.Since(waitingSince).Round(time.Second))
		}
		everAnnounced = true
		retryCh = nil
		announced = true
		if len(hashes) != prevHeld {
			if body.Bloom != nil {
				fmt.Fprintf(os.Stderr, "announced %d held segments (bloom filter, %d bytes)\n", len(hashes), len(body.Bloom.Bits))
			} else {
				fmt.Fprintf(os.Stderr, "announced %d held segments\n", len(hashes))
			}
			prevHeld = len(hashes)
		}
	}
	leaveTracker := func() {
		if tracker == "" || !announced {
			return
		}
		lb := announceBody{NodeID: id, Address: advertise}
		signBody("leave", &lb, idSigner)
		_ = trackerPost(tracker, "/leave", lb)
		announced = false
		prevHeld = -1
	}
	syncSchedule := func() {
		if tracker == "" {
			return
		}
		if schedWin.Active(time.Now()) {
			announce()
		} else if announced {
			fmt.Fprintf(os.Stderr, "schedule paused (%s); leaving tracker until active window\n", schedWin.String())
			leaveTracker()
		}
	}
	syncSchedule()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	hb := nodeHeartbeat
	if hb <= 0 {
		hb = 30 * time.Second
	}
	ticker := time.NewTicker(hb)
	defer ticker.Stop()

	var schedTimer *time.Timer
	var schedCh <-chan time.Time
	resetSchedTimer := func() {
		if schedWin.AlwaysActive() {
			return
		}
		d := schedWin.NextChange(time.Now())
		if d <= 0 {
			return
		}
		d += 100 * time.Millisecond
		if schedTimer == nil {
			schedTimer = time.NewTimer(d)
		} else {
			if !schedTimer.Stop() {
				select {
				case <-schedTimer.C:
				default:
				}
			}
			schedTimer.Reset(d)
		}
		schedCh = schedTimer.C
	}
	resetSchedTimer()
	defer func() {
		if schedTimer != nil {
			schedTimer.Stop()
		}
	}()

	for {
		select {
		case <-ctx.Done():
			if tracker != "" && announced {
				fmt.Fprintln(os.Stderr, "\nleaving network...")
				leaveTracker()
			}
			shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			srv.Shutdown(shutCtx)
			cancel()
			return nil
		case <-schedCh:
			syncSchedule()
			resetSchedTimer()
		case <-retryCh:
			retryCh = nil
			syncSchedule()
		case <-ticker.C:
			syncSchedule()
		}
	}
}

type announceBody struct {
	NodeID    string                   `json:"node_id"`
	Address   string                   `json:"address"`
	Kind      string                   `json:"kind,omitempty"`
	Hashes    []string                 `json:"hashes,omitempty"`
	Bloom     *trackerpkg.BloomPayload `json:"bloom,omitempty"`
	Timestamp int64                    `json:"ts,omitempty"`
	Signature string                   `json:"sig,omitempty"`
}

func buildAnnounceBody(nodeID, advertise, kind string, hashes []string, bloomThreshold int, sg *sign.Signer) announceBody {
	body := announceBody{
		NodeID:  nodeID,
		Address: advertise,
		Kind:    kind,
	}
	if bloomThreshold > 0 && len(hashes) > bloomThreshold {
		bf := trackerpkg.NewBloom(len(hashes), 0.01)
		for _, h := range hashes {
			bf.Add(h)
		}
		payload := bf.Encode()
		body.Bloom = &payload
	} else {
		body.Hashes = hashes
	}
	signBody("announce", &body, sg)
	return body
}

func signBody(op string, b *announceBody, sg *sign.Signer) {
	if sg == nil {
		return
	}
	b.Timestamp = time.Now().Unix()
	msg := trackerpkg.CanonicalMessage(op, b.NodeID, b.Address, b.Timestamp, trackerpkg.AnnounceDigest(b.Hashes, b.Bloom))
	b.Signature = hex.EncodeToString(sg.Sign(msg))
}

var trackerHTTP = &http.Client{Timeout: 10 * time.Second}

func trackerPost(base, path string, body announceBody) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	resp, err := trackerHTTP.Post(base+path, "application/json", bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		reason, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return &trackerError{path: path, status: resp.StatusCode, reason: strings.TrimSpace(string(reason))}
	}
	return nil
}

type trackerError struct {
	path   string
	status int
	reason string
}

func (e *trackerError) Error() string {
	if e.reason == "" {
		return fmt.Sprintf("%s: status %d", e.path, e.status)
	}
	return fmt.Sprintf("%s: status %d: %s", e.path, e.status, e.reason)
}
