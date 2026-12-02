package cmd

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/sign"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

func TestDownloadWithTrustBundleKeyRotation(t *testing.T) {
	tmp := t.TempDir()
	origStore := storeDir
	t.Cleanup(func() {
		storeDir = origStore
		downloadServer, downloadTracker, downloadAssembly, downloadOutput = "", "", "", ""
		downloadVerifyKey, downloadNoVerify, downloadParallel = "", false, 8
		downloadChroms, downloadFAI = nil, false
	})

	oldKey, _ := sign.Generate()
	newKey, _ := sign.Generate()
	untrustedKey, _ := sign.Generate()

	// Origin signs assembly with newKey (rotated key).
	originStore, err := store.Open(filepath.Join(tmp, "origin-store"))
	if err != nil {
		t.Fatalf("open origin store: %v", err)
	}
	defer originStore.Close()
	seq := []byte("ACGTACGTACGT")
	h, _ := originStore.Put(seq)
	catDir := filepath.Join(tmp, "origin-cat")
	_ = os.MkdirAll(catDir, 0o755)
	m := &manifest.Manifest{
		Version:    1,
		Assembly:   "ROT",
		TotalBases: len(seq),
		Chromosomes: []manifest.Chromosome{{
			Name:     "chr1",
			Length:   len(seq),
			Hash:     "blake3:" + h,
			Segments: []manifest.Segment{{Hash: "blake3:" + h, Length: len(seq)}},
		}},
	}
	mPath := filepath.Join(catDir, "ROT.manifest.json")
	_ = m.Write(mPath)
	rawM, _ := os.ReadFile(mPath)
	_ = os.WriteFile(mPath+".sig", newKey.Sign(rawM), 0o644)

	cat, _ := httpapi.ScanCatalog(catDir)
	srv := httptest.NewServer(httpapi.NewHandler(originStore, cat, "", "", catDir, "", httpapi.WithSigner(newKey)))
	defer srv.Close()

	// Trust bundle contains oldKey + newKey.
	bundlePath := filepath.Join(tmp, "trusted.keys")
	_ = os.WriteFile(bundlePath, []byte("# Rotation bundle\n"+oldKey.PublicHex()+" old\n"+newKey.PublicHex()+" new\n"), 0o644)

	storeDir = filepath.Join(tmp, "client-store")
	downloadServer = srv.URL
	downloadAssembly = "ROT"
	downloadOutput = filepath.Join(tmp, "ROT.fa")
	downloadVerifyKey = bundlePath
	if err := runDownload(nil, nil); err != nil {
		t.Fatalf("download with trust bundle should succeed: %v", err)
	}

	// Bundle with only oldKey + untrustedKey must reject newKey-signed manifest.
	downloadVerifyKey = oldKey.PublicHex() + "," + untrustedKey.PublicHex()
	downloadOutput = filepath.Join(tmp, "ROT-fail.fa")
	if err := runDownload(nil, nil); err == nil {
		t.Fatal("expected download to reject manifest signed by key outside trust bundle")
	}
}
