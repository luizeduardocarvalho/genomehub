package cmd

import (
	"fmt"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
	"os"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/dustin/go-humanize"
	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
)

var dashOutDir string

func init() {
	dashCmd.Flags().StringVar(&dashOutDir, "output-dir", ".", "local directory where [L] writes downloaded FASTA files")
}

func (m dashModel) saveLocalCmd(assembly string) tea.Cmd {
	server := m.base
	trk := m.tracker
	outDir := m.outDir
	if strings.TrimSpace(outDir) == "" {
		outDir = "."
	}
	localStore := storeDir
	return func() tea.Msg {
		outPath, bases, fetched, skipped, err := saveLocalFASTA(server, trk, assembly, outDir, localStore)
		if err != nil {
			return actionMsg{text: "save local " + assembly, err: err}
		}
		return actionMsg{
			text: fmt.Sprintf("saved %s → %s (%s bp, %d fetched / %d cached)",
				assembly, outPath, humanize.Comma(bases), fetched, skipped),
		}
	}
}

func saveLocalFASTA(server, tracker, assembly, outDir, localStore string) (string, int64, int64, int64, error) {
	if !isSafeCacheName(assembly) {
		return "", 0, 0, 0, fmt.Errorf("unsafe assembly name %q", assembly)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", 0, 0, 0, fmt.Errorf("create output dir: %w", err)
	}
	s, err := store.Open(localStore)
	if store.IsLocked(err) {
		tmpDir, terr := os.MkdirTemp("", "genomehub-dash-*")
		if terr != nil {
			return "", 0, 0, 0, fmt.Errorf("create temporary cache: %w", terr)
		}
		defer os.RemoveAll(tmpDir)
		s, err = store.Open(filepath.Join(tmpDir, "segments"))
	}
	if err != nil {
		return "", 0, 0, 0, fmt.Errorf("open local store: %w", err)
	}
	defer s.Close()

	mirror, _, _ := resolveNetwork("", "", "", true)
	d := &downloader{
		server:   strings.TrimRight(server, "/"),
		tracker:  strings.TrimRight(tracker, "/"),
		store:    s,
		parallel: 8,
		quiet:    true,
	}
	if strings.TrimRight(mirror, "/") != d.server {
		d.mirrorFallback = mirror
	}
	chroms, err := d.fetchGenome(assembly)
	if err != nil {
		return "", 0, 0, 0, err
	}

	var totalBases int64
	for _, c := range chroms {
		totalBases += int64(len(c.Sequence))
	}

	outPath := filepath.Join(outDir, assembly+".fa")
	tmp, err := os.CreateTemp(outDir, ".gh-local-*.tmp")
	if err != nil {
		return "", 0, 0, 0, fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)

	if err := fasta.Write(tmpPath, chroms); err != nil {
		return "", 0, 0, 0, fmt.Errorf("write FASTA: %w", err)
	}
	if err := os.Rename(tmpPath, outPath); err != nil {
		return "", 0, 0, 0, fmt.Errorf("move FASTA into place: %w", err)
	}
	return outPath, totalBases, d.fetched.Load(), d.skipped.Load(), nil
}
