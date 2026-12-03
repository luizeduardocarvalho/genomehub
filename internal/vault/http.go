package vault

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

const (
	HeaderMember    = "X-GH-Member"
	HeaderTimestamp = "X-GH-Timestamp"
	HeaderSignature = "X-GH-Signature"

	httpAuthSkew = 5 * time.Minute
)

// VaultStatus is the strictly opaque status payload exposed by GET /status on
// a vault server. Even in relay mode it never reveals assembly names, species,
// or plaintext DNA.
type VaultStatus struct {
	VaultID           string `json:"vault_id"`
	Mode              string `json:"mode"`
	KeyEpoch          int    `json:"key_epoch"`
	Members           int    `json:"members"`
	OpaqueDatasets    int    `json:"opaque_datasets"`
	EncryptedSegments int    `json:"encrypted_segments"`
	EncryptedBytes    int64  `json:"encrypted_bytes"`
	Label             string `json:"label"` // always "🔒 opaque"
}

func canonicalHTTPAuth(method, path string, ts int64) []byte {
	return []byte(fmt.Sprintf("gh-vault-http-v1\n%s\n%s\n%d", strings.ToUpper(method), path, ts))
}

// SignRequest attaches Ed25519 member authentication headers to req.
func SignRequest(req *http.Request, id *Identity) {
	if id == nil {
		return
	}
	ts := time.Now().Unix()
	msg := canonicalHTTPAuth(req.Method, req.URL.Path, ts)
	sig := ed25519.Sign(id.SignPriv, msg)
	req.Header.Set(HeaderMember, id.Public().SignPub)
	req.Header.Set(HeaderTimestamp, strconv.FormatInt(ts, 10))
	req.Header.Set(HeaderSignature, hex.EncodeToString(sig))
}

// VerifyRequest authenticates an incoming HTTP request against the vault's
// signed roster. Rejects missing headers, clock skew > 5m, non-members, or bad signatures.
func VerifyRequest(r *Roster, req *http.Request, now time.Time) (*Member, error) {
	memberPub := strings.TrimSpace(req.Header.Get(HeaderMember))
	tsStr := strings.TrimSpace(req.Header.Get(HeaderTimestamp))
	sigHex := strings.TrimSpace(req.Header.Get(HeaderSignature))
	if memberPub == "" || tsStr == "" || sigHex == "" {
		return nil, fmt.Errorf("missing member authentication headers")
	}
	ts, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("invalid timestamp header")
	}
	skew := now.Sub(time.Unix(ts, 0))
	if skew > httpAuthSkew || skew < -httpAuthSkew {
		return nil, fmt.Errorf("request timestamp outside acceptable window")
	}
	var found *Member
	for i := range r.Members {
		if r.Members[i].SignPub == memberPub {
			found = &r.Members[i]
			break
		}
	}
	if found == nil {
		return nil, fmt.Errorf("identity %s is not a member of vault %q", memberPub[:min(12, len(memberPub))], r.VaultID)
	}
	pubBytes, err := hex.DecodeString(found.SignPub)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("invalid member public key")
	}
	sigBytes, err := hex.DecodeString(sigHex)
	if err != nil {
		return nil, fmt.Errorf("invalid signature encoding")
	}
	msg := canonicalHTTPAuth(req.Method, req.URL.Path, ts)
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), msg, sigBytes) {
		return nil, fmt.Errorf("member signature verification failed")
	}
	return found, nil
}

// Server serves an isolated vault directory over HTTP. In ModePrivate (default),
// every route except /healthz requires a valid Ed25519 member signature.
type Server struct {
	vDir  string
	store *store.Store
	now   func() time.Time
}

// NewServer constructs a vault HTTP server for vDir and its isolated segment store.
func NewServer(vDir string, vs *store.Store) (*Server, error) {
	if _, err := LoadRoster(filepath.Join(vDir, "vault.json")); err != nil {
		return nil, err
	}
	return &Server{
		vDir:  vDir,
		store: vs,
		now:   time.Now,
	}, nil
}

// Handler returns the HTTP handler for this vault.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /status", s.withAuth(s.handleStatus))
	mux.HandleFunc("GET /vault.json", s.withAuth(s.handleRoster))
	mux.HandleFunc("GET /manifests", s.withAuth(s.handleListManifests))
	mux.HandleFunc("GET /manifests/{opaqueID}", s.withAuth(s.handleGetManifest))
	mux.HandleFunc("GET /segments/{hash}", s.withAuth(s.handleGetSegment))
	return mux
}

func (s *Server) withAuth(next func(http.ResponseWriter, *http.Request, *Roster)) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		// Reload roster on each request so member revocations take effect immediately!
		r, err := LoadRoster(filepath.Join(s.vDir, "vault.json"))
		if err != nil {
			http.Error(w, "vault roster unavailable", http.StatusInternalServerError)
			return
		}
		if r.Mode != ModeRelay {
			if _, err := VerifyRequest(r, req, s.now()); err != nil {
				http.Error(w, "unauthorized: "+err.Error(), http.StatusUnauthorized)
				return
			}
		}
		next(w, req, r)
	}
}

func (s *Server) handleStatus(w http.ResponseWriter, _ *http.Request, r *Roster) {
	mFiles, _ := filepath.Glob(filepath.Join(s.vDir, "manifests", "*.manifest.enc"))
	hashes, _ := s.store.ListHashes()
	var totalBytes int64
	for _, h := range hashes {
		if b, err := s.store.Get(h); err == nil {
			totalBytes += int64(len(b))
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(VaultStatus{
		VaultID:           r.VaultID,
		Mode:              r.Mode,
		KeyEpoch:          r.KeyEpoch,
		Members:           len(r.Members),
		OpaqueDatasets:    len(mFiles),
		EncryptedSegments: len(hashes),
		EncryptedBytes:    totalBytes,
		Label:             "🔒 opaque",
	})
}

func (s *Server) handleRoster(w http.ResponseWriter, _ *http.Request, _ *Roster) {
	raw, err := os.ReadFile(filepath.Join(s.vDir, "vault.json"))
	if err != nil {
		http.Error(w, "roster not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(raw)
}

func (s *Server) handleListManifests(w http.ResponseWriter, _ *http.Request, _ *Roster) {
	mFiles, _ := filepath.Glob(filepath.Join(s.vDir, "manifests", "*.manifest.enc"))
	ids := make([]string, 0, len(mFiles))
	for _, f := range mFiles {
		ids = append(ids, strings.TrimSuffix(filepath.Base(f), ".manifest.enc"))
	}
	sort.Strings(ids)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string][]string{"manifests": ids})
}

func isHexID(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func (s *Server) handleGetManifest(w http.ResponseWriter, req *http.Request, _ *Roster) {
	id := req.PathValue("opaqueID")
	if !isHexID(id) {
		http.Error(w, "invalid manifest id", http.StatusBadRequest)
		return
	}
	raw, err := os.ReadFile(filepath.Join(s.vDir, "manifests", id+".manifest.enc"))
	if err != nil {
		http.Error(w, "manifest not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(raw)
}

func (s *Server) handleGetSegment(w http.ResponseWriter, req *http.Request, _ *Roster) {
	hash := strings.TrimPrefix(req.PathValue("hash"), "blake3:")
	if !isHexID(hash) {
		http.Error(w, "invalid segment hash", http.StatusBadRequest)
		return
	}
	data, err := s.store.Get(hash)
	if err != nil {
		http.Error(w, "segment not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "private, immutable")
	_, _ = w.Write(data)
}
