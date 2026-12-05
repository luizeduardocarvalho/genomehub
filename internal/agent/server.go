//go:build agent

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	AgentAPIVersion      = 1
	DefaultListenAddr    = "127.0.0.1:17444"
	maxControlBodyBytes  = 64 << 10 // 64 KiB
	maxJobBodyBytes      = 8 << 20  // 8 MiB (allows up to 4 MiB BLAST query FASTA + JSON overhead)
	sseHeartbeatInterval = 15 * time.Second
)

type ServerConfig struct {
	ListenAddr    string
	Version       string
	Pairs         *PairStore
	Jobs          *JobManager
	Journal       *RunJournal
	Keys          *KeyManager
	VaultRegistry *VaultRegistry
}

// Server exposes the loopback-only HTTP + SSE API for LabFlux (ADR 0008).
type Server struct {
	cfg     ServerConfig
	port    string
	handler http.Handler
}

// ValidateLoopbackAddr enforces that the agent listens strictly on 127.0.0.1
// (never 0.0.0.0, ::, or a routable LAN interface).
func ValidateLoopbackAddr(addr string) (host, port string, err error) {
	h, p, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return "", "", fmt.Errorf("invalid listen address %q: %w", addr, err)
	}
	ip := net.ParseIP(h)
	if ip == nil || !ip.IsLoopback() {
		return "", "", fmt.Errorf("agent refuses to bind non-loopback address %q (use 127.0.0.1:<port>)", addr)
	}
	if p != "0" {
		pn, perr := strconv.Atoi(p)
		if perr != nil || pn < 1 || pn > 65535 {
			return "", "", fmt.Errorf("invalid port %q", p)
		}
	}
	return h, p, nil
}

func NewServer(cfg ServerConfig) (*Server, error) {
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = DefaultListenAddr
	}
	_, port, err := ValidateLoopbackAddr(cfg.ListenAddr)
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg:  cfg,
		port: port,
	}
	s.handler = s.buildHandler()
	return s, nil
}

// SetPort updates the expected Host port when bound to an ephemeral :0 port in tests.
func (s *Server) SetPort(port string) {
	s.port = port
}

func (s *Server) Handler() http.Handler {
	return s.handler
}

func (s *Server) buildHandler() http.Handler {
	mux := http.NewServeMux()

	// Reachability probe (returns no secrets, no vault list, no user identity).
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("OPTIONS /healthz", s.handlePreflightPublic)

	// Pairing endpoints.
	mux.HandleFunc("POST /v1/pair/start", s.handlePairStart)
	mux.HandleFunc("OPTIONS /v1/pair/start", s.handlePreflightPublic)
	mux.HandleFunc("POST /v1/pair/exchange", s.handlePairExchange)
	mux.HandleFunc("OPTIONS /v1/pair/exchange", s.handlePreflightPair)

	// Local loopback-only non-framed user approval page.
	mux.HandleFunc("GET /pair/approve", s.handlePairApprovePage)
	mux.HandleFunc("POST /pair/approve", s.handlePairApproveSubmit)

	// Authenticated API (requires matching paired Origin + Authorization: Bearer).
	mux.HandleFunc("OPTIONS /v1/status", s.handlePreflightAuthed)
	mux.HandleFunc("GET /v1/status", s.withAuth(s.handleStatus))

	mux.HandleFunc("OPTIONS /v1/jobs", s.handlePreflightAuthed)
	mux.HandleFunc("POST /v1/jobs", s.withAuth(s.handleStartJob))

	mux.HandleFunc("OPTIONS /v1/jobs/{id}/events", s.handlePreflightAuthed)
	mux.HandleFunc("GET /v1/jobs/{id}/events", s.withAuth(s.handleJobEvents))

	mux.HandleFunc("OPTIONS /v1/jobs/{id}", s.handlePreflightAuthed)
	mux.HandleFunc("DELETE /v1/jobs/{id}", s.withAuth(s.handleCancelJob))

	mux.HandleFunc("OPTIONS /v1/runs", s.handlePreflightAuthed)
	mux.HandleFunc("GET /v1/runs", s.withAuth(s.handleListRuns))

	mux.HandleFunc("OPTIONS /v1/runs/ack", s.handlePreflightAuthed)
	mux.HandleFunc("POST /v1/runs/ack", s.withAuth(s.handleAckRuns))

	return s.withHostCheck(mux)
}

