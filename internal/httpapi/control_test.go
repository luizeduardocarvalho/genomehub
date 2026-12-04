package httpapi_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/delta"
	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

func makeGenome(t *testing.T, s *store.Store, catalogDir, assembly, organism string, chroms map[string][]byte) {
	t.Helper()
	var mchroms []manifest.Chromosome
	bases := 0
	for name, seq := range chroms {
		h, err := s.Put(seq)
		if err != nil {
			t.Fatalf("put: %v", err)
		}
		mchroms = append(mchroms, manifest.Chromosome{
			Name: name, Length: len(seq), Hash: "blake3:" + store.HashBytes(seq),
			Segments: []manifest.Segment{{Hash: "blake3:" + h, Length: len(seq)}},
		})
		bases += len(seq)
	}
	m := &manifest.Manifest{Version: 1, Assembly: assembly, Organism: organism, TotalBases: bases, Chromosomes: mchroms}
	if err := m.Write(filepath.Join(catalogDir, assembly+".manifest.json")); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func getJSON(t *testing.T, url string, v any) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: status %d", url, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		t.Fatalf("decode %s: %v", url, err)
	}
}

func postJSON(t *testing.T, url string, body any) int {
	t.Helper()
	data, _ := json.Marshal(body)
	resp, err := http.Post(url, "application/json", bytes.NewReader(data))
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

func seedingHave(t *testing.T, base, assembly string) (have, total int, found bool) {
	t.Helper()
	var st httpapi.Status
	getJSON(t, base+"/status", &st)
	for _, s := range st.Seeding {
		if s.Assembly == assembly {
			return s.Have, s.Total, true
		}
	}
	return 0, 0, false
}

func waitDownload(t *testing.T, base, assembly string) httpapi.DownloadStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var st httpapi.Status
		getJSON(t, base+"/status", &st)
		for _, d := range st.Downloads {
			if d.Assembly == assembly && d.State != "running" && d.State != "paused" {
				return d
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("download of %s did not finish", assembly)
	return httpapi.DownloadStatus{}
}

func TestControlPlane(t *testing.T) {
	originStore := openStore(t)
	originCat := t.TempDir()
	makeGenome(t, originStore, originCat, "GEN", "Homo sapiens", map[string][]byte{
		"chr1": bytes.Repeat([]byte("AC"), 100),
		"chr2": bytes.Repeat([]byte("GT"), 100),
		"chr3": bytes.Repeat([]byte("TA"), 100),
	})
	cat, err := httpapi.ScanCatalog(originCat)
	if err != nil {
		t.Fatal(err)
	}
	origin := httptest.NewServer(httpapi.NewHandler(originStore, cat, "", "", "", ""))
	defer origin.Close()

	peerStore := openStore(t)
	empty, _ := httpapi.ScanCatalog(t.TempDir())
	peer := httptest.NewServer(httpapi.NewHandler(peerStore, empty, "", origin.URL, t.TempDir(), ""))
	defer peer.Close()

	var reg []httpapi.RegistryEntry
	getJSON(t, origin.URL+"/registry", &reg)
	if len(reg) != 1 || reg[0].Assembly != "GEN" || reg[0].Segments != 3 {
		t.Fatalf("registry = %+v", reg)
	}

	var disc []httpapi.DiscoverEntry
	getJSON(t, peer.URL+"/discover", &disc)
	if len(disc) != 1 || disc[0].Have != 0 || disc[0].Total != 3 || disc[0].Local {
		t.Fatalf("discover = %+v", disc)
	}

	if code := postJSON(t, peer.URL+"/actions/manifest", map[string]any{"assembly": "GEN"}); code != http.StatusOK {
		t.Fatalf("track status %d", code)
	}
	if have, total, ok := seedingHave(t, peer.URL, "GEN"); !ok || have != 0 || total != 3 {
		t.Fatalf("after track: %d/%d ok=%v", have, total, ok)
	}

	postJSON(t, peer.URL+"/actions/download", map[string]any{"assembly": "GEN", "chroms": []string{"chr1"}})
	if d := waitDownload(t, peer.URL, "GEN"); d.State != "done" {
		t.Fatalf("chr1 download state %q", d.State)
	}
	if have, _, _ := seedingHave(t, peer.URL, "GEN"); have != 1 {
		t.Fatalf("after chr1 download: have=%d want 1", have)
	}

	postJSON(t, peer.URL+"/actions/download", map[string]any{"assembly": "GEN"})
	waitDownload(t, peer.URL, "GEN")
	if have, total, _ := seedingHave(t, peer.URL, "GEN"); have != 3 || total != 3 {
		t.Fatalf("after full download: %d/%d", have, total)
	}
}

func TestReconstruct(t *testing.T) {
	originStore := openStore(t)
	originCat := t.TempDir()
	makeGenome(t, originStore, originCat, "GEN", "x", map[string][]byte{
		"chr1": bytes.Repeat([]byte("ACGT"), 50),
		"chr2": bytes.Repeat([]byte("TTGG"), 40),
	})
	cat, _ := httpapi.ScanCatalog(originCat)
	origin := httptest.NewServer(httpapi.NewHandler(originStore, cat, "", "", "", ""))
	defer origin.Close()

	peerStore := openStore(t)
	empty, _ := httpapi.ScanCatalog(t.TempDir())
	peerDataDir := t.TempDir()
	peerManifestDir := filepath.Join(peerDataDir, "manifests")
	peer := httptest.NewServer(httpapi.NewHandler(peerStore, empty, "", origin.URL, peerManifestDir, ""))
	defer peer.Close()

	if code := postJSON(t, peer.URL+"/actions/reconstruct", map[string]any{"assembly": "GEN", "output": "x.fa"}); code == http.StatusOK {
		t.Fatal("reconstruct should fail before download")
	}

	postJSON(t, peer.URL+"/actions/download", map[string]any{"assembly": "GEN"})
	waitDownload(t, peer.URL, "GEN")

	data, _ := json.Marshal(map[string]any{"assembly": "GEN", "output": "GEN-custom.fa"})
	resp, err := http.Post(peer.URL+"/actions/reconstruct", "application/json", bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	var res httpapi.ReconstructResult
	json.NewDecoder(resp.Body).Decode(&res)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !res.Verified || res.Chromosomes != 2 || res.Bases != 360 {
		t.Fatalf("reconstruct status=%d result=%+v want 200 verified 2 chroms 360 bp", resp.StatusCode, res)
	}
	wantOut := filepath.Join(peerDataDir, "reconstructed", "GEN-custom.fa")
	if res.Path != wantOut {
		t.Fatalf("reconstruct path = %q, want %q", res.Path, wantOut)
	}
	if fi, err := os.Stat(wantOut); err != nil || fi.Size() == 0 {
		t.Fatalf("fasta not written: %v", err)
	}

	victim := filepath.Join(t.TempDir(), "victim.txt")
	if err := os.WriteFile(victim, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	badPayloads := []map[string]any{
		{"assembly": "GEN", "output": victim},
		{"assembly": "GEN", "output": "../escape.fa"},
		{"assembly": "GEN", "output": "sub/escape.fa"},
		{"assembly": "GEN", "output": `..\escape.fa`},
		{"assembly": "GEN", "output": ".."},
		{"assembly": "../../escape"},
	}
	for _, payload := range badPayloads {
		if code := postJSON(t, peer.URL+"/actions/reconstruct", payload); code != http.StatusBadRequest {
			t.Fatalf("payload %v: status = %d, want 400", payload, code)
		}
	}
	if got, _ := os.ReadFile(victim); string(got) != "original" {
		t.Fatalf("victim file was modified: %q", got)
	}

	linkPath := filepath.Join(peerDataDir, "reconstructed", "link.fa")
	if err := os.Symlink(victim, linkPath); err == nil {
		if code := postJSON(t, peer.URL+"/actions/reconstruct", map[string]any{"assembly": "GEN", "output": "link.fa"}); code != http.StatusBadRequest {
			t.Fatalf("symlink output: status = %d, want 400", code)
		}
		if got, _ := os.ReadFile(victim); string(got) != "original" {
			t.Fatalf("symlink target was overwritten: %q", got)
		}
	}
}

func TestDeleteRefcount(t *testing.T) {
	originStore := openStore(t)
	originCat := t.TempDir()
	shared := bytes.Repeat([]byte("AC"), 100)
	makeGenome(t, originStore, originCat, "A", "x", map[string][]byte{"chr1": shared, "chr2": bytes.Repeat([]byte("GG"), 100)})
	makeGenome(t, originStore, originCat, "B", "x", map[string][]byte{"chr1": shared, "chr2": bytes.Repeat([]byte("TT"), 100)})
	cat, _ := httpapi.ScanCatalog(originCat)
	origin := httptest.NewServer(httpapi.NewHandler(originStore, cat, "", "", "", ""))
	defer origin.Close()

	peerStore := openStore(t)
	empty, _ := httpapi.ScanCatalog(t.TempDir())
	peer := httptest.NewServer(httpapi.NewHandler(peerStore, empty, "", origin.URL, t.TempDir(), ""))
	defer peer.Close()

	for _, a := range []string{"A", "B"} {
		postJSON(t, peer.URL+"/actions/download", map[string]any{"assembly": a})
		waitDownload(t, peer.URL, a)
	}

	var st httpapi.Status
	getJSON(t, peer.URL+"/status", &st)
	if st.SegmentsHeld != 3 {
		t.Fatalf("held = %d want 3", st.SegmentsHeld)
	}

	resp, err := http.Post(peer.URL+"/actions/delete", "application/json", bytes.NewReader([]byte(`{"assembly":"A"}`)))
	if err != nil {
		t.Fatal(err)
	}
	var res httpapi.DeleteResult
	json.NewDecoder(resp.Body).Decode(&res)
	resp.Body.Close()
	if res.Deleted != 1 || res.Kept != 1 {
		t.Fatalf("delete result = %+v want deleted 1 kept 1", res)
	}

	if have, total, _ := seedingHave(t, peer.URL, "B"); have != 2 || total != 2 {
		t.Fatalf("B after delete A: %d/%d", have, total)
	}
	getJSON(t, peer.URL+"/status", &st)
	if st.SegmentsHeld != 2 {
		t.Fatalf("held after delete = %d want 2", st.SegmentsHeld)
	}
}

func TestUnseedKeepsSegments(t *testing.T) {
	originStore := openStore(t)
	originCat := t.TempDir()
	makeGenome(t, originStore, originCat, "G", "x", map[string][]byte{"chr1": bytes.Repeat([]byte("AC"), 100)})
	cat, _ := httpapi.ScanCatalog(originCat)
	origin := httptest.NewServer(httpapi.NewHandler(originStore, cat, "", "", "", ""))
	defer origin.Close()

	peerStore := openStore(t)
	empty, _ := httpapi.ScanCatalog(t.TempDir())
	peer := httptest.NewServer(httpapi.NewHandler(peerStore, empty, "", origin.URL, t.TempDir(), ""))
	defer peer.Close()

	postJSON(t, peer.URL+"/actions/download", map[string]any{"assembly": "G"})
	waitDownload(t, peer.URL, "G")

	if code := postJSON(t, peer.URL+"/actions/unseed", map[string]any{"assembly": "G"}); code != http.StatusNoContent {
		t.Fatalf("unseed status %d", code)
	}
	var st httpapi.Status
	getJSON(t, peer.URL+"/status", &st)
	if len(st.Seeding) != 0 {
		t.Fatalf("still seeding after unseed: %+v", st.Seeding)
	}
	if st.SegmentsHeld != 1 {
		t.Fatalf("segments dropped on unseed: held=%d want 1", st.SegmentsHeld)
	}
}

func TestDeltaDownload(t *testing.T) {
	refChroms := []fasta.Chromosome{
		{Name: "chr1", Sequence: bytes.Repeat([]byte("ACGT"), 25)},
		{Name: "chr2", Sequence: bytes.Repeat([]byte("TGCA"), 25)},
	}

	originStore := openStore(t)
	originCat := t.TempDir()

	makeGenome(t, originStore, originCat, "TAIR10", "Arabidopsis thaliana", map[string][]byte{
		"chr1": refChroms[0].Sequence,
		"chr2": refChroms[1].Sequence,
	})

	ler0Chr1 := append(append([]byte(nil), refChroms[0].Sequence[:80]...), bytes.Repeat([]byte("T"), 20)...)
	ler0Chr2 := refChroms[1].Sequence
	d := &delta.Delta{
		Version:       1,
		Assembly:      "Ler0",
		Reference:     "TAIR10",
		ReferenceHash: delta.ReferenceHash(refChroms),
		TotalBases:    len(ler0Chr1) + len(ler0Chr2),
		LiteralBases:  20,
		Chromosomes: []delta.ChromDelta{
			{
				Name: "chr1", Length: len(ler0Chr1),
				Hash: "blake3:" + store.HashBytes(ler0Chr1),
				Ops: []delta.Op{
					{Type: delta.OpCopy, RefChrom: "chr1", RefStart: 0, RefEnd: 80},
					{Type: delta.OpLiteral, Bytes: bytes.Repeat([]byte("T"), 20)},
				},
			},
			{
				Name: "chr2", Length: len(ler0Chr2),
				Hash: "blake3:" + store.HashBytes(ler0Chr2),
				Ops: []delta.Op{
					{Type: delta.OpCopy, RefChrom: "chr2", RefStart: 0, RefEnd: len(ler0Chr2)},
				},
			},
		},
	}

	deltaPath := filepath.Join(t.TempDir(), "Ler0.delta.ghd")
	if err := d.Write(deltaPath); err != nil {
		t.Fatalf("write delta: %v", err)
	}
	blob, err := os.ReadFile(deltaPath)
	if err != nil {
		t.Fatal(err)
	}

	const chunkSize = 32
	var chunks []delta.Chunk
	for i := 0; i < len(blob); i += chunkSize {
		end := i + chunkSize
		if end > len(blob) {
			end = len(blob)
		}
		h, err := originStore.Put(blob[i:end])
		if err != nil {
			t.Fatalf("put chunk: %v", err)
		}
		chunks = append(chunks, delta.Chunk{Hash: h, Length: end - i})
	}
	recipe := &delta.Recipe{Assembly: "Ler0", Reference: "TAIR10", TotalSize: len(blob), Chunks: chunks}
	if err := recipe.Write(filepath.Join(originCat, "Ler0.deltarecipe.json")); err != nil {
		t.Fatalf("write recipe: %v", err)
	}

	cat, err := httpapi.ScanCatalog(originCat)
	if err != nil {
		t.Fatal(err)
	}
	origin := httptest.NewServer(httpapi.NewHandler(originStore, cat, "", "", "", ""))
	defer origin.Close()

	peerStore := openStore(t)
	empty, _ := httpapi.ScanCatalog(t.TempDir())
	peer := httptest.NewServer(httpapi.NewHandler(peerStore, empty, "", origin.URL, t.TempDir(), ""))
	defer peer.Close()

	var disc []httpapi.DiscoverEntry
	getJSON(t, peer.URL+"/discover", &disc)
	if len(disc) != 2 {
		t.Fatalf("discover = %d entries, want 2: %+v", len(disc), disc)
	}

	postJSON(t, peer.URL+"/actions/download", map[string]any{"assembly": "Ler0"})
	d1 := waitDownload(t, peer.URL, "Ler0")
	if d1.State != "done" {
		t.Fatalf("Ler0 download state %q error=%q", d1.State, d1.Error)
	}
	if d1.Total != len(chunks) {
		t.Fatalf("Ler0 total chunks %d, want %d", d1.Total, len(chunks))
	}

	have, total, ok := seedingHave(t, peer.URL, "Ler0")
	if !ok || total != len(chunks) || have != len(chunks) {
		t.Fatalf("Ler0 seeding: %d/%d ok=%v", have, total, ok)
	}

	d2 := waitDownload(t, peer.URL, "TAIR10")
	if d2.State != "done" {
		t.Fatalf("TAIR10 reference download state %q", d2.State)
	}
	haveRef, totalRef, okRef := seedingHave(t, peer.URL, "TAIR10")
	if !okRef || totalRef == 0 || haveRef != totalRef {
		t.Fatalf("TAIR10 seeding after auto-download: %d/%d ok=%v", haveRef, totalRef, okRef)
	}
}

func buildLer0Origin(t *testing.T) (*httptest.Server, int) {
	t.Helper()
	refChroms := []fasta.Chromosome{
		{Name: "chr1", Sequence: bytes.Repeat([]byte("ACGT"), 25)},
		{Name: "chr2", Sequence: bytes.Repeat([]byte("TGCA"), 25)},
	}
	originStore := openStore(t)
	originCat := t.TempDir()
	makeGenome(t, originStore, originCat, "TAIR10", "Arabidopsis thaliana", map[string][]byte{
		"chr1": refChroms[0].Sequence,
		"chr2": refChroms[1].Sequence,
	})

	ler0Chr1 := append(append([]byte(nil), refChroms[0].Sequence[:80]...), bytes.Repeat([]byte("T"), 20)...)
	ler0Chr2 := refChroms[1].Sequence
	d := &delta.Delta{
		Version: 1, Assembly: "Ler0", Reference: "TAIR10",
		ReferenceHash: delta.ReferenceHash(refChroms),
		TotalBases:    len(ler0Chr1) + len(ler0Chr2), LiteralBases: 20,
		Chromosomes: []delta.ChromDelta{
			{
				Name: "chr1", Length: len(ler0Chr1),
				Hash: "blake3:" + store.HashBytes(ler0Chr1),
				Ops: []delta.Op{
					{Type: delta.OpCopy, RefChrom: "chr1", RefStart: 0, RefEnd: 80},
					{Type: delta.OpLiteral, Bytes: bytes.Repeat([]byte("T"), 20)},
				},
			},
			{
				Name: "chr2", Length: len(ler0Chr2),
				Hash: "blake3:" + store.HashBytes(ler0Chr2),
				Ops: []delta.Op{
					{Type: delta.OpCopy, RefChrom: "chr2", RefStart: 0, RefEnd: len(ler0Chr2)},
				},
			},
		},
	}
	deltaPath := filepath.Join(t.TempDir(), "Ler0.delta.ghd")
	if err := d.Write(deltaPath); err != nil {
		t.Fatalf("write delta: %v", err)
	}
	blob, err := os.ReadFile(deltaPath)
	if err != nil {
		t.Fatal(err)
	}
	const chunkSize = 32
	var chunks []delta.Chunk
	for i := 0; i < len(blob); i += chunkSize {
		end := i + chunkSize
		if end > len(blob) {
			end = len(blob)
		}
		h, err := originStore.Put(blob[i:end])
		if err != nil {
			t.Fatalf("put chunk: %v", err)
		}
		chunks = append(chunks, delta.Chunk{Hash: h, Length: end - i})
	}
	recipe := &delta.Recipe{Assembly: "Ler0", Reference: "TAIR10", TotalSize: len(blob), Chunks: chunks}
	if err := recipe.Write(filepath.Join(originCat, "Ler0.deltarecipe.json")); err != nil {
		t.Fatalf("write recipe: %v", err)
	}
	cat, err := httpapi.ScanCatalog(originCat)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(httpapi.NewHandler(originStore, cat, "", "", "", ""))
	t.Cleanup(srv.Close)
	return srv, len(chunks)
}

func TestDeltaUnseed(t *testing.T) {
	origin, _ := buildLer0Origin(t)

	peerStore := openStore(t)
	empty, _ := httpapi.ScanCatalog(t.TempDir())
	peer := httptest.NewServer(httpapi.NewHandler(peerStore, empty, "", origin.URL, t.TempDir(), ""))
	defer peer.Close()

	postJSON(t, peer.URL+"/actions/download", map[string]any{"assembly": "Ler0"})
	if d := waitDownload(t, peer.URL, "Ler0"); d.State != "done" {
		t.Fatalf("Ler0 download: %q %q", d.State, d.Error)
	}
	waitDownload(t, peer.URL, "TAIR10")

	var st httpapi.Status
	getJSON(t, peer.URL+"/status", &st)
	heldBefore := st.SegmentsHeld

	if code := postJSON(t, peer.URL+"/actions/unseed", map[string]any{"assembly": "Ler0"}); code != http.StatusNoContent {
		t.Fatalf("unseed status %d", code)
	}

	getJSON(t, peer.URL+"/status", &st)
	for _, s := range st.Seeding {
		if s.Assembly == "Ler0" {
			t.Fatalf("Ler0 still in seeding after unseed")
		}
	}
	if st.SegmentsHeld != heldBefore {
		t.Fatalf("unseed freed chunks: held %d→%d, want unchanged", heldBefore, st.SegmentsHeld)
	}
}

func TestDeltaDelete(t *testing.T) {
	origin, numChunks := buildLer0Origin(t)

	peerStore := openStore(t)
	empty, _ := httpapi.ScanCatalog(t.TempDir())
	peer := httptest.NewServer(httpapi.NewHandler(peerStore, empty, "", origin.URL, t.TempDir(), ""))
	defer peer.Close()

	postJSON(t, peer.URL+"/actions/download", map[string]any{"assembly": "Ler0"})
	if d := waitDownload(t, peer.URL, "Ler0"); d.State != "done" {
		t.Fatalf("Ler0 download: %q %q", d.State, d.Error)
	}
	waitDownload(t, peer.URL, "TAIR10")

	var st httpapi.Status
	getJSON(t, peer.URL+"/status", &st)
	heldBefore := st.SegmentsHeld

	resp, err := http.Post(peer.URL+"/actions/delete", "application/json", bytes.NewReader([]byte(`{"assembly":"Ler0"}`)))
	if err != nil {
		t.Fatal(err)
	}
	var res httpapi.DeleteResult
	json.NewDecoder(resp.Body).Decode(&res)
	resp.Body.Close()

	if res.Deleted != numChunks || res.Kept != 0 {
		t.Fatalf("delete result = %+v, want deleted %d kept 0", res, numChunks)
	}

	getJSON(t, peer.URL+"/status", &st)
	if st.SegmentsHeld != heldBefore-numChunks {
		t.Fatalf("held %d→%d, want %d", heldBefore, st.SegmentsHeld, heldBefore-numChunks)
	}
	for _, s := range st.Seeding {
		if s.Assembly == "Ler0" {
			t.Fatalf("Ler0 still seeding after delete")
		}
	}
	if _, _, ok := seedingHave(t, peer.URL, "TAIR10"); !ok {
		t.Fatalf("TAIR10 gone after Ler0 delete")
	}
}

func TestDiscoverStaticMirrorRegistryJSON(t *testing.T) {
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/registry.json":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`[{"assembly":"Phypa_V3","organism":"Physcomitrium patens","version":1,"segments":1,"bases":4,"kind":"manifest"}]`))
		case "/genomes/Phypa_V3/manifest":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"version":1,"assembly":"Phypa_V3","chromosomes":[{"name":"chr1","length":4,"hash":"blake3:abcd","segments":[{"hash":"blake3:1234","length":4}]}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mirror.Close()

	peerStore := openStore(t)
	empty, _ := httpapi.ScanCatalog(t.TempDir())
	peer := httptest.NewServer(httpapi.NewHandler(peerStore, empty, "", mirror.URL, t.TempDir(), ""))
	defer peer.Close()

	var disc []httpapi.DiscoverEntry
	getJSON(t, peer.URL+"/discover", &disc)
	if len(disc) != 1 || disc[0].Assembly != "Phypa_V3" {
		t.Fatalf("discover = %+v, want [Phypa_V3]", disc)
	}
}
