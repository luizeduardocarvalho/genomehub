package cmd

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

func TestDashSaveLocalFASTA(t *testing.T) {
	// Set up a simulated remote node with one imported genome.
	remoteDir := t.TempDir()
	remoteStore, err := store.Open(filepath.Join(remoteDir, "segments"))
	if err != nil {
		t.Fatal(err)
	}
	defer remoteStore.Close()

	chroms := []fasta.Chromosome{
		{Name: "chr1", Sequence: []byte("ACGTACGTACGTACGTACGTACGTACGTACGT")},
		{Name: "chr2", Sequence: []byte("TTTTGGGGCCCCAAAA")},
	}
	var mChroms []manifest.Chromosome
	for _, c := range chroms {
		h, err := remoteStore.Put(c.Sequence)
		if err != nil {
			t.Fatal(err)
		}
		mChroms = append(mChroms, manifest.Chromosome{
			Name:   c.Name,
			Length: len(c.Sequence),
			Hash:   "blake3:" + store.HashBytes(c.Sequence),
			Segments: []manifest.Segment{{
				Hash:   "blake3:" + h,
				Length: len(c.Sequence),
			}},
		})
	}
	m := manifest.Manifest{
		Assembly:    "RemoteRef",
		Version:     1,
		Chromosomes: mChroms,
	}
	catDir := filepath.Join(remoteDir, "catalog")
	if err := os.MkdirAll(catDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := m.Write(filepath.Join(catDir, "RemoteRef.manifest.json")); err != nil {
		t.Fatal(err)
	}
	cat, err := httpapi.ScanCatalog(catDir)
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(httpapi.NewHandler(remoteStore, cat, "", "", "", ""))
	defer srv.Close()

	// Point local client store and output dir to separate fresh temp dirs.
	clientDir := t.TempDir()
	origStore := storeDir
	storeDir = filepath.Join(clientDir, "segments")
	defer func() { storeDir = origStore }()

	outDir := filepath.Join(clientDir, "downloads")
	dm := newDashModel(srv.URL, "", srv.URL, time.Second)
	dm.outDir = outDir
	dm.active = tabSeeding
	dm.st.Seeding = []httpapi.Seeding{{Assembly: "RemoteRef", Have: 2, Total: 2}}

	nextModel, cmd := dm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'L'}})
	if cmd == nil {
		t.Fatalf("expected non-nil tea.Cmd on pressing L")
	}
	dm = nextModel.(dashModel)
	if !strings.Contains(dm.flash, "saving RemoteRef") {
		t.Fatalf("unexpected pending flash: %q", dm.flash)
	}

	msg := cmd()
	act, ok := msg.(actionMsg)
	if !ok {
		t.Fatalf("expected actionMsg, got %T", msg)
	}
	if act.err != nil {
		t.Fatalf("saveLocalCmd failed: %v", act.err)
	}
	if !strings.Contains(act.text, "RemoteRef.fa") {
		t.Fatalf("expected output path in actionMsg text, got %q", act.text)
	}

	got, err := fasta.Read(filepath.Join(outDir, "RemoteRef.fa"))
	if err != nil {
		t.Fatalf("read saved FASTA: %v", err)
	}
	if len(got) != len(chroms) {
		t.Fatalf("got %d chromosomes, want %d", len(got), len(chroms))
	}
	for i := range chroms {
		if got[i].Name != chroms[i].Name || !bytes.Equal(got[i].Sequence, chroms[i].Sequence) {
			t.Fatalf("chromosome %d mismatch", i)
		}
	}
}

func TestSaveLocalFASTARejectsUnsafeName(t *testing.T) {
	dir := t.TempDir()
	if _, _, _, _, err := saveLocalFASTA("http://127.0.0.1:1", "", "../escape", dir, filepath.Join(dir, "seg")); err == nil {
		t.Fatalf("expected error for path-traversal assembly name")
	}
}
