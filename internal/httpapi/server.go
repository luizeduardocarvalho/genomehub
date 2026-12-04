package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/delta"
	"github.com/luizeduardocarvalho/genomehub/internal/events"
	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/logging"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/sign"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

type Option func(*server)

func WithSigner(s *sign.Signer) Option {
	return func(srv *server) { srv.signer = s }
}

func WithSelfURL(u string) Option {
	return func(srv *server) { srv.selfURL = strings.TrimRight(u, "/") }
}

type Catalog struct {
	ManifestPaths map[string]string
	DeltaPaths    map[string]string
	RecipePaths   map[string]string
}

func ScanCatalog(dir string) (*Catalog, error) {
	c := &Catalog{ManifestPaths: map[string]string{}, DeltaPaths: map[string]string{}, RecipePaths: map[string]string{}}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		p := filepath.Join(dir, name)
		switch {
		case strings.HasSuffix(name, ".deltarecipe.json"):
			r, err := delta.ReadRecipe(p)
			if err == nil && r.Assembly != "" {
				c.RecipePaths[r.Assembly] = p
			}
		case strings.HasSuffix(name, ".manifest.json"):
			m, err := manifest.Read(p)
			if err == nil && m.Assembly != "" {
				c.ManifestPaths[m.Assembly] = p
			}
		case strings.HasSuffix(name, ".delta.ghd"), strings.HasSuffix(name, ".delta.json"):
			d, err := delta.Read(p)
			if err == nil && d.Assembly != "" {
				c.DeltaPaths[d.Assembly] = p
			}
		}
	}
	return c, nil
}

type Seeding struct {
	Assembly string `json:"assembly"`
	Organism string `json:"organism,omitempty"`
	Version  int    `json:"version,omitempty"`
	Kind     string `json:"kind"`
	Have     int    `json:"have"`
	Total    int    `json:"total"`
}

type ServeHit struct {
	Path     string `json:"path"`
	Assembly string `json:"assembly,omitempty"`
	Bytes    int    `json:"bytes"`
	Status   int    `json:"status"`
	AgoSec   int    `json:"ago_seconds"`
}

type Status struct {
	UptimeSeconds int      `json:"uptime_seconds"`
	SegmentsHeld  int      `json:"segments_held"`
	Manifests     []string `json:"manifests"`
	Deltas        []string `json:"deltas"`
	Requests      int64    `json:"requests"`
	BytesServed   int64    `json:"bytes_served"`

	Seeding     []Seeding        `json:"seeding"`
	ReqPerSec   float64          `json:"req_per_sec"`
	BytesPerSec float64          `json:"bytes_per_sec"`
	Served      []ServeHit       `json:"served"`
	Recent      []events.Event   `json:"recent"`
	Downloads   []DownloadStatus `json:"downloads"`
}

type RegistryEntry struct {
	Assembly      string            `json:"assembly"`
	Organism      string            `json:"organism,omitempty"`
	Accession     string            `json:"accession,omitempty"`
	TaxonomyID    int               `json:"taxonomy_id,omitempty"`
	Source        string            `json:"source,omitempty"`
	License       string            `json:"license,omitempty"`
	AnnotationURL string            `json:"annotation_url,omitempty"`
	AssemblyLevel string            `json:"assembly_level,omitempty"`
	Lineage       *manifest.Lineage `json:"lineage,omitempty"`
	Version       int               `json:"version"`
	Segments      int               `json:"segments"`
	Bases         int               `json:"bases"`
	Chromosomes   int               `json:"chromosomes,omitempty"`
	CreatedAt     *time.Time        `json:"created_at,omitempty"`
	Signed        bool              `json:"signed,omitempty"`
	Kind          string            `json:"kind"`
}

type DiscoverEntry struct {
	RegistryEntry
	Have          int  `json:"have"`
	Total         int  `json:"total"`
	Local         bool `json:"local"`
	LocalVersion  int  `json:"local_version,omitempty"`
	Sources       int  `json:"sources"`
	CoverageKnown bool `json:"coverage_known"`
}

const maxEagerSegments = 20000

type hit struct {
	t        time.Time
	bytes    int
	status   int
	path     string
	assembly string
}

const (
	rateWindow  = 10 * time.Second
	feedSize    = 16
	recentLimit = 8
)

type server struct {
	store       *store.Store
	catalogMu   sync.Mutex
	catalog     atomic.Pointer[Catalog]
	start       time.Time
	eventsPath  string
	manifestDir string
	registryURL string
	trackerURL  string
	reqs        atomic.Int64
	bytes       atomic.Int64

	signer *sign.Signer

	mu        sync.Mutex
	rateWin   []hit
	feed      []hit
	segOf     map[string]string
	covCache  map[string]segset
	discCache map[string]segset
	discMiss  map[string]time.Time
	selfURL   string

	dlMu    sync.Mutex
	dlTasks map[string]*dlTask
}

