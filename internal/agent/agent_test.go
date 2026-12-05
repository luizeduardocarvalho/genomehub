//go:build agent

package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
	"github.com/luizeduardocarvalho/genomehub/internal/vault"
)

type mockKeychain struct {
	mu    sync.Mutex
	items map[string]string
}

func (m *mockKeychain) Get(account string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.items[account]
	if !ok {
		return "", errors.New("not found")
	}
	return v, nil
}

func (m *mockKeychain) Set(account, secret string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.items == nil {
		m.items = map[string]string{}
	}
	m.items[account] = secret
	return nil
}

func (m *mockKeychain) Delete(account string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.items, account)
	return nil
}

func TestReferenceParseFormatAndCrossPublishDigest(t *testing.T) {
	seq1 := []byte("ACGTACGTACGTACGT")
	seq2 := []byte("TTTTGGGGCCCCAAAA")
	h1 := "blake3:" + store.HashBytes(seq1)
	h2 := "blake3:" + store.HashBytes(seq2)

	vm := &vault.VaultManifest{
		Version:  1,
		VaultID:  "moss-2026",
		Assembly: "Sanionia_Run01",
		Format:   vault.FormatFASTA,
		Streams: []vault.VaultStream{
			{Name: "chr1", Length: int64(len(seq1)), Hash: h1},
			{Name: "chr2", Length: int64(len(seq2)), Hash: h2},
		},
	}
	pubM := &manifest.Manifest{
		Version:  1,
		Assembly: "Sanionia_Run01",
		Chromosomes: []manifest.Chromosome{
			{Name: "chr1", Length: len(seq1), Hash: h1},
			{Name: "chr2", Length: len(seq2), Hash: h2},
		},
	}

	vd := VaultDatasetDigest(vm)
	pd := PublicDatasetDigest(pubM)
	if vd != pd {
		t.Fatalf("vault digest %s != public digest %s for identical sequences", vd, pd)
	}

	rawVault := "genomehub:vault/moss-2026/Sanionia_Run01@blake3:" + vd
	ref, err := ParseReference(rawVault)
	if err != nil {
		t.Fatalf("ParseReference(%q): %v", rawVault, err)
	}
	if ref.String() != rawVault {
		t.Fatalf("round-trip got %q, want %q", ref.String(), rawVault)
	}
	if got := ref.DigestOnly().String(); got != "genomehub:vault/moss-2026@blake3:"+vd {
		t.Fatalf("DigestOnly got %q", got)
	}

	digestOnlyRef, err := ParseReference("genomehub:vault/moss-2026@blake3:" + vd)
	if err != nil || digestOnlyRef.Assembly != "" || digestOnlyRef.VaultID != "moss-2026" {
		t.Fatalf("digest-only parse failed: ref=%+v err=%v", digestOnlyRef, err)
	}

	pubRef, err := ParseReference("genomehub:public/Sanionia_Run01@blake3:" + pd)
	if err != nil || pubRef.Kind != RefKindPublic || pubRef.Assembly != "Sanionia_Run01" {
		t.Fatalf("public parse failed: ref=%+v err=%v", pubRef, err)
	}

	for _, bad := range []string{
		"http://example.com",
		"genomehub:vault/moss-2026/Run01",
		"genomehub:vault/moss-2026/Run01@blake3:short",
		"genomehub:vault/../evil/Run01@blake3:" + vd,
		"genomehub:vault/moss-2026/a..b@blake3:" + vd,
		"genomehub:unknown/foo@blake3:" + vd,
	} {
		if _, err := ParseReference(bad); err == nil {
			t.Errorf("expected error for invalid ref %q", bad)
		}
	}
}

