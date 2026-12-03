package cmd

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
	"github.com/luizeduardocarvalho/genomehub/internal/sign"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

// sigMirror serves REF signed by a fresh key. advertise picks what /pubkey
// returns given that key ("" = 404); sigStatus, when set, answers every
// manifest.sig request with that status instead.
func sigMirror(t *testing.T, advertise func(signerKey string) string, sigStatus int) (srvURL, signerKey string) {
	t.Helper()
	signer, originStore, catDir, _ := buildSignedTestFixture(t)
	cat, err := httpapi.ScanCatalog(catDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := httpapi.SignCatalogManifests(cat, signer); err != nil {
		t.Fatal(err)
	}
	advertised := advertise(signer.PublicHex())
	base := httpapi.NewHandler(originStore, cat, "", "", "", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/pubkey":
			if advertised == "" {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(advertised + "\n"))
		case sigStatus != 0 && strings.HasSuffix(r.URL.Path, "/manifest.sig"):
			w.WriteHeader(sigStatus)
		default:
			base.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, signer.PublicHex()
}

func sigClient(t *testing.T, server string, trusted []string, source string) *downloader {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "client"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	prev := storeDir
	storeDir = filepath.Join(t.TempDir(), "segments")
	t.Cleanup(func() { storeDir = prev })
	return &downloader{server: server, store: st, parallel: 1, verifyPubs: trusted, trustSource: source, quiet: true}
}

func newKey(t *testing.T) string {
	t.Helper()
	s, err := sign.Generate()
	if err != nil {
		t.Fatal(err)
	}
	return s.PublicHex()
}

func wantAll(t *testing.T, err error, wants ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, w := range wants {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("error lacks %q:\n%s", w, err)
		}
	}
}

var ownKey = func(k string) string { return k }

func TestUntrustedSignatureWithBuiltinKeySaysUpdate(t *testing.T) {
	trusted := []string{newKey(t), newKey(t)}
	srv, mirrorKey := sigMirror(t, ownKey, 0)
	_, err := sigClient(t, srv, trusted, trustBuiltin).fetchGenome("REF")
	wantAll(t, err,
		"manifest REF is signed by a key this genomehub does not trust.",
		"trusted: "+shortKey(trusted[0])+", "+shortKey(trusted[1])+" (built into genomehub ",
		"mirror:  "+shortKey(mirrorKey)+" (advertised at "+srv+"/pubkey)",
		"probably rotated its signing key", upgradeCommand(),
		"do not use --no-verify")
}

func TestUntrustedSignatureWithPinnedKeySaysHowToUnpin(t *testing.T) {
	cases := map[string]string{
		"--verify-key":                       "drop --verify-key",
		"GENOMEHUB_VERIFY_KEY":               "unset GENOMEHUB_VERIFY_KEY",
		"verify-key in /home/u/.genomehub/x": "genomehub config unset verify-key",
	}
	srv, _ := sigMirror(t, ownKey, 0)
	for source, hint := range cases {
		_, err := sigClient(t, srv, []string{newKey(t)}, source).fetchGenome("REF")
		wantAll(t, err, "(from "+source+")", "overrides genomehub's built-in key", hint)
		if strings.Contains(err.Error(), "probably rotated") {
			t.Errorf("%s: pinned keys must not blame the release:\n%s", source, err)
		}
	}
}

func TestSignatureMismatchUnderTrustedMirrorKeyCallsOutTampering(t *testing.T) {
	trusted := newKey(t)
	// The mirror claims the trusted key, but REF was signed by another one.
	srv, _ := sigMirror(t, func(string) string { return trusted }, 0)
	_, err := sigClient(t, srv, []string{trusted}, trustBuiltin).fetchGenome("REF")
	wantAll(t, err, "the file was altered", "Do not bypass this with --no-verify", "--tracker none")
	if strings.Contains(err.Error(), upgradeCommand()) {
		t.Errorf("tampering must not be blamed on an old release:\n%s", err)
	}
}

func TestUntrustedSignatureWithoutMirrorPubkey(t *testing.T) {
	srv, _ := sigMirror(t, func(string) string { return "" }, 0)
	_, err := sigClient(t, srv, []string{newKey(t)}, trustBuiltin).fetchGenome("REF")
	wantAll(t, err, "does not trust", "probably rotated")
	if strings.Contains(err.Error(), "mirror:  ") {
		t.Errorf("no advertised key, yet one is shown:\n%s", err)
	}
}

func TestUnsignedManifestSaysWhatToDo(t *testing.T) {
	srv, _ := sigMirror(t, ownKey, http.StatusNotFound)
	_, err := sigClient(t, srv, []string{newKey(t)}, trustBuiltin).fetchGenome("REF")
	wantAll(t, err,
		"manifest REF is not signed: "+srv+"/genomes/REF/manifest.sig returned HTTP 404, so it cannot be verified.",
		"re-run with --no-verify", "genomehub mirror --sign-key")
	if strings.Contains(err.Error(), "retry in a moment") {
		t.Errorf("a 404 is not transient:\n%s", err)
	}

	srv, _ = sigMirror(t, ownKey, http.StatusServiceUnavailable)
	_, err = sigClient(t, srv, []string{newKey(t)}, trustBuiltin).fetchGenome("REF")
	wantAll(t, err, "returned HTTP 503", "retry in a moment")
}

func TestVerifyKeySource(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("GENOMEHUB_CONFIG", cfg)
	t.Setenv("GENOMEHUB_VERIFY_KEY", "")
	if got := verifyKeySource(""); got != trustBuiltin {
		t.Fatalf("no overrides: %q", got)
	}
	if err := os.WriteFile(cfg, []byte(`{"verify_key":"abc"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := verifyKeySource(""); got != "verify-key in "+cfg {
		t.Fatalf("config: %q", got)
	}
	t.Setenv("GENOMEHUB_VERIFY_KEY", "abc")
	if got := verifyKeySource(""); got != "GENOMEHUB_VERIFY_KEY" {
		t.Fatalf("env: %q", got)
	}
	if got := verifyKeySource("abc"); got != "--verify-key" {
		t.Fatalf("flag: %q", got)
	}
}

func TestBuiltinTrustsOriginAndBackupKeys(t *testing.T) {
	keys, err := sign.ResolvePublicKeys(defaultVerifyKey)
	if err != nil {
		t.Fatalf("built-in key list: %v", err)
	}
	if len(keys) != 2 {
		t.Fatalf("built-in keys = %v, want origin + backup", keys)
	}
}
