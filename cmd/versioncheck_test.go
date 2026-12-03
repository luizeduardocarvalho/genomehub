package cmd

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// captureStderr runs fn with os.Stderr redirected and returns what it wrote.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stderr = w
	fn()
	w.Close()
	os.Stderr = old
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(r)
	r.Close()
	return buf.String()
}

func withVersion(t *testing.T, v string) {
	t.Helper()
	prev := version
	version = v
	t.Cleanup(func() { version = prev })
}

func compatServer(t *testing.T, status int, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/client.json" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestCheckServerCompat(t *testing.T) {
	t.Cleanup(func() { outdatedFor = nil })
	cases := []struct {
		name     string
		version  string
		status   int
		body     string
		outdated bool
	}{
		{"older client is warned", "v0.6.0", 200, `{"min_version":"0.6.1","message":"The signing key was rotated."}`, true},
		{"v prefix in min_version", "v0.5.9", 200, `{"min_version":"v0.6.1"}`, true},
		{"same version is fine", "v0.6.1", 200, `{"min_version":"0.6.1"}`, false},
		{"newer version is fine", "v0.7.0", 200, `{"min_version":"0.6.1"}`, false},
		{"dev builds never warn", "dev", 200, `{"min_version":"9.9.9"}`, false},
		{"prerelease builds never warn", "v0.6.0-rc1", 200, `{"min_version":"9.9.9"}`, false},
		{"no client.json", "v0.6.0", 404, ``, false},
		{"garbage", "v0.6.0", 200, `not json`, false},
		{"bad version", "v0.6.0", 200, `{"min_version":"soon"}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withVersion(t, tc.version)
			server := compatServer(t, tc.status, tc.body)
			stderr := captureStderr(t, func() { checkServerCompat(server) })
			if got := outdatedFor != nil; got != tc.outdated {
				t.Fatalf("outdated = %v, want %v (stderr %q)", got, tc.outdated, stderr)
			}
			if !tc.outdated {
				if stderr != "" {
					t.Fatalf("unexpected warning: %q", stderr)
				}
				return
			}
			for _, want := range []string{"requires genomehub v0.6.1 or newer", "you are running " + tc.version, "To update, run: "} {
				if !strings.Contains(stderr, want) {
					t.Errorf("warning %q missing %q", stderr, want)
				}
			}
			if strings.Contains(tc.body, "rotated") && !strings.Contains(stderr, "The signing key was rotated.") {
				t.Errorf("warning %q missing the mirror's message", stderr)
			}
		})
	}
}

func TestCheckServerCompatUnreachableIsSilent(t *testing.T) {
	withVersion(t, "v0.6.0")
	t.Cleanup(func() { outdatedFor = nil })
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	if out := captureStderr(t, func() { checkServerCompat(url) }); out != "" || outdatedFor != nil {
		t.Fatalf("unreachable mirror: stderr %q outdated %v", out, outdatedFor)
	}
}

func TestCompatFailureHint(t *testing.T) {
	withVersion(t, "v0.6.0")
	t.Cleanup(func() { outdatedFor = nil })
	outdatedFor = nil
	if out := captureStderr(t, printCompatFailureHint); out != "" {
		t.Fatalf("hint without a requirement: %q", out)
	}
	outdatedFor = &ClientCompat{MinVersion: "0.6.1"}
	out := captureStderr(t, printCompatFailureHint)
	if !strings.Contains(out, "genomehub v0.6.0 is older than the mirror requires (v0.6.1 or newer)") {
		t.Fatalf("hint = %q", out)
	}
}

func TestReleaseNotice(t *testing.T) {
	prevStore, prevURL, prevTTY := storeDir, latestReleaseURL, stderrIsTerminal
	t.Cleanup(func() { storeDir, latestReleaseURL, stderrIsTerminal = prevStore, prevURL, prevTTY })
	t.Setenv(noUpdateCheckEnv, "")
	t.Setenv("CI", "")
	stderrIsTerminal = func() bool { return true }
	withVersion(t, "v0.6.0")

	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		_, _ = w.Write([]byte(`{"tag_name":"v0.6.1"}`))
	}))
	t.Cleanup(srv.Close)
	latestReleaseURL = srv.URL
	storeDir = filepath.Join(t.TempDir(), "segments")

	run := func(cmd string) string {
		return captureStderr(t, func() {
			startReleaseCheck(cmd)
			if releaseCheck.done != nil {
				<-releaseCheck.done
			}
			printReleaseNotice(cmd)
		})
	}

	out := run("download")
	if !strings.Contains(out, "A new genomehub release is available: v0.6.0 → v0.6.1") || !strings.Contains(out, "To update, run: ") {
		t.Fatalf("notice = %q", out)
	}
	if hits != 1 {
		t.Fatalf("hits = %d, want 1", hits)
	}
	// Cached for a day: the second run prints from the cache without asking GitHub.
	if out := run("info"); !strings.Contains(out, "v0.6.1") || hits != 1 {
		t.Fatalf("cached run: notice %q hits %d", out, hits)
	}
	// Services, the update command itself and non-interactive runs stay quiet.
	for _, cmd := range []string{"serve", "node", "tracker", "update", "version"} {
		if out := run(cmd); out != "" {
			t.Errorf("%s printed %q", cmd, out)
		}
	}
	stderrIsTerminal = func() bool { return false }
	if out := run("download"); out != "" {
		t.Errorf("non-TTY printed %q", out)
	}
	stderrIsTerminal = func() bool { return true }
	t.Setenv(noUpdateCheckEnv, "1")
	if out := run("download"); out != "" {
		t.Errorf("%s=1 printed %q", noUpdateCheckEnv, out)
	}
	t.Setenv(noUpdateCheckEnv, "")
	// Up to date: nothing to say.
	withVersion(t, "v0.6.1")
	if out := run("download"); out != "" {
		t.Errorf("up-to-date printed %q", out)
	}
}

func TestReleaseCheckOfflineKeepsLastKnown(t *testing.T) {
	prevStore, prevURL, prevTTY := storeDir, latestReleaseURL, stderrIsTerminal
	t.Cleanup(func() { storeDir, latestReleaseURL, stderrIsTerminal = prevStore, prevURL, prevTTY })
	t.Setenv(noUpdateCheckEnv, "")
	t.Setenv("CI", "")
	stderrIsTerminal = func() bool { return true }
	withVersion(t, "v0.6.0")
	storeDir = filepath.Join(t.TempDir(), "segments")
	saveVersionCheckState(versionCheckState{CheckedAt: time.Now().Add(-48 * time.Hour), Latest: "0.6.1"})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden) // e.g. GitHub's unauthenticated rate limit
	}))
	t.Cleanup(srv.Close)
	latestReleaseURL = srv.URL

	startReleaseCheck("download")
	<-releaseCheck.done
	st := loadVersionCheckState()
	if st.Latest != "0.6.1" || time.Since(st.CheckedAt) > time.Minute {
		t.Fatalf("state after failed check = %+v", st)
	}
}

func TestClassifyInstall(t *testing.T) {
	none := func(string) bool { return false }
	condaMeta := func(p string) bool { return filepath.Base(p) == "conda-meta" && strings.Contains(p, "envs/bio") }
	cases := []struct {
		exe   string
		isDir func(string) bool
		want  installMethod
	}{
		{"/opt/homebrew/Caskroom/genomehub/0.6.0/genomehub", none, installHomebrew},
		{"/usr/local/Cellar/genomehub/0.6.0/bin/genomehub", none, installHomebrew},
		{"/home/me/miniforge3/envs/bio/bin/genomehub", condaMeta, installConda},
		{"/usr/local/bin/genomehub", none, installDirect},
		{"/home/me/.local/bin/genomehub", none, installDirect},
	}
	for _, tc := range cases {
		if got := classifyInstall(tc.exe, tc.isDir); got != tc.want {
			t.Errorf("classifyInstall(%q) = %v, want %v", tc.exe, got, tc.want)
		}
	}
}

func TestMirrorClientCompat(t *testing.T) {
	if b, err := mirrorClientCompat("", ""); err != nil || b != nil {
		t.Fatalf("no requirement: %s %v", b, err)
	}
	if _, err := mirrorClientCompat("", "why"); err == nil {
		t.Fatal("notice without version accepted")
	}
	for _, bad := range []string{"0.6", "latest", "0.6.1-rc1"} {
		if _, err := mirrorClientCompat(bad, ""); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	b, err := mirrorClientCompat("v0.6.1", " Key rotated. ")
	if err != nil {
		t.Fatal(err)
	}
	var c ClientCompat
	if err := json.Unmarshal(b, &c); err != nil || c.MinVersion != "0.6.1" || c.Message != "Key rotated." {
		t.Fatalf("client.json = %s (%v)", b, err)
	}
}

func TestMirrorWritesAndKeepsClientJSON(t *testing.T) {
	prevStore, prevCat, prevOut, prevKey, prevMeta, prevMin, prevNote := storeDir, mirrorCatalog, mirrorOut, mirrorSignKey, mirrorMetaOnly, mirrorMinCli, mirrorCliNote
	t.Cleanup(func() {
		storeDir, mirrorCatalog, mirrorOut, mirrorSignKey, mirrorMetaOnly, mirrorMinCli, mirrorCliNote = prevStore, prevCat, prevOut, prevKey, prevMeta, prevMin, prevNote
	})
	storeDir = filepath.Join(t.TempDir(), "missing-store")
	mirrorCatalog = t.TempDir()
	writeEnrichManifest(t, mirrorCatalog, "G1", "Testus", 1000)
	mirrorOut, mirrorSignKey, mirrorMetaOnly = t.TempDir(), "", true
	mirrorMinCli, mirrorCliNote = "0.6.1", "The signing key was rotated."

	if out, err := captureStdout(t, func() error { return runMirror(nil, nil) }); err != nil {
		t.Fatalf("mirror: %v\n%s", err, out)
	}
	path := filepath.Join(mirrorOut, "client.json")
	first, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(first), `"min_version": "0.6.1"`) {
		t.Fatalf("client.json = %s (%v)", first, err)
	}

	// A later run without the flag must keep the published requirement.
	mirrorMinCli, mirrorCliNote = "", ""
	if out, err := captureStdout(t, func() error { return runMirror(nil, nil) }); err != nil {
		t.Fatalf("second mirror: %v\n%s", err, out)
	}
	if again, err := os.ReadFile(path); err != nil || !bytes.Equal(again, first) {
		t.Fatalf("client.json after re-mirror = %s (%v)", again, err)
	}
}