// withHostCheck blocks DNS rebinding by requiring Host to be strictly
// 127.0.0.1[:port], [::1][:port], or localhost[:port].
func (s *Server) withHostCheck(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.isAllowedHost(r.Host) {
			slog.Warn("agent rejected non-loopback host", "host", r.Host, "path", r.URL.Path)
			writeError(w, http.StatusForbidden, "invalid_host", "request Host header must be loopback (127.0.0.1 or localhost)")
			return
		}
		// Never accept tokens in query strings.
		q := r.URL.Query()
		if q.Has("token") || q.Has("access_token") || q.Has("authorization") {
			slog.Warn("agent rejected query-string token", "path", r.URL.Path)
			writeError(w, http.StatusBadRequest, "token_in_query_forbidden", "bearer tokens must be sent in the Authorization header, never in URL query parameters")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) isAllowedHost(rawHost string) bool {
	h := strings.TrimSpace(strings.ToLower(rawHost))
	if h == "" {
		return false
	}
	host, port, err := net.SplitHostPort(h)
	if err != nil {
		// Allow host without explicit port only if server port is 80 or ephemeral unset.
		host = strings.Trim(h, "[]")
		port = ""
	}
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return false
	}
	if s.port != "" && s.port != "0" {
		if port == "" {
			return s.port == "80"
		}
		if port != s.port {
			return false
		}
	}
	return true
}

func setCORSHeaders(w http.ResponseWriter, origin string, methods string) {
	if origin != "" {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Add("Vary", "Origin")
	}
	w.Header().Set("Access-Control-Allow-Methods", methods)
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
	w.Header().Set("Access-Control-Max-Age", "300")
	// Required for Chrome's Private Network Access / Local Network Access preflight.
	w.Header().Set("Access-Control-Allow-Private-Network", "true")
}

func (s *Server) handlePreflightPublic(w http.ResponseWriter, r *http.Request) {
	origin, err := NormalizeOrigin(r.Header.Get("Origin"))
	if err != nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	setCORSHeaders(w, origin, "GET, POST, OPTIONS")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePreflightPair(w http.ResponseWriter, r *http.Request) {
	origin, err := NormalizeOrigin(r.Header.Get("Origin"))
	if err != nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if !s.cfg.Pairs.HasPendingOrigin(origin) && !s.cfg.Pairs.IsPairedOrigin(origin) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	setCORSHeaders(w, origin, "POST, OPTIONS")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePreflightAuthed(w http.ResponseWriter, r *http.Request) {
	origin, err := NormalizeOrigin(r.Header.Get("Origin"))
	if err != nil || !s.cfg.Pairs.IsPairedOrigin(origin) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	setCORSHeaders(w, origin, "GET, POST, DELETE, OPTIONS")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) withAuth(next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		origin, err := NormalizeOrigin(r.Header.Get("Origin"))
		if err != nil {
			writeError(w, http.StatusForbidden, "origin_required", "Origin header is required")
			return
		}
		if !s.cfg.Pairs.IsPairedOrigin(origin) {
			slog.Warn("agent rejected unpaired origin", "origin", origin, "path", r.URL.Path)
			writeError(w, http.StatusForbidden, "origin_not_paired", "origin is not paired with this agent")
			return
		}
		setCORSHeaders(w, origin, "GET, POST, DELETE, OPTIONS")

		authz := strings.TrimSpace(r.Header.Get("Authorization"))
		if !strings.HasPrefix(authz, "Bearer ") {
			slog.Warn("agent rejected missing bearer token", "origin", origin, "path", r.URL.Path)
			writeError(w, http.StatusUnauthorized, "unauthorized", "Authorization: Bearer <token> header required")
			return
		}
		token := strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
		if _, ok := s.cfg.Pairs.Verify(origin, token); !ok {
			slog.Warn("agent rejected invalid or revoked bearer token", "origin", origin, "path", r.URL.Path)
			writeError(w, http.StatusUnauthorized, "unauthorized", "invalid or revoked bearer token for origin")
			return
		}
		next(w, r, origin)
	}
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if rawOrigin := r.Header.Get("Origin"); rawOrigin != "" {
		if origin, err := NormalizeOrigin(rawOrigin); err == nil {
			setCORSHeaders(w, origin, "GET, OPTIONS")
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":    "ok",
		"agent_api": AgentAPIVersion,
		"version":   s.cfg.Version,
	})
}

func (s *Server) handlePairStart(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBodyBytes)
	var body struct {
		Origin string `json:"origin,omitempty"`
		Code   string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "invalid request body")
		return
	}

	rawOrigin := strings.TrimSpace(r.Header.Get("Origin"))
	if rawOrigin != "" {
		origin, err := NormalizeOrigin(rawOrigin)
		if err != nil {
			writeError(w, http.StatusForbidden, "invalid_origin", err.Error())
			return
		}
		setCORSHeaders(w, origin, "POST, OPTIONS")
		// Browser callers can only request pairing for their own Origin.
		if body.Origin != "" {
			bodyOrigin, err := NormalizeOrigin(body.Origin)
			if err != nil || bodyOrigin != origin {
				writeError(w, http.StatusForbidden, "origin_mismatch", "request body origin must match Origin header")
				return
			}
		}
		body.Origin = origin
	}

	pending, err := s.cfg.Pairs.Start(body.Origin, body.Code)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_pair_request", err.Error())
		return
	}

	approvalURL := fmt.Sprintf("http://%s/pair/approve?id=%s", r.Host, pending.ID)
	slog.Info("agent pairing requested", "pair_id", pending.ID, "origin", pending.Origin)
	writeJSON(w, http.StatusCreated, map[string]any{
		"pair_id":      pending.ID,
		"origin":       pending.Origin,
		"status":       pending.Status,
		"expires_at":   pending.ExpiresAt,
		"approval_url": approvalURL,
	})
}

