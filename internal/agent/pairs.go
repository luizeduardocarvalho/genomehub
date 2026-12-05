//go:build agent

package agent

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zeebo/blake3"
)

const (
	pairChallengeTTL = 5 * time.Minute
	pairStatusWait   = "pending"
	pairStatusOK     = "approved"
	pairStatusDenied = "denied"
)

var (
	ErrPairNotFound = errors.New("pairing request not found or expired")
	ErrPairPending  = errors.New("pairing request is still awaiting user approval")
	ErrPairDenied   = errors.New("pairing request was denied by user")
	ErrPairMismatch = errors.New("pairing origin or code mismatch")
)

type PairRecord struct {
	ID         string     `json:"id"`
	Origin     string     `json:"origin"`
	TokenHash  string     `json:"token_hash"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

type pairsFile struct {
	Version int          `json:"version"`
	Pairs   []PairRecord `json:"pairs"`
}

type PendingPair struct {
	ID        string    `json:"id"`
	Origin    string    `json:"origin"`
	Code      string    `json:"code"`
	CSRFToken string    `json:"-"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// PairStore manages persisted paired origins (~/.genomehub/agent/pairs.json)
// and short-lived in-memory pairing challenges.
type PairStore struct {
	path string
	now  func() time.Time

	mu       sync.Mutex
	pairs    map[string]PairRecord  // keyed by ID
	pending  map[string]PendingPair // keyed by ID
	lastInfo os.FileInfo            // last stat of ps.path to detect external CLI updates (e.g. revoke)
	hasFile  bool
}

func NewPairStore(path string) (*PairStore, error) {
	ps := &PairStore{
		path:    path,
		now:     time.Now,
		pairs:   map[string]PairRecord{},
		pending: map[string]PendingPair{},
	}
	if err := ps.load(); err != nil {
		return nil, err
	}
	return ps, nil
}

func DefaultPairsPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".genomehub", "agent", "pairs.json")
}

// NormalizeOrigin validates and canonicalizes a browser Origin header
// (scheme + host[:port], lowercase, no path/query/fragment).
func NormalizeOrigin(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "null" {
		return "", fmt.Errorf("missing or null origin")
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("invalid origin %q: %w", raw, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", fmt.Errorf("unsupported origin scheme %q", u.Scheme)
	}
	if u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("origin %q must contain only scheme and host[:port]", raw)
	}
	return scheme + "://" + strings.ToLower(u.Host), nil
}

func (ps *PairStore) load() error {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return ps.reloadFromDiskLocked()
}

func (ps *PairStore) reloadFromDiskLocked() error {
	fi, err := os.Stat(ps.path)
	if err != nil {
		if os.IsNotExist(err) {
			clear(ps.pairs)
			ps.lastInfo = nil
			ps.hasFile = false
			return nil
		}
		return fmt.Errorf("stat pairs store: %w", err)
	}
	raw, err := os.ReadFile(ps.path)
	if err != nil {
		if os.IsNotExist(err) {
			clear(ps.pairs)
			ps.lastInfo = nil
			ps.hasFile = false
			return nil
		}
		return fmt.Errorf("read pairs store: %w", err)
	}
	var f pairsFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return fmt.Errorf("parse pairs store %s: %w", ps.path, err)
	}
	next := make(map[string]PairRecord, len(f.Pairs))
	for _, p := range f.Pairs {
		next[p.ID] = p
	}
	ps.pairs = next
	ps.lastInfo = fi
	ps.hasFile = true
	return nil
}

// syncFromDiskLocked reloads pairs.json if an external process (such as
// `genomehub agent pairs revoke`) modified or removed it since our last read/write.
func (ps *PairStore) syncFromDiskLocked() {
	fi, err := os.Stat(ps.path)
	if err != nil {
		if os.IsNotExist(err) && ps.hasFile {
			clear(ps.pairs)
			ps.lastInfo = nil
			ps.hasFile = false
		}
		return
	}
	if ps.hasFile && ps.lastInfo != nil &&
		os.SameFile(fi, ps.lastInfo) &&
		fi.ModTime().Equal(ps.lastInfo.ModTime()) &&
		fi.Size() == ps.lastInfo.Size() {
		return
	}
	_ = ps.reloadFromDiskLocked()
}

