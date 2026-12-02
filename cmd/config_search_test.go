package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/sign"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

func TestResolveNetworkPrecedence(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GENOMEHUB_SERVER", "")
	t.Setenv("GENOMEHUB_TRACKER", "")
	t.Setenv("GENOMEHUB_VERIFY_KEY", "")

	// 1. No flags, no env, no config -> built-in official network defaults.
	srv, tr, vk := resolveNetwork("", "", "", false)
	if srv != defaultRegistry || tr != defaultTracker || vk != defaultVerifyKey {
		t.Fatalf("built-in defaults = (%q, %q, %q), want (%q, %q, %q)",
			srv, tr, vk, defaultRegistry, defaultTracker, defaultVerifyKey)
	}

	// 2. --no-verify suppresses verify-key even on default server.
	_, _, vk = resolveNetwork("", "", "", true)
	if vk != "" {
		t.Fatalf("--no-verify should clear verify-key, got %q", vk)
	}

	// 3. Explicit custom --server does NOT inherit public tracker or verify-key.
	srv, tr, vk = resolveNetwork("http://127.0.0.1:8080/", "", "", false)
	if srv != "http://127.0.0.1:8080" || tr != "" || vk != "" {
		t.Fatalf("custom server = (%q, %q, %q), want (http://127.0.0.1:8080, \"\", \"\")", srv, tr, vk)
	}

	// 4. Config file overrides built-in defaults.
	if err := configSetCmd.RunE(configSetCmd, []string{"server", "https://lab.example.org/"}); err != nil {
		t.Fatalf("config set server: %v", err)
	}
	if err := configSetCmd.RunE(configSetCmd, []string{"tracker", "https://tr.example.org:9000/"}); err != nil {
		t.Fatalf("config set tracker: %v", err)
	}
	if err := configSetCmd.RunE(configSetCmd, []string{"verify-key", "cafebabe"}); err != nil {
		t.Fatalf("config set verify-key: %v", err)
	}
	srv, tr, vk = resolveNetwork("", "", "", false)
	if srv != "https://lab.example.org" || tr != "https://tr.example.org:9000" || vk != "cafebabe" {
		t.Fatalf("config values = (%q, %q, %q)", srv, tr, vk)
	}

	// 5. Env vars beat config file; "none" disables tracker/verify-key.
	t.Setenv("GENOMEHUB_SERVER", "https://env.example.org")
	t.Setenv("GENOMEHUB_TRACKER", "none")
	t.Setenv("GENOMEHUB_VERIFY_KEY", "none")
	srv, tr, vk = resolveNetwork("", "", "", false)
	if srv != "https://env.example.org" || tr != "" || vk != "" {
		t.Fatalf("env override = (%q, %q, %q)", srv, tr, vk)
	}

	// 6. CLI flags beat env vars.
	srv, tr, vk = resolveNetwork("https://flag.example.org", "https://flag-tr:9000", "deadbeef", false)
	if srv != "https://flag.example.org" || tr != "https://flag-tr:9000" || vk != "deadbeef" {
		t.Fatalf("flag override = (%q, %q, %q)", srv, tr, vk)
	}

	// 7. config unset clears persisted keys.
	if err := configUnsetCmd.RunE(configUnsetCmd, []string{"server"}); err != nil {
		t.Fatalf("config unset server: %v", err)
	}
	if got := loadCLIConfig().Server; got != "" {
		t.Fatalf("server after unset = %q, want empty", got)
	}
	if err := configUnsetCmd.RunE(configUnsetCmd, []string{"bogus"}); err == nil {
		t.Fatal("expected error for unknown unset key")
	}

	// 8. config get & config defaults run cleanly.
	out, err := captureStdout(t, func() error { return configGetCmd.RunE(configGetCmd, nil) })
	if err != nil || !strings.Contains(out, "verify-key: cafebabe") {
		t.Fatalf("config get all = %q (err=%v)", out, err)
	}
	defOut, err := captureStdout(t, func() error {
		configDefaultsCmd.Run(configDefaultsCmd, nil)
		return nil
	})
	if err != nil || !strings.Contains(defOut, "https://env.example.org") {
		t.Fatalf("config defaults = %q (err=%v)", defOut, err)
	}
}

