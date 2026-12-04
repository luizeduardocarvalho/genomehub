package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
	"github.com/luizeduardocarvalho/genomehub/internal/sign"
)

// runMetaMirror mirrors catalog (metadata only, no --sign-key) with verifyKey
// and returns the output directory and the run's error.
func runMetaMirror(t *testing.T, catalog, verifyKey string) (string, error) {
	t.Helper()
	prevStore, prevCat, prevOut, prevKey, prevMeta, prevVerify := storeDir, mirrorCatalog, mirrorOut, mirrorSignKey, mirrorMetaOnly, mirrorVerify
	t.Cleanup(func() {
		storeDir, mirrorCatalog, mirrorOut, mirrorSignKey, mirrorMetaOnly, mirrorVerify = prevStore, prevCat, prevOut, prevKey, prevMeta, prevVerify
	})
	storeDir = filepath.Join(t.TempDir(), "missing-store")
	mirrorCatalog, mirrorOut, mirrorSignKey, mirrorMetaOnly, mirrorVerify = catalog, t.TempDir(), "", true, verifyKey
	_, err := captureStdout(t, func() error { return runMirror(nil, nil) })
	return mirrorOut, err
}

func signFile(t *testing.T, s *sign.Signer, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".sig", s.Sign(raw), 0o644); err != nil {
		t.Fatal(err)
	}
}

func registrySigned(t *testing.T, out string) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(out, "registry.json"))
	if err != nil {
		t.Fatal(err)
	}
	var reg []httpapi.RegistryEntry
	if err := json.Unmarshal(raw, &reg); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, e := range reg {
		got[e.Assembly] = e.Signed
	}
	return got
}

func TestMirrorPublishesVerifiedPassThroughSignatures(t *testing.T) {
	cat := t.TempDir()
	signer, _ := sign.Generate()
	signFile(t, signer, writeEnrichManifest(t, cat, "SIGNED", "Testus", 1000))
	writeEnrichManifest(t, cat, "PLAIN", "Testus", 1000)

	out, err := runMetaMirror(t, cat, signer.PublicHex())
	if err != nil {
		t.Fatalf("mirror: %v", err)
	}
	if got := registrySigned(t, out); !got["SIGNED"] || got["PLAIN"] {
		t.Fatalf("registry signed flags = %v, want SIGNED only", got)
	}
	if _, err := os.Stat(filepath.Join(out, "genomes", "SIGNED", "manifest.sig")); err != nil {
		t.Fatalf("verified signature not published: %v", err)
	}
	if _, err := os.Stat(filepath.Join(out, "genomes", "PLAIN", "manifest.sig")); !os.IsNotExist(err) {
		t.Fatal("an unsigned genome gained a signature")
	}
}

func TestMirrorRefusesStaleOrForeignSignatures(t *testing.T) {
	signer, _ := sign.Generate()
	cases := map[string]func(t *testing.T, cat string) (verifyKey string){
		"stale after an edit": func(t *testing.T, cat string) string {
			p := writeEnrichManifest(t, cat, "G1", "Testus", 1000)
			signFile(t, signer, p)
			writeEnrichManifest(t, cat, "G1", "Testus edited", 1000) // rewrites the manifest, keeps the old .sig
			return signer.PublicHex()
		},
		"made with another key": func(t *testing.T, cat string) string {
			signFile(t, signer, writeEnrichManifest(t, cat, "G1", "Testus", 1000))
			other, _ := sign.Generate()
			return other.PublicHex()
		},
		"built-in keys by default": func(t *testing.T, cat string) string {
			signFile(t, signer, writeEnrichManifest(t, cat, "G1", "Testus", 1000))
			return ""
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			cat := t.TempDir()
			verifyKey := setup(t, cat)
			out, err := runMetaMirror(t, cat, verifyKey)
			if err == nil {
				t.Fatal("mirror published a signature that does not verify")
			}
			for _, want := range []string{"1 existing signature(s) do not verify", "G1.manifest.json.sig", "--sign-key", "--verify-key"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error lacks %q:\n%v", want, err)
				}
			}
			if entries, _ := os.ReadDir(out); len(entries) != 0 {
				t.Errorf("mirror wrote %d entries before refusing", len(entries))
			}
		})
	}
}

func TestMirrorChecksDeltaSignatures(t *testing.T) {
	signer, _, catDir, deltaBytes := buildSignedTestFixture(t)
	deltaPath := filepath.Join(catDir, "ALT.delta.ghd")
	if err := os.WriteFile(deltaPath, deltaBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	signFile(t, signer, deltaPath)
	if _, err := runMetaMirror(t, catDir, signer.PublicHex()); err != nil {
		t.Fatalf("valid delta signature refused: %v", err)
	}
	other, _ := sign.Generate()
	if _, err := runMetaMirror(t, catDir, other.PublicHex()); err == nil || !strings.Contains(err.Error(), "ALT.delta.ghd.sig") {
		t.Fatalf("foreign delta signature accepted: %v", err)
	}
}