func (ps *PairStore) saveLocked() error {
	list := make([]PairRecord, 0, len(ps.pairs))
	for _, p := range ps.pairs {
		list = append(list, p)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].CreatedAt.Before(list[j].CreatedAt) })
	if err := writeJSONAtomic(ps.path, pairsFile{Version: 1, Pairs: list}, 0o600); err != nil {
		return err
	}
	if fi, err := os.Stat(ps.path); err == nil {
		ps.lastInfo = fi
		ps.hasFile = true
	}
	return nil
}

func (ps *PairStore) prunePendingLocked(now time.Time) {
	for id, p := range ps.pending {
		if now.After(p.ExpiresAt) {
			delete(ps.pending, id)
		}
	}
}

// Start registers a short-lived pairing challenge for origin + human-verifiable code.
func (ps *PairStore) Start(rawOrigin, code string) (PendingPair, error) {
	origin, err := NormalizeOrigin(rawOrigin)
	if err != nil {
		return PendingPair{}, err
	}
	code = strings.TrimSpace(code)
	if len(code) < 4 || len(code) > 64 {
		return PendingPair{}, fmt.Errorf("pairing code must be 4-64 characters")
	}

	ps.mu.Lock()
	defer ps.mu.Unlock()
	now := ps.now().UTC()
	ps.prunePendingLocked(now)

	// Reuse an existing non-expired challenge for the same (origin, code) so
	// both browser-initiated /v1/pair/start and genomehub://pair handoff share
	// the same pending ID.
	for _, existing := range ps.pending {
		if existing.Origin == origin && subtle.ConstantTimeCompare([]byte(existing.Code), []byte(code)) == 1 {
			return existing, nil
		}
	}

	p := PendingPair{
		ID:        randomHex(12),
		Origin:    origin,
		Code:      code,
		CSRFToken: randomHex(16),
		Status:    pairStatusWait,
		CreatedAt: now,
		ExpiresAt: now.Add(pairChallengeTTL),
	}
	ps.pending[p.ID] = p
	return p, nil
}

func (ps *PairStore) GetPending(id string) (PendingPair, error) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	now := ps.now().UTC()
	ps.prunePendingLocked(now)
	p, ok := ps.pending[id]
	if !ok {
		return PendingPair{}, ErrPairNotFound
	}
	return p, nil
}

// Approve marks a pending challenge approved after the user confirms the code.
func (ps *PairStore) Approve(id, confirmCode string) (PendingPair, error) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	now := ps.now().UTC()
	ps.prunePendingLocked(now)
	p, ok := ps.pending[id]
	if !ok {
		return PendingPair{}, ErrPairNotFound
	}
	if subtle.ConstantTimeCompare([]byte(strings.TrimSpace(confirmCode)), []byte(p.Code)) != 1 {
		return PendingPair{}, ErrPairMismatch
	}
	p.Status = pairStatusOK
	ps.pending[id] = p
	return p, nil
}

func (ps *PairStore) Deny(id string) error {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	now := ps.now().UTC()
	ps.prunePendingLocked(now)
	p, ok := ps.pending[id]
	if !ok {
		return ErrPairNotFound
	}
	p.Status = pairStatusDenied
	ps.pending[id] = p
	return nil
}