type segset struct {
	hashes  map[string]struct{}
	total   int
	entry   RegistryEntry
	summary *GenomeSummary
}

func NewHandler(s *store.Store, cat *Catalog, eventsPath, registryURL, manifestDir, trackerURL string, opts ...Option) http.Handler {
	srv := &server{start: time.Now(), store: s, eventsPath: eventsPath,
		manifestDir: manifestDir, registryURL: strings.TrimRight(registryURL, "/"),
		trackerURL: strings.TrimRight(trackerURL, "/")}
	srv.catalog.Store(cat)
	for _, o := range opts {
		o(srv)
	}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /metrics", srv.handleMetrics)

	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		heldSet := map[string]struct{}{}
		if hs, err := s.ListHashes(); err == nil {
			for _, h := range hs {
				heldSet[strings.TrimPrefix(h, "blake3:")] = struct{}{}
			}
		}
		reqps, bps, feed := srv.activity()
		st := Status{
			UptimeSeconds: int(time.Since(srv.start).Seconds()),
			SegmentsHeld:  len(heldSet),
			Manifests:     keys(srv.cur().ManifestPaths),
			Deltas:        keys(srv.cur().DeltaPaths),
			Requests:      srv.reqs.Load(),
			BytesServed:   srv.bytes.Load(),
			Seeding:       srv.seeding(heldSet),
			ReqPerSec:     reqps,
			BytesPerSec:   bps,
			Served:        feed,
			Recent:        events.Tail(srv.eventsPath, recentLimit),
			Downloads:     srv.downloads(),
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(st)
	})

	registry := func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, srv.registry()) }
	mux.HandleFunc("GET /registry", registry)
	mux.HandleFunc("GET /registry.json", registry)

	mux.HandleFunc("GET /discover", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, srv.discover())
	})

	mux.HandleFunc("GET /coverage/{assembly}", func(w http.ResponseWriter, r *http.Request) {
		a := r.PathValue("assembly")
		held := map[string]struct{}{}
		if hs, err := s.ListHashes(); err == nil {
			for _, h := range hs {
				held[strings.TrimPrefix(h, "blake3:")] = struct{}{}
			}
		}
		cur := srv.cur()
		local := cur.hasLocal(a)
		have, total := srv.coverageOf(a, local, held, srv.registryBases())
		writeJSON(w, DiscoverEntry{
			RegistryEntry: RegistryEntry{Assembly: a, Segments: total},
			Have:          have, Total: total, Local: local, CoverageKnown: true,
		})
	})

	mux.HandleFunc("POST /actions/manifest", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Assembly string `json:"assembly"`
		}
		if err := decodeActionJSON(w, r, &req); err != nil || req.Assembly == "" {
			http.Error(w, "bad request: need {assembly}", http.StatusBadRequest)
			return
		}
		ver, err := srv.trackManifest(req.Assembly)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		writeJSON(w, map[string]any{"assembly": req.Assembly, "version": ver, "tracked": true})
	})

	dlAction := func(op string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Assembly string   `json:"assembly"`
				Chroms   []string `json:"chroms,omitempty"`
			}
			if err := decodeActionJSON(w, r, &req); err != nil || req.Assembly == "" {
				http.Error(w, "bad request: need {assembly}", http.StatusBadRequest)
				return
			}
			switch op {
			case "start":
				if err := srv.startDownload(req.Assembly, req.Chroms); err != nil {
					http.Error(w, err.Error(), http.StatusBadGateway)
					return
				}
			case "pause":
				srv.pauseDownload(req.Assembly)
			case "resume":
				srv.resumeDownload(req.Assembly)
			case "cancel":
				srv.cancelDownload(req.Assembly)
			}
			w.WriteHeader(http.StatusNoContent)
		}
	}
	mux.HandleFunc("GET /genomes/{assembly}/chromosomes", func(w http.ResponseWriter, r *http.Request) {
		cov, err := srv.chromCoverage(r.PathValue("assembly"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		writeJSON(w, cov)
	})

	mux.HandleFunc("POST /actions/download", dlAction("start"))
	mux.HandleFunc("POST /actions/download/pause", dlAction("pause"))
	mux.HandleFunc("POST /actions/download/resume", dlAction("resume"))
	mux.HandleFunc("POST /actions/download/cancel", dlAction("cancel"))

	mux.HandleFunc("POST /actions/delete", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Assembly string `json:"assembly"`
		}
		if err := decodeActionJSON(w, r, &req); err != nil || req.Assembly == "" {
			http.Error(w, "bad request: need {assembly}", http.StatusBadRequest)
			return
		}
		res, err := srv.deleteGenome(req.Assembly)
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		writeJSON(w, res)
	})

	mux.HandleFunc("POST /actions/unseed", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Assembly string `json:"assembly"`
		}
		if err := decodeActionJSON(w, r, &req); err != nil || req.Assembly == "" {
			http.Error(w, "bad request: need {assembly}", http.StatusBadRequest)
			return
		}
		if !srv.unseed(req.Assembly) {
			http.Error(w, "not in catalog", http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /actions/reconstruct", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Assembly string `json:"assembly"`
			Output   string `json:"output,omitempty"`
		}
		if err := decodeActionJSON(w, r, &req); err != nil || req.Assembly == "" {
			http.Error(w, "bad request: need {assembly}", http.StatusBadRequest)
			return
		}
		path, err := srv.reconstructPath(req.Assembly, req.Output)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		chroms, err := srv.reconstructGenome(req.Assembly)
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if err := fasta.Write(path, chroms); err != nil {
			http.Error(w, "write fasta: "+err.Error(), http.StatusInternalServerError)
			return
		}
		bases := 0
		for _, c := range chroms {
			bases += len(c.Sequence)
		}
		fmt.Fprintf(os.Stdout, "reconstructed %s → %s (%d chroms, %d bp, verified)\n", req.Assembly, path, len(chroms), bases)
		writeJSON(w, ReconstructResult{Assembly: req.Assembly, Path: path, Chromosomes: len(chroms), Bases: bases, Verified: true})
	})

	mux.HandleFunc("GET /segments/{hash}", func(w http.ResponseWriter, r *http.Request) {
		hash := strings.TrimPrefix(r.PathValue("hash"), "blake3:")
		data, err := s.Get(hash)
		if err != nil {
			http.Error(w, "segment not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write(data)
	})

	mux.HandleFunc("HEAD /segments/{hash}", srv.hasSegment)
	mux.HandleFunc("POST /segments/{hash}", srv.putSegment)
	mux.HandleFunc("POST /genomes/{assembly}/manifest", srv.receiveManifest)

	mux.HandleFunc("GET /genomes/{assembly}/summary.json", func(w http.ResponseWriter, r *http.Request) {
		a := r.PathValue("assembly")
		if _, ok := srv.cur().ManifestPaths[a]; !ok {
			http.Error(w, "no manifest for assembly", http.StatusNotFound)
			return
		}
		ss := srv.segsFor(a)
		if ss.summary == nil {
			http.Error(w, "manifest unreadable", http.StatusInternalServerError)
			return
		}
		sum := *ss.summary
		sum.Signed = srv.signed(a)
		writeJSON(w, sum)
	})

	mux.HandleFunc("GET /genomes/{assembly}/manifest", func(w http.ResponseWriter, r *http.Request) {
		p, ok := srv.cur().ManifestPaths[r.PathValue("assembly")]
		if !ok {
			http.Error(w, "no manifest for assembly", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		http.ServeFile(w, r, p)
	})

	mux.HandleFunc("GET /genomes/{assembly}/manifest.sig", func(w http.ResponseWriter, r *http.Request) {
		p, ok := srv.cur().ManifestPaths[r.PathValue("assembly")]
		if !ok {
			http.Error(w, "no manifest for assembly", http.StatusNotFound)
			return
		}
		sigPath := p + ".sig"
		if _, err := os.Stat(sigPath); err != nil {
			http.Error(w, "manifest not signed", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeFile(w, r, sigPath)
	})

	mux.HandleFunc("GET /pubkey", func(w http.ResponseWriter, _ *http.Request) {
		if srv.signer == nil {
			http.Error(w, "node does not sign", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprintln(w, srv.signer.PublicHex())
	})

	mux.HandleFunc("GET /deltas/{assembly}", func(w http.ResponseWriter, r *http.Request) {
		a := r.PathValue("assembly")
		cur := srv.cur()
		if strings.HasSuffix(a, ".sig") {
			base := strings.TrimSuffix(a, ".sig")
			p, ok := cur.RecipePaths[base]
			if !ok {
				p, ok = cur.DeltaPaths[base]
			}
			if !ok {
				http.Error(w, "no delta for assembly", http.StatusNotFound)
				return
			}
			sigPath := p + ".sig"
			if _, err := os.Stat(sigPath); err != nil {
				http.Error(w, "delta not signed", http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			http.ServeFile(w, r, sigPath)
			return
		}
		if p, ok := cur.RecipePaths[a]; ok {
			w.Header().Set("Content-Type", "application/json")
			http.ServeFile(w, r, p)
			return
		}
		if p, ok := cur.DeltaPaths[a]; ok {
			w.Header().Set("Content-Type", "application/octet-stream")
			http.ServeFile(w, r, p)
			return
		}
		http.Error(w, "no delta for assembly", http.StatusNotFound)
	})

	mux.HandleFunc("GET /catalog", func(w http.ResponseWriter, _ *http.Request) {
		type entry struct {
			Assembly string `json:"assembly"`
			Kind     string `json:"kind"`
		}
		var list []entry
		for a := range srv.cur().ManifestPaths {
			list = append(list, entry{a, "manifest"})
		}
		for a := range srv.cur().RecipePaths {
			list = append(list, entry{a, "delta-recipe"})
		}
		for a := range srv.cur().DeltaPaths {
			if _, chunked := srv.cur().RecipePaths[a]; chunked {
				continue
			}
			list = append(list, entry{a, "delta"})
		}
		sort.Slice(list, func(i, j int) bool { return list[i].Assembly < list[j].Assembly })
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(list)
	})

	return srv.logging(mux)
}

func (srv *server) logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w, status: 200}
		start := time.Now()
		next.ServeHTTP(rec, r)
		srv.reqs.Add(1)
		if p := r.URL.Path; isContentPath(p) {
			srv.bytes.Add(int64(rec.bytes))
			srv.record(hit{t: time.Now(), bytes: rec.bytes, status: rec.status,
				path: p, assembly: srv.assemblyOf(p)})
		}
		logging.LogHTTPRequest(r.Method, r.URL.Path, rec.status, rec.bytes, humanBytes(rec.bytes), time.Since(start))
	})
}

const discMissTTL = time.Minute

func isContentPath(p string) bool {
	return strings.HasPrefix(p, "/segments/") || strings.HasPrefix(p, "/genomes/") || strings.HasPrefix(p, "/deltas/")
}

func (srv *server) record(h hit) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	cut := time.Now().Add(-rateWindow)
	srv.rateWin = append(srv.rateWin, h)
	for len(srv.rateWin) > 0 && srv.rateWin[0].t.Before(cut) {
		srv.rateWin = srv.rateWin[1:]
	}
	srv.feed = append(srv.feed, h)
	if len(srv.feed) > feedSize {
		srv.feed = srv.feed[len(srv.feed)-feedSize:]
	}
}

func (srv *server) activity() (reqps, bps float64, feed []ServeHit) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	cut := time.Now().Add(-rateWindow)
	var n, b int
	for _, h := range srv.rateWin {
		if h.t.Before(cut) {
			continue
		}
		n++
		b += h.bytes
	}
	secs := rateWindow.Seconds()
	reqps, bps = float64(n)/secs, float64(b)/secs
	feed = make([]ServeHit, 0, len(srv.feed))
	now := time.Now()
	for i := len(srv.feed) - 1; i >= 0; i-- {
		h := srv.feed[i]
		feed = append(feed, ServeHit{
			Path: h.path, Assembly: h.assembly, Bytes: h.bytes,
			Status: h.status, AgoSec: int(now.Sub(h.t).Seconds()),
		})
	}
	return reqps, bps, feed
}

func (srv *server) seeding(held map[string]struct{}) []Seeding {
	out := make([]Seeding, 0, len(srv.cur().ManifestPaths)+len(srv.cur().DeltaPaths))
	for _, a := range keys(srv.cur().ManifestPaths) {
		ss := srv.segsFor(a)
		have := 0
		for h := range ss.hashes {
			if _, ok := held[h]; ok {
				have++
			}
		}
		out = append(out, Seeding{Assembly: a, Organism: ss.entry.Organism, Version: ss.entry.Version, Kind: "manifest", Have: have, Total: ss.total})
	}
	seen := map[string]struct{}{}
	for _, a := range keys(srv.cur().RecipePaths) {
		rss := srv.recipeSegsFor(a)
		have := 0
		for h := range rss.hashes {
			if _, ok := held[h]; ok {
				have++
			}
		}
		out = append(out, Seeding{Assembly: a, Kind: "delta", Have: have, Total: rss.total})
		seen[a] = struct{}{}
	}
	for _, a := range keys(srv.cur().DeltaPaths) {
		if _, dup := seen[a]; dup {
			continue
		}
		out = append(out, Seeding{Assembly: a, Kind: "delta", Have: 1, Total: 1})
	}
	return out
}

func (srv *server) cur() *Catalog { return srv.catalog.Load() }

func (c *Catalog) hasLocal(assembly string) bool {
	if _, ok := c.ManifestPaths[assembly]; ok {
		return true
	}
	if _, ok := c.RecipePaths[assembly]; ok {
		return true
	}
	_, ok := c.DeltaPaths[assembly]
	return ok
}

const (
	maxActionBody = 1 << 20
	maxRemoteBody = 64 << 20
	maxDiscCache  = 2048
)

func decodeActionJSON(w http.ResponseWriter, r *http.Request, v any) error {
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if ct != "" && !strings.HasPrefix(ct, "application/json") {
		return fmt.Errorf("content-type must be application/json")
	}
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, maxActionBody)).Decode(v)
}

func (srv *server) trackManifest(assembly string) (int, error) {
	if srv.registryURL == "" {
		return 0, fmt.Errorf("no upstream registry configured")
	}
	if srv.manifestDir == "" {
		return 0, fmt.Errorf("no manifest directory configured")
	}
	raw, err := getRemoteBytes(srv.registryURL + "/genomes/" + assembly + "/manifest")
	if err != nil {
		return 0, fmt.Errorf("fetch manifest: %w", err)
	}
	m, err := manifest.Parse(raw)
	if err != nil {
		return 0, fmt.Errorf("parse manifest: %w", err)
	}
	if m.Assembly == "" {
		return 0, fmt.Errorf("registry returned an empty manifest for %q", assembly)
	}
	path, err := srv.installManifestRaw(m, raw)
	if err != nil {
		return 0, err
	}
	if srv.signer == nil {
		if sig, err := getRemoteBytes(srv.registryURL + "/genomes/" + assembly + "/manifest.sig"); err == nil && len(sig) > 0 {
			_ = os.WriteFile(path+".sig", sig, 0o644)
		} else {
			_ = os.Remove(path + ".sig")
		}
	}
	return m.Version, nil
}

func (srv *server) installManifest(m *manifest.Manifest) (string, error) {
	return srv.installManifestRaw(m, nil)
}

func (srv *server) installManifestRaw(m *manifest.Manifest, raw []byte) (string, error) {
	if !safeName(m.Assembly) {
		return "", fmt.Errorf("invalid assembly name %q", m.Assembly)
	}
	if err := os.MkdirAll(srv.manifestDir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(srv.manifestDir, m.Assembly+".manifest.json")
	if len(raw) > 0 {
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			return "", fmt.Errorf("persist manifest: %w", err)
		}
	} else {
		if err := m.Write(path); err != nil {
			return "", fmt.Errorf("persist manifest: %w", err)
		}
	}
	if srv.signer != nil {
		if err := signManifestFile(srv.signer, path); err != nil {
			return "", fmt.Errorf("sign manifest: %w", err)
		}
	}

	srv.catalogMu.Lock()
	old := srv.cur()
	next := &Catalog{
		ManifestPaths: cloneMap(old.ManifestPaths),
		DeltaPaths:    cloneMap(old.DeltaPaths),
		RecipePaths:   cloneMap(old.RecipePaths),
	}
	next.ManifestPaths[m.Assembly] = path
	srv.catalog.Store(next)
	srv.catalogMu.Unlock()

	srv.mu.Lock()
	delete(srv.covCache, m.Assembly)
	delete(srv.discCache, m.Assembly)
	delete(srv.discMiss, m.Assembly)
	srv.mu.Unlock()
	return path, nil
}

func signManifestFile(s *sign.Signer, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return os.WriteFile(path+".sig", s.Sign(data), 0o644)
}

func SignCatalogManifests(cat *Catalog, s *sign.Signer) (int, error) {
	n := 0
	pubHex := s.PublicHex()
	signMap := func(m map[string]string) error {
		for _, p := range m {
			if existing, err := os.ReadFile(p + ".sig"); err == nil {
				if raw, rerr := os.ReadFile(p); rerr == nil {
					if ok, verr := sign.Verify(pubHex, raw, existing); verr == nil && ok {
						continue
					}
				}
			}
			if err := signManifestFile(s, p); err != nil {
				return err
			}
			n++
		}
		return nil
	}
	for _, m := range []map[string]string{cat.ManifestPaths, cat.RecipePaths, cat.DeltaPaths} {
		if err := signMap(m); err != nil {
			return n, err
		}
	}
	return n, nil
}

func cloneMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func isGHD1(b []byte) bool {
	return len(b) >= 4 && string(b[:4]) == "GHD1"
}

func isJSONDelta(b []byte) bool {
	var probe struct {
		Chromosomes json.RawMessage `json:"chromosomes"`
		Chunks      json.RawMessage `json:"chunks"`
	}
	if json.Unmarshal(b, &probe) != nil {
		return false
	}
	return len(probe.Chromosomes) > 0 && len(probe.Chunks) == 0
}

func (srv *server) trackDelta(assembly string) (string, error) {
	if !safeName(assembly) {
		return "", fmt.Errorf("invalid assembly name %q", assembly)
	}
	if srv.registryURL == "" {
		return "", fmt.Errorf("no upstream registry configured")
	}
	if srv.manifestDir == "" {
		return "", fmt.Errorf("no manifest directory configured")
	}
	resp, err := httpClient.Get(srv.registryURL + "/deltas/" + assembly)
	if err != nil {
		return "", fmt.Errorf("fetch delta: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", fmt.Errorf("%s: no delta on registry", assembly)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET /deltas/%s: status %d", assembly, resp.StatusCode)
	}
	body, err := readBounded(resp.Body, maxRemoteBody)
	if err != nil {
		return "", fmt.Errorf("read delta: %w", err)
	}
	if err := os.MkdirAll(srv.manifestDir, 0o755); err != nil {
		return "", err
	}

	var refAssembly, path string
	var isRaw bool
	if isGHD1(body) || isJSONDelta(body) {
		isRaw = true
		ext := ".delta.ghd"
		if !isGHD1(body) {
			ext = ".delta.json"
		}
		path = filepath.Join(srv.manifestDir, assembly+ext)
		if err := os.WriteFile(path, body, 0o644); err != nil {
			return "", fmt.Errorf("persist delta: %w", err)
		}
		d, err := delta.Read(path)
		if err != nil {
			return "", fmt.Errorf("parse delta: %w", err)
		}
		refAssembly = d.Reference
	} else {
		var r delta.Recipe
		if err := json.Unmarshal(body, &r); err != nil {
			return "", fmt.Errorf("parse delta recipe: %w", err)
		}
		refAssembly = r.Reference
		path = filepath.Join(srv.manifestDir, assembly+".deltarecipe.json")
		if err := r.Write(path); err != nil {
			return "", fmt.Errorf("persist recipe: %w", err)
		}
	}
	srv.catalogMu.Lock()
	old := srv.cur()
	next := &Catalog{
		ManifestPaths: cloneMap(old.ManifestPaths),
		DeltaPaths:    cloneMap(old.DeltaPaths),
		RecipePaths:   cloneMap(old.RecipePaths),
	}
	if isRaw {
		next.DeltaPaths[assembly] = path
	} else {
		next.RecipePaths[assembly] = path
	}
	srv.catalog.Store(next)
	srv.catalogMu.Unlock()
	srv.mu.Lock()
	delete(srv.covCache, assembly)
	delete(srv.discCache, assembly)
	delete(srv.discMiss, assembly)
	srv.mu.Unlock()
	return refAssembly, nil
}

func (srv *server) localRefAssembly(assembly string) string {
	cur := srv.cur()
	if p, ok := cur.RecipePaths[assembly]; ok {
		if r, err := delta.ReadRecipe(p); err == nil {
			return r.Reference
		}
	}
	if p, ok := cur.DeltaPaths[assembly]; ok {
		if d, err := delta.Read(p); err == nil {
			return d.Reference
		}
	}
	return ""
}

func (srv *server) recipeChunkHashes(assembly string) (map[string]struct{}, error) {
	p, ok := srv.cur().RecipePaths[assembly]
	if !ok {
		return nil, fmt.Errorf("%s: not a recipe-backed delta in catalog", assembly)
	}
	r, err := delta.ReadRecipe(p)
	if err != nil {
		return nil, fmt.Errorf("load recipe: %w", err)
	}
	out := map[string]struct{}{}
	for _, c := range r.Chunks {
		out[strings.TrimPrefix(c.Hash, "blake3:")] = struct{}{}
	}
	return out, nil
}

func (srv *server) recipeSegsFor(assembly string) segset {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if srv.covCache == nil {
		srv.covCache = map[string]segset{}
		srv.segOf = map[string]string{}
	}
	if ss, ok := srv.covCache[assembly]; ok {
		return ss
	}
	ss := segset{hashes: map[string]struct{}{}}
	if p, ok := srv.cur().RecipePaths[assembly]; ok {
		if r, err := delta.ReadRecipe(p); err == nil {
			for _, c := range r.Chunks {
				h := strings.TrimPrefix(c.Hash, "blake3:")
				ss.hashes[h] = struct{}{}
				srv.segOf[h] = assembly
			}
			ss.total = len(ss.hashes)
		}
	}
	srv.covCache[assembly] = ss
	return ss
}

func (srv *server) signed(assembly string) bool {
	p, ok := srv.cur().ManifestPaths[assembly]
	if !ok {
		return false
	}
	_, err := os.Stat(p + ".sig")
	return err == nil
}

func (srv *server) registry() []RegistryEntry {
	cur := srv.cur()
	out := make([]RegistryEntry, 0, len(cur.ManifestPaths)+len(cur.RecipePaths)+len(cur.DeltaPaths))
	for _, a := range keys(cur.ManifestPaths) {
		ss := srv.segsFor(a)
		e := ss.entry
		e.Assembly, e.Segments, e.Kind = a, ss.total, "manifest"
		e.Signed = srv.signed(a)
		out = append(out, e)
	}
	listed := map[string]struct{}{}
	for _, a := range keys(cur.RecipePaths) {
		r, err := delta.ReadRecipe(cur.RecipePaths[a])
		if err != nil {
			continue
		}
		out = append(out, RegistryEntry{Assembly: a, Kind: "delta", Segments: len(r.Chunks)})
		listed[a] = struct{}{}
	}
	for _, a := range keys(cur.DeltaPaths) {
		if _, dup := listed[a]; dup {
			continue
		}
		out = append(out, RegistryEntry{Assembly: a, Kind: "delta", Segments: 1})
	}
	return out
}

func (srv *server) discover() []DiscoverEntry {
	held := map[string]struct{}{}
	if hs, err := srv.store.ListHashes(); err == nil {
		for _, h := range hs {
			held[strings.TrimPrefix(h, "blake3:")] = struct{}{}
		}
	}

	union := map[string]RegistryEntry{}
	sources := map[string]int{}
	add := func(reg []RegistryEntry) {
		for _, e := range reg {
			sources[e.Assembly]++
			if ex, ok := union[e.Assembly]; !ok || e.Version > ex.Version {
				union[e.Assembly] = e
			}
		}
	}
	bases := srv.registryBases()
	got := false
	for _, b := range bases {
		var reg []RegistryEntry
		if getRemoteJSON(b+"/registry", &reg) == nil || getRemoteJSON(b+"/registry.json", &reg) == nil {
			add(reg)
			got = true
		}
	}
	if !got {
		add(srv.registry())
	}

	out := make([]DiscoverEntry, 0, len(union))
	cur := srv.cur()
	for a, e := range union {
		local := cur.hasLocal(a)
		entry := DiscoverEntry{RegistryEntry: e, Local: local, Sources: sources[a]}
		if local {
			if _, isMan := cur.ManifestPaths[a]; isMan {
				entry.LocalVersion = srv.segsFor(a).entry.Version
			}
		}
		if local || e.Segments <= maxEagerSegments {
			entry.Have, entry.Total = srv.coverageOf(a, local, held, bases)
			entry.CoverageKnown = true
		} else {
			entry.Total = e.Segments
		}
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Assembly < out[j].Assembly })
	return out
}

func (srv *server) coverageOf(assembly string, local bool, held map[string]struct{}, bases []string) (have, total int) {
	hashes := srv.discoverHashes(assembly, local, bases)
	for h := range hashes {
		if _, ok := held[h]; ok {
			have++
		}
	}
	total = len(hashes)
	return have, total
}

func (srv *server) registryBases() []string {
	seen := map[string]bool{}
	var out []string
	addBase := func(u string) {
		u = strings.TrimRight(u, "/")
		if u != "" && !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	addBase(srv.registryURL)
	if srv.trackerURL != "" {
		var nodes []struct {
			Address string `json:"address"`
			Online  bool   `json:"online"`
		}
		if getRemoteJSON(srv.trackerURL+"/nodes", &nodes) == nil {
			for _, n := range nodes {
				if n.Online && isSafePeerURL(n.Address) && strings.TrimRight(n.Address, "/") != srv.selfURL {
					addBase(n.Address)
				}
			}
		}
	}
	return out
}

func (srv *server) discoverHashes(assembly string, local bool, bases []string) map[string]struct{} {
	if local {
		cur := srv.cur()
		if _, ok := cur.ManifestPaths[assembly]; ok {
			return srv.segsFor(assembly).hashes
		}
		return srv.recipeSegsFor(assembly).hashes
	}
	srv.mu.Lock()
	if srv.discCache == nil {
		srv.discCache = map[string]segset{}
	}
	if ss, ok := srv.discCache[assembly]; ok {
		srv.mu.Unlock()
		return ss.hashes
	}
	if t, ok := srv.discMiss[assembly]; ok && time.Since(t) < discMissTTL {
		srv.mu.Unlock()
		return map[string]struct{}{}
	}
	srv.mu.Unlock()

	ss := segset{hashes: map[string]struct{}{}}
	for _, b := range bases {
		var m manifest.Manifest
		if err := getRemoteJSON(b+"/genomes/"+assembly+"/manifest", &m); err == nil && m.Assembly != "" {
			for _, c := range m.Chromosomes {
				for _, seg := range c.Segments {
					ss.hashes[strings.TrimPrefix(seg.Hash, "blake3:")] = struct{}{}
				}
			}
			break
		}
		resp, err := httpClient.Get(b + "/deltas/" + assembly)
		if err != nil {
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			continue
		}
		body, err := readBounded(resp.Body, maxRemoteBody)
		resp.Body.Close()
		if err != nil || isGHD1(body) {
			continue
		}
		var r delta.Recipe
		if json.Unmarshal(body, &r) == nil && len(r.Chunks) > 0 {
			for _, c := range r.Chunks {
				ss.hashes[strings.TrimPrefix(c.Hash, "blake3:")] = struct{}{}
			}
			break
		}
	}
	srv.mu.Lock()
	if len(ss.hashes) > 0 {
		if len(srv.discCache) >= maxDiscCache {
			srv.discCache = map[string]segset{}
		}
		srv.discCache[assembly] = ss
		delete(srv.discMiss, assembly)
	} else {
		if srv.discMiss == nil || len(srv.discMiss) >= maxDiscCache {
			srv.discMiss = map[string]time.Time{}
		}
		srv.discMiss[assembly] = time.Now()
	}
	srv.mu.Unlock()
	return ss.hashes
}

func (srv *server) segsFor(assembly string) segset {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if srv.covCache == nil {
		srv.covCache = map[string]segset{}
		srv.segOf = map[string]string{}
	}
	if ss, ok := srv.covCache[assembly]; ok {
		return ss
	}
	ss := segset{hashes: map[string]struct{}{}}
	if p, ok := srv.cur().ManifestPaths[assembly]; ok {
		if m, err := manifest.Read(p); err == nil {
			for _, c := range m.Chromosomes {
				for _, seg := range c.Segments {
					h := strings.TrimPrefix(seg.Hash, "blake3:")
					ss.hashes[h] = struct{}{}
					srv.segOf[h] = assembly
				}
			}
			ss.total = len(ss.hashes)
			sum := NewGenomeSummary(m, ss.total)
			ss.entry = sum.RegistryEntry
			ss.summary = &sum
		}
	}
	srv.covCache[assembly] = ss
	return ss
}

func (srv *server) assemblyOf(path string) string {
	switch {
	case strings.HasPrefix(path, "/deltas/"):
		return strings.TrimPrefix(path, "/deltas/")
	case strings.HasPrefix(path, "/genomes/"):
		rest := strings.TrimPrefix(path, "/genomes/")
		if i := strings.IndexByte(rest, '/'); i >= 0 {
			return rest[:i]
		}
		return rest
	case strings.HasPrefix(path, "/segments/"):
		h := strings.TrimPrefix(strings.TrimPrefix(path, "/segments/"), "blake3:")
		srv.ensureSegIndex()
		srv.mu.Lock()
		defer srv.mu.Unlock()
		return srv.segOf[h]
	}
	return ""
}

func (srv *server) ensureSegIndex() {
	for _, a := range keys(srv.cur().ManifestPaths) {
		srv.segsFor(a)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func isSafePeerURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if strings.Contains(u.Path, "..") {
		return false
	}
	host := u.Hostname()
	if host == "" {
		return false
	}
	if ip := net.ParseIP(host); ip != nil && isBlockedSSRFIP(ip) {
		return false
	}
	return true
}

func isBlockedSSRFIP(ip net.IP) bool {
	return ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified()
}

func safePeerDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		if isBlockedSSRFIP(ip.IP) {
			return nil, fmt.Errorf("blocked peer IP %s", ip.IP)
		}
	}
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	return d.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
}

var httpClient = &http.Client{
	Timeout: 30 * time.Second,
	Transport: &http.Transport{
		Proxy:       http.ProxyFromEnvironment,
		DialContext: safePeerDialContext,
	},
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func readBounded(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("response exceeds %d-byte limit", limit)
	}
	return b, nil
}

func getRemoteBytes(rawURL string) ([]byte, error) {
	resp, err := httpClient.Get(rawURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: status %d", rawURL, resp.StatusCode)
	}
	return readBounded(resp.Body, maxRemoteBody)
}

func getRemoteJSON(url string, v any) error {
	raw, err := getRemoteBytes(url)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	n, err := r.ResponseWriter.Write(b)
	r.bytes += n
	return n, err
}

func humanBytes(b int) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%dB", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f%cB", float64(b)/float64(div), "KMGTPE"[exp])
}
