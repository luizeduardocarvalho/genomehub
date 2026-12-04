package httpapi

import (
	"context"
	"fmt"
	"math/rand"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

type ChromCoverage struct {
	Name     string `json:"name"`
	Segments int    `json:"segments"`
	Have     int    `json:"have"`
}

func (srv *server) manifestFor(assembly string) (*manifest.Manifest, error) {
	if p, ok := srv.cur().ManifestPaths[assembly]; ok {
		return manifest.Read(p)
	}
	if srv.registryURL == "" {
		return nil, fmt.Errorf("%s not local and no registry configured", assembly)
	}
	var m manifest.Manifest
	if err := getRemoteJSON(srv.registryURL+"/genomes/"+assembly+"/manifest", &m); err != nil {
		return nil, err
	}
	return &m, nil
}

func (srv *server) chromCoverage(assembly string) ([]ChromCoverage, error) {
	m, err := srv.manifestFor(assembly)
	if err != nil {
		return nil, err
	}
	out := make([]ChromCoverage, 0, len(m.Chromosomes))
	for _, c := range m.Chromosomes {
		have := 0
		for _, seg := range c.Segments {
			if has, _ := srv.store.Has(strings.TrimPrefix(seg.Hash, "blake3:")); has {
				have++
			}
		}
		out = append(out, ChromCoverage{Name: c.Name, Segments: len(c.Segments), Have: have})
	}
	return out, nil
}

func (srv *server) chromHashes(assembly string, chroms []string) (map[string]struct{}, error) {
	m, err := srv.manifestFor(assembly)
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, c := range chroms {
		want[c] = true
	}
	out := map[string]struct{}{}
	for _, c := range m.Chromosomes {
		if len(want) > 0 && !want[c.Name] {
			continue
		}
		for _, seg := range c.Segments {
			out[strings.TrimPrefix(seg.Hash, "blake3:")] = struct{}{}
		}
	}
	return out, nil
}

type DownloadStatus struct {
	Assembly string `json:"assembly"`
	State    string `json:"state"`
	Have     int    `json:"have"`
	Total    int    `json:"total"`
	Bytes    int64  `json:"bytes"`
	Error    string `json:"error,omitempty"`
}

type dlTask struct {
	assembly string
	chroms   []string
	have     atomic.Int64
	bytes    atomic.Int64
	paused   atomic.Bool
	cancel   context.CancelFunc
	done     chan struct{}

	mu     sync.Mutex
	total  int
	state  string
	errMsg string
}

func (t *dlTask) setTotal(n int)    { t.mu.Lock(); t.total = n; t.mu.Unlock() }
func (t *dlTask) setState(s string) { t.mu.Lock(); t.state = s; t.mu.Unlock() }
func (t *dlTask) setErr(e string)   { t.mu.Lock(); t.state, t.errMsg = "error", e; t.mu.Unlock() }

func (t *dlTask) active() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.state == "running" || t.state == "paused"
}

func (t *dlTask) snapshot() DownloadStatus {
	t.mu.Lock()
	defer t.mu.Unlock()
	return DownloadStatus{
		Assembly: t.assembly, State: t.state, Have: int(t.have.Load()),
		Total: t.total, Bytes: t.bytes.Load(), Error: t.errMsg,
	}
}

func (srv *server) downloads() []DownloadStatus {
	srv.dlMu.Lock()
	defer srv.dlMu.Unlock()
	out := make([]DownloadStatus, 0, len(srv.dlTasks))
	for _, t := range srv.dlTasks {
		out = append(out, t.snapshot())
	}
	return out
}

