package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/luizeduardocarvalho/genomehub/internal/delta"
	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/sign"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
	"github.com/spf13/cobra"
)

var (
	mirrorCatalog  string
	mirrorOut      string
	mirrorSignKey  string
	mirrorPrune    bool
	mirrorForce    bool
	mirrorMetaOnly bool
	mirrorMinCli   string
	mirrorCliNote  string
	mirrorVerify   string
)

var mirrorCmd = &cobra.Command{
	Use:   "mirror",
	Short: "Export a catalog + store as a static object tree for a free-egress bucket/CDN",
	Long: `Writes the read API as plain files, keyed exactly as clients request them:

  segments/{hash}                 segment bytes
  genomes/{assembly}/manifest     manifest JSON
  genomes/{assembly}/manifest.sig detached signature (with --sign-key, or an
                                  existing <manifest>.sig that verifies)
  genomes/{assembly}/summary.json metadata + sequence names/lengths (for web browsing)
  deltas/{assembly}               delta blob or recipe
  pubkey                          signing public key (with --sign-key)
  registry.json                   catalog listing of every genome (for web browsing)
  client.json                     oldest client release that works (with --min-client-version)

Mirrors incrementally by default: existing segment files with matching size are
skipped without reading BadgerDB or rewriting disk, and unchanged manifests /
registry.json keep their mtime so rclone/aws s3 sync transfers only new files.
Pass --prune to remove obsolete files from the output directory, or --force to
rewrite everything unconditionally.

--metadata-only writes everything except segments (manifests, signatures,
summaries, registry.json, pubkey) straight from the catalog, without opening
the segment store. Use it to re-sign manifests or publish refreshed metadata
(e.g. after 'enrich') for a bucket whose segments are already uploaded.

--min-client-version tells clients which release they need, e.g. after
rotating the signing key. Clients from v0.6.1 on read it before downloading
and tell outdated users to update. Without the flag an existing client.json
in --out is kept, never removed.

Examples:
  genomehub mirror --catalog ./catalog --out ./static --sign-key origin.key
  genomehub mirror --catalog ./catalog --out ./static --sign-key origin.key --prune
  genomehub mirror --catalog ./catalog --out ./meta --sign-key origin.key --metadata-only
  rclone copy ./static r2:my-bucket`,
	RunE: runMirror,
}

func init() {
	mirrorCmd.Flags().StringVar(&mirrorCatalog, "catalog", ".", "directory of *.manifest.json and *.delta.* files to mirror")
	mirrorCmd.Flags().StringVar(&mirrorOut, "out", "", "output directory for the static tree (required)")
	mirrorCmd.Flags().StringVar(&mirrorSignKey, "sign-key", "", "ed25519 private key (from `keygen`); sign manifests into the tree")
	mirrorCmd.Flags().StringVar(&mirrorVerify, "verify-key", "", "without --sign-key: public key(s) existing .sig files must verify against (hex, comma-separated list, or trust-bundle file; default: genomehub's built-in keys)")
	mirrorCmd.Flags().BoolVar(&mirrorPrune, "prune", false, "delete stale segments, manifests, and deltas in --out no longer in the catalog")
	mirrorCmd.Flags().BoolVar(&mirrorForce, "force", false, "rewrite all files even when unchanged files already exist in --out")
	mirrorCmd.Flags().BoolVar(&mirrorMetaOnly, "metadata-only", false, "write manifests, signatures, summaries and registry.json only; skip segments and the store")
	mirrorCmd.Flags().StringVar(&mirrorMinCli, "min-client-version", "", "write client.json: oldest genomehub release (X.Y.Z) that works with this mirror")
	mirrorCmd.Flags().StringVar(&mirrorCliNote, "client-notice", "", "one-sentence reason shown to outdated clients (with --min-client-version)")
	mirrorCmd.MarkFlagsMutuallyExclusive("metadata-only", "prune")
	mirrorCmd.MarkFlagRequired("out")
	rootCmd.AddCommand(mirrorCmd)
}

