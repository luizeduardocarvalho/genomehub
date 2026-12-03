package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/delta"
	"github.com/luizeduardocarvalho/genomehub/internal/events"
	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/sign"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
	trackerpkg "github.com/luizeduardocarvalho/genomehub/internal/tracker"
	"github.com/spf13/cobra"
)

var (
	downloadServer    string
	downloadAssembly  string
	downloadOutput    string
	downloadTracker   string
	downloadParallel  int
	downloadVerifyKey string
	downloadNoVerify  bool
	downloadChroms    []string
)

var downloadCmd = &cobra.Command{
	Use:   "download [assembly]",
	Short: "Download a genome from a node, fetching only segments not already local",
	Long: `Fetches a genome from a serving node and reconstructs its FASTA. Segments
already present in the local store are not re-downloaded. If the genome is stored
as a delta, its reference genome is resolved (downloaded if missing) and the delta
applied. Each segment is re-hashed on arrival, so the source need not be trusted.

With no flags, connects to the default GenomeHub network (or your saved
'genomehub config' settings) and writes <assembly>.fa in the current directory.

Examples:
  genomehub download TAIR10
  genomehub download TAIR10 --chrom chr1,chr2 --output chr1-2.fa
  genomehub download TAIR10 --output tair10.fa.gz
  genomehub download --server http://origin:8080 --assembly Ler0 --output Ler0.fa`,
	Args: cobra.MaximumNArgs(1),
	RunE: runDownload,
}

func init() {
	downloadCmd.Flags().StringVar(&downloadServer, "server", "", "origin/mirror base URL (default: config/env or public GenomeHub R2 mirror)")
	downloadCmd.Flags().StringVar(&downloadTracker, "tracker", "", "tracker URL for P2P segment fetches ('none' to disable)")
	downloadCmd.Flags().StringVar(&downloadAssembly, "assembly", "", "assembly to download (or pass as positional argument)")
	downloadCmd.Flags().StringVar(&downloadOutput, "output", "", "output FASTA path (default: <assembly>.fa; '-' streams to stdout)")
	downloadCmd.Flags().IntVar(&downloadParallel, "parallel", 8, "number of segments to fetch concurrently (across peers)")
	downloadCmd.Flags().StringVar(&downloadVerifyKey, "verify-key", "", "trusted ed25519 public key(s): hex, comma-separated list, or trust-bundle file")
	downloadCmd.Flags().BoolVar(&downloadNoVerify, "no-verify", false, "skip ed25519 signature verification even when a verify-key is configured")
	downloadCmd.Flags().StringSliceVar(&downloadChroms, "chrom", nil, "download only specific chromosome(s), comma-separated or repeated (e.g. --chrom chr1,chr2)")
	rootCmd.AddCommand(downloadCmd)
}

// downloader holds per-run client state and transfer accounting. Counters are
// atomic because segments are fetched concurrently.
type downloader struct {
	server   string
	tracker  string
	store    *store.Store
	parallel int

	verifyPub   string              // legacy single pubkey hex (kept for callers/tests)
	verifyPubs  []string            // trusted pubkey hexes (supports key rotation & multi-institution trust)
	trustSource string              // where verifyPubs came from (verifyKeySource), for error messages
	chroms      map[string]struct{} // optional chromosome subset filter (empty = all)
	regions     []fasta.Region      // optional genomic interval extractions (empty = full chromosomes)
	quiet       bool                // suppress stderr logs and TTY progress bar (for TUI callers)

	wire          atomic.Int64 // bytes received over the network
	fetched       atomic.Int64 // segments fetched
	skipped       atomic.Int64 // segments already local
	fromPeer      atomic.Int64 // segments fetched from a peer (not origin)
	fromOrigin    atomic.Int64 // segments fetched from origin
	peerFallbacks atomic.Int64 // peer retries/fallbacks (404, error, or corrupt hash)
	bloomMisses   atomic.Int64 // peer 404s (e.g. Bloom filter false positives)

	// Batched tracker lookups (POST /peers): resolved[hash] holds the peers for
	// every hash looked up in bulk (nil = nobody has it). trackerLegacy is set
	// when the tracker predates the batch route, so lookups go per segment.
	peerMu        sync.RWMutex
	resolved      map[string][]string
	trackerLegacy bool

	healthOnce sync.Once
	peerHealth *peerHealthTracker
}