func TestDownloadPositionalAssemblyAndConfigDefaults(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("GENOMEHUB_SERVER", "")
	t.Setenv("GENOMEHUB_TRACKER", "")
	t.Setenv("GENOMEHUB_VERIFY_KEY", "")

	origStore := storeDir
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	t.Cleanup(func() {
		storeDir = origStore
		_ = os.Chdir(origWD)
		downloadServer, downloadTracker, downloadAssembly, downloadOutput = "", "", "", ""
		downloadVerifyKey, downloadNoVerify, downloadParallel = "", false, 8
	})

	// Spin up a signed origin serving assembly "TAIR10".
	signer, err := sign.Generate()
	if err != nil {
		t.Fatalf("sign.Generate: %v", err)
	}
	originStore, err := store.Open(filepath.Join(tmp, "origin-store"))
	if err != nil {
		t.Fatalf("open origin store: %v", err)
	}
	defer originStore.Close()
	seq := []byte("ACGTACGTACGTACGT")
	h, err := originStore.Put(seq)
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	catDir := filepath.Join(tmp, "origin-cat")
	if err := os.MkdirAll(catDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	m := &manifest.Manifest{
		Version:    1,
		Assembly:   "TAIR10",
		Organism:   "Arabidopsis thaliana",
		TotalBases: len(seq),
		Chromosomes: []manifest.Chromosome{{
			Name:     "chr1",
			Length:   len(seq),
			Hash:     "blake3:" + store.HashBytes(seq),
			Segments: []manifest.Segment{{Hash: "blake3:" + h, Length: len(seq)}},
		}},
	}
	mPath := filepath.Join(catDir, "TAIR10.manifest.json")
	if err := m.Write(mPath); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	rawM, _ := os.ReadFile(mPath)
	if err := os.WriteFile(mPath+".sig", signer.Sign(rawM), 0o644); err != nil {
		t.Fatalf("write sig: %v", err)
	}
	cat, _ := httpapi.ScanCatalog(catDir)
	srv := httptest.NewServer(httpapi.NewHandler(originStore, cat, "", "", catDir, "", httpapi.WithSigner(signer)))
	defer srv.Close()

	// Persist server + verify-key in config so zero-flag `download TAIR10` works.
	if err := configSetCmd.RunE(configSetCmd, []string{"server", srv.URL}); err != nil {
		t.Fatalf("set server: %v", err)
	}
	if err := configSetCmd.RunE(configSetCmd, []string{"verify-key", signer.PublicHex()}); err != nil {
		t.Fatalf("set verify-key: %v", err)
	}

	workDir := filepath.Join(tmp, "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatalf("mkdir work: %v", err)
	}
	if err := os.Chdir(workDir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	storeDir = filepath.Join(tmp, "client-store")
	downloadServer, downloadTracker, downloadAssembly, downloadOutput = "", "", "", ""
	downloadVerifyKey, downloadNoVerify, downloadParallel = "", false, 4

	// Missing assembly fails cleanly.
	if err := runDownload(nil, nil); err == nil {
		t.Fatal("expected error when no assembly provided")
	}

	// Unsafe assembly rejected when deriving default output filename.
	if err := runDownload(nil, []string{"../evil"}); err == nil {
		t.Fatal("expected error for unsafe positional assembly")
	}

	// Positional assembly writes TAIR10.fa in cwd using config server + verify-key.
	if err := runDownload(nil, []string{"TAIR10"}); err != nil {
		t.Fatalf("runDownload positional: %v", err)
	}
	chroms, err := fasta.Read(filepath.Join(workDir, "TAIR10.fa"))
	if err != nil || len(chroms) != 1 || string(chroms[0].Sequence) != string(seq) {
		t.Fatalf("downloaded FASTA mismatch: chroms=%+v err=%v", chroms, err)
	}
}

func TestSearchCommandAndStaticMirrorFallback(t *testing.T) {
	t.Cleanup(func() {
		searchServer, searchKind, searchJSON = "", "", false
	})

	entries := []httpapi.RegistryEntry{
		{Assembly: "TAIR10", Organism: "Arabidopsis thaliana", Accession: "GCF_000001735.4", Source: "NCBI RefSeq", Version: 1, Segments: 120, Bases: 119000000, Kind: "manifest"},
		{Assembly: "Ler0", Organism: "Arabidopsis thaliana", Version: 1, Segments: 8, Bases: 118000000, Kind: "delta"},
		{Assembly: "ECOLI", Organism: "Escherichia coli", Version: 2, Segments: 12, Bases: 4600000, Kind: "manifest"},
	}

	// Serve ONLY /registry.json (simulating static Cloudflare R2 mirror where /registry returns 404).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/registry.json" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(entries)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	// 1. All entries table.
	searchServer = srv.URL
	searchKind = ""
	searchJSON = false
	out, err := captureStdout(t, func() error { return runSearch(nil, nil) })
	if err != nil {
		t.Fatalf("runSearch all: %v", err)
	}
	if !strings.Contains(out, "TAIR10") || !strings.Contains(out, "GCF_000001735.4") || !strings.Contains(out, "Ler0") || !strings.Contains(out, "ECOLI") {
		t.Fatalf("missing expected rows:\n%s", out)
	}

	// 1b. Search matches by accession and source.
	outAcc, err := captureStdout(t, func() error { return runSearch(nil, []string{"gcf_000001735"}) })
	if err != nil {
		t.Fatalf("runSearch accession: %v", err)
	}
	if !strings.Contains(outAcc, "TAIR10") || strings.Contains(outAcc, "ECOLI") {
		t.Fatalf("unexpected accession search output:\n%s", outAcc)
	}

	// 2. Substring filter + --kind delta.
	searchKind = "delta"
	outDelta, err := captureStdout(t, func() error { return runSearch(nil, []string{"arabidopsis"}) })
	if err != nil {
		t.Fatalf("runSearch delta: %v", err)
	}
	if !strings.Contains(outDelta, "Ler0") || strings.Contains(outDelta, "TAIR10") || strings.Contains(outDelta, "ECOLI") {
		t.Fatalf("unexpected delta filter output:\n%s", outDelta)
	}

	// 3. --json output.
	searchKind = ""
	searchJSON = true
	outJSON, err := captureStdout(t, func() error { return runSearch(nil, []string{"ecoli"}) })
	if err != nil {
		t.Fatalf("runSearch json: %v", err)
	}
	var decoded []httpapi.RegistryEntry
	if err := json.Unmarshal([]byte(outJSON), &decoded); err != nil {
		t.Fatalf("invalid json output: %v\n%s", err, outJSON)
	}
	if len(decoded) != 1 || decoded[0].Assembly != "ECOLI" {
		t.Fatalf("decoded = %+v, want [ECOLI]", decoded)
	}

	// 4. Invalid --kind returns error.
	searchKind = "invalid"
	if err := runSearch(nil, nil); err == nil {
		t.Fatal("expected error for invalid --kind")
	}
}
