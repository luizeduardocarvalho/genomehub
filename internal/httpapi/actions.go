package httpapi

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// DeleteResult reports what a cache delete removed vs kept.
type DeleteResult struct {
	Assembly string `json:"assembly"`
	Deleted  int    `json:"deleted"` // segments removed (unique to this genome)
	Kept     int    `json:"kept"`    // segments retained (shared with other held genomes)
}

// keptHashesExcluding returns the union of segment/chunk hashes referenced by
// every OTHER manifest and delta recipe in cur so deleting assembly never drops
// content shared across genomes (even across manifest and delta kinds).
func (srv *server) keptHashesExcluding(cur *Catalog, assembly string) map[string]struct{} {
	keep := map[string]struct{}{}
	for a := range cur.Manifests {
		if a == assembly {
			continue
		}
		for h := range srv.segsFor(a).hashes {
			keep[h] = struct{}{}
		}
	}
	for a := range cur.Recipes {
		if a == assembly {
			continue
		}
		for h := range srv.recipeSegsFor(a).hashes {
			keep[h] = struct{}{}
		}
	}
	return keep
}

// deleteGenome drops a genome from the local cache: it removes only the segments
// no other held genome needs (segments are shared, so blind deletion would
// corrupt others), then stops seeding it. Returns how many were freed vs kept.
func (srv *server) deleteGenome(assembly string) (DeleteResult, error) {
	// Stop any in-flight download for this assembly before inspecting or deleting
	// segments so workers cannot put segments back after deletion.
	srv.cancelAndWaitDownload(assembly)
	cur := srv.cur()

	var mine map[string]struct{}
	switch {
	case cur.Recipes[assembly] != "":
		mine = srv.recipeSegsFor(assembly).hashes
	case cur.Deltas[assembly] != "":
		// Raw-blob delta: file-served, no store entries — just unseed.
		if !srv.unseed(assembly) {
			return DeleteResult{}, fmt.Errorf("%s is not in this node's catalog", assembly)
		}
		return DeleteResult{Assembly: assembly}, nil
	case cur.Manifests[assembly] != "":
		mine = srv.segsFor(assembly).hashes
	default:
		return DeleteResult{}, fmt.Errorf("%s is not in this node's catalog", assembly)
	}

	keep := srv.keptHashesExcluding(cur, assembly)
	res := DeleteResult{Assembly: assembly}
	for h := range mine {
		if _, shared := keep[h]; shared {
			res.Kept++
			continue
		}
		if has, _ := srv.store.Has(h); has {
			if err := srv.store.Delete(h); err != nil {
				return res, err
			}
			res.Deleted++
		}
	}

	srv.unseed(assembly)
	return res, nil
}

// unseed removes a genome from the catalog so the node stops advertising/serving
// it — without touching store segments. Persisted files owned under manifestDir
// (along with detached .sig files) are deleted so they do not reappear on
// restart. Handles manifests, recipe-backed deltas, and raw-blob deltas.
func (srv *server) unseed(assembly string) bool {
	srv.catalogMu.Lock()
	old := srv.cur()
	next := &Catalog{
		Manifests: cloneMap(old.Manifests),
		Deltas:    cloneMap(old.Deltas),
		Recipes:   cloneMap(old.Recipes),
	}

	var paths []string
	if p, ok := old.Manifests[assembly]; ok {
		paths = append(paths, p)
		delete(next.Manifests, assembly)
	}
	if p, ok := old.Recipes[assembly]; ok {
		paths = append(paths, p)
		delete(next.Recipes, assembly)
	}
	if p, ok := old.Deltas[assembly]; ok {
		paths = append(paths, p)
		delete(next.Deltas, assembly)
	}
	if len(paths) == 0 {
		srv.catalogMu.Unlock()
		return false
	}

	srv.catalog.Store(next)
	srv.catalogMu.Unlock()

	// Only remove files we own (tracked under manifestDir); never delete origin files.
	if srv.manifestDir != "" {
		cleanDir := filepath.Clean(srv.manifestDir)
		for _, p := range paths {
			cleanPath := filepath.Clean(p)
			if strings.HasPrefix(cleanPath, cleanDir+string(os.PathSeparator)) {
				os.Remove(cleanPath)
				os.Remove(cleanPath + ".sig")
			}
		}
	}

	srv.mu.Lock()
	delete(srv.covCache, assembly)
	delete(srv.discCache, assembly)
	srv.mu.Unlock()
	return true
}