func (d *downloader) health() *peerHealthTracker {
	d.healthOnce.Do(func() {
		if d.peerHealth == nil {
			d.peerHealth = newPeerHealthTracker()
		}
	})
	return d.peerHealth
}

func runDownload(_ *cobra.Command, args []string) error {
	assembly := strings.TrimSpace(downloadAssembly)
	if assembly == "" && len(args) == 1 {
		assembly = strings.TrimSpace(args[0])
	}
	if assembly == "" {
		return fmt.Errorf("assembly required (pass as positional arg or --assembly)")
	}
	outPath := strings.TrimSpace(downloadOutput)
	if outPath == "" {
		if strings.ContainsAny(assembly, "/\\\x00:") || assembly == "." || assembly == ".." {
			return fmt.Errorf("invalid assembly name %q for default output filename (pass --output explicitly)", assembly)
		}
		outPath = assembly + ".fa"
	}

	regions, err := loadRegions(downloadRegions, downloadBED)
	if err != nil {
		return err
	}
	if len(regions) > 0 && len(downloadChroms) > 0 {
		return fmt.Errorf("cannot combine --chrom with --region or --bed")
	}

	server, tracker, verifyKey := resolveNetwork(downloadServer, downloadTracker, downloadVerifyKey, downloadNoVerify)
	checkServerCompat(server)

	s, err := store.Open(storeDir)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer s.Close()

	d := &downloader{
		server:   server,
		tracker:  tracker,
		store:    s,
		parallel: downloadParallel,
		chroms:   parseChromFilter(downloadChroms),
		regions:  regions,
	}
	if verifyKey != "" {
		pubs, err := sign.ResolvePublicKeys(verifyKey)
		if err != nil {
			return fmt.Errorf("verify key: %w", err)
		}
		d.verifyPubs = pubs
		d.trustSource = verifyKeySource(downloadVerifyKey)
	}

	chroms, err := d.fetchGenome(assembly)
	if err != nil {
		return err
	}

	faiPath, err := writeFASTAOutput(outPath, chroms, downloadFAI)
	if err != nil {
		return err
	}
	if _, err := maybeDownloadAnnotation(assembly, outPath); err != nil {
		return err
	}

	note := ""
	if d.tracker != "" {
		note = fmt.Sprintf("%d from peers, %d from origin", d.fromPeer.Load(), d.fromOrigin.Load())
	}
	events.Append(eventsPath(), events.Event{
		Op:       events.Download,
		Assembly: assembly,
		Bytes:    d.wire.Load(),
		Segments: int(d.fetched.Load()),
		Note:     note,
	})

	out := statusOut(outPath)
	fmt.Fprintf(out, "\ndownloaded %s → %s\n", assembly, outPath)
	if faiPath != "" {
		fmt.Fprintf(out, "  index:    %s\n", faiPath)
	}
	fmt.Fprintf(out, "  segments: %d fetched, %d already local\n", d.fetched.Load(), d.skipped.Load())
	if d.tracker != "" {
		if fb := d.peerFallbacks.Load(); fb > 0 {
			fmt.Fprintf(out, "  sources: %d from peers, %d from origin (%d fallback(s), %d Bloom 404(s))\n",
				d.fromPeer.Load(), d.fromOrigin.Load(), fb, d.bloomMisses.Load())
		} else {
			fmt.Fprintf(out, "  sources: %d from peers, %d from origin\n", d.fromPeer.Load(), d.fromOrigin.Load())
		}
	}
	fmt.Fprintf(out, "  over the wire: %s\n", fmtBytesInt(d.wire.Load()))
	return nil
}

// isGHD1 reports whether body is a raw delta blob (vs a JSON recipe).
func isGHD1(body []byte) bool {
	return len(body) >= 4 && string(body[:4]) == "GHD1"
}

func (d *downloader) logf(format string, args ...any) {
	if !d.quiet {
		fmt.Fprintf(os.Stderr, format, args...)
	}
}

