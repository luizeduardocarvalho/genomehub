package cmd

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

const updateRepo = "luizeduardocarvalho/genomehub"

// updateHTTPClient returns a dedicated client for self-updates with strict TLS
// verification (never inheriting --insecure from http.DefaultTransport).
func updateHTTPClient() *http.Client {
	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
	}
	return &http.Client{
		Transport: tr,
		Timeout:   2 * time.Minute,
	}
}

var updateCmd = &cobra.Command{
	Use:   "update",
	Short: "Update genomehub to the latest release",
	Long: `Checks the latest GitHub release and, if newer than the running binary,
downloads the build for this OS/arch and replaces the current executable
in place. Re-run with sudo if the binary lives in a root-owned directory.`,
	RunE: runUpdate,
}

func init() {
	rootCmd.AddCommand(updateCmd)
}

func runUpdate(_ *cobra.Command, _ []string) error {
	// Replacing a binary that a package manager owns would desync it (the
	// next upgrade or uninstall would clobber or orphan our copy).
	switch detectInstall() {
	case installHomebrew:
		return fmt.Errorf("genomehub was installed with Homebrew; update it with: %s", brewUpgradeCmd)
	case installConda:
		return fmt.Errorf("genomehub was installed with conda; update it with: %s", condaUpgradeCmd)
	}

	client := updateHTTPClient()

	// Latest release tag.
	var rel struct {
		TagName string `json:"tag_name"`
	}
	resp, err := client.Get("https://api.github.com/repos/" + updateRepo + "/releases/latest")
	if err != nil {
		return fmt.Errorf("check latest release: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("check latest release: status %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return fmt.Errorf("decode release: %w", err)
	}
	if rel.TagName == "" {
		return fmt.Errorf("could not determine the latest release")
	}
	latest := strings.TrimPrefix(rel.TagName, "v")

	curVer := resolvedVersion()
	cur := strings.TrimPrefix(curVer, "v")
	if cmp, ok := compareSemver(cur, latest); ok && cmp >= 0 {
		fmt.Printf("already up to date (%s)\n", curVer)
		return nil
	}
	fmt.Printf("updating %s → v%s ...\n", curVer, latest)

	// Build the asset + checksums URLs for this platform.
	ext := "tar.gz"
	if runtime.GOOS == "windows" {
		ext = "zip"
	}
	asset := fmt.Sprintf("genomehub_%s_%s_%s.%s", latest, runtime.GOOS, runtime.GOARCH, ext)
	baseURL := fmt.Sprintf("https://github.com/%s/releases/download/%s", updateRepo, rel.TagName)

	checksums, err := fetchBytes(client, baseURL+"/checksums.txt")
	if err != nil {
		return fmt.Errorf("fetch checksums.txt: %w", err)
	}
	wantSHA, err := lookupChecksum(checksums, asset)
	if err != nil {
		return err
	}

	archive, err := fetchBytes(client, baseURL+"/"+asset)
	if err != nil {
		return err
	}
	if err := verifySHA256(archive, wantSHA); err != nil {
		return fmt.Errorf("verify %s: %w", asset, err)
	}

	bin, err := extractBinary(archive, ext, runtime.GOOS)
	if err != nil {
		return err
	}

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, _ = filepath.EvalSymlinks(exe)

	if err := replaceExecutable(exe, bin); err != nil {
		if os.IsPermission(err) {
			return fmt.Errorf("permission denied writing %s — re-run with sudo, or reinstall via the install script", exe)
		}
		return err
	}
	fmt.Printf("updated to v%s at %s\n", latest, exe)
	saveVersionCheckState(versionCheckState{CheckedAt: time.Now().UTC(), Latest: latest})
	return nil
}

func fetchBytes(client *http.Client, rawURL string) ([]byte, error) {
	resp, err := client.Get(rawURL)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", rawURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: status %d", rawURL, resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}

func compareSemver(a, b string) (int, bool) {
	pa, oka := parseSemverCore(a)
	pb, okb := parseSemverCore(b)
	if !oka || !okb {
		return 0, false
	}
	for i := 0; i < 3; i++ {
		if pa[i] < pb[i] {
			return -1, true
		}
		if pa[i] > pb[i] {
			return 1, true
		}
	}
	return 0, true
}

func parseSemverCore(v string) ([3]int, bool) {
	var out [3]int
	v = strings.TrimPrefix(v, "v")
	if idx := strings.IndexAny(v, "-+"); idx >= 0 {
		v = v[:idx]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i := 0; i < 3; i++ {
		n, err := strconv.Atoi(parts[i])
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

func lookupChecksum(checksums []byte, asset string) (string, error) {
	sc := bufio.NewScanner(bytes.NewReader(checksums))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 2 && strings.TrimPrefix(fields[1], "*") == asset {
			return strings.ToLower(fields[0]), nil
		}
	}
	return "", fmt.Errorf("checksum for %s not found in checksums.txt", asset)
}

func verifySHA256(data []byte, wantHex string) error {
	sum := sha256.Sum256(data)
	gotHex := hex.EncodeToString(sum[:])
	if subtle.ConstantTimeCompare([]byte(gotHex), []byte(strings.ToLower(wantHex))) != 1 {
		return fmt.Errorf("sha256 mismatch: got %s, want %s", gotHex, wantHex)
	}
	return nil
}

// extractBinary returns the genomehub binary bytes from inside a release
// archive (tar.gz on unix, zip on windows), accepting only regular files.
func extractBinary(data []byte, ext, goos string) ([]byte, error) {
	name := "genomehub"
	if goos == "windows" {
		name = "genomehub.exe"
	}

	if ext == "zip" {
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, err
		}
		for _, f := range zr.File {
			if f.FileInfo().IsDir() || !f.Mode().IsRegular() {
				continue
			}
			if filepath.Base(f.Name) == name {
				rc, err := f.Open()
				if err != nil {
					return nil, err
				}
				defer rc.Close()
				return io.ReadAll(rc)
			}
		}
		return nil, fmt.Errorf("%s not found in archive", name)
	}

	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		if filepath.Base(h.Name) == name {
			return io.ReadAll(tr)
		}
	}
	return nil, fmt.Errorf("%s not found in archive", name)
}

// replaceExecutable swaps the running binary for new bytes using an
// unpredictable temp file in the target directory (avoiding symlink attacks).
func replaceExecutable(exe string, newBin []byte) error {
	dir := filepath.Dir(exe)
	f, err := os.CreateTemp(dir, ".genomehub-update-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(newBin); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Chmod(0o755); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if runtime.GOOS == "windows" {
		old := exe + ".old"
		os.Remove(old)
		if err := os.Rename(exe, old); err != nil {
			os.Remove(tmp)
			return err
		}
		if err := os.Rename(tmp, exe); err != nil {
			os.Rename(old, exe) // roll back
			return err
		}
		return nil
	}
	if err := os.Rename(tmp, exe); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