func runMirror(_ *cobra.Command, _ []string) error {
	if mirrorMetaOnly && mirrorPrune {
		return fmt.Errorf("--metadata-only cannot be combined with --prune (it would delete every segment)")
	}
	compatJSON, err := mirrorClientCompat(mirrorMinCli, mirrorCliNote)
	if err != nil {
		return err
	}
	var s *store.Store
	if !mirrorMetaOnly {
		var err error
		if s, err = store.Open(storeDir); err != nil {
			return fmt.Errorf("open store: %w", err)
		}
		defer s.Close()
	}

	cat, err := httpapi.ScanCatalog(mirrorCatalog)
	if err != nil {
		return fmt.Errorf("scan catalog: %w", err)
	}

	var signer *sign.Signer
	if mirrorSignKey != "" {
		signer, err = sign.LoadSigner(mirrorSignKey)
		if err != nil {
			return fmt.Errorf("load sign key: %w", err)
		}
	} else if err := checkPassThroughSigs(cat, firstNonEmpty(mirrorVerify, defaultVerifyKey)); err != nil {
		return err
	}

	seen := map[string]struct{}{}     // segment hashes already handled (dedup across genomes)
	liveKeys := map[string]struct{}{} // all relative keys belonging to this mirror run
	var segWritten, segSkipped int
	var segWrittenBytes, segSkippedBytes int64

	putFile := func(key string, data []byte) error {
		liveKeys[key] = struct{}{}
		return writeMirrorIncremental(mirrorOut, key, data, mirrorForce)
	}

	writeSeg := func(hash string, expectedLen int) error {
		if mirrorMetaOnly {
			return nil
		}
		hash = strings.TrimPrefix(hash, "blake3:")
		if _, ok := seen[hash]; ok {
			return nil
		}
		key := "segments/" + hash
		liveKeys[key] = struct{}{}

		// Incremental fast path: segments are immutable and content-addressed,
		// so an existing file of the expected size does not need to be re-read
		// from BadgerDB or rewritten to disk.
		if !mirrorForce {
			if dst, err := mirrorTargetPath(mirrorOut, key); err == nil {
				if fi, serr := os.Stat(dst); serr == nil && fi.Mode().IsRegular() {
					if (expectedLen > 0 && fi.Size() == int64(expectedLen)) || (expectedLen <= 0 && fi.Size() > 0) {
						seen[hash] = struct{}{}
						segSkipped++
						segSkippedBytes += fi.Size()
						return nil
					}
				}
			}
		}

		data, err := s.Get(hash)
		if err != nil {
			return fmt.Errorf("segment %s not in store: %w", hash, err)
		}
		if err := writeMirror(mirrorOut, key, data); err != nil {
			return err
		}
		seen[hash] = struct{}{}
		segWritten++
		segWrittenBytes += int64(len(data))
		return nil
	}

	// registry.json: a browsable catalog summary (same shape as GET /registry),
	// so a static front-end can list genomes straight from the mirror.
	registry := make([]httpapi.RegistryEntry, 0, len(cat.Manifests))

	// Manifests + their segments + (optional) signatures.
	for a, path := range cat.Manifests {
		raw, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read manifest %s: %w", a, err)
		}
		if err := putFile("genomes/"+a+"/manifest", raw); err != nil {
			return err
		}
		sig, signed := mirrorSig(signer, path, raw)
		if signed {
			if err := putFile("genomes/"+a+"/manifest.sig", sig); err != nil {
				return err
			}
		}
		m, err := manifest.Parse(raw)
		if err != nil {
			return fmt.Errorf("parse manifest %s: %w", a, err)
		}
		for _, c := range m.Chromosomes {
			for _, seg := range c.Segments {
				if err := writeSeg(seg.Hash, seg.Length); err != nil {
					return err
				}
			}
		}
		summary := httpapi.NewGenomeSummary(m, httpapi.UniqueSegments(m))
		summary.Signed = signed
		sumBytes, err := json.MarshalIndent(summary, "", "  ")
		if err != nil {
			return err
		}
		if err := putFile("genomes/"+a+"/summary.json", sumBytes); err != nil {
			return err
		}
		registry = append(registry, summary.RegistryEntry)
	}

	// Raw delta blobs (skipped if superseded by a chunked recipe for the same assembly).
	for a, path := range cat.Deltas {
		if _, hasRecipe := cat.Recipes[a]; hasRecipe {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read delta %s: %w", a, err)
		}
		if err := putFile("deltas/"+a, raw); err != nil {
			return err
		}
		if sig, ok := mirrorSig(signer, path, raw); ok {
			if err := putFile("deltas/"+a+".sig", sig); err != nil {
				return err
			}
		}
		registry = append(registry, httpapi.RegistryEntry{Assembly: a, Kind: "delta", Segments: 1})
	}

	// Recipe-backed deltas: the recipe plus each of its chunk segments.
	for a, path := range cat.Recipes {
		raw, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read recipe %s: %w", a, err)
		}
		if err := putFile("deltas/"+a, raw); err != nil {
			return err
		}
		if sig, ok := mirrorSig(signer, path, raw); ok {
			if err := putFile("deltas/"+a+".sig", sig); err != nil {
				return err
			}
		}
		r, err := delta.ParseRecipe(raw)
		if err != nil {
			return fmt.Errorf("parse recipe %s: %w", a, err)
		}
		for _, ch := range r.Chunks {
			if err := writeSeg(ch.Hash, ch.Length); err != nil {
				return err
			}
		}
		registry = append(registry, httpapi.RegistryEntry{Assembly: a, Kind: "delta", Segments: len(r.Chunks)})
	}

	// Sort registry deterministically so unchanged re-mirrors produce identical bytes.
	sort.Slice(registry, func(i, j int) bool { return registry[i].Assembly < registry[j].Assembly })
	regBytes, err := json.MarshalIndent(registry, "", "  ")
	if err != nil {
		return err
	}
	if err := putFile("registry.json", regBytes); err != nil {
		return err
	}

	if signer != nil {
		if err := putFile("pubkey", []byte(signer.PublicHex()+"\n")); err != nil {
			return err
		}
	}
	if compatJSON != nil {
		if err := putFile(clientCompatFile, compatJSON); err != nil {
			return err
		}
	} else {
		// Keep a previously published requirement: dropping it silently would
		// stop warning outdated clients.
		liveKeys[clientCompatFile] = struct{}{}
	}

	pruned := 0
	if mirrorPrune {
		pruned, err = pruneMirror(mirrorOut, liveKeys)
		if err != nil {
			return fmt.Errorf("prune mirror: %w", err)
		}
	}

	totalSegs := segWritten + segSkipped
	totalBytes := segWrittenBytes + segSkippedBytes
	fmt.Printf("mirrored %d manifests, %d deltas to %s\n", len(cat.Manifests), len(cat.Deltas)+len(cat.Recipes), mirrorOut)
	if mirrorMetaOnly {
		fmt.Println("  metadata only: segments skipped")
	} else if segSkipped > 0 {
		fmt.Printf("  %d unique segments, %s (%d written / %s, %d unchanged / %s skipped)\n",
			totalSegs, fmtBytes(totalBytes), segWritten, fmtBytes(segWrittenBytes), segSkipped, fmtBytes(segSkippedBytes))
	} else {
		fmt.Printf("  %d unique segments, %s\n", totalSegs, fmtBytes(totalBytes))
	}
	if pruned > 0 {
		fmt.Printf("  pruned %d stale file(s)\n", pruned)
	}
	if signer != nil {
		fmt.Printf("  signed with %s\n", signer.PublicHex())
	}
	if compatJSON != nil {
		fmt.Printf("  clients must be v%s or newer (client.json)\n", strings.TrimPrefix(strings.TrimSpace(mirrorMinCli), "v"))
	}
	fmt.Printf("upload with e.g.: rclone copy %s r2:your-bucket\n", mirrorOut)
	return nil
}