func (d *downloader) verifyKeys() []string {
	if len(d.verifyPubs) > 0 {
		return d.verifyPubs
	}
	if d.verifyPub != "" {
		return []string{d.verifyPub}
	}
	return nil
}

// handleManifestSig fetches the manifest's detached signature, verifies it
// against the pinned trusted key(s) when --verify-key is set, and caches it
// beside the manifest so this node can relay it. A missing signature is fatal
// only when verification was requested.
func (d *downloader) handleManifestSig(assembly string, manifestBody []byte) error {
	keys := d.verifyKeys()
	sig, status, err := d.get("/genomes/" + assembly + "/manifest.sig")
	if err != nil {
		if len(keys) > 0 {
			return fmt.Errorf("fetch signature for %s: %w", assembly, err)
		}
		return nil
	}
	if status != http.StatusOK {
		if len(keys) > 0 {
			return d.unsignedError("manifest", assembly, "/genomes/"+assembly+"/manifest.sig", status)
		}
		return nil
	}
	if len(keys) > 0 {
		matched, ok, err := sign.VerifyAny(keys, manifestBody, sig)
		if err != nil {
			return fmt.Errorf("verify %s: %w", assembly, err)
		}
		if !ok {
			return d.untrustedError("manifest", assembly)
		}
		if len(keys) > 1 {
			d.logf("manifest %s signature verified (key %s…)\n", assembly, matched[:12])
		} else {
			d.logf("manifest %s signature verified\n", assembly)
		}
	}
	saveManifestSig(assembly, sig)
	return nil
}

func isSafeCacheName(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	if strings.ContainsAny(s, "/\\\x00:") {
		return false
	}
	return filepath.Base(s) == s
}

// saveManifestSig caches a manifest's signature beside its manifest in the cache
// dir (named to match the server's <manifest>.sig lookup), so a node serving
// this box relays the origin's signature unchanged.
func saveManifestSig(assembly string, sig []byte) {
	if !isSafeCacheName(assembly) {
		return
	}
	dir := manifestCacheDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, assembly+".manifest.json.sig"), sig, 0o644)
}

// saveDeltaRecipeCache writes a fetched delta recipe to the manifest cache dir
// so an interrupted download is immediately visible as partial in info/dash.
func saveDeltaRecipeCache(assembly string, body []byte) {
	if !isSafeCacheName(assembly) {
		return
	}
	dir := manifestCacheDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, assembly+".deltarecipe.json"), body, 0o644)
}

// saveManifestCache writes a fetched manifest to the manifest cache dir so a
// co-located node can serve it and report seeding coverage. Best-effort: a
// failure here never fails the download.
func saveManifestCache(assembly string, body []byte) {
	if !isSafeCacheName(assembly) {
		return
	}
	dir := manifestCacheDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, assembly+".manifest.json"), body, 0o644)
}

// handleDeltaSig fetches the delta's detached signature (at /deltas/{a}.sig)
// and verifies it against the pinned origin key when --verify-key is set.
// Without this check, an untrusted peer could answer /deltas/{a} with an
// unsigned forged delta referencing a validly signed genome and bypass
// --verify-key entirely.
func (d *downloader) handleDeltaSig(assembly string, deltaBody []byte) error {
	keys := d.verifyKeys()
	if len(keys) == 0 {
		return nil
	}
	sig, status, err := d.get("/deltas/" + assembly + ".sig")
	if err != nil {
		return fmt.Errorf("fetch delta signature for %s: %w", assembly, err)
	}
	if status != http.StatusOK {
		return d.unsignedError("delta", assembly, "/deltas/"+assembly+".sig", status)
	}
	matched, ok, err := sign.VerifyAny(keys, deltaBody, sig)
	if err != nil {
		return fmt.Errorf("verify delta %s: %w", assembly, err)
	}
	if !ok {
		return d.untrustedError("delta", assembly)
	}
	if len(keys) > 1 {
		d.logf("delta %s signature verified (key %s…)\n", assembly, matched[:12])
	} else {
		d.logf("delta %s signature verified\n", assembly)
	}
	return nil
}

