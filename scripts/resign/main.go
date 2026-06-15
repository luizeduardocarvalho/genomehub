// Command resign backfills detached manifest signatures for a static R2/B2
// mirror whose manifests were uploaded unsigned. A `.sig` is signed over the
// manifest *bytes* (not the segments), so we can fetch each manifest straight
// from the public mirror, sign it with the origin key, and emit a sig tree to
// upload — no re-download/re-import of any genome.
//
// Usage:
//   go run ./scripts/resign --key origin.key \
//     --base https://pub-xxxx.r2.dev --out tmp/sigs
//   rclone copy tmp/sigs r2:genome-hub        # uploads genomes/<a>/manifest.sig
//
// It signs every assembly listed in <base>/registry.json, verifies each sig
// against <base>/pubkey, and skips any manifest that already has a valid sig.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/sign"
)

func main() {
	keyPath := flag.String("key", "", "ed25519 private key file (origin.key)")
	base := flag.String("base", "", "mirror base URL, e.g. https://pub-xxxx.r2.dev")
	out := flag.String("out", "tmp/sigs", "output dir for the sig tree to upload")
	force := flag.Bool("force", false, "rewrite sigs even if a valid one is already served")
	flag.Parse()

	if *keyPath == "" || *base == "" {
		fmt.Fprintln(os.Stderr, "need --key and --base")
		os.Exit(2)
	}
	baseURL := strings.TrimRight(*base, "/")

	signer, err := sign.LoadSigner(*keyPath)
	if err != nil {
		die("load key: %v", err)
	}
	pubHex := signer.PublicHex()

	// Sanity: the key must match the pubkey the mirror already advertises,
	// otherwise every download --verify-key would reject these sigs.
	if served, err := fetch(baseURL + "/pubkey"); err == nil {
		if got := strings.TrimSpace(string(served)); got != "" && got != pubHex {
			die("key mismatch: --key public is %s but %s/pubkey is %s", pubHex, baseURL, got)
		}
	}

	assemblies, err := registryAssemblies(baseURL)
	if err != nil {
		die("read registry: %v", err)
	}
	fmt.Printf("signing %d manifest(s) with %s\n", len(assemblies), pubHex)

	var signed, skipped, failed int
	for _, a := range assemblies {
		manifest, err := fetch(baseURL + "/genomes/" + a + "/manifest")
		if err != nil {
			fmt.Printf("  FAIL  %s  (manifest: %v)\n", a, err)
			failed++
			continue
		}
		if !*force {
			if existing, err := fetch(baseURL + "/genomes/" + a + "/manifest.sig"); err == nil {
				if ok, _ := sign.Verify(pubHex, manifest, existing); ok {
					skipped++
					continue
				}
			}
		}
		sig := signer.Sign(manifest)
		if ok, _ := sign.Verify(pubHex, manifest, sig); !ok {
			fmt.Printf("  FAIL  %s  (self-verify failed)\n", a)
			failed++
			continue
		}
		dst := filepath.Join(*out, "genomes", a, "manifest.sig")
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			die("mkdir: %v", err)
		}
		if err := os.WriteFile(dst, sig, 0o644); err != nil {
			die("write %s: %v", dst, err)
		}
		fmt.Printf("  sign  %s\n", a)
		signed++
	}

	// Drop the pubkey alongside so a single rclone copy fixes a mirror that
	// never uploaded one.
	if err := os.WriteFile(filepath.Join(*out, "pubkey"), []byte(pubHex+"\n"), 0o644); err == nil {
		fmt.Printf("wrote %s/pubkey\n", *out)
	}

	fmt.Printf("\nsigned: %d   already-valid: %d   failed: %d\n", signed, skipped, failed)
	fmt.Printf("upload: rclone copy %s <remote>\n", *out)
	if failed > 0 {
		os.Exit(1)
	}
}

func registryAssemblies(baseURL string) ([]string, error) {
	body, err := fetch(baseURL + "/registry.json")
	if err != nil {
		return nil, err
	}
	var reg []struct {
		Assembly string `json:"assembly"`
	}
	if err := json.Unmarshal(body, &reg); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(reg))
	for _, e := range reg {
		if e.Assembly != "" {
			out = append(out, e.Assembly)
		}
	}
	return out, nil
}

var client = &http.Client{Timeout: 30 * time.Second}

func fetch(url string) ([]byte, error) {
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}

func die(format string, a ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", a...)
	os.Exit(1)
}