func (s *Server) handlePairExchange(w http.ResponseWriter, r *http.Request) {
	origin, err := NormalizeOrigin(r.Header.Get("Origin"))
	if err != nil {
		writeError(w, http.StatusForbidden, "origin_required", "Origin header is required")
		return
	}
	if s.cfg.Pairs.HasPendingOrigin(origin) || s.cfg.Pairs.IsPairedOrigin(origin) {
		setCORSHeaders(w, origin, "POST, OPTIONS")
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxControlBodyBytes)
	var body struct {
		PairID string `json:"pair_id"`
		Code   string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "invalid request body")
		return
	}

	token, rec, err := s.cfg.Pairs.Exchange(body.PairID, origin, body.Code)
	if err != nil {
		switch {
		case errors.Is(err, ErrPairPending):
			writeJSON(w, http.StatusAccepted, map[string]any{"status": "pending"})
		case errors.Is(err, ErrPairDenied):
			writeError(w, http.StatusForbidden, "pair_denied", err.Error())
		case errors.Is(err, ErrPairNotFound):
			writeError(w, http.StatusNotFound, "pair_not_found", err.Error())
		case errors.Is(err, ErrPairMismatch):
			writeError(w, http.StatusForbidden, "pair_mismatch", err.Error())
		default:
			writeError(w, http.StatusInternalServerError, "error", err.Error())
		}
		return
	}

	slog.Info("agent origin paired", "pair_id", rec.ID, "origin", rec.Origin)
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "approved",
		"pair_id": rec.ID,
		"origin":  rec.Origin,
		"token":   token,
	})
}