// isJSONDelta reports whether a JSON payload from /deltas/{a} is a raw
// delta.Delta (.delta.json) rather than a chunked delta.Recipe (.deltarecipe.json).
func isJSONDelta(body []byte) bool {
	var probe struct {
		Chromosomes json.RawMessage `json:"chromosomes"`
		Chunks      json.RawMessage `json:"chunks"`
	}
	if json.Unmarshal(body, &probe) != nil {
		return false
	}
	return len(probe.Chromosomes) > 0 && len(probe.Chunks) == 0
}

// fetchGenome reconstructs a genome by assembly: a delta (recipe or raw) if the
// node has one, otherwise a segment manifest. Shared by `download` and `work`.
func (d *downloader) fetchGenome(assembly string) ([]fasta.Chromosome, error) {
	body, status, err := d.get("/deltas/" + assembly)
	if err != nil {
		return nil, err
	}
	switch {
	case status == http.StatusOK:
		if err := d.handleDeltaSig(assembly, body); err != nil {
			return nil, err
		}
		if isGHD1(body) || isJSONDelta(body) {
			return d.fromDelta(assembly, body)
		}
		return d.fromDeltaRecipe(assembly, body)
	case status == http.StatusNotFound || status == http.StatusForbidden:
		// No delta for this assembly → it's a manifest genome. Static hosts
		// (object storage / CDN) sometimes answer a missing key with 403 rather
		// than 404, so treat both as "absent" and fall through to the manifest.
		return d.fromManifest(assembly)
	default:
		return nil, fmt.Errorf("GET /deltas/%s: status %d", assembly, status)
	}
}

// fromDeltaRecipe reassembles a chunked delta: fetch its chunks (peer-parallel,
// like genome segments), concatenate in order into the delta blob, then proceed
// exactly as a raw delta. This is what lets deltas swarm across peers.
func (d *downloader) fromDeltaRecipe(assembly string, recipeJSON []byte) ([]fasta.Chromosome, error) {
	var r delta.Recipe
	if err := json.Unmarshal(recipeJSON, &r); err != nil {
		return nil, fmt.Errorf("parse delta recipe: %w", err)
	}
	if r.Assembly != assembly {
		return nil, fmt.Errorf("delta recipe assembly %q does not match requested %q", r.Assembly, assembly)
	}
	d.logf("%s delta: %d chunks (%d bytes)\n", r.Assembly, len(r.Chunks), r.TotalSize)
	// Persist the recipe before fetching chunks so interrupted downloads show as partial.
	saveDeltaRecipeCache(assembly, recipeJSON)

	hashes := make([]string, len(r.Chunks))
	for i, c := range r.Chunks {
		hashes[i] = c.Hash
	}
	if err := d.fetchAll(assembly+" delta", hashes); err != nil {
		return nil, err
	}

	if r.TotalSize < 0 {
		return nil, fmt.Errorf("invalid negative delta recipe total_size %d", r.TotalSize)
	}
	const maxPreallocBytes = 16 << 20
	blob := make([]byte, 0, min(r.TotalSize, maxPreallocBytes))
	for _, c := range r.Chunks {
		data, err := d.store.Get(strings.TrimPrefix(c.Hash, "blake3:"))
		if err != nil {
			return nil, fmt.Errorf("delta chunk %s missing after fetch: %w", c.Hash, err)
		}
		blob = append(blob, data...)
	}
	return d.fromDelta(assembly, blob)
}

