package cmd

import (
	"math/rand"
	"sort"
	"sync"
	"time"
)

const (
	peerEWMAAlpha          = 0.3
	peerUnmeasuredScoreMs  = 50.0
	peerBaseCooldown       = 5 * time.Second
	peerMaxCooldown        = 60 * time.Second
	peerMaxNotFoundStreak  = 5
	peerNotFoundPenaltyMs  = 25.0
)

type peerStats struct {
	ewmaMs         float64
	samples        int
	consecFailures int
	consec404      int
	cooldownUntil  time.Time
}

// peerHealthTracker scores candidate P2P peers by EWMA latency and recent
// failures/404s so downloads prefer healthy, fast peers and skip degraded ones
// without stalling on Bloom false positives or broken connections.
type peerHealthTracker struct {
	mu    sync.Mutex
	peers map[string]*peerStats
	now   func() time.Time
}

func newPeerHealthTracker() *peerHealthTracker {
	return &peerHealthTracker{
		peers: map[string]*peerStats{},
		now:   time.Now,
	}
}

func (t *peerHealthTracker) getLocked(peer string) *peerStats {
	st, ok := t.peers[peer]
	if !ok {
		st = &peerStats{}
		t.peers[peer] = st
	}
	return st
}

// RecordSuccess updates the peer's EWMA latency and clears any error/404 streak.
func (t *peerHealthTracker) RecordSuccess(peer string, latency time.Duration) {
	ms := float64(latency.Microseconds()) / 1000.0
	if ms < 0.1 {
		ms = 0.1
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.getLocked(peer)
	if st.samples == 0 {
		st.ewmaMs = ms
	} else {
		st.ewmaMs = peerEWMAAlpha*ms + (1-peerEWMAAlpha)*st.ewmaMs
	}
	st.samples++
	st.consecFailures = 0
	st.consec404 = 0
	st.cooldownUntil = time.Time{}
}

// RecordNotFound records a peer 404 (e.g. a Bloom filter false positive). A
// single 404 is expected occasionally under Bloom announces and does not put
// the peer into cooldown; only sustained consecutive 404s trigger a short
// cooldown.
func (t *peerHealthTracker) RecordNotFound(peer string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.getLocked(peer)
	st.consec404++
	if st.consec404 >= peerMaxNotFoundStreak {
		shift := min(st.consec404-peerMaxNotFoundStreak, 3)
		cd := peerBaseCooldown << shift
		if cd > 30*time.Second {
			cd = 30 * time.Second
		}
		st.cooldownUntil = t.now().Add(cd)
	}
}

// RecordFailure records a hard transport error, 5xx response, or hash mismatch
// and places the peer in exponential cooldown so subsequent segments route
// around it immediately.
func (t *peerHealthTracker) RecordFailure(peer string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.getLocked(peer)
	st.consecFailures++
	shift := min(st.consecFailures-1, 4)
	cd := peerBaseCooldown << shift
	if cd > peerMaxCooldown {
		cd = peerMaxCooldown
	}
	st.cooldownUntil = t.now().Add(cd)
}

// RankPeers filters out peers currently in cooldown and returns the remaining
// candidates ordered from healthiest/fastest to slowest, with ties broken
// randomly to spread load across equal peers.
func (t *peerHealthTracker) RankPeers(candidates []string) []string {
	if len(candidates) == 0 {
		return nil
	}
	now := t.now()

	type scored struct {
		peer  string
		score float64
		tie   int
	}

	t.mu.Lock()
	out := make([]scored, 0, len(candidates))
	for _, p := range candidates {
		st, ok := t.peers[p]
		if ok && !st.cooldownUntil.IsZero() && now.Before(st.cooldownUntil) {
			continue // skip degraded peer during cooldown
		}
		sc := peerUnmeasuredScoreMs
		if ok {
			if st.samples > 0 {
				sc = st.ewmaMs
			}
			sc += float64(st.consec404) * peerNotFoundPenaltyMs
		}
		out = append(out, scored{peer: p, score: sc, tie: rand.Int()})
	}
	t.mu.Unlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].score == out[j].score {
			return out[i].tie < out[j].tie
		}
		return out[i].score < out[j].score
	})

	ranked := make([]string, len(out))
	for i, s := range out {
		ranked[i] = s.peer
	}
	return ranked
}
