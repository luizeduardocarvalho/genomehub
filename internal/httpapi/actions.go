package httpapi

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type DeleteResult struct {
	Assembly string `json:"assembly"`
	Deleted  int    `json:"deleted"`
	Kept     int    `json:"kept"`
}

func (srv *server) keptHashesExcluding(cur *Catalog, assembly string) map[string]struct{} {
	keep := map[string]struct{}{}
	for a := range cur.ManifestPaths {
		if a == assembly {
			continue
		}
		for h := range srv.segsFor(a).hashes {
			keep[h] = struct{}{}
		}
	}
	for a := range cur.RecipePaths {
		if a == assembly {
			continue
		}
		for h := range srv.recipeSegsFor(a).hashes {
			keep[h] = struct{}{}
		}
	}
	return keep
}

func (srv *server) deleteGenome(assembly string) (DeleteResult, error) {
	srv.cancelAndWaitDownload(assembly)
	cur := srv.cur()

	var mine map[string]struct{}
	switch {
	case cur.RecipePaths[assembly] != "":
		mine = srv.recipeSegsFor(assembly).hashes
	case cur.DeltaPaths[assembly] != "":
		if !srv.unseed(assembly) {
			return DeleteResult{}, fmt.Errorf("%s is not in this node's catalog", assembly)
		}
		return DeleteResult{Assembly: assembly}, nil
	case cur.ManifestPaths[assembly] != "":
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

func (srv *server) unseed(assembly string) bool {
	srv.catalogMu.Lock()
	old := srv.cur()
	next := &Catalog{
		ManifestPaths: cloneMap(old.ManifestPaths),
		DeltaPaths:    cloneMap(old.DeltaPaths),
		RecipePaths:   cloneMap(old.RecipePaths),
	}

	var paths []string
	if p, ok := old.ManifestPaths[assembly]; ok {
		paths = append(paths, p)
		delete(next.ManifestPaths, assembly)
	}
	if p, ok := old.RecipePaths[assembly]; ok {
		paths = append(paths, p)
		delete(next.RecipePaths, assembly)
	}
	if p, ok := old.DeltaPaths[assembly]; ok {
		paths = append(paths, p)
		delete(next.DeltaPaths, assembly)
	}
	if len(paths) == 0 {
		srv.catalogMu.Unlock()
		return false
	}

	srv.catalog.Store(next)
	srv.catalogMu.Unlock()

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