// fromDelta reconstructs a delta-encoded genome, resolving its reference first.
func (d *downloader) fromDelta(assembly string, deltaBytes []byte) ([]fasta.Chromosome, error) {
	tmp, err := os.CreateTemp("", "ghd-*.delta")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(deltaBytes); err != nil {
		return nil, err
	}
	tmp.Close()

	dl, err := delta.Read(tmp.Name())
	if err != nil {
		return nil, fmt.Errorf("parse delta: %w", err)
	}
	if dl.Assembly != assembly {
		return nil, fmt.Errorf("delta assembly %q does not match requested %q", dl.Assembly, assembly)
	}
	d.logf("%s is a delta against %s — resolving reference...\n", dl.Assembly, dl.Reference)

	// Validate requested chromosome filter against the delta up front before
	// fetching the reference genome.
	if len(d.chroms) > 0 {
		avail := make(map[string]struct{}, len(dl.Chromosomes))
		names := make([]string, 0, len(dl.Chromosomes))
		for _, cd := range dl.Chromosomes {
			avail[cd.Name] = struct{}{}
			names = append(names, cd.Name)
		}
		if err := validateChromFilter(assembly, d.chroms, avail, names); err != nil {
			return nil, err
		}
	}

	// Reconstruct the full reference so delta.Apply can verify ReferenceHash.
	refChroms, err := d.fromManifestAll(dl.Reference, false)
	if err != nil {
		return nil, fmt.Errorf("resolve reference %s: %w", dl.Reference, err)
	}
	applied, err := delta.Apply(dl, refChroms)
	if err != nil {
		return nil, err
	}
	if len(d.regions) > 0 {
		return sliceRegionsFromChroms(assembly, applied, d.regions)
	}
	if len(d.chroms) == 0 {
		return applied, nil
	}
	filtered := make([]fasta.Chromosome, 0, len(d.chroms))
	for _, c := range applied {
		if _, ok := d.chroms[c.Name]; ok {
			filtered = append(filtered, c)
		}
	}
	return filtered, nil
}

func parseChromFilter(list []string) map[string]struct{} {
	if len(list) == 0 {
		return nil
	}
	out := map[string]struct{}{}
	for _, raw := range list {
		if name := strings.TrimSpace(raw); name != "" {
			out[name] = struct{}{}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func validateChromFilter(assembly string, want, avail map[string]struct{}, availList []string) error {
	var missing []string
	for name := range want {
		if _, ok := avail[name]; !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%s: chromosome(s) not found: %s (available: %s)",
			assembly, strings.Join(missing, ", "), strings.Join(availList, ", "))
	}
	return nil
}

// fromManifest downloads a genome's manifest, fetches any missing segments for
// the requested chromosomes (or all chromosomes when d.chroms is empty), and
// reconstructs them (verifying each chromosome hash).
func (d *downloader) fromManifest(assembly string) ([]fasta.Chromosome, error) {
	return d.fromManifestAll(assembly, true)
}

func (d *downloader) fromManifestAll(assembly string, applyChromFilter bool) ([]fasta.Chromosome, error) {
	body, status, err := d.get("/genomes/" + assembly + "/manifest")
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("GET manifest for %s: status %d", assembly, status)
	}
	// Fetch the detached signature (if any). Verify it against the pinned origin
	// key when --verify-key is set — this is what makes a manifest relayed by an
	// untrusted peer trustworthy. The signature is cached so this node can relay
	// it in turn.
	if err := d.handleManifestSig(assembly, body); err != nil {
		return nil, err
	}

	var m manifest.Manifest
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("parse manifest %s: %w", assembly, err)
	}
	if m.Assembly != assembly {
		return nil, fmt.Errorf("manifest assembly %q does not match requested %q", m.Assembly, assembly)
	}

	// Region/BED extraction: validate intervals, cache manifest, and fetch ONLY
	// the segments overlapping the requested genomic coordinates.
	if applyChromFilter && len(d.regions) > 0 {
		saveManifestCache(assembly, body)
		return d.fetchRegionsFromManifest(assembly, &m)
	}

	// Select requested chromosomes (or all when no filter is active).
	selected := m.Chromosomes
	if applyChromFilter && len(d.chroms) > 0 {
		avail := make(map[string]struct{}, len(m.Chromosomes))
		names := make([]string, 0, len(m.Chromosomes))
		for _, c := range m.Chromosomes {
			avail[c.Name] = struct{}{}
			names = append(names, c.Name)
		}
		if err := validateChromFilter(assembly, d.chroms, avail, names); err != nil {
			return nil, err
		}
		selected = make([]manifest.Chromosome, 0, len(d.chroms))
		for _, c := range m.Chromosomes {
			if _, ok := d.chroms[c.Name]; ok {
				selected = append(selected, c)
			}
		}
	}

	// Persist the manifest right after verification (before fetchAll) so an
	// interrupted download already shows up as partial in `info` and `dash`,
	// and a co-located node can attribute segments immediately.
	saveManifestCache(assembly, body)

	// Fetch every needed segment concurrently (across peers), then assemble in
	// order from the local store.
	var allHashes []string
	for _, c := range selected {
		for _, seg := range c.Segments {
			allHashes = append(allHashes, seg.Hash)
		}
	}
	if err := d.fetchAll(assembly, allHashes); err != nil {
		return nil, err
	}

	const maxPreallocBytes = 16 << 20
	var chroms []fasta.Chromosome
	for _, c := range selected {
		if c.Length < 0 {
			return nil, fmt.Errorf("chromosome %s: invalid negative length %d", c.Name, c.Length)
		}
		seq := make([]byte, 0, min(c.Length, maxPreallocBytes))
		for _, seg := range c.Segments {
			hash := strings.TrimPrefix(seg.Hash, "blake3:")
			data, err := d.store.Get(hash)
			if err != nil {
				return nil, fmt.Errorf("segment %s missing after fetch: %w", hash, err)
			}
			seq = append(seq, data...)
		}
		if got := "blake3:" + store.HashBytes(seq); got != c.Hash {
			return nil, fmt.Errorf("chromosome %s: integrity check failed", c.Name)
		}
		chroms = append(chroms, fasta.Chromosome{Name: c.Name, Sequence: seq})
	}
	return chroms, nil
}