func TestKeyManagerUnlockTTLAndKeychain(t *testing.T) {
	dir := t.TempDir()
	privPath := filepath.Join(dir, "researcher.key")
	pubPath := filepath.Join(dir, "researcher.pub")
	id, err := vault.GenerateIdentity("Bench User")
	if err != nil {
		t.Fatal(err)
	}
	if err := vault.SaveIdentityWithPassphrase(privPath, pubPath, id, "s3cr3t-pass"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GENOMEHUB_VAULT_PASSPHRASE", "")

	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	kc := &mockKeychain{}
	km := NewKeyManager(KeyManagerOptions{
		DefaultPath: privPath,
		TTL:         5 * time.Minute,
		UseKeychain: true,
		Keychain:    kc,
		Now:         func() time.Time { return now },
	})

	state, _, _ := km.State("")
	if state != KeyStateLocked {
		t.Fatalf("expected locked state, got %q", state)
	}
	if _, err := km.Get(""); !errors.Is(err, ErrKeyLocked) {
		t.Fatalf("expected ErrKeyLocked, got %v", err)
	}

	// Explicit unlock with TTL.
	if _, err := km.Unlock("", "s3cr3t-pass", 2*time.Minute); err != nil {
		t.Fatalf("Unlock failed: %v", err)
	}
	if st, pub, _ := km.State(""); st != KeyStateUnlocked || pub == nil || pub.Name != "Bench User" {
		t.Fatalf("expected unlocked Bench User, got state=%q pub=%+v", st, pub)
	}

	// Advance past TTL -> locked again.
	now = now.Add(3 * time.Minute)
	if st, _, _ := km.State(""); st != KeyStateLocked {
		t.Fatalf("expected locked after TTL expiry, got %q", st)
	}

	// Enroll in keychain -> unlocks automatically.
	absPath, _ := filepath.Abs(privPath)
	_ = kc.Set(absPath, "s3cr3t-pass")
	if st, _, _ := km.State(""); st != KeyStateUnlocked {
		t.Fatalf("expected unlocked via keychain, got %q", st)
	}
}

func TestLoopbackHardeningAndPairingFlow(t *testing.T) {
	if _, _, err := ValidateLoopbackAddr("0.0.0.0:17444"); err == nil {
		t.Fatal("expected ValidateLoopbackAddr to reject 0.0.0.0")
	}
	if _, _, err := ValidateLoopbackAddr("192.168.1.10:17444"); err == nil {
		t.Fatal("expected ValidateLoopbackAddr to reject LAN IP")
	}

	dir := t.TempDir()
	pairs, err := NewPairStore(filepath.Join(dir, "pairs.json"))
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewRunJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	km := NewKeyManager(KeyManagerOptions{DefaultPath: filepath.Join(dir, "missing.key")})
	jm := NewJobManager("0.8.0-beta.1", 2, journal, func(_ context.Context, _ JobSpec, _ *JobEmitter) (ActionOutcome, error) {
		return ActionOutcome{}, nil
	})
	srv, err := NewServer(ServerConfig{
		ListenAddr:    "127.0.0.1:0",
		Version:       "0.8.0-beta.1",
		Pairs:         pairs,
		Jobs:          jm,
		Journal:       journal,
		Keys:          km,
		VaultRegistry: NewVaultRegistry(filepath.Join(dir, "vaults.json")),
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	u, _ := url.Parse(ts.URL)
	srv.SetPort(u.Port())

	client := ts.Client()

	// 1. DNS rebinding Host rejected.
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/healthz", nil)
	req.Host = "evil.example.com:" + u.Port()
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for non-loopback Host, got %d", resp.StatusCode)
	}

	// 2. Query-string token rejected.
	resp, err = client.Get(ts.URL + "/healthz?token=secret")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for query token, got %d", resp.StatusCode)
	}

	// 3. Unpaired origin blocked on /v1/status and preflight.
	const origin = "https://labflux.example"
	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/v1/status", nil)
	req.Header.Set("Origin", origin)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for unpaired origin, got %d", resp.StatusCode)
	}

	// 4. Start pairing from LabFlux origin.
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/v1/pair/start", strings.NewReader(`{"code":"MOSS-4242"}`))
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var startResp struct {
		PairID      string `json:"pair_id"`
		ApprovalURL string `json:"approval_url"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&startResp)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || startResp.PairID == "" {
		t.Fatalf("pair start failed: status=%d resp=%+v", resp.StatusCode, startResp)
	}
	if resp.Header.Get("Access-Control-Allow-Private-Network") != "true" {
		t.Fatalf("missing PNA header on pair start")
	}

	// 4b. Starting again with the same (origin, code) (e.g. via genomehub://pair)
	// reuses the exact same pending pair_id.
	dupPending, err := pairs.Start(origin, "MOSS-4242")
	if err != nil || dupPending.ID != startResp.PairID {
		t.Fatalf("expected duplicate Start to reuse pair_id %q, got %q (err=%v)", startResp.PairID, dupPending.ID, err)
	}

	// 5. Exchange before approval -> 202 pending.
	exBody, _ := json.Marshal(map[string]string{"pair_id": startResp.PairID, "code": "MOSS-4242"})
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/v1/pair/exchange", bytes.NewReader(exBody))
	req.Header.Set("Origin", origin)
	resp, _ = client.Do(req)
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 pending before approval, got %d", resp.StatusCode)
	}

	// 6. Approval page has strict anti-framing headers.
	resp, err = client.Get(ts.URL + "/pair/approve?id=" + startResp.PairID)
	if err != nil {
		t.Fatal(err)
	}
	htmlBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.Header.Get("X-Frame-Options") != "DENY" || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("missing anti-framing headers on /pair/approve: XFO=%q CSP=%q",
			resp.Header.Get("X-Frame-Options"), resp.Header.Get("Content-Security-Policy"))
	}
	if !strings.Contains(string(htmlBytes), origin) {
		t.Fatalf("approval page did not render requesting origin %q", origin)
	}

	// Approve with wrong code -> 400.
	pending, _ := pairs.GetPending(startResp.PairID)
	badForm := url.Values{"id": {pending.ID}, "csrf": {pending.CSRFToken}, "decision": {"approve"}, "code": {"WRONG"}}
	resp, _ = client.PostForm(ts.URL+"/pair/approve", badForm)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for wrong confirmation code, got %d", resp.StatusCode)
	}

	// Approve with matching code + CSRF -> 200.
	goodForm := url.Values{"id": {pending.ID}, "csrf": {pending.CSRFToken}, "decision": {"approve"}, "code": {"MOSS-4242"}}
	resp, _ = client.PostForm(ts.URL+"/pair/approve", goodForm)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on approval submit, got %d", resp.StatusCode)
	}

	// 7. Exchange now succeeds and returns bearer token.
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/v1/pair/exchange", bytes.NewReader(exBody))
	req.Header.Set("Origin", origin)
	resp, _ = client.Do(req)
	var exResp struct {
		PairID string `json:"pair_id"`
		Token  string `json:"token"`
		Origin string `json:"origin"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&exResp)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || exResp.Token == "" {
		t.Fatalf("exchange failed: status=%d resp=%+v", resp.StatusCode, exResp)
	}

	// 8. Authenticated /v1/status succeeds with matching Origin + token, fails with another Origin.
	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/v1/status", nil)
	req.Header.Set("Origin", origin)
	req.Header.Set("Authorization", "Bearer "+exResp.Token)
	resp, _ = client.Do(req)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on authed /v1/status, got %d", resp.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/v1/status", nil)
	req.Header.Set("Origin", "https://other.example")
	req.Header.Set("Authorization", "Bearer "+exResp.Token)
	resp, _ = client.Do(req)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when using token from different origin, got %d", resp.StatusCode)
	}

	// 9. Revoking invalidates token immediately.
	if n, err := pairs.Revoke(exResp.PairID); err != nil || n != 1 {
		t.Fatalf("Revoke failed: n=%d err=%v", n, err)
	}
	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/v1/status", nil)
	req.Header.Set("Origin", origin)
	req.Header.Set("Authorization", "Bearer "+exResp.Token)
	resp, _ = client.Do(req)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 after revoking pair, got %d", resp.StatusCode)
	}
}