var pairApproveTmpl = template.Must(template.New("approve").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>Approve GenomeHub Agent Pairing</title>
<style>
  body { font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; max-width: 480px; margin: 48px auto; padding: 0 20px; color: #111; line-height: 1.5; }
  .card { border: 1px solid #d0d7de; border-radius: 10px; padding: 24px; background: #fff; box-shadow: 0 2px 10px rgba(0,0,0,0.05); }
  .origin { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; background: #f6f8fa; padding: 8px 12px; border-radius: 6px; font-weight: 600; word-break: break-all; }
  label { display: block; margin-top: 16px; font-weight: 600; }
  input[type=text] { width: 100%; box-sizing: border-box; padding: 10px; margin-top: 6px; font-family: ui-monospace, monospace; font-size: 16px; border: 1px solid #8c959f; border-radius: 6px; }
  .actions { display: flex; gap: 10px; margin-top: 20px; }
  button { padding: 10px 18px; border-radius: 6px; border: 1px solid transparent; font-size: 14px; font-weight: 600; cursor: pointer; }
  .approve { background: #1f883d; color: #fff; }
  .deny { background: #f6f8fa; color: #cf222e; border-color: #d0d7de; }
  .note { margin-top: 14px; font-size: 13px; color: #57606a; }
  .err { color: #cf222e; font-weight: 600; margin-top: 12px; }
  .ok { color: #1f883d; font-weight: 600; }
</style>
</head>
<body>
<div class="card">
  <h2>Pair local GenomeHub Agent</h2>
  {{if .Done}}
    <p class="{{if .Approved}}ok{{else}}err{{end}}">{{.Message}}</p>
    <p class="note">You can close this tab and return to the application.</p>
  {{else}}
    <p>The following web origin is requesting permission to run read-only typed actions (<code>status</code>, <code>verify</code>, <code>region</code>, <code>blast</code>) on your local GenomeHub agent:</p>
    <div class="origin">{{.Origin}}</div>
    <p class="note">Only approve if you initiated pairing from this origin. Confirm the code shown on that page matches:</p>
    {{if .Error}}<p class="err">{{.Error}}</p>{{end}}
    <form method="POST" action="/pair/approve">
      <input type="hidden" name="id" value="{{.ID}}">
      <input type="hidden" name="csrf" value="{{.CSRF}}">
      <label for="code">Confirmation code</label>
      <input id="code" name="code" type="text" autocomplete="off" placeholder="Enter code shown in LabFlux" required autofocus>
      <div class="actions">
        <button class="approve" type="submit" name="decision" value="approve">Approve origin</button>
        <button class="deny" type="submit" name="decision" value="deny" formnovalidate>Deny</button>
      </div>
    </form>
    <p class="note">Vault admin actions (<code>publish</code>, <code>add-member</code>, <code>remove-member</code>, <code>rekey</code>, <code>seal</code>) are never exposed to browsers. You can revoke access anytime with <code>genomehub agent pairs</code>.</p>
  {{end}}
</div>
</body>
</html>`))

func setNoFrameHeaders(w http.ResponseWriter) {
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
}

func (s *Server) handlePairApprovePage(w http.ResponseWriter, r *http.Request) {
	setNoFrameHeaders(w)
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	p, err := s.cfg.Pairs.GetPending(id)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		_ = pairApproveTmpl.Execute(w, map[string]any{
			"Done":    true,
			"Message": "Pairing request not found or expired.",
		})
		return
	}
	if p.Status != pairStatusWait {
		_ = pairApproveTmpl.Execute(w, map[string]any{
			"Done":     true,
			"Approved": p.Status == pairStatusOK,
			"Message":  fmt.Sprintf("Pairing request for %s is already %s.", p.Origin, p.Status),
		})
		return
	}
	_ = pairApproveTmpl.Execute(w, map[string]any{
		"ID":     p.ID,
		"Origin": p.Origin,
		"CSRF":   p.CSRFToken,
	})
}

func (s *Server) handlePairApproveSubmit(w http.ResponseWriter, r *http.Request) {
	setNoFrameHeaders(w)
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBodyBytes)
	if err := r.ParseForm(); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	id := strings.TrimSpace(r.FormValue("id"))
	csrf := strings.TrimSpace(r.FormValue("csrf"))
	decision := strings.TrimSpace(r.FormValue("decision"))
	code := strings.TrimSpace(r.FormValue("code"))

	p, err := s.cfg.Pairs.GetPending(id)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		_ = pairApproveTmpl.Execute(w, map[string]any{
			"Done":    true,
			"Message": "Pairing request not found or expired.",
		})
		return
	}
	if csrf == "" || csrf != p.CSRFToken {
		w.WriteHeader(http.StatusForbidden)
		_ = pairApproveTmpl.Execute(w, map[string]any{
			"Done":    true,
			"Message": "Invalid approval session token.",
		})
		return
	}
	if decision == "deny" {
		_ = s.cfg.Pairs.Deny(id)
		slog.Info("agent pairing denied by user", "pair_id", id, "origin", p.Origin)
		_ = pairApproveTmpl.Execute(w, map[string]any{
			"Done":     true,
			"Approved": false,
			"Message":  fmt.Sprintf("Denied pairing for %s.", p.Origin),
		})
		return
	}
	if _, err := s.cfg.Pairs.Approve(id, code); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = pairApproveTmpl.Execute(w, map[string]any{
			"ID":     p.ID,
			"Origin": p.Origin,
			"CSRF":   p.CSRFToken,
			"Error":  "Code did not match the code shown in the requesting page.",
		})
		return
	}
	slog.Info("agent pairing approved by user", "pair_id", id, "origin", p.Origin)
	_ = pairApproveTmpl.Execute(w, map[string]any{
		"Done":     true,
		"Approved": true,
		"Message":  fmt.Sprintf("Approved %s. Return to the page to complete pairing.", p.Origin),
	})
}

func (s *Server) handleStatus(w http.ResponseWriter, _ *http.Request, origin string) {
	keyState, pub, expiresAt := s.cfg.Keys.State("")
	vaultIDs := []string{}
	if s.cfg.VaultRegistry != nil {
		if ids, err := s.cfg.VaultRegistry.ListIDs(); err == nil {
			vaultIDs = ids
		}
	}
	resp := map[string]any{
		"agent_api":         AgentAPIVersion,
		"version":           s.cfg.Version,
		"origin":            origin,
		"key_state":         keyState,
		"configured_vaults": vaultIDs,
		"active_jobs":       s.cfg.Jobs.ActiveCount(),
	}
	if pub != nil {
		resp["identity_name"] = pub.Name
		if len(pub.SignPub) >= 12 {
			resp["sign_pub_short"] = pub.SignPub[:12]
		}
	}
	if expiresAt != nil {
		resp["unlock_expires_at"] = expiresAt.Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleStartJob(w http.ResponseWriter, r *http.Request, origin string) {
	r.Body = http.MaxBytesReader(w, r.Body, maxJobBodyBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "request body exceeds maximum allowed size")
		return
	}
	var req struct {
		Action string          `json:"action"`
		Scope  string          `json:"scope"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "invalid job request JSON")
		return
	}
	snap, err := s.cfg.Jobs.Start(context.Background(), JobSpec{
		Origin: origin,
		Scope:  strings.TrimSpace(req.Scope),
		Action: strings.TrimSpace(req.Action),
		Params: req.Params,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, StructuredErrorCode(err), err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, snap)
}

func (s *Server) handleJobEvents(w http.ResponseWriter, r *http.Request, origin string) {
	id := r.PathValue("id")
	j, err := s.cfg.Jobs.Get(id, origin)
	if err != nil {
		writeError(w, http.StatusNotFound, "job_not_found", err.Error())
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming_unsupported", "streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	writeSSE := func(ev JobEvent) error {
		if _, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.Seq, ev.Type, string(ev.Data)); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}

	backlog, ch, closed, unsub := j.subscribe()
	defer unsub()

	for _, ev := range backlog {
		if err := writeSSE(ev); err != nil {
			return
		}
	}
	if closed {
		return
	}

	ticker := time.NewTicker(sseHeartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case ev, open := <-ch:
			if !open {
				return
			}
			if err := writeSSE(ev); err != nil {
				return
			}
		}
	}
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request, origin string) {
	id := r.PathValue("id")
	snap, err := s.cfg.Jobs.Cancel(id, origin)
	if err != nil {
		writeError(w, http.StatusNotFound, "job_not_found", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleListRuns(w http.ResponseWriter, r *http.Request, origin string) {
	scope := strings.TrimSpace(r.URL.Query().Get("scope"))
	unackedOnly := strings.EqualFold(r.URL.Query().Get("unacked"), "true") || r.URL.Query().Get("unacked") == "1"
	runs := s.cfg.Journal.List(origin, scope, unackedOnly)
	writeJSON(w, http.StatusOK, map[string]any{
		"origin": origin,
		"scope":  scope,
		"runs":   runs,
	})
}

func (s *Server) handleAckRuns(w http.ResponseWriter, r *http.Request, origin string) {
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBodyBytes)
	var body struct {
		Scope string   `json:"scope"`
		IDs   []string `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "invalid ack request body")
		return
	}
	n, err := s.cfg.Journal.Ack(origin, strings.TrimSpace(body.Scope), body.IDs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"acknowledged": n})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{
		"code":  code,
		"error": msg,
	})
}
