// Package tracker is the stateless coordination service for the peer network: a
// hash -> [nodes] content index plus node liveness. It knows nothing about genome
// structure (ADR 0003 §3). State is in-memory and rebuilds from node announces, so
// the tracker can restart without durable storage — nodes re-announce on their next
// heartbeat cycle.
package tracker

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/sign"
	"github.com/zeebo/blake3"
)

// DefaultTimeout is how long a node may go without a heartbeat before it is
// considered offline and dropped from peer lists.
const DefaultTimeout = 90 * time.Second

// announceSkew bounds how far an announce/leave timestamp may be from now, to
// reject replayed or clock-skewed signed requests.
const announceSkew = 5 * time.Minute

// CanonicalMessage is the exact byte string a signed announce/leave covers. It
// binds the operation, node identity (its public key), advertised address,
// freshness timestamp, and a digest of the held-hash set, so a captured
// signature can't be replayed as a different op or with a tampered hash list.
// Node and tracker compute it identically.
func CanonicalMessage(op, nodeID, address string, ts int64, hashesDigest string) []byte {
	return []byte(fmt.Sprintf("%s\n%s\n%s\n%d\n%s", op, nodeID, address, ts, hashesDigest))
}

// HashesDigest is a stable blake3 digest over a held-hash set (order-independent),
// length-prefixed so newline characters cannot cause hash-set collisions.
func HashesDigest(hashes []string) string {
	cp := append([]string(nil), hashes...)
	sort.Strings(cp)
	h := blake3.New()
	for _, x := range cp {
		fmt.Fprintf(h, "%d:%s\x00", len(x), x)
	}
	return hex.EncodeToString(h.Sum(nil))
}

type nodeState struct {
	Address    string
	Kind       string
	LastSeen   time.Time
	held       map[string]struct{} // exact hashes this node holds
	bloom      *BloomFilter        // optional compact Bloom filter of held hashes
	bloomCount int                 // reported count inside bloom filter
}

// Registry is the in-memory tracker state.
type Registry struct {
	mu      sync.RWMutex
	nodes   map[string]*nodeState          // node id -> state
	content map[string]map[string]struct{} // hash -> set of node ids
	timeout time.Duration

	// RequireIdentity rejects unsigned announce/leave requests. When false,
	// unsigned requests are accepted (backward compatible) but any request that
	// IS signed is still verified.
	RequireIdentity bool

	// VerifyAnnounce makes the tracker spot-check that an announcing node
	// actually serves a random sample of the hashes it claims, by probing
	// HEAD /segments/{hash} at its advertised address. A node that announces
	// content it does not hold is rejected, so it can't draw fetch traffic it
	// will only 404.
	VerifyAnnounce bool
	verifySample   int
	httpClient     *http.Client
}

// ValidateAddress checks that an announced peer address is a clean http/https
// origin without userinfo, query, fragment, path traversal, or link-local/
// cloud-metadata IPs.
func ValidateAddress(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid address: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("address scheme must be http or https")
	}
	if u.Host == "" || u.Hostname() == "" {
		return fmt.Errorf("address missing host")
	}
	if u.User != nil {
		return fmt.Errorf("address must not include userinfo")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("address must not include query or fragment")
	}
	if strings.Contains(u.Path, "..") {
		return fmt.Errorf("address path must not contain '..'")
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && isBlockedIP(ip) {
		return fmt.Errorf("address IP %s is not allowed", ip)
	}
	return nil
}

func isBlockedIP(ip net.IP) bool {
	return ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified()
}

func safeTrackerDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		if isBlockedIP(ip.IP) {
			return nil, fmt.Errorf("blocked peer IP %s", ip.IP)
		}
	}
	d := &net.Dialer{Timeout: 3 * time.Second}
	return d.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
}

