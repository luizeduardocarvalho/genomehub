package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Two signals tell users their genomehub is out of date:
//
//  1. Compatibility. A mirror may publish /client.json naming the oldest
//     client that works against it (e.g. after the origin signing key was
//     rotated, older binaries cannot verify any manifest). Commands that read
//     from a mirror fetch it up front and warn before doing any work, and
//     repeat the hint after the error if the run then fails.
//  2. Newer release. At most once a day, a background check asks GitHub for
//     the latest release; when the running binary is older, a one-line notice
//     is printed after the command finishes (interactive terminals only).
//
// Both are best effort: any network or parse failure is silent, and neither
// ever blocks or fails a command.

// clientCompatFile is the mirror path of the compatibility document.
const clientCompatFile = "client.json"

// ClientCompat is the mirror's /client.json.
type ClientCompat struct {
	// MinVersion is the oldest client release that works against this mirror,
	// as "X.Y.Z" (a leading "v" is accepted).
	MinVersion string `json:"min_version"`
	// Message says why, in one sentence (optional).
	Message string `json:"message,omitempty"`
}

const (
	releaseCheckInterval = 24 * time.Hour
	versionCheckTimeout  = 4 * time.Second
	versionCheckFile     = "version-check.json"
	noUpdateCheckEnv     = "GENOMEHUB_NO_UPDATE_CHECK"
)

// latestReleaseURL is a var so tests can point it at a stub.
var latestReleaseURL = "https://api.github.com/repos/" + updateRepo + "/releases/latest"

// versionCheckState is persisted beside the store so the release check runs
// at most once per interval across invocations.
type versionCheckState struct {
	CheckedAt time.Time `json:"checked_at"`
	Latest    string    `json:"latest"`
}

func versionCheckPath() string {
	return filepath.Join(filepath.Dir(storeDir), versionCheckFile)
}

// currentSemver returns the running binary's version without the "v" prefix,
// or "" for dev and other non-release builds, which never nag.
func currentSemver() string {
	v := strings.TrimPrefix(resolvedVersion(), "v")
	if _, ok := parseSemverCore(v); !ok || strings.ContainsAny(v, "-+") {
		return ""
	}
	return v
}

// olderThan reports whether release version cur is strictly older than want.
func olderThan(cur, want string) bool {
	c, ok := compareSemver(cur, want)
	return ok && c < 0
}

// ── 1. mirror compatibility ───────────────────────────────────────────────

// outdatedFor is set by checkServerCompat when the running binary is older
// than the mirror requires, so a failure can name the cause.
var outdatedFor *ClientCompat

// checkServerCompat fetches server's /client.json and, when this binary is
// older than its min_version, prints a warning to stderr and remembers it so
// a later failure can point at the cause. Silent on any error.
func checkServerCompat(server string) {
	outdatedFor = nil
	cur := currentSemver()
	if cur == "" || server == "" {
		return
	}
	compat, ok := fetchClientCompat(server)
	if !ok || !olderThan(cur, compat.MinVersion) {
		return
	}
	outdatedFor = compat
	fmt.Fprintln(os.Stderr, compatWarning(cur, compat))
}

func fetchClientCompat(server string) (*ClientCompat, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), versionCheckTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(server, "/")+"/"+clientCompatFile, nil)
	if err != nil {
		return nil, false
	}
	resp, err := cmdHTTP.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	var c ClientCompat
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&c); err != nil {
		return nil, false
	}
	c.MinVersion = strings.TrimPrefix(strings.TrimSpace(c.MinVersion), "v")
	if _, ok := parseSemverCore(c.MinVersion); !ok {
		return nil, false
	}
	c.Message = strings.TrimSpace(c.Message)
	return &c, true
}

func compatWarning(cur string, c *ClientCompat) string {
	var b strings.Builder
	fmt.Fprintf(&b, "warning: this mirror requires genomehub v%s or newer; you are running v%s.\n", c.MinVersion, cur)
	if c.Message != "" {
		fmt.Fprintf(&b, "  %s\n", c.Message)
	} else {
		b.WriteString("  Some things will not work until you update.\n")
	}
	fmt.Fprintf(&b, "  To update, run: %s", upgradeCommand())
	return b.String()
}

// printCompatFailureHint runs after a failed command: when the mirror said
// this binary is too old, it names that as the likely cause, since the error
// itself (e.g. a signature mismatch) does not.
func printCompatFailureHint() {
	if outdatedFor == nil {
		return
	}
	fmt.Fprintf(os.Stderr, "\nThis is likely because genomehub v%s is older than the mirror requires (v%s or newer).\nTo update, run: %s\n",
		currentSemver(), outdatedFor.MinVersion, upgradeCommand())
}

// ── 2. newer release available ────────────────────────────────────────────

var releaseCheck struct {
	done chan struct{}
}

