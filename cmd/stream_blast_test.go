package cmd

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

func setupRelatedAssembliesServer(t *testing.T) (*httptest.Server, string, string) {
	t.Helper()
	srvDir := t.TempDir()
	s, err := store.Open(filepath.Join(srvDir, "segments"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })

	segCore := []byte("AAAAACCCCCGGGGGTTTTT") // 20 bp shared across G1 and G2
	segA := []byte("ACGTACGTAC")              // 10 bp unique to G1
	segB := []byte("TGCATGCATG")              // 10 bp unique to G2

	hCore, err := s.Put(segCore)
	if err != nil {
		t.Fatal(err)
	}
	hA, err := s.Put(segA)
	if err != nil {
		t.Fatal(err)
	}
	hB, err := s.Put(segB)
	if err != nil {
		t.Fatal(err)
	}

	catDir := filepath.Join(srvDir, "catalog")
	if err := os.MkdirAll(catDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// G1: segA (offset 0..10) + segCore (offset 10..30)
	seq1 := append(append([]byte(nil), segA...), segCore...)
	m1 := manifest.Manifest{
		Version:  1,
		Assembly: "Moss1",
		Chromosomes: []manifest.Chromosome{{
			Name:   "chr1",
			Length: len(seq1),
			Hash:   "blake3:" + store.HashBytes(seq1),
			Segments: []manifest.Segment{
				{Hash: "blake3:" + hA, Length: len(segA)},
				{Hash: "blake3:" + hCore, Length: len(segCore)},
			},
		}},
	}
	if err := m1.Write(filepath.Join(catDir, "Moss1.manifest.json")); err != nil {
		t.Fatal(err)
	}

	// G2: segCore (offset 0..20) + segB (offset 20..30)
	seq2 := append(append([]byte(nil), segCore...), segB...)
	m2 := manifest.Manifest{
		Version:  1,
		Assembly: "Moss2",
		Chromosomes: []manifest.Chromosome{{
			Name:   "chr2",
			Length: len(seq2),
			Hash:   "blake3:" + store.HashBytes(seq2),
			Segments: []manifest.Segment{
				{Hash: "blake3:" + hCore, Length: len(segCore)},
				{Hash: "blake3:" + hB, Length: len(segB)},
			},
		}},
	}
	if err := m2.Write(filepath.Join(catDir, "Moss2.manifest.json")); err != nil {
		t.Fatal(err)
	}

	cat, err := httpapi.ScanCatalog(catDir)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(httpapi.NewHandler(s, cat, "", "", "", ""))
	t.Cleanup(srv.Close)
	return srv, hCore, srvDir
}

func TestStreamMultipleAssembliesToStdout(t *testing.T) {
	srv, _, _ := setupRelatedAssembliesServer(t)

	clientDir := t.TempDir()
	origStore := storeDir
	storeDir = filepath.Join(clientDir, "segments")
	defer func() { storeDir = origStore }()

	var out bytes.Buffer
	origOut := fastaStdout
	fastaStdout = &out
	defer func() { fastaStdout = origOut }()

	origSrv, origTrk, origNV, origCap := streamServer, streamTracker, streamNoVerify, streamCacheMax
	defer func() {
		streamServer, streamTracker, streamNoVerify, streamCacheMax = origSrv, origTrk, origNV, origCap
	}()
	streamServer = srv.URL
	streamTracker = "none"
	streamNoVerify = true
	streamCacheMax = "10MB"

	if err := runStream(nil, []string{"Moss1", "Moss2"}); err != nil {
		t.Fatalf("runStream failed: %v", err)
	}

	chroms, err := fasta.ReadFrom(&out)
	if err != nil {
		t.Fatalf("parse streamed FASTA: %v", err)
	}
	if len(chroms) != 2 {
		t.Fatalf("got %d streamed records, want 2", len(chroms))
	}
	if chroms[0].Name != "Moss1|chr1" || chroms[1].Name != "Moss2|chr2" {
		t.Fatalf("unexpected prefixed headers: %q, %q", chroms[0].Name, chroms[1].Name)
	}
}

func TestDedupAndStreamBlast(t *testing.T) {
	srv, hCore, _ := setupRelatedAssembliesServer(t)

	clientDir := t.TempDir()
	origStore := storeDir
	storeDir = filepath.Join(clientDir, "segments")
	defer func() { storeDir = origStore }()

	queryPath := filepath.Join(clientDir, "query.fa")
	if err := os.WriteFile(queryPath, []byte(">gene1\nCCCCCGGGGG\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Fake blastn binary: counts subject FASTA records in a counter file and
	// emits a hit on any record containing "CCCCCGGGGG" at 1-based positions 6..15.
	countFile := filepath.Join(clientDir, "subject_records.count")
	fakeBlast := filepath.Join(clientDir, "fake-blastn.sh")
	script := `#!/bin/sh
subj=""
while [ $# -gt 0 ]; do
  if [ "$1" = "-subject" ]; then
    shift
    subj="$1"
  fi
  shift
done
grep -c '^>' "$subj" >> "` + countFile + `"
awk '/^>/{name=substr($0,2); next} /CCCCCGGGGG/{pos=index($0,"CCCCCGGGGG"); printf "gene1\t%s\t100.0\t10\t0\t0\t1\t10\t%d\t%d\t1e-20\t50.0\n", name, pos, pos+9}' "$subj"
`
	if err := os.WriteFile(fakeBlast, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origQ, origM, origS, origT, origNV, origB, origO := blastQuery, blastMode, blastServer, blastTracker, blastNoVerify, blastBin, blastOut
	defer func() {
		blastQuery, blastMode, blastServer, blastTracker, blastNoVerify, blastBin, blastOut = origQ, origM, origS, origT, origNV, origB, origO
	}()

	dedupOut := filepath.Join(clientDir, "dedup.tsv")
	blastQuery = queryPath
	blastMode = "dedup"
	blastServer = srv.URL
	blastTracker = "none"
	blastNoVerify = true
	blastBin = fakeBlast
	blastOut = dedupOut

	if err := runBlast(nil, []string{"Moss1", "Moss2"}); err != nil {
		t.Fatalf("runBlast(dedup) failed: %v", err)
	}

	// Verify blastn received ONLY 3 unique segments (hA, hCore, hB), NOT 4!
	cntBytes, err := os.ReadFile(countFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(cntBytes)) != "3" {
		t.Fatalf("dedup BLAST searched %q subject records, want 3 unique segments (not 4 naive); hCore=%s", strings.TrimSpace(string(cntBytes)), hCore)
	}

	// Verify hit on hCore (offset 6..15 inside segCore) mapped to BOTH:
	//   Moss1 chr1: 10 + 6 = 16 .. 10 + 15 = 25
	//   Moss2 chr2:  0 + 6 =  6 ..  0 + 15 = 15
	gotDedup, err := os.ReadFile(dedupOut)
	if err != nil {
		t.Fatal(err)
	}
	text := string(gotDedup)
	if !strings.Contains(text, "Moss1\tgene1\tchr1\t100.0\t10\t0\t0\t1\t10\t16\t25\t") {
		t.Fatalf("missing mapped Moss1 coordinate (16..25) in dedup BLAST output:\n%s", text)
	}
	if !strings.Contains(text, "Moss2\tgene1\tchr2\t100.0\t10\t0\t0\t1\t10\t6\t15\t") {
		t.Fatalf("missing mapped Moss2 coordinate (6..15) in dedup BLAST output:\n%s", text)
	}

	// Verify stream mode produces identical mapped coordinates!
	streamOut := filepath.Join(clientDir, "stream.tsv")
	blastMode = "stream"
	blastOut = streamOut
	if err := runBlast(nil, []string{"Moss1", "Moss2"}); err != nil {
		t.Fatalf("runBlast(stream) failed: %v", err)
	}
	gotStream, err := os.ReadFile(streamOut)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotStream) != text {
		t.Fatalf("stream BLAST output differed from dedup BLAST:\nstream:\n%s\ndedup:\n%s", gotStream, text)
	}
}