func isValidHash(h string) bool {
	h = strings.TrimPrefix(h, "blake3:")
	if h == "" || len(h) > 128 {
		return false
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func NewRegistry(timeout time.Duration) *Registry {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &Registry{
		nodes:        map[string]*nodeState{},
		content:      map[string]map[string]struct{}{},
		timeout:      timeout,
		verifySample: 3,
		httpClient: &http.Client{
			Timeout: 3 * time.Second,
			Transport: &http.Transport{
				Proxy:       http.ProxyFromEnvironment,
				DialContext: safeTrackerDialContext,
			},
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// verifyHeld probes a random sample of the announced hashes against the node's
// advertised address (HEAD /segments/{hash}); any sampled hash the node does
// not serve fails the announce. Sampling keeps the cost bounded for nodes that
// hold millions of segments.
func (r *Registry) verifyHeld(a announceReq) error {
	addr := strings.TrimRight(a.Address, "/")
	for _, h := range sampleHashes(a.Hashes, r.verifySample) {
		if !isValidHash(h) {
			return fmt.Errorf("invalid announced hash %q", h)
		}
		req, err := http.NewRequest(http.MethodHead, addr+"/segments/"+strings.TrimPrefix(h, "blake3:"), nil)
		if err != nil {
			return err
		}
		resp, err := r.httpClient.Do(req)
		if err != nil {
			return fmt.Errorf("probe %s failed", h)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("node does not serve announced segment %s (status %d)", h, resp.StatusCode)
		}
	}
	return nil
}

// sampleHashes returns up to k distinct hashes chosen at random.
func sampleHashes(hashes []string, k int) []string {
	if len(hashes) <= k {
		return hashes
	}
	perm := rand.Perm(len(hashes))[:k]
	out := make([]string, k)
	for i, j := range perm {
		out[i] = hashes[j]
	}
	return out
}

type announceReq struct {
	NodeID    string        `json:"node_id"`
	Address   string        `json:"address"`
	Kind      string        `json:"kind"`
	Hashes    []string      `json:"hashes"`
	Bloom     *BloomPayload `json:"bloom,omitempty"`
	Timestamp int64         `json:"ts,omitempty"`
	Signature string        `json:"sig,omitempty"` // hex ed25519 sig over CanonicalMessage; NodeID is the public key
}

// verify authenticates a signed request. NodeID is the signer's public key, so
// a valid signature proves the caller owns that identity — no node can announce
// or leave as another. An unsigned request is allowed unless RequireIdentity.
func (r *Registry) verify(op string, a announceReq) error {
	if a.Signature == "" {
		if r.RequireIdentity {
			return fmt.Errorf("unsigned request rejected (tracker requires identity)")
		}
		return nil
	}
	if d := time.Since(time.Unix(a.Timestamp, 0)); d > announceSkew || d < -announceSkew {
		return fmt.Errorf("timestamp outside acceptable window")
	}
	sig, err := hex.DecodeString(a.Signature)
	if err != nil {
		return fmt.Errorf("bad signature encoding")
	}
	msg := CanonicalMessage(op, a.NodeID, a.Address, a.Timestamp, AnnounceDigest(a.Hashes, a.Bloom))
	ok, err := sign.Verify(a.NodeID, msg, sig)
	if err != nil {
		return fmt.Errorf("verify identity: %w", err)
	}
	if !ok {
		return fmt.Errorf("signature does not match node identity")
	}
	return nil
}

// announce registers (or refreshes) a node and replaces its held-hash set.
func (r *Registry) announce(a announceReq) {
	r.announceWithBloom(a, nil)
}

// announceWithBloom registers (or refreshes) a node and replaces its held-hash
// set and/or compact Bloom filter.
func (r *Registry) announceWithBloom(a announceReq, bf *BloomFilter) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.removeLocked(a.NodeID) // clear any prior content entries before re-adding
	held := make(map[string]struct{}, len(a.Hashes))
	for _, h := range a.Hashes {
		held[h] = struct{}{}
		if r.content[h] == nil {
			r.content[h] = map[string]struct{}{}
		}
		r.content[h][a.NodeID] = struct{}{}
	}
	bloomCount := 0
	if a.Bloom != nil {
		bloomCount = a.Bloom.Count
	}
	r.nodes[a.NodeID] = &nodeState{
		Address:    a.Address,
		Kind:       a.Kind,
		LastSeen:   time.Now(),
		held:       held,
		bloom:      bf,
		bloomCount: bloomCount,
	}
}

// heartbeat refreshes a node's liveness; returns false if the node is unknown
// (so the caller re-announces).
func (r *Registry) heartbeat(nodeID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	n, ok := r.nodes[nodeID]
	if !ok {
		return false
	}
	n.LastSeen = time.Now()
	return true
}

func (r *Registry) leave(nodeID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.removeLocked(nodeID)
}

// removeLocked deletes a node and all its content-index entries. Caller holds mu.
func (r *Registry) removeLocked(nodeID string) {
	n, ok := r.nodes[nodeID]
	if !ok {
		return
	}
	for h := range n.held {
		if set := r.content[h]; set != nil {
			delete(set, nodeID)
			if len(set) == 0 {
				delete(r.content, h)
			}
		}
	}
	delete(r.nodes, nodeID)
}

// peers returns the addresses of live nodes holding hash (matching either an
// exact announced hash set or a compact Bloom filter).
func (r *Registry) peers(hash string) []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	seen := map[string]struct{}{}
	var out []string
	addAddr := func(addr string) {
		if _, dup := seen[addr]; !dup {
			seen[addr] = struct{}{}
			out = append(out, addr)
		}
	}
	for id := range r.content[hash] {
		if n, ok := r.nodes[id]; ok && time.Since(n.LastSeen) <= r.timeout {
			addAddr(n.Address)
		}
	}
	for _, n := range r.nodes {
		if n.bloom != nil && time.Since(n.LastSeen) <= r.timeout && n.bloom.MayContain(hash) {
			addAddr(n.Address)
		}
	}
	sort.Strings(out)
	return out
}

// MaxBatchHashes bounds one POST /peers request: large enough for any genome in
// a few requests, small enough to keep a lookup cheap.
const MaxBatchHashes = 10000

// BatchPeersRequest is the body of POST /peers.
type BatchPeersRequest struct {
	Hashes []string `json:"hashes"`
}

// BatchPeersResponse answers POST /peers: the live holders of every requested
// hash that has at least one (hashes without holders are omitted), plus how
// many nodes are online, so a client seeing 0 can skip the tracker entirely.
type BatchPeersResponse struct {
	Peers  map[string][]string `json:"peers"`
	Online int                 `json:"online"`
}

// peersMany resolves many hashes under one lock.
func (r *Registry) peersMany(hashes []string) BatchPeersResponse {
	r.mu.RLock()
	defer r.mu.RUnlock()
	resp := BatchPeersResponse{Peers: map[string][]string{}}
	var live, bloomNodes []*nodeState
	liveIDs := map[string]*nodeState{}
	for id, n := range r.nodes {
		if time.Since(n.LastSeen) > r.timeout {
			continue
		}
		live = append(live, n)
		liveIDs[id] = n
		if n.bloom != nil {
			bloomNodes = append(bloomNodes, n)
		}
	}
	resp.Online = len(live)
	if len(live) == 0 {
		return resp
	}
	for _, hash := range hashes {
		if _, done := resp.Peers[hash]; done {
			continue
		}
		seen := map[string]struct{}{}
		var out []string
		for id := range r.content[hash] {
			if n, ok := liveIDs[id]; ok {
				if _, dup := seen[n.Address]; !dup {
					seen[n.Address] = struct{}{}
					out = append(out, n.Address)
				}
			}
		}
		for _, n := range bloomNodes {
			if _, dup := seen[n.Address]; !dup && n.bloom.MayContain(hash) {
				seen[n.Address] = struct{}{}
				out = append(out, n.Address)
			}
		}
		if len(out) > 0 {
			sort.Strings(out)
			resp.Peers[hash] = out
		}
	}
	return resp
}

// NodeView is the public per-node status used by /nodes (and dashboards).
type NodeView struct {
	NodeID     string `json:"node_id"`
	Address    string `json:"address"`
	Kind       string `json:"kind"`
	Held       int    `json:"held"`
	AgeSeconds int    `json:"age_seconds"`
	Online     bool   `json:"online"`
}

func (r *Registry) nodeViews() []NodeView {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]NodeView, 0, len(r.nodes))
	for id, n := range r.nodes {
		age := time.Since(n.LastSeen)
		held := len(n.held)
		if n.bloom != nil && n.bloomCount > held {
			held = n.bloomCount
		}
		out = append(out, NodeView{
			NodeID:     id,
			Address:    n.Address,
			Kind:       n.Kind,
			Held:       held,
			AgeSeconds: int(age.Seconds()),
			Online:     age <= r.timeout,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NodeID < out[j].NodeID })
	return out
}

// GC drops nodes whose heartbeat has timed out. Run periodically.
func (r *Registry) GC() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, n := range r.nodes {
		if time.Since(n.LastSeen) > r.timeout {
			r.removeLocked(id)
		}
	}
}

// Handler builds the tracker HTTP API and starts a background GC loop.
func (r *Registry) Handler() http.Handler {
	go func() {
		t := time.NewTicker(r.timeout / 2)
		for range t.C {
			r.GC()
		}
	}()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /metrics", r.handleMetrics)

	const (
		maxAnnounceBody  = 16 << 20 // 16 MiB (hundreds of thousands of hashes)
		maxSmallPostBody = 64 << 10 // 64 KiB for heartbeat/leave
		maxBatchBody     = 2 << 20  // 2 MiB: MaxBatchHashes hex hashes with JSON overhead
	)

	mux.HandleFunc("POST /announce", func(w http.ResponseWriter, req *http.Request) {
		var a announceReq
		if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, maxAnnounceBody)).Decode(&a); err != nil || a.NodeID == "" || a.Address == "" {
			http.Error(w, "bad announce", http.StatusBadRequest)
			return
		}
		if err := ValidateAddress(a.Address); err != nil {
			http.Error(w, "invalid announce address: "+err.Error(), http.StatusBadRequest)
			return
		}
		bf, err := DecodeBloom(a.Bloom)
		if err != nil {
			http.Error(w, "invalid bloom filter: "+err.Error(), http.StatusBadRequest)
			return
		}
		if err := r.verify("announce", a); err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		if r.VerifyAnnounce && len(a.Hashes) > 0 {
			if err := r.verifyHeld(a); err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
		}
		r.announceWithBloom(a, bf)
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /heartbeat", func(w http.ResponseWriter, req *http.Request) {
		var a announceReq
		if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, maxSmallPostBody)).Decode(&a); err != nil || a.NodeID == "" {
			http.Error(w, "bad heartbeat", http.StatusBadRequest)
			return
		}
		if err := r.verify("heartbeat", a); err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		if !r.heartbeat(a.NodeID) {
			http.Error(w, "unknown node, re-announce", http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /leave", func(w http.ResponseWriter, req *http.Request) {
		var a announceReq
		if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, maxSmallPostBody)).Decode(&a); err != nil || a.NodeID == "" {
			http.Error(w, "bad leave", http.StatusBadRequest)
			return
		}
		if err := r.verify("leave", a); err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		r.leave(a.NodeID)
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("GET /peers/{hash}", func(w http.ResponseWriter, req *http.Request) {
		writeJSON(w, map[string][]string{"peers": r.peers(req.PathValue("hash"))})
	})

	mux.HandleFunc("POST /peers", func(w http.ResponseWriter, req *http.Request) {
		var b BatchPeersRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, maxBatchBody)).Decode(&b); err != nil {
			http.Error(w, "bad peers request", http.StatusBadRequest)
			return
		}
		if len(b.Hashes) > MaxBatchHashes {
			http.Error(w, fmt.Sprintf("too many hashes (max %d per request)", MaxBatchHashes), http.StatusRequestEntityTooLarge)
			return
		}
		for _, h := range b.Hashes {
			if !isValidHash(h) {
				http.Error(w, fmt.Sprintf("invalid hash %q", h), http.StatusBadRequest)
				return
			}
		}
		writeJSON(w, r.peersMany(b.Hashes))
	})

	mux.HandleFunc("GET /nodes", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, r.nodeViews())
	})

	return mux
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}