func isStderrTTY() bool {
	fi, err := os.Stderr.Stat()
	return err == nil && (fi.Mode()&os.ModeCharDevice) != 0
}

func formatETA(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", max(1, int(d.Seconds())))
	}
	m := int(d.Minutes())
	s := int(d.Seconds()) % 60
	if m < 60 {
		return fmt.Sprintf("%dm%02ds", m, s)
	}
	return fmt.Sprintf("%dh%02dm", m/60, m%60)
}

func formatProgressLine(label string, done, total int64, wireBytes, peers, origin int64, elapsed time.Duration) string {
	const width = 20
	pct := 0
	filled := 0
	if total > 0 {
		pct = int(done * 100 / total)
		if pct > 100 {
			pct = 100
		}
		filled = int(done * width / total)
		if filled > width {
			filled = width
		}
	}
	bar := strings.Repeat("█", filled) + strings.Repeat("░", width-filled)

	var parts []string
	parts = append(parts, fmt.Sprintf("%s [%s] %d/%d (%d%%)", label, bar, done, total, pct))
	if elapsed > 100*time.Millisecond && wireBytes > 0 {
		bps := float64(wireBytes) / elapsed.Seconds()
		parts = append(parts, fmtBytes(int64(bps))+"/s")
	}
	if done > 0 && done < total && elapsed > 200*time.Millisecond {
		rem := time.Duration(float64(elapsed) * float64(total-done) / float64(done))
		parts = append(parts, "ETA "+formatETA(rem))
	}
	if peers+origin > 0 && peers > 0 {
		peerPct := int(peers * 100 / (peers + origin))
		parts = append(parts, fmt.Sprintf("peers %d%%", peerPct))
	}
	return strings.Join(parts, " · ")
}