// checkPassThroughSigs verifies every existing <file>.sig the mirror would
// publish unchanged (no --sign-key) against the trusted keys, before anything is
// written. A signature that does not verify (stale after an edit, or made with
// another key) would be published as "signed" yet rejected by every client, so
// the run stops and names each one instead.
func checkPassThroughSigs(cat *httpapi.Catalog, keySpec string) error {
	keys, err := sign.ResolvePublicKeys(keySpec)
	if err != nil {
		return fmt.Errorf("--verify-key: %w", err)
	}
	var paths []string
	for _, p := range cat.Manifests {
		paths = append(paths, p)
	}
	for a, p := range cat.Deltas {
		if _, hasRecipe := cat.Recipes[a]; !hasRecipe {
			paths = append(paths, p)
		}
	}
	for _, p := range cat.Recipes {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	var bad []string
	for _, p := range paths {
		sig, err := os.ReadFile(p + ".sig")
		if os.IsNotExist(err) {
			continue // unsigned: published without a signature, reported as unsigned
		}
		if err != nil {
			return fmt.Errorf("read %s.sig: %w", p, err)
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return fmt.Errorf("read %s: %w", p, err)
		}
		if _, ok, err := sign.VerifyAny(keys, raw, sig); err != nil || !ok {
			bad = append(bad, filepath.Base(p)+".sig")
		}
	}
	if len(bad) == 0 {
		return nil
	}
	return fmt.Errorf("%d existing signature(s) do not verify against the trusted key(s) %s:\n  %s\n"+
		"Publishing them would mark these genomes signed while every client rejects them. Either re-sign\n"+
		"with --sign-key <origin key>, pass the key they were made with via --verify-key, or delete the\n"+
		"stale .sig files to publish those genomes unsigned",
		len(bad), shortKeys(keys), strings.Join(bad, "\n  "))
}

// mirrorSig returns the detached signature to write for a manifest: a fresh one
// when a signer is supplied (over the exact served bytes), else the existing
// <manifest>.sig beside the file, which checkPassThroughSigs has verified.
func mirrorSig(signer *sign.Signer, manifestPath string, raw []byte) ([]byte, bool) {
	if signer != nil {
		return signer.Sign(raw), true
	}
	if existing, err := os.ReadFile(manifestPath + ".sig"); err == nil {
		return existing, true
	}
	return nil, false
}

func mirrorTargetPath(outDir, key string) (string, error) {
	if key == "" || strings.HasPrefix(key, "/") || strings.ContainsAny(key, "\\\x00") {
		return "", fmt.Errorf("invalid mirror key %q", key)
	}
	cleanRoot := filepath.Clean(outDir)
	p := filepath.Clean(filepath.Join(cleanRoot, filepath.FromSlash(key)))
	if !strings.HasPrefix(p, cleanRoot+string(os.PathSeparator)) {
		return "", fmt.Errorf("mirror key %q escapes output directory", key)
	}
	return p, nil
}

func writeMirror(outDir, key string, data []byte) error {
	p, err := mirrorTargetPath(outDir, key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o644)
}

func writeMirrorIncremental(outDir, key string, data []byte, force bool) error {
	p, err := mirrorTargetPath(outDir, key)
	if err != nil {
		return err
	}
	if !force {
		if existing, rerr := os.ReadFile(p); rerr == nil && bytes.Equal(existing, data) {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o644)
}

// pruneMirror removes files under segments/, genomes/, and deltas/ in outDir
// that are not present in liveKeys, plus any emptied assembly directories under
// genomes/.
func pruneMirror(outDir string, liveKeys map[string]struct{}) (int, error) {
	cleanRoot := filepath.Clean(outDir)
	pruned := 0
	for _, sub := range []string{"segments", "genomes", "deltas"} {
		base := filepath.Join(cleanRoot, sub)
		if _, err := os.Stat(base); os.IsNotExist(err) {
			continue
		}
		var dirs []string
		err := filepath.WalkDir(base, func(path string, d fs.DirEntry, werr error) error {
			if werr != nil {
				return werr
			}
			if d.IsDir() {
				if path != base {
					dirs = append(dirs, path)
				}
				return nil
			}
			rel, rerr := filepath.Rel(cleanRoot, path)
			if rerr != nil {
				return rerr
			}
			key := filepath.ToSlash(rel)
			if _, alive := liveKeys[key]; !alive {
				if rmErr := os.Remove(path); rmErr != nil && !os.IsNotExist(rmErr) {
					return rmErr
				}
				pruned++
			}
			return nil
		})
		if err != nil {
			return pruned, err
		}
		// Clean up empty directories bottom-up (e.g. genomes/<removed-assembly>).
		for i := len(dirs) - 1; i >= 0; i-- {
			_ = os.Remove(dirs[i]) // succeeds only if empty
		}
	}
	return pruned, nil
}

// mirrorClientCompat validates the --min-client-version / --client-notice pair
// and renders client.json, or returns nil when no requirement was given.
func mirrorClientCompat(minVersion, notice string) ([]byte, error) {
	minVersion = strings.TrimPrefix(strings.TrimSpace(minVersion), "v")
	notice = strings.TrimSpace(notice)
	if minVersion == "" {
		if notice != "" {
			return nil, fmt.Errorf("--client-notice needs --min-client-version")
		}
		return nil, nil
	}
	if _, ok := parseSemverCore(minVersion); !ok || strings.ContainsAny(minVersion, "-+") {
		return nil, fmt.Errorf("--min-client-version %q: want a release version like 0.6.1", minVersion)
	}
	return json.MarshalIndent(ClientCompat{MinVersion: minVersion, Message: notice}, "", "  ")
}
