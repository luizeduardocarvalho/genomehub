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

const clientCompatFile = "client.json"

type ClientCompat struct {
	MinVersion string `json:"min_version"`
	Message    string `json:"message,omitempty"`
}

const (
	releaseCheckInterval = 24 * time.Hour
	versionCheckTimeout  = 4 * time.Second
	versionCheckFile     = "version-check.json"
	noUpdateCheckEnv     = "GENOMEHUB_NO_UPDATE_CHECK"
)

var latestReleaseURL = "https://api.github.com/repos/" + updateRepo + "/releases/latest"

type versionCheckState struct {
	CheckedAt time.Time `json:"checked_at"`
	Latest    string    `json:"latest"`
}

func versionCheckPath() string {
	return filepath.Join(filepath.Dir(storeDir), versionCheckFile)
}

func currentSemver() string {
	v := strings.TrimPrefix(resolvedVersion(), "v")
	if _, ok := parseSemverCore(v); !ok || strings.ContainsAny(v, "-+") {
		return ""
	}
	return v
}

func olderThan(cur, want string) bool {
	c, ok := compareSemver(cur, want)
	return ok && c < 0
}

var outdatedFor *ClientCompat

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

func printCompatFailureHint() {
	if outdatedFor == nil {
		return
	}
	fmt.Fprintf(os.Stderr, "\nThis is likely because genomehub v%s is older than the mirror requires (v%s or newer).\nTo update, run: %s\n",
		currentSemver(), outdatedFor.MinVersion, upgradeCommand())
}

var releaseCheck struct {
	done chan struct{}
}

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

type installMethod int

const (
	installDirect installMethod = iota
	installHomebrew
	installConda
)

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