func (srv *server) startDownload(assembly string, chroms []string) error {
	if srv.registryURL == "" {
		return fmt.Errorf("no upstream registry configured")
	}
	srv.dlMu.Lock()
	if srv.dlTasks == nil {
		srv.dlTasks = map[string]*dlTask{}
	}
	if t, ok := srv.dlTasks[assembly]; ok && t.active() {
		srv.dlMu.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	t := &dlTask{assembly: assembly, chroms: chroms, cancel: cancel, done: make(chan struct{}), state: "running"}
	srv.dlTasks[assembly] = t
	srv.dlMu.Unlock()

	go func() {
		defer close(t.done)
		srv.runDownload(ctx, t)
	}()
	return nil
}

func (srv *server) pauseDownload(assembly string)  { srv.flipDownload(assembly, "pause") }
func (srv *server) resumeDownload(assembly string) { srv.flipDownload(assembly, "resume") }
func (srv *server) cancelDownload(assembly string) { srv.flipDownload(assembly, "cancel") }

func (srv *server) cancelAndWaitDownload(assembly string) {
	srv.dlMu.Lock()
	t := srv.dlTasks[assembly]
	srv.dlMu.Unlock()
	if t == nil {
		return
	}
	srv.flipDownload(assembly, "cancel")
	if t.done != nil {
		<-t.done
	}
}

func (srv *server) flipDownload(assembly, op string) {
	srv.dlMu.Lock()
	t := srv.dlTasks[assembly]
	srv.dlMu.Unlock()
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	switch op {
	case "pause":
		if t.state == "running" {
			t.paused.Store(true)
			t.state = "paused"
		}
	case "resume":
		if t.state == "paused" {
			t.paused.Store(false)
			t.state = "running"
		}
	case "cancel":
		t.paused.Store(false)
		t.cancel()
	}
}

func (srv *server) probeDelta(assembly string) bool {
	cur := srv.cur()
	if _, ok := cur.RecipePaths[assembly]; ok {
		return true
	}
	if _, ok := cur.DeltaPaths[assembly]; ok {
		return true
	}
	if srv.registryURL == "" {
		return false
	}
	resp, err := httpClient.Head(srv.registryURL + "/deltas/" + assembly)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func (srv *server) runDeltaDownload(ctx context.Context, t *dlTask) {
	cur := srv.cur()
	_, hasRecipe := cur.RecipePaths[t.assembly]
	_, hasDelta := cur.DeltaPaths[t.assembly]

	var refAssembly string
	if hasRecipe || hasDelta {
		refAssembly = srv.localRefAssembly(t.assembly)
	} else {
		var err error
		refAssembly, err = srv.trackDelta(t.assembly)
		if err != nil {
			t.setErr(err.Error())
			return
		}
	}

	if _, ok := srv.cur().RecipePaths[t.assembly]; !ok {
		t.setTotal(1)
		t.have.Add(1)
		if refAssembly != "" {
			srv.startDownload(refAssembly, nil)
		}
		t.setState("done")
		return
	}

	hashes, err := srv.recipeChunkHashes(t.assembly)
	if err != nil {
		t.setErr(err.Error())
		return
	}
	t.setTotal(len(hashes))

	var missing []string
	for h := range hashes {
		if has, _ := srv.store.Has(h); has {
			t.have.Add(1)
		} else {
			missing = append(missing, h)
		}
	}

	const workers = 8
	ch := make(chan string)
	var wg sync.WaitGroup
	var failOnce sync.Once
	var failErr error
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for h := range ch {
				for t.paused.Load() {
					select {
					case <-ctx.Done():
						return
					case <-time.After(200 * time.Millisecond):
					}
				}
				if ctx.Err() != nil {
					return
				}
				n, err := srv.fetchSegment(h)
				if err != nil {
					failOnce.Do(func() { failErr = err; t.cancel() })
					return
				}
				t.have.Add(1)
				t.bytes.Add(int64(n))
			}
		}()
	}
	for _, h := range missing {
		select {
		case <-ctx.Done():
			goto drain
		case ch <- h:
		}
	}
drain:
	close(ch)
	wg.Wait()

	switch {
	case failErr != nil:
		t.setErr(failErr.Error())
	case ctx.Err() != nil:
		t.setState("cancelled")
	default:
		if refAssembly != "" {
			srv.startDownload(refAssembly, nil)
		}
		t.setState("done")
	}
}

func (srv *server) runDownload(ctx context.Context, t *dlTask) {
	if srv.probeDelta(t.assembly) {
		srv.runDeltaDownload(ctx, t)
		return
	}
	if _, err := srv.trackManifest(t.assembly); err != nil {
		t.setErr(err.Error())
		return
	}
	hashes, err := srv.chromHashes(t.assembly, t.chroms)
	if err != nil {
		t.setErr(err.Error())
		return
	}
	t.setTotal(len(hashes))

	var missing []string
	for h := range hashes {
		if has, _ := srv.store.Has(h); has {
			t.have.Add(1)
		} else {
			missing = append(missing, h)
		}
	}

	const workers = 8
	ch := make(chan string)
	var wg sync.WaitGroup
	var failOnce sync.Once
	var failErr error
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for h := range ch {
				for t.paused.Load() {
					select {
					case <-ctx.Done():
						return
					case <-time.After(200 * time.Millisecond):
					}
				}
				if ctx.Err() != nil {
					return
				}
				n, err := srv.fetchSegment(h)
				if err != nil {
					failOnce.Do(func() { failErr = err; t.cancel() })
					return
				}
				t.have.Add(1)
				t.bytes.Add(int64(n))
			}
		}()
	}
	for _, h := range missing {
		select {
		case <-ctx.Done():
			goto drain
		case ch <- h:
		}
	}
drain:
	close(ch)
	wg.Wait()

	switch {
	case failErr != nil:
		t.setErr(failErr.Error())
	case ctx.Err() != nil:
		t.setState("cancelled")
	default:
		t.setState("done")
	}
}

func (srv *server) fetchSegment(hash string) (int, error) {
	for _, peer := range srv.trackerPeers(hash) {
		if n, ok := srv.tryFetch(strings.TrimRight(peer, "/")+"/segments/"+hash, hash); ok {
			return n, nil
		}
	}
	if srv.registryURL != "" {
		if n, ok := srv.tryFetch(srv.registryURL+"/segments/"+hash, hash); ok {
			return n, nil
		}
	}
	return 0, fmt.Errorf("segment %s: no source", hash)
}

func (srv *server) tryFetch(url, hash string) (int, bool) {
	resp, err := httpClient.Get(url)
	if err != nil {
		return 0, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, false
	}
	body, err := readBounded(resp.Body, maxUpload)
	if err != nil || store.HashBytes(body) != hash {
		return 0, false
	}
	if _, err := srv.store.Put(body); err != nil {
		return 0, false
	}
	return len(body), true
}

func (srv *server) trackerPeers(hash string) []string {
	if srv.trackerURL == "" {
		return nil
	}
	var resp struct {
		Peers []string `json:"peers"`
	}
	if err := getRemoteJSON(srv.trackerURL+"/peers/"+hash, &resp); err != nil {
		return nil
	}
	peers := resp.Peers[:0]
	for _, p := range resp.Peers {
		if isSafePeerURL(p) {
			peers = append(peers, p)
		}
	}
	rand.Shuffle(len(peers), func(i, j int) { peers[i], peers[j] = peers[j], peers[i] })
	return peers
}