// Exchange consumes an approved pairing challenge and mints a persisted bearer
// token bound to that exact origin.
func (ps *PairStore) Exchange(id, rawOrigin, code string) (token string, rec PairRecord, err error) {
	origin, err := NormalizeOrigin(rawOrigin)
	if err != nil {
		return "", PairRecord{}, err
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	now := ps.now().UTC()
	ps.prunePendingLocked(now)

	var (
		p  PendingPair
		ok bool
	)
	if strings.TrimSpace(id) != "" {
		p, ok = ps.pending[id]
		if !ok {
			return "", PairRecord{}, ErrPairNotFound
		}
		if p.Origin != origin || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(code)), []byte(p.Code)) != 1 {
			return "", PairRecord{}, ErrPairMismatch
		}
	} else {
		trimmedCode := strings.TrimSpace(code)
		for _, cand := range ps.pending {
			if cand.Origin == origin && subtle.ConstantTimeCompare([]byte(trimmedCode), []byte(cand.Code)) == 1 {
				p = cand
				ok = true
				break
			}
		}
		if !ok {
			return "", PairRecord{}, ErrPairNotFound
		}
	}
	switch p.Status {
	case pairStatusWait:
		return "", PairRecord{}, ErrPairPending
	case pairStatusDenied:
		delete(ps.pending, p.ID)
		return "", PairRecord{}, ErrPairDenied
	case pairStatusOK:
		delete(ps.pending, p.ID)
	default:
		return "", PairRecord{}, ErrPairNotFound
	}

	ps.syncFromDiskLocked()
	rawToken := "gha_" + randomBase64URL(32)
	rec = PairRecord{
		ID:        randomHex(8),
		Origin:    origin,
		TokenHash: hashToken(rawToken),
		CreatedAt: now,
	}
	ps.pairs[rec.ID] = rec
	if err := ps.saveLocked(); err != nil {
		delete(ps.pairs, rec.ID)
		return "", PairRecord{}, err
	}
	return rawToken, rec, nil
}

// Verify checks that rawToken matches a stored token bound to rawOrigin.
func (ps *PairStore) Verify(rawOrigin, rawToken string) (PairRecord, bool) {
	origin, err := NormalizeOrigin(rawOrigin)
	if err != nil || strings.TrimSpace(rawToken) == "" {
		return PairRecord{}, false
	}
	wantHash := hashToken(strings.TrimSpace(rawToken))

	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.syncFromDiskLocked()
	for id, rec := range ps.pairs {
		if rec.Origin != origin {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(rec.TokenHash), []byte(wantHash)) == 1 {
			now := ps.now().UTC()
			rec.LastUsedAt = &now
			ps.pairs[id] = rec
			return rec, true
		}
	}
	return PairRecord{}, false
}

// IsPairedOrigin reports whether rawOrigin has at least one active token.
func (ps *PairStore) IsPairedOrigin(rawOrigin string) bool {
	origin, err := NormalizeOrigin(rawOrigin)
	if err != nil {
		return false
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.syncFromDiskLocked()
	for _, rec := range ps.pairs {
		if rec.Origin == origin {
			return true
		}
	}
	return false
}

// HasPendingOrigin reports whether rawOrigin has an active pairing challenge.
func (ps *PairStore) HasPendingOrigin(rawOrigin string) bool {
	origin, err := NormalizeOrigin(rawOrigin)
	if err != nil {
		return false
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.prunePendingLocked(ps.now().UTC())
	for _, p := range ps.pending {
		if p.Origin == origin {
			return true
		}
	}
	return false
}

func (ps *PairStore) List() []PairRecord {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.syncFromDiskLocked()
	out := make([]PairRecord, 0, len(ps.pairs))
	for _, p := range ps.pairs {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// Revoke removes pairs matching either an exact pair ID or a normalized origin.
func (ps *PairStore) Revoke(target string) (int, error) {
	target = strings.TrimSpace(target)
	normOrigin, _ := NormalizeOrigin(target)

	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.syncFromDiskLocked()
	removed := 0
	for id, rec := range ps.pairs {
		if id == target || (normOrigin != "" && rec.Origin == normOrigin) {
			delete(ps.pairs, id)
			removed++
		}
	}
	if removed == 0 {
		return 0, nil
	}
	if err := ps.saveLocked(); err != nil {
		return 0, err
	}
	return removed, nil
}

func hashToken(token string) string {
	sum := blake3.Sum256([]byte("gh-agent-token-v1\x00" + token))
	return hex.EncodeToString(sum[:])
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func randomBase64URL(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