// fetchAll ensures every (deduplicated) hash is present locally, fetching missing
// ones through a bounded worker pool so different segments stream from different
// peers at once. Returns the first error encountered.
func (d *downloader) fetchAll(label string, hashes []string) error {
	seen := map[string]struct{}{}
	var work []string
	for _, h := range hashes {
		if _, ok := seen[h]; ok {
			continue
		}
		seen[h] = struct{}{}
		work = append(work, h)
	}
	if len(work) == 0 {
		return nil
	}
	d.resolvePeers(work)

	n := d.parallel
	if n < 1 {
		n = 1
	}
	sem := make(chan struct{}, n)
	var wg sync.WaitGroup
	var once sync.Once
	var firstErr error
	var failed atomic.Bool
	var done atomic.Int64

	total := int64(len(work))
	start := time.Now()
	startWire := d.wire.Load()
	startPeers := d.fromPeer.Load()
	startOrig := d.fromOrigin.Load()

	// Live single-line progress bar when stderr is an interactive terminal.
	var progStop chan struct{}
	var progDone chan struct{}
	if !d.quiet && isStderrTTY() {
		progStop = make(chan struct{})
		progDone = make(chan struct{})
		render := func(final bool) {
			line := formatProgressLine(
				label,
				done.Load(), total,
				d.wire.Load()-startWire,
				d.fromPeer.Load()-startPeers,
				d.fromOrigin.Load()-startOrig,
				time.Since(start),
			)
			if final {
				fmt.Fprintf(os.Stderr, "\r%-80s\n", line)
			} else {
				fmt.Fprintf(os.Stderr, "\r%-80s", line)
			}
		}
		go func() {
			defer close(progDone)
			t := time.NewTicker(120 * time.Millisecond)
			defer t.Stop()
			for {
				select {
				case <-progStop:
					render(true)
					return
				case <-t.C:
					render(false)
				}
			}
		}()
	}

	for _, h := range work {
		if failed.Load() {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(h string) {
			defer wg.Done()
			defer func() { <-sem }()
			if failed.Load() {
				return
			}
			if _, err := d.ensureSegment(h); err != nil {
				failed.Store(true)
				once.Do(func() { firstErr = err })
				return
			}
			done.Add(1)
		}(h)
	}
	wg.Wait()
	if progStop != nil {
		close(progStop)
		<-progDone
	}
	return firstErr
}

// ensureSegment returns a segment's bytes from the local store, fetching and
// verifying it when absent. With a tracker configured it tries peers first, then
// falls back to origin. Every fetched segment is re-hashed before it is trusted.
func (d *downloader) ensureSegment(hashWithPrefix string) ([]byte, error) {
	hash := strings.TrimPrefix(hashWithPrefix, "blake3:")
	if has, _ := d.store.Has(hash); has {
		d.skipped.Add(1)
		return d.store.Get(hash)
	}

	// Try healthy peers from the tracker first, ordered by EWMA latency and
	// skipping peers currently in cooldown after errors/repeated 404s.
	if d.tracker != "" {
		h := d.health()
		for _, peer := range h.RankPeers(d.peersFor(hash)) {
			t0 := time.Now()
			body, status, err := d.getURL(strings.TrimRight(peer, "/") + "/segments/" + hash)
			if err != nil {
				h.RecordFailure(peer)
				d.peerFallbacks.Add(1)
				continue
			}
			if status == http.StatusNotFound {
				// Expected occasionally under compact Bloom filter announces;
				// fall back cleanly to the next peer or origin.
				h.RecordNotFound(peer)
				d.bloomMisses.Add(1)
				d.peerFallbacks.Add(1)
				continue
			}
			if status != http.StatusOK {
				h.RecordFailure(peer)
				d.peerFallbacks.Add(1)
				continue
			}
			if store.HashBytes(body) != hash {
				h.RecordFailure(peer)
				d.peerFallbacks.Add(1)
				continue // bad bytes from a peer — try the next source
			}
			h.RecordSuccess(peer, time.Since(t0))
			if _, err := d.store.Put(body); err != nil {
				return nil, err
			}
			d.fetched.Add(1)
			d.fromPeer.Add(1)
			return body, nil
		}
	}

	// Fall back to origin.
	body, status, err := d.getURL(d.server + "/segments/" + hash)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("GET segment %s: status %d", hash, status)
	}
	if got := store.HashBytes(body); got != hash {
		return nil, fmt.Errorf("segment %s failed verification (got hash %s)", hash, got)
	}
	if _, err := d.store.Put(body); err != nil {
		return nil, err
	}
	d.fetched.Add(1)
	d.fromOrigin.Add(1)
	return body, nil
}

// trackerBatchTimeout bounds a batched lookup: a slow or dead tracker must not
// stall a download that the mirror can serve on its own.
const trackerBatchTimeout = 10 * time.Second

var trackerLookupHTTP = &http.Client{Timeout: trackerBatchTimeout}