// releaseCheckSkipped lists commands that never show the notice: the update
// path itself, version output, shell completion, and long-running services
// whose stderr is a log.
var releaseCheckSkipped = map[string]bool{
	"update": true, "version": true, "completion": true, "help": true,
	cobraCompleteCmd: true, cobraCompleteNoDescCmd: true,
	"serve": true, "node": true, "tracker": true, "coordinator": true, "dash": true,
}

const (
	cobraCompleteCmd       = "__complete"
	cobraCompleteNoDescCmd = "__completeNoDesc"
)

func releaseCheckEnabled(cmdName string) bool {
	if currentSemver() == "" || releaseCheckSkipped[cmdName] {
		return false
	}
	if os.Getenv(noUpdateCheckEnv) != "" || os.Getenv("CI") != "" {
		return false
	}
	return stderrIsTerminal()
}

// stderrIsTerminal is a var so tests can simulate an interactive session.
var stderrIsTerminal = func() bool {
	fi, err := os.Stderr.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func loadVersionCheckState() versionCheckState {
	var st versionCheckState
	if b, err := os.ReadFile(versionCheckPath()); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	return st
}

// startReleaseCheck refreshes the cached latest release in the background
// when the cache is older than releaseCheckInterval.
func startReleaseCheck(cmdName string) {
	releaseCheck.done = nil
	if !releaseCheckEnabled(cmdName) {
		return
	}
	if st := loadVersionCheckState(); time.Since(st.CheckedAt) < releaseCheckInterval {
		return
	}
	done := make(chan struct{})
	releaseCheck.done = done
	go func() {
		defer close(done)
		latest, ok := fetchLatestRelease()
		st := versionCheckState{CheckedAt: time.Now().UTC(), Latest: latest}
		if !ok {
			// Remember the attempt so an offline machine does not retry on
			// every command, but keep the last known release.
			st.Latest = loadVersionCheckState().Latest
		}
		saveVersionCheckState(st)
	}()
}

var saveStateMu sync.Mutex

func saveVersionCheckState(st versionCheckState) {
	saveStateMu.Lock()
	defer saveStateMu.Unlock()
	b, err := json.Marshal(st)
	if err != nil {
		return
	}
	p := versionCheckPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".version-check-*")
	if err != nil {
		return
	}
	_, werr := tmp.Write(b)
	cerr := tmp.Close()
	if werr != nil || cerr != nil || os.Rename(tmp.Name(), p) != nil {
		os.Remove(tmp.Name())
	}
}

func fetchLatestRelease() (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), versionCheckTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, latestReleaseURL, nil)
	if err != nil {
		return "", false
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := updateHTTPClient().Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	var rel struct {
		TagName string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rel); err != nil {
		return "", false
	}
	v := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
	if _, ok := parseSemverCore(v); !ok {
		return "", false
	}
	return v, true
}

// printReleaseNotice runs after the command (success or failure). It gives an
// in-flight refresh a moment to land, then prints a notice when the cached
// latest release is newer than this binary.
func printReleaseNotice(cmdName string) {
	if !releaseCheckEnabled(cmdName) {
		return
	}
	if done := releaseCheck.done; done != nil {
		select {
		case <-done:
		case <-time.After(time.Second):
		}
	}
	cur := currentSemver()
	latest := loadVersionCheckState().Latest
	if latest == "" || !olderThan(cur, latest) {
		return
	}
	fmt.Fprintf(os.Stderr, "\nA new genomehub release is available: v%s → v%s\n", cur, latest)
	fmt.Fprintf(os.Stderr, "Older versions may stop working with the public mirror. To update, run: %s\n", upgradeCommand())
}

// ── how to upgrade ────────────────────────────────────────────────────────

type installMethod int

const (
	installDirect installMethod = iota
	installHomebrew
	installConda
)

// detectInstall guesses how the running binary was installed so notices name
// the right upgrade command, and `update` never overwrites a binary that a
// package manager owns.
func detectInstall() installMethod {
	exe, err := os.Executable()
	if err != nil {
		return installDirect
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return classifyInstall(exe, func(p string) bool {
		fi, err := os.Stat(p)
		return err == nil && fi.IsDir()
	})
}

func classifyInstall(exe string, isDir func(string) bool) installMethod {
	p := filepath.ToSlash(exe)
	if strings.Contains(p, "/Caskroom/") || strings.Contains(p, "/Cellar/") {
		return installHomebrew
	}
	// A conda environment has conda-meta/ beside bin/.
	if isDir(filepath.Join(filepath.Dir(filepath.Dir(exe)), "conda-meta")) {
		return installConda
	}
	return installDirect
}

const (
	brewUpgradeCmd   = "brew upgrade genomehub"
	condaUpgradeCmd  = "conda update -c conda-forge -c bioconda genomehub"
	directUpgradeCmd = "genomehub update"
)

func upgradeCommand() string {
	switch detectInstall() {
	case installHomebrew:
		return brewUpgradeCmd
	case installConda:
		return condaUpgradeCmd
	default:
		return directUpgradeCmd
	}
}
