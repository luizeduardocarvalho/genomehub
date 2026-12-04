package httpapi

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/luizeduardocarvalho/genomehub/internal/delta"
	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

type ReconstructResult struct {
	Assembly    string `json:"assembly"`
	Path        string `json:"path"`
	Chromosomes int    `json:"chromosomes"`
	Bases       int    `json:"bases"`
	Verified    bool   `json:"verified"`
}

func (srv *server) reconstructGenome(assembly string) ([]fasta.Chromosome, error) {
	cur := srv.cur()
	if p, ok := cur.ManifestPaths[assembly]; ok {
		return reconstructManifest(srv.store, p)
	}
	if _, ok := cur.RecipePaths[assembly]; ok {
		return srv.reconstructDelta(assembly)
	}
	if _, ok := cur.DeltaPaths[assembly]; ok {
		return srv.reconstructDelta(assembly)
	}
	return nil, fmt.Errorf("%s is not held by this node", assembly)
}

func reconstructManifest(s *store.Store, manifestPath string) ([]fasta.Chromosome, error) {
	m, err := manifest.Read(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}
	const maxPreallocBytes = 16 << 20
	var chroms []fasta.Chromosome
	for _, c := range m.Chromosomes {
		if c.Length < 0 {
			return nil, fmt.Errorf("chromosome %s: invalid negative length %d", c.Name, c.Length)
		}
		seq := make([]byte, 0, min(c.Length, maxPreallocBytes))
		for _, seg := range c.Segments {
			data, err := s.Get(strings.TrimPrefix(seg.Hash, "blake3:"))
			if err != nil {
				return nil, fmt.Errorf("missing segment %s (download the genome first): %w", seg.Hash, err)
			}
			seq = append(seq, data...)
		}
		if got := "blake3:" + store.HashBytes(seq); got != c.Hash {
			return nil, fmt.Errorf("chromosome %s: integrity check failed", c.Name)
		}
		chroms = append(chroms, fasta.Chromosome{Name: c.Name, Sequence: seq})
	}
	return chroms, nil
}

func (srv *server) reconstructDelta(assembly string) ([]fasta.Chromosome, error) {
	cur := srv.cur()

	ghdPath := ""
	if recipePath, ok := cur.RecipePaths[assembly]; ok {
		r, err := delta.ReadRecipe(recipePath)
		if err != nil {
			return nil, fmt.Errorf("read delta recipe: %w", err)
		}
		if r.TotalSize < 0 {
			return nil, fmt.Errorf("invalid negative delta recipe total_size %d", r.TotalSize)
		}
		const maxPreallocBytes = 16 << 20
		blob := make([]byte, 0, min(r.TotalSize, maxPreallocBytes))
		for _, c := range r.Chunks {
			data, err := srv.store.Get(strings.TrimPrefix(c.Hash, "blake3:"))
			if err != nil {
				return nil, fmt.Errorf("missing delta chunk %s (download the genome first): %w", c.Hash, err)
			}
			blob = append(blob, data...)
		}
		tmp, err := os.CreateTemp("", "ghd-*.delta")
		if err != nil {
			return nil, err
		}
		defer os.Remove(tmp.Name())
		if _, err := tmp.Write(blob); err != nil {
			tmp.Close()
			return nil, err
		}
		tmp.Close()
		ghdPath = tmp.Name()
	} else if p, ok := cur.DeltaPaths[assembly]; ok {
		ghdPath = p
	} else {
		return nil, fmt.Errorf("%s has no delta", assembly)
	}

	d, err := delta.Read(ghdPath)
	if err != nil {
		return nil, fmt.Errorf("parse delta: %w", err)
	}
	refPath, ok := cur.ManifestPaths[d.Reference]
	if !ok {
		return nil, fmt.Errorf("reference %s not held - download it first", d.Reference)
	}
	ref, err := reconstructManifest(srv.store, refPath)
	if err != nil {
		return nil, fmt.Errorf("reconstruct reference %s: %w", d.Reference, err)
	}
	return delta.Apply(d, ref)
}

func safeName(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	if strings.ContainsAny(s, "/\\\x00:") {
		return false
	}
	return filepath.Base(s) == s
}

func (srv *server) reconstructPath(assembly, output string) (string, error) {
	if srv.manifestDir == "" {
		return "", fmt.Errorf("no default directory configured for reconstruction")
	}
	name := output
	if name == "" {
		if !safeName(assembly) {
			return "", fmt.Errorf("invalid assembly name %q", assembly)
		}
		name = assembly + ".fa"
	} else if !safeName(name) {
		return "", fmt.Errorf("invalid output filename %q (must be a plain filename, no path separators)", output)
	}

	dir := filepath.Clean(filepath.Join(filepath.Dir(srv.manifestDir), "reconstructed"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	target := filepath.Clean(filepath.Join(dir, name))
	if !strings.HasPrefix(target, dir+string(os.PathSeparator)) {
		return "", fmt.Errorf("output path escapes reconstructed directory")
	}
	if fi, err := os.Lstat(target); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("refusing to write through symlink %q", name)
	}
	return target, nil
}