func TestEndToEndVaultActionsSSEAndScopedRunReplay(t *testing.T) {
	ghDir := t.TempDir()
	agentDir := filepath.Join(ghDir, "agent")

	// 1. Create an encrypted vault + member identity and serve it via vault.Server.
	admin, err := vault.GenerateIdentity("PI")
	if err != nil {
		t.Fatal(err)
	}
	member, err := vault.GenerateIdentity("Postdoc")
	if err != nil {
		t.Fatal(err)
	}
	memberKeyPath := filepath.Join(ghDir, "researcher.key")
	memberPubPath := filepath.Join(ghDir, "researcher.pub")
	if err := vault.SaveIdentity(memberKeyPath, memberPubPath, member); err != nil {
		t.Fatal(err)
	}

	vDir := filepath.Join(ghDir, "server-vaults", "moss-2026")
	for _, sub := range []string{vDir, filepath.Join(vDir, "segments"), filepath.Join(vDir, "manifests")} {
		if err := os.MkdirAll(sub, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	roster, kVault, err := vault.InitRoster("moss-2026", "Antarctic Moss Lab", vault.ModePrivate, admin)
	if err != nil {
		t.Fatal(err)
	}
	if err := roster.AddMember(admin, kVault, member.Public(), vault.RoleMember); err != nil {
		t.Fatal(err)
	}
	if err := vault.SaveRoster(filepath.Join(vDir, "vault.json"), roster); err != nil {
		t.Fatal(err)
	}

	vs, err := store.Open(filepath.Join(vDir, "segments"))
	if err != nil {
		t.Fatal(err)
	}
	defer vs.Close()

	seq := []byte("ACGTTGCAAACCGGTTACGTTGCAAACCGGTT")
	blob, cipherHash, segKey, err := vault.SealSegment(kVault, seq)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vs.Put(blob); err != nil {
		t.Fatal(err)
	}
	vm := &vault.VaultManifest{
		Version:    1,
		VaultID:    "moss-2026",
		KeyEpoch:   roster.KeyEpoch,
		Assembly:   "Sanionia_Run01",
		Format:     vault.FormatFASTA,
		TotalBytes: int64(len(seq)),
		CreatedAt:  time.Now().UTC(),
		Streams: []vault.VaultStream{{
			Name:   "chr1",
			Length: int64(len(seq)),
			Hash:   "blake3:" + store.HashBytes(seq),
			Segments: []vault.VaultSegment{{
				Hash:      "blake3:" + cipherHash,
				Key:       base64.StdEncoding.EncodeToString(segKey[:]),
				PlainLen:  len(seq),
				CipherLen: len(blob),
			}},
		}},
	}
	encManifest, err := vault.SealManifest(kVault, vm)
	if err != nil {
		t.Fatal(err)
	}
	opaqueID := vault.OpaqueManifestID(kVault, vm.Assembly)
	if err := os.WriteFile(filepath.Join(vDir, "manifests", opaqueID+".manifest.enc"), encManifest, 0o600); err != nil {
		t.Fatal(err)
	}

	vaultSrv, err := vault.NewServer(vDir, vs)
	if err != nil {
		t.Fatal(err)
	}
	vaultHTTP := httptest.NewServer(vaultSrv.Handler())
	defer vaultHTTP.Close()

	// 2. Configure local vaults.json + fake blastn script + agent server.
	vaultReg := NewVaultRegistry(filepath.Join(ghDir, "vaults.json"))
	if err := vaultReg.Set("moss-2026", VaultConfig{
		ServerURL:    vaultHTTP.URL,
		AdminKey:     admin.Public().SignPub,
		IdentityPath: memberKeyPath,
	}); err != nil {
		t.Fatal(err)
	}

	fakeBlast := filepath.Join(ghDir, "fake-blastn.sh")
	script := "#!/bin/sh\ncat >/dev/null\nprintf 'q1\\tchr1\\t100.0\\t12\\t0\\t0\\t1\\t12\\t1\\t12\\t1e-20\\t24.0\\n'\n"
	if err := os.WriteFile(fakeBlast, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	pairs, err := NewPairStore(filepath.Join(agentDir, "pairs.json"))
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewRunJournal(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	km := NewKeyManager(KeyManagerOptions{DefaultPath: memberKeyPath})
	exec := NewExecutor(ExecutorConfig{
		GenomeHubDir:  ghDir,
		VaultRegistry: vaultReg,
		KeyManager:    km,
		BlastBin:      fakeBlast,
	})
	jm := NewJobManager("0.8.0-beta.1", 2, journal, exec.Run)
	srv, err := NewServer(ServerConfig{
		ListenAddr:    "127.0.0.1:0",
		Version:       "0.8.0-beta.1",
		Pairs:         pairs,
		Jobs:          jm,
		Journal:       journal,
		Keys:          km,
		VaultRegistry: vaultReg,
	})
	if err != nil {
		t.Fatal(err)
	}
	agentHTTP := httptest.NewServer(srv.Handler())
	defer agentHTTP.Close()
	au, _ := url.Parse(agentHTTP.URL)
	srv.SetPort(au.Port())

	// Pair origin directly via PairStore for action tests.
	const origin = "https://labflux.example"
	pending, _ := pairs.Start(origin, "TEST-1234")
	_, _ = pairs.Approve(pending.ID, "TEST-1234")
	token, _, err := pairs.Exchange(pending.ID, origin, "TEST-1234")
	if err != nil {
		t.Fatal(err)
	}

	runJob := func(scope, action string, params any) (events map[string][]json.RawMessage, rec RunRecord) {
		t.Helper()
		pRaw, _ := json.Marshal(params)
		body, _ := json.Marshal(map[string]any{
			"action": action,
			"scope":  scope,
			"params": json.RawMessage(pRaw),
		})
		req, _ := http.NewRequest(http.MethodPost, agentHTTP.URL+"/v1/jobs", bytes.NewReader(body))
		req.Header.Set("Origin", origin)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := agentHTTP.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var snap JobSnapshot
		_ = json.NewDecoder(resp.Body).Decode(&snap)
		resp.Body.Close()
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("start %s failed: status=%d", action, resp.StatusCode)
		}

		sseReq, _ := http.NewRequest(http.MethodGet, agentHTTP.URL+"/v1/jobs/"+snap.ID+"/events", nil)
		sseReq.Header.Set("Origin", origin)
		sseReq.Header.Set("Authorization", "Bearer "+token)
		sseResp, err := agentHTTP.Client().Do(sseReq)
		if err != nil {
			t.Fatal(err)
		}
		defer sseResp.Body.Close()
		if sseResp.StatusCode != http.StatusOK {
			t.Fatalf("SSE status=%d", sseResp.StatusCode)
		}

		events = map[string][]json.RawMessage{}
		sc := bufio.NewScanner(sseResp.Body)
		var curEvent string
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "event:") {
				curEvent = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			} else if strings.HasPrefix(line, "data:") {
				data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
				events[curEvent] = append(events[curEvent], json.RawMessage(data))
				if curEvent == "run_record" {
					_ = json.Unmarshal([]byte(data), &rec)
				}
			}
		}
		return events, rec
	}

	digest := VaultDatasetDigest(vm)
	namedRef := "genomehub:vault/moss-2026/Sanionia_Run01@blake3:" + digest
	digestOnlyRef := "genomehub:vault/moss-2026@blake3:" + digest

	// A. Verify with named ref under scope "lab-a".
	ev, rec := runJob("lab-a", ActionVerify, VerifyParams{Ref: namedRef})
	if rec.ExitCode != 0 || rec.Version != 1 {
		t.Fatalf("verify failed: rec=%+v events=%v", rec, ev)
	}
	if strings.Contains(rec.Command, vaultHTTP.URL) || strings.Contains(rec.Command, ghDir) {
		t.Fatalf("run record leaked internal URL or local path in command: %q", rec.Command)
	}

	// B. Verify with digest-only ref under scope "lab-b" (assembly name must NOT leak!).
	_, recB := runJob("lab-b", ActionVerify, VerifyParams{Ref: digestOnlyRef})
	if recB.ExitCode != 0 {
		t.Fatalf("digest-only verify failed: %+v", recB)
	}
	if strings.Contains(recB.Command, "Sanionia_Run01") {
		t.Fatalf("digest-only run record leaked assembly name: %q", recB.Command)
	}

	// C. Region extraction on chr1:5-12 -> "TGCAAACC".
	evReg, recReg := runJob("lab-a", ActionRegion, RegionParams{Ref: namedRef, Regions: []string{"chr1:5-12"}})
	if recReg.ExitCode != 0 {
		t.Fatalf("region failed: %+v", recReg)
	}
	var regRes struct {
		FASTA string `json:"fasta"`
	}
	_ = json.Unmarshal(evReg["result"][0], &regRes)
	if !strings.Contains(regRes.FASTA, "TGCAAACC") {
		t.Fatalf("unexpected region FASTA: %q", regRes.FASTA)
	}

	// D. BLAST action with query posted directly to agent.
	evBlast, recBlast := runJob("lab-a", ActionBlast, BlastParams{
		Refs:       []string{namedRef},
		QueryName:  "cold_gene.fa",
		QueryFASTA: ">q1\nACGTTGCAAACC\n",
		Evalue:     "1e-10",
	})
	if recBlast.ExitCode != 0 || len(recBlast.Outputs) != 1 || recBlast.Outputs[0].Name != "hits.tsv" {
		t.Fatalf("blast failed: rec=%+v", recBlast)
	}
	var blastRes struct {
		HitsCount int    `json:"hits_count"`
		TSV       string `json:"tsv"`
	}
	_ = json.Unmarshal(evBlast["result"][0], &blastRes)
	if blastRes.HitsCount != 1 || !strings.Contains(blastRes.TSV, "Sanionia_Run01\tq1\tchr1") {
		t.Fatalf("unexpected blast result: %+v", blastRes)
	}

	// E. Verify scoped run replay isolation: lab-a sees 3 unacked runs, lab-b sees 1.
	listRuns := func(scope string) []RunRecord {
		req, _ := http.NewRequest(http.MethodGet, agentHTTP.URL+"/v1/runs?unacked=true&scope="+scope, nil)
		req.Header.Set("Origin", origin)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := agentHTTP.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out struct {
			Runs []RunRecord `json:"runs"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return out.Runs
	}

	runsA := listRuns("lab-a")
	runsB := listRuns("lab-b")
	if len(runsA) != 3 {
		t.Fatalf("expected 3 unacked runs for lab-a, got %d", len(runsA))
	}
	if len(runsB) != 1 || runsB[0].ID != recB.ID {
		t.Fatalf("expected 1 unacked run (%s) for lab-b, got %+v", recB.ID, runsB)
	}

	// Ack lab-a trying to include lab-b's ID -> lab-b's ID must remain unacked!
	ackBody, _ := json.Marshal(map[string]any{
		"scope": "lab-a",
		"ids":   []string{runsA[0].ID, recB.ID},
	})
	req, _ := http.NewRequest(http.MethodPost, agentHTTP.URL+"/v1/runs/ack", bytes.NewReader(ackBody))
	req.Header.Set("Origin", origin)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, _ := agentHTTP.Client().Do(req)
	resp.Body.Close()
	if len(listRuns("lab-a")) != 2 {
		t.Fatalf("expected 2 unacked runs remaining for lab-a")
	}
	if len(listRuns("lab-b")) != 1 {
		t.Fatalf("lab-a ack must not affect lab-b runs")
	}
}

func TestJobCancellation(t *testing.T) {
	dir := t.TempDir()
	journal, _ := NewRunJournal(dir)
	started := make(chan struct{})
	jm := NewJobManager("0.8.0-beta.1", 1, journal, func(ctx context.Context, _ JobSpec, emit *JobEmitter) (ActionOutcome, error) {
		close(started)
		emit.Log("working...")
		<-ctx.Done()
		return ActionOutcome{Command: "genomehub verify --ref test"}, ctx.Err()
	})

	snap, err := jm.Start(context.Background(), JobSpec{
		Origin: "https://labflux.example",
		Scope:  "lab-1",
		Action: ActionVerify,
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if _, err := jm.Cancel(snap.ID, "https://labflux.example"); err != nil {
		t.Fatal(err)
	}
	j, _ := jm.Get(snap.ID, "https://labflux.example")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if j.snapshot().State == JobStateCancelled {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("job did not transition to cancelled; state=%q", j.snapshot().State)
}

func TestPairStoreExternalCLIRevokeHotReload(t *testing.T) {
	pairsPath := filepath.Join(t.TempDir(), "pairs.json")
	serverStore, err := NewPairStore(pairsPath)
	if err != nil {
		t.Fatal(err)
	}

	pairOrigin := func(ps *PairStore, origin, code string) string {
		p, err := ps.Start(origin, code)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ps.Approve(p.ID, code); err != nil {
			t.Fatal(err)
		}
		tok, _, err := ps.Exchange(p.ID, origin, code)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}

	const originA = "https://lab-a.example"
	const originB = "https://lab-b.example"
	const originC = "https://lab-c.example"

	tokA := pairOrigin(serverStore, originA, "CODE-AAAA")
	tokB := pairOrigin(serverStore, originB, "CODE-BBBB")

	// Simulate `genomehub agent pairs revoke` running in a separate CLI process.
	cliStore, err := NewPairStore(pairsPath)
	if err != nil {
		t.Fatal(err)
	}
	removed, err := cliStore.Revoke(originA)
	if err != nil || removed != 1 {
		t.Fatalf("cli revoke failed: removed=%d err=%v", removed, err)
	}

	// Running agent's PairStore must immediately reject originA without restart.
	if serverStore.IsPairedOrigin(originA) {
		t.Fatal("expected revoked originA to be immediately unpaired in running PairStore")
	}
	if _, ok := serverStore.Verify(originA, tokA); ok {
		t.Fatal("expected revoked tokA to fail Verify immediately")
	}
	if _, ok := serverStore.Verify(originB, tokB); !ok {
		t.Fatal("expected unrevoked tokB to remain valid")
	}

	// Pairing a new origin must not resurrect the externally revoked originA.
	tokC := pairOrigin(serverStore, originC, "CODE-CCCC")
	if _, ok := serverStore.Verify(originC, tokC); !ok {
		t.Fatal("expected new tokC to be valid")
	}
	if _, ok := serverStore.Verify(originA, tokA); ok {
		t.Fatal("revoked originA was resurrected after subsequent Exchange")
	}
}

func TestHostCheckRejectsMissingPortOnNon80(t *testing.T) {
	dir := t.TempDir()
	pairs, _ := NewPairStore(filepath.Join(dir, "pairs.json"))
	journal, _ := NewRunJournal(dir)
	km := NewKeyManager(KeyManagerOptions{DefaultPath: filepath.Join(dir, "missing.key")})
	jm := NewJobManager("0.8.0-beta.1", 1, journal, func(_ context.Context, _ JobSpec, _ *JobEmitter) (ActionOutcome, error) {
		return ActionOutcome{}, nil
	})
	srv, err := NewServer(ServerConfig{
		ListenAddr: "127.0.0.1:17444",
		Version:    "0.8.0-beta.1",
		Pairs:      pairs,
		Jobs:       jm,
		Journal:    journal,
		Keys:       km,
	})
	if err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://localhost/healthz", nil)
	req.Host = "localhost"
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for Host missing non-80 port, got %d", rec.Code)
	}

	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "http://localhost:17444/healthz", nil)
	req2.Host = "localhost:17444"
	srv.Handler().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 for exact loopback Host:port, got %d", rec2.Code)
	}
}

func TestConcurrentVaultCacheSharing(t *testing.T) {
	dir := t.TempDir()
	cachePath := filepath.Join(dir, "vaults", "moss", "cache")
	exec := NewExecutor(ExecutorConfig{GenomeHubDir: dir})

	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			cs, release, err := exec.acquireCache(cachePath, 1<<20)
			if err != nil {
				errs <- err
				return
			}
			defer release()
			if _, err := cs.Put([]byte(strings.Repeat("ACGT", idx+1))); err != nil {
				errs <- err
				return
			}
			time.Sleep(25 * time.Millisecond)
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent cache access failed: %v", err)
	}

	// After all callers release, the store must be closed so another process can open it.
	s, err := store.Open(cachePath)
	if err != nil {
		t.Fatalf("expected cache store to be released and reopenable, got: %v", err)
	}
	_ = s.Close()
}

func TestErrorRedactionNoVaultURLOrLocalPaths(t *testing.T) {
	dir := t.TempDir()
	exec := NewExecutor(ExecutorConfig{
		GenomeHubDir: dir,
		HTTPClient:   &http.Client{Timeout: 500 * time.Millisecond},
	})

	// 1. Public manifest missing must not leak local directory path.
	pubRef := Reference{Kind: RefKindPublic, Assembly: "MissingAsm", Digest: strings.Repeat("a", 64)}
	if _, _, err := exec.openPublicManifest(pubRef); err == nil {
		t.Fatal("expected error for missing public manifest")
	} else if strings.Contains(err.Error(), dir) {
		t.Fatalf("public manifest error leaked local filesystem path %q: %v", dir, err)
	}

	// 2. Unreachable vault server must not leak internal LAN/Tailscale URL.
	id, err := vault.GenerateIdentity("Researcher")
	if err != nil {
		t.Fatal(err)
	}
	const secretVaultURL = "http://127.0.0.1:1"
	vs := &vaultSession{
		client: &http.Client{Timeout: 500 * time.Millisecond},
		base:   secretVaultURL,
		id:     id,
	}
	if _, err := vs.signedGET(context.Background(), "/vault.json"); err == nil {
		t.Fatal("expected unreachable vault error")
	} else if strings.Contains(err.Error(), "127.0.0.1:1") || strings.Contains(err.Error(), secretVaultURL) {
		t.Fatalf("vault transport error leaked internal server URL: %v", err)
	}
}

func TestJobManagerPrunesFinishedJobs(t *testing.T) {
	dir := t.TempDir()
	journal, _ := NewRunJournal(dir)
	jm := NewJobManager("0.8.0-beta.1", 4, journal, func(_ context.Context, _ JobSpec, _ *JobEmitter) (ActionOutcome, error) {
		return ActionOutcome{Command: "genomehub agent status"}, nil
	})

	total := maxRetainedFinishedJobs + 12
	for i := 0; i < total; i++ {
		snap, err := jm.Start(context.Background(), JobSpec{
			Origin: "https://labflux.example",
			Scope:  "lab-1",
			Action: ActionStatus,
		})
		if err != nil {
			t.Fatal(err)
		}
		j, err := jm.Get(snap.ID, "https://labflux.example")
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if j.snapshot().State == JobStateDone {
				break
			}
			time.Sleep(2 * time.Millisecond)
		}
	}

	jm.mu.Lock()
	count := len(jm.jobs)
	jm.mu.Unlock()
	if count > maxRetainedFinishedJobs+1 {
		t.Fatalf("expected JobManager to bound finished jobs to <= %d, got %d", maxRetainedFinishedJobs+1, count)
	}
}
