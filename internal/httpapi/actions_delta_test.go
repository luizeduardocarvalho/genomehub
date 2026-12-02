package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/delta"
	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
)

func TestDeleteCrossKindRefCountAndVersionTracking(t *testing.T) {
	s := openStore(t)
	manDir := t.TempDir()

	// Create a shared chunk used by BOTH a manifest genome and a delta recipe,
	// plus one unique chunk for the delta recipe.
	sharedBytes := []byte("SHARED_BETWEEN_MANIFEST_AND_RECIPE")
	uniqueDeltaBytes := []byte("UNIQUE_DELTA_CHUNK_BYTES")
	hShared, err := s.Put(sharedBytes)
	if err != nil {
		t.Fatalf("put shared: %v", err)
	}
	hUnique, err := s.Put(uniqueDeltaBytes)
	if err != nil {
		t.Fatalf("put unique: %v", err)
	}

	m := &manifest.Manifest{
		Version:    1,
		Assembly:   "REF",
		Organism:   "Arabidopsis thaliana",
		TotalBases: len(sharedBytes),
		Chromosomes: []manifest.Chromosome{{
			Name:     "chr1",
			Length:   len(sharedBytes),
			Hash:     "blake3:" + hShared,
			Segments: []manifest.Segment{{Hash: "blake3:" + hShared, Length: len(sharedBytes)}},
		}},
	}
	if err := m.Write(filepath.Join(manDir, "REF.manifest.json")); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	rec := &delta.Recipe{
		Assembly:  "QRY",
		Reference: "REF",
		TotalSize: len(sharedBytes) + len(uniqueDeltaBytes),
		Chunks: []delta.Chunk{
			{Hash: hShared, Length: len(sharedBytes)},
			{Hash: hUnique, Length: len(uniqueDeltaBytes)},
		},
	}
	recPath := filepath.Join(manDir, "QRY.deltarecipe.json")
	if err := rec.Write(recPath); err != nil {
		t.Fatalf("write recipe: %v", err)
	}
	if err := os.WriteFile(recPath+".sig", []byte("sig"), 0o644); err != nil {
		t.Fatalf("write recipe sig: %v", err)
	}

	// Upstream origin advertises REF at version 2 so DiscoverEntry reports an upgrade.
	originStore := openStore(t)
	originCatDir := t.TempDir()
	hOrig, _ := originStore.Put(sharedBytes)
	mV2 := *m
	mV2.Version = 2
	mV2.Chromosomes[0].Segments[0].Hash = "blake3:" + hOrig
	_ = mV2.Write(filepath.Join(originCatDir, "REF.manifest.json"))
	originCat, _ := httpapi.ScanCatalog(originCatDir)
	originSrv := httptest.NewServer(httpapi.NewHandler(originStore, originCat, "", "", originCatDir, ""))
	defer originSrv.Close()

	cat, err := httpapi.ScanCatalog(manDir)
	if err != nil {
		t.Fatalf("ScanCatalog: %v", err)
	}
	peerSrv := httptest.NewServer(httpapi.NewHandler(s, cat, "", originSrv.URL, manDir, ""))
	defer peerSrv.Close()

	// 1. /status exposes Seeding.Version (v1), and /discover exposes LocalVersion=1 vs Version=2.
	var st httpapi.Status
	getJSON(t, peerSrv.URL+"/status", &st)
	foundRef := false
	for _, sd := range st.Seeding {
		if sd.Assembly == "REF" {
			foundRef = true
			if sd.Version != 1 {
				t.Fatalf("Seeding[REF].Version = %d, want 1", sd.Version)
			}
		}
	}
	if !foundRef {
		t.Fatal("REF not found in /status.Seeding")
	}

	var disc []httpapi.DiscoverEntry
	getJSON(t, peerSrv.URL+"/discover", &disc)
	if len(disc) != 1 || disc[0].Version != 2 || disc[0].LocalVersion != 1 {
		t.Fatalf("discover = %+v, want Version=2 LocalVersion=1", disc)
	}

	// 2. Deleting delta recipe QRY must delete hUnique, KEEP hShared (used by REF),
	// and remove QRY.deltarecipe.json + .sig.
	if code := postJSON(t, peerSrv.URL+"/actions/delete", map[string]string{"assembly": "QRY"}); code != http.StatusOK {
		t.Fatalf("POST /actions/delete(QRY) status = %d, want 200", code)
	}
	if has, _ := s.Has(hUnique); has {
		t.Fatal("unique delta chunk should have been deleted")
	}
	if has, _ := s.Has(hShared); !has {
		t.Fatal("chunk shared with manifest REF must survive delta deletion")
	}
	if _, err := os.Stat(recPath); !os.IsNotExist(err) {
		t.Fatalf("expected recipe file removed, err=%v", err)
	}
	if _, err := os.Stat(recPath + ".sig"); !os.IsNotExist(err) {
		t.Fatalf("expected recipe .sig removed, err=%v", err)
	}
}