// resolvePeers looks up the holders of every missing hash in a few batched
// POST /peers calls (tracker.MaxBatchHashes each) instead of one request per
// segment. When the tracker reports no online nodes, fails, or is unreachable,
// every hash resolves to "no peers" and segments come straight from the
// mirror. A tracker without the batch route (404/405) falls back to
// per-segment lookups, as does a 200 whose body is not a batch answer.
func (d *downloader) resolvePeers(hashes []string) {
	if d.tracker == "" || len(hashes) == 0 {
		return
	}
	d.peerMu.RLock()
	legacy := d.trackerLegacy
	d.peerMu.RUnlock()
	if legacy {
		return
	}
	var missing []string
	for _, h := range hashes {
		h = strings.TrimPrefix(h, "blake3:")
		if has, _ := d.store.Has(h); !has {
			missing = append(missing, h)
		}
	}

	found := map[string][]string{}
	for start := 0; start < len(missing); start += trackerpkg.MaxBatchHashes {
		end := min(start+trackerpkg.MaxBatchHashes, len(missing))
		resp, status, err := d.batchPeers(missing[start:end])
		if errors.Is(err, errBatchUnsupported) || status == http.StatusNotFound || status == http.StatusMethodNotAllowed {
			d.peerMu.Lock()
			d.trackerLegacy = true
			d.peerMu.Unlock()
			return
		}
		if err != nil {
			d.logf("tracker %s unavailable (%v); fetching from the mirror\n", d.tracker, err)
			break
		}
		for h, peers := range resp.Peers {
			found[h] = peers
		}
		if resp.Online == 0 {
			break // nobody is seeding: the remaining batches cannot find anything
		}
	}

	d.peerMu.Lock()
	defer d.peerMu.Unlock()
	if d.resolved == nil {
		d.resolved = map[string][]string{}
	}
	for _, h := range missing {
		d.resolved[h] = found[h]
	}
}

func (d *downloader) batchPeers(hashes []string) (trackerpkg.BatchPeersResponse, int, error) {
	var out trackerpkg.BatchPeersResponse
	body, err := json.Marshal(trackerpkg.BatchPeersRequest{Hashes: hashes})
	if err != nil {
		return out, 0, err
	}
	resp, err := trackerLookupHTTP.Post(strings.TrimRight(d.tracker, "/")+"/peers", "application/json", bytes.NewReader(body))
	if err != nil {
		return out, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return out, resp.StatusCode, err
	}
	d.wire.Add(int64(len(raw)))
	if resp.StatusCode != http.StatusOK {
		return out, resp.StatusCode, fmt.Errorf("POST /peers: status %d", resp.StatusCode)
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Peers == nil {
		// A 200 that is not a batch answer comes from a tracker that only
		// knows GET /peers/{hash} (and answers every path with it).
		return out, resp.StatusCode, errBatchUnsupported
	}
	return out, resp.StatusCode, nil
}

var errBatchUnsupported = errors.New("tracker does not support POST /peers")

// peersFor returns a hash's holders in random order (spreading load across
// them): from the batched lookup when it covered this hash, else per segment.
func (d *downloader) peersFor(hash string) []string {
	d.peerMu.RLock()
	peers, ok := d.resolved[hash]
	d.peerMu.RUnlock()
	if !ok {
		return d.trackerPeers(hash)
	}
	out := append([]string(nil), peers...)
	rand.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}

// trackerPeers asks the tracker which nodes hold a hash, returned in random order
// so load spreads across holders instead of always hitting the first one. Used
// for trackers without the batched POST /peers route.
func (d *downloader) trackerPeers(hash string) []string {
	body, status, err := d.getURL(d.tracker + "/peers/" + hash)
	if err != nil || status != http.StatusOK {
		return nil
	}
	var r struct {
		Peers []string `json:"peers"`
	}
	if json.Unmarshal(body, &r) != nil {
		return nil
	}
	rand.Shuffle(len(r.Peers), func(i, j int) { r.Peers[i], r.Peers[j] = r.Peers[j], r.Peers[i] })
	return r.Peers
}

// get performs a GET against the origin server.
func (d *downloader) get(path string) ([]byte, int, error) {
	return d.getURL(d.server + path)
}

var downloadHTTP = &http.Client{Timeout: 5 * time.Minute}

// getURL performs a GET against an absolute URL, accounting the bytes received.
func (d *downloader) getURL(url string) ([]byte, int, error) {
	resp, err := downloadHTTP.Get(url)
	if err != nil {
		return nil, 0, fmt.Errorf("GET %s: %w", url, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.StatusCode, err
	}
	d.wire.Add(int64(len(body)))
	return body, resp.StatusCode, nil
}
