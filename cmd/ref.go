package cmd

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/seqref"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
	"github.com/luizeduardocarvalho/genomehub/internal/vault"
	"github.com/spf13/cobra"
	"github.com/zeebo/blake3"
)

var (
	refManifestPath string

	vaultRefVaultID    string
	vaultRefServer     string
	vaultRefAdminKey   string
	vaultRefDigestOnly bool

	regionRefFlag  string
	regionSpecs    []string
	regionOutPath  string
	regionIdentity string
)

var refCmd = &cobra.Command{
	Use:   "ref <assembly>",
	Short: "Print a canonical content-addressed Sequence Reference for a public genome",
	Long: `Prints an opaque, digest-pinned GenomeHub Sequence Reference (ADR 0008):

  genomehub:public/<assembly>@blake3:<digest>

Reads either --manifest <path> or the locally cached manifest in
~/.genomehub/manifests/<assembly>.manifest.json.`,
	Args: cobra.MaximumNArgs(1),
	RunE: runPublicRef,
}

var vaultRefCmd = &cobra.Command{
	Use:   "ref <assembly>",
	Short: "Print a canonical content-addressed Sequence Reference for a vault dataset",
	Long: `Prints an opaque, digest-pinned GenomeHub Sequence Reference (ADR 0008):

  genomehub:vault/<vault-id>/<assembly>@blake3:<digest>
  genomehub:vault/<vault-id>@blake3:<digest>    (with --digest-only)

The digest hashes the canonical plaintext dataset content, so the reference
stays valid across 'vault rekey' and matches 'genomehub ref' after
'vault publish'. Resolves against a local vault store, --server, or
~/.genomehub/vaults.json.`,
	Args: cobra.ExactArgs(1),
	RunE: runVaultRef,
}

var regionCmd = &cobra.Command{
	Use:   "region --ref <ref> --region <chr:start-end>",
	Short: "Extract 1-based genomic region(s) from a Sequence Reference",
	Long: `Extracts one or more 1-based inclusive genomic intervals from a
genomehub:vault/... or genomehub:public/... Sequence Reference, verifying the
canonical dataset digest before writing FASTA output.`,
	RunE: runRegionRef,
}

func init() {
	refCmd.Flags().StringVar(&refManifestPath, "manifest", "", "path to a public .manifest.json file (default: ~/.genomehub/manifests/<assembly>.manifest.json)")
	rootCmd.AddCommand(refCmd)

	vaultRefCmd.Flags().StringVar(&vaultRefVaultID, "vault", "", "vault ID (required unless --server is set)")
	vaultRefCmd.Flags().StringVar(&vaultRefServer, "server", "", "remote vault server URL (optional; falls back to local vault or ~/.genomehub/vaults.json)")
	vaultRefCmd.Flags().StringVar(&vaultRefAdminKey, "admin-key", "", "expected vault admin Ed25519 sign_pub hex or researcher.pub path")
	vaultRefCmd.Flags().BoolVar(&vaultRefDigestOnly, "digest-only", false, "omit the assembly name from the printed reference")
	vaultCmd.AddCommand(vaultRefCmd)

	regionCmd.Flags().StringVar(&regionRefFlag, "ref", "", "GenomeHub Sequence Reference (genomehub:vault/... or genomehub:public/...) (required)")
	regionCmd.Flags().StringArrayVar(&regionSpecs, "region", nil, "1-based inclusive interval(s) to extract, repeatable (e.g. --region chr1:1-1000) (required)")
	regionCmd.Flags().StringVar(&regionOutPath, "out", "", "output FASTA path (default: stdout)")
	regionCmd.Flags().StringVar(&regionIdentity, "identity", "", "researcher private key override for vault references")
	_ = regionCmd.MarkFlagRequired("ref")
	_ = regionCmd.MarkFlagRequired("region")
	rootCmd.AddCommand(regionCmd)
}

func vaultRegistryPath() string {
	return filepath.Join(filepath.Dir(storeDir), "vaults.json")
}

func runPublicRef(_ *cobra.Command, args []string) error {
	var mPath string
	if strings.TrimSpace(refManifestPath) != "" {
		mPath = refManifestPath
	} else {
		if len(args) == 0 {
			return fmt.Errorf("pass an <assembly> name or --manifest <path>")
		}
		asm := strings.TrimSpace(args[0])
		if strings.HasSuffix(asm, ".json") {
			if _, err := os.Stat(asm); err == nil {
				mPath = asm
			}
		}
		if mPath == "" {
			mPath = filepath.Join(manifestCacheDir(), asm+".manifest.json")
		}
	}
	m, err := manifest.Read(mPath)
	if err != nil {
		return fmt.Errorf("read public manifest %s: %w", mPath, err)
	}
	fmt.Println(seqref.ForPublic(m).String())
	return nil
}

func runVaultRef(_ *cobra.Command, args []string) error {
	assembly := strings.TrimSpace(args[0])
	if assembly == "" {
		return fmt.Errorf("assembly name is required")
	}

	serverURL := strings.TrimSpace(vaultRefServer)
	adminKey := strings.TrimSpace(vaultRefAdminKey)
	idPath := strings.TrimSpace(vaultIdentityPath)
	vaultID := strings.TrimSpace(vaultRefVaultID)

	// 1. Direct local vault store when no --server is passed and local vault exists.
	if serverURL == "" && vaultID != "" {
		vDir, err := vaultDir(vaultID)
		if err != nil {
			return err
		}
		if _, statErr := os.Stat(filepath.Join(vDir, "vault.json")); statErr == nil {
			id, err := loadVaultIdentityFrom(idPath)
			if err != nil {
				return err
			}
			vm, _, err := loadLocalVaultManifest(vDir, assembly, "", id)
			if err != nil {
				return err
			}
			fmt.Println(seqref.ForVault(vm, vaultRefDigestOnly).String())
			return nil
		}
		// Fall back to ~/.genomehub/vaults.json for remote vault resolution.
		reg := seqref.NewVaultRegistry(vaultRegistryPath())
		cfg, err := reg.Lookup(vaultID)
		if err != nil {
			return fmt.Errorf("vault %q not found locally and %w", vaultID, err)
		}
		serverURL = cfg.ServerURL
		if adminKey == "" {
			adminKey = cfg.AdminKey
		}
		if idPath == "" {
			idPath = cfg.IdentityPath
		}
	}

	if serverURL == "" {
		return fmt.Errorf("specify --vault <vault-id> or --server <url>")
	}
	id, err := loadVaultIdentityFrom(idPath)
	if err != nil {
		return err
	}
	sess, err := openRemoteVaultSessionWithAdmin(serverURL, id, "", adminKey)
	if err != nil {
		return err
	}
	defer sess.Close()
	if vaultID != "" && sess.roster.VaultID != vaultID {
		return fmt.Errorf("vault server returned vault %q, expected %q", sess.roster.VaultID, vaultID)
	}
	vm, err := sess.fetchManifest(assembly)
	if err != nil {
		return err
	}
	fmt.Println(seqref.ForVault(vm, vaultRefDigestOnly).String())
	return nil
}

// resolvedVaultTarget abstracts either a local encrypted vault store or a
// remote vault server session resolved from a genomehub:vault/... reference.
type resolvedVaultTarget struct {
	vm         *vault.VaultManifest
	remote     *remoteVaultSession
	localStore *store.Store
}

func (t *resolvedVaultTarget) Close() {
	if t.remote != nil {
		t.remote.Close()
	}
	if t.localStore != nil {
		_ = t.localStore.Close()
	}
}

func (t *resolvedVaultTarget) fetchSegment(seg vault.VaultSegment) ([]byte, error) {
	if t.remote != nil {
		return t.remote.fetchSegment(seg)
	}
	hash := strings.TrimPrefix(seg.Hash, "blake3:")
	blob, err := t.localStore.Get(hash)
	if err != nil {
		return nil, fmt.Errorf("local vault segment %s: %w", hash, err)
	}
	if store.HashBytes(blob) != hash {
		return nil, fmt.Errorf("encrypted segment %s BLAKE3 mismatch", hash)
	}
	segKey, err := seg.DecodeKey()
	if err != nil {
		return nil, err
	}
	return vault.OpenSegment(blob, segKey)
}

func (t *resolvedVaultTarget) streamToWriter(dst io.Writer, stripQual bool, chromFilter map[string]struct{}) error {
	if t.remote != nil {
		if t.vm.Format == vault.FormatFASTA && len(chromFilter) > 0 {
			filtered := *t.vm
			filtered.Streams = nil
			for _, st := range t.vm.Streams {
				if _, ok := chromFilter[st.Name]; ok {
					filtered.Streams = append(filtered.Streams, st)
				}
			}
			return t.remote.streamDatasetToWriter(&filtered, dst, false)
		}
		return t.remote.streamDatasetToWriter(t.vm, dst, stripQual)
	}
	if t.vm.Format == vault.FormatFASTA {
		for _, st := range t.vm.Streams {
			if len(chromFilter) > 0 {
				if _, ok := chromFilter[st.Name]; !ok {
					continue
				}
			}
			var seq []byte
			for _, seg := range st.Segments {
				plain, err := t.fetchSegment(seg)
				if err != nil {
					return err
				}
				seq = append(seq, plain...)
			}
			if got := "blake3:" + store.HashBytes(seq); got != st.Hash {
				return fmt.Errorf("stream %s integrity check failed", st.Name)
			}
			if err := fasta.WriteTo(dst, []fasta.Chromosome{{Name: st.Name, Sequence: seq}}); err != nil {
				return err
			}
		}
		return nil
	}
	if stripQual && t.vm.Format == vault.FormatFASTQ {
		pr, pw := io.Pipe()
		errCh := make(chan error, 1)
		go func() {
			_, serr := vault.StripFASTQQuality(pr, dst)
			_ = pr.CloseWithError(serr)
			errCh <- serr
		}()
		var werr error
		for _, st := range t.vm.Streams {
			h := blake3.New()
			for _, seg := range st.Segments {
				plain, err := t.fetchSegment(seg)
				if err != nil {
					werr = err
					break
				}
				_, _ = h.Write(plain)
				if _, err := pw.Write(plain); err != nil {
					werr = err
					break
				}
			}
			if werr != nil {
				break
			}
			if got := "blake3:" + hex.EncodeToString(h.Sum(nil)); got != st.Hash {
				werr = fmt.Errorf("stream %s integrity check failed", st.Name)
				break
			}
		}
		_ = pw.CloseWithError(werr)
		serr := <-errCh
		if werr != nil {
			return werr
		}
		return serr
	}
	return fmt.Errorf("unsupported vault format %q", t.vm.Format)
}

func loadLocalVaultManifest(vDir, assembly, digestHex string, id *vault.Identity) (*vault.VaultManifest, *vault.Roster, error) {
	r, err := vault.LoadRoster(filepath.Join(vDir, "vault.json"))
	if err != nil {
		return nil, nil, err
	}
	keys, err := r.UnwrapVaultKeysOrdered(id)
	if err != nil {
		return nil, nil, fmt.Errorf("unlock vault %q: %w", r.VaultID, err)
	}
	mDir := filepath.Join(vDir, "manifests")
	var vm *vault.VaultManifest
	if assembly != "" {
		var lastErr error
		for _, k := range keys {
			opaqueID := vault.OpaqueManifestID(k, assembly)
			enc, err := os.ReadFile(filepath.Join(mDir, opaqueID+".manifest.enc"))
			if err != nil {
				lastErr = err
				continue
			}
			opened, err := vault.OpenManifest(k, enc)
			if err != nil {
				lastErr = err
				continue
			}
			vm = opened
			break
		}
		if vm == nil {
			return nil, nil, fmt.Errorf("assembly %q not found in local vault %q: %w", assembly, r.VaultID, lastErr)
		}
	} else {
		entries, err := os.ReadDir(mDir)
		if err != nil {
			return nil, nil, err
		}
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".manifest.enc") {
				continue
			}
			enc, err := os.ReadFile(filepath.Join(mDir, ent.Name()))
			if err != nil {
				continue
			}
			opened, _, err := vault.OpenManifestAnyKey(keys, enc)
			if err != nil {
				continue
			}
			if seqref.VaultDatasetDigest(opened) == digestHex {
				vm = opened
				break
			}
		}
		if vm == nil {
			return nil, nil, fmt.Errorf("no dataset in local vault %q matches blake3:%s", r.VaultID, digestHex)
		}
	}
	return vm, r, nil
}

func (vs *remoteVaultSession) fetchManifestByDigest(digestHex string) (*vault.VaultManifest, error) {
	raw, err := vaultSignedGET(vs.base, "/manifests", vs.id)
	if err != nil {
		return nil, err
	}
	var list struct {
		Manifests []string `json:"manifests"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	for _, opaqueID := range list.Manifests {
		enc, err := vaultSignedGET(vs.base, "/manifests/"+opaqueID, vs.id)
		if err != nil {
			continue
		}
		vm, _, err := vault.OpenManifestAnyKey(vs.vaultKeys, enc)
		if err != nil {
			continue
		}
		if seqref.VaultDatasetDigest(vm) == digestHex {
			return vm, nil
		}
	}
	return nil, fmt.Errorf("no dataset in vault %q matches blake3:%s", vs.roster.VaultID, digestHex)
}

func resolveVaultRefTarget(ref seqref.Reference, cacheMax, identityOverride string) (*resolvedVaultTarget, error) {
	reg := seqref.NewVaultRegistry(vaultRegistryPath())
	if cfg, err := reg.Lookup(ref.VaultID); err == nil {
		idPath := strings.TrimSpace(identityOverride)
		if idPath == "" {
			idPath = cfg.IdentityPath
		}
		id, err := loadVaultIdentityFrom(idPath)
		if err != nil {
			return nil, err
		}
		effCache := strings.TrimSpace(cacheMax)
		if effCache == "" {
			effCache = cfg.CacheMax
		}
		sess, err := openRemoteVaultSessionWithAdmin(cfg.ServerURL, id, effCache, cfg.AdminKey)
		if err != nil {
			return nil, err
		}
		if sess.roster.VaultID != ref.VaultID {
			sess.Close()
			return nil, fmt.Errorf("vault server returned vault %q, expected %q", sess.roster.VaultID, ref.VaultID)
		}
		var vm *vault.VaultManifest
		if ref.Assembly != "" {
			vm, err = sess.fetchManifest(ref.Assembly)
		} else {
			vm, err = sess.fetchManifestByDigest(ref.Digest)
		}
		if err != nil {
			sess.Close()
			return nil, err
		}
		if got := seqref.VaultDatasetDigest(vm); got != ref.Digest {
			sess.Close()
			return nil, fmt.Errorf("digest mismatch: reference pins blake3:%s, vault manifest computes blake3:%s", ref.Digest, got)
		}
		return &resolvedVaultTarget{vm: vm, remote: sess}, nil
	}

	// Fallback: check local vault store under ~/.genomehub/vaults/<vault-id>.
	vDir, err := vaultDir(ref.VaultID)
	if err != nil {
		return nil, err
	}
	if _, statErr := os.Stat(filepath.Join(vDir, "vault.json")); statErr != nil {
		return nil, fmt.Errorf("%w: %s (configure via 'genomehub agent vault-add' or initialize locally)", seqref.ErrVaultNotConfigured, ref.VaultID)
	}
	id, err := loadVaultIdentityFrom(identityOverride)
	if err != nil {
		return nil, err
	}
	vm, _, err := loadLocalVaultManifest(vDir, ref.Assembly, ref.Digest, id)
	if err != nil {
		return nil, err
	}
	if got := seqref.VaultDatasetDigest(vm); got != ref.Digest {
		return nil, fmt.Errorf("digest mismatch: reference pins blake3:%s, vault manifest computes blake3:%s", ref.Digest, got)
	}
	vs, err := store.Open(filepath.Join(vDir, "segments"))
	if err != nil {
		return nil, fmt.Errorf("open local vault store: %w", err)
	}
	return &resolvedVaultTarget{vm: vm, localStore: vs}, nil
}

func resolvePublicRefManifest(ref seqref.Reference) (*manifest.Manifest, *store.Store, error) {
	mPath := filepath.Join(manifestCacheDir(), ref.Assembly+".manifest.json")
	m, err := manifest.Read(mPath)
	if err != nil {
		return nil, nil, fmt.Errorf("public manifest %s not cached locally: %w", ref.Assembly, err)
	}
	if got := seqref.PublicDatasetDigest(m); got != ref.Digest {
		return nil, nil, fmt.Errorf("digest mismatch: reference pins blake3:%s, public manifest computes blake3:%s", ref.Digest, got)
	}
	s, err := openStore(storeDir)
	if err != nil {
		return nil, nil, fmt.Errorf("open public store: %w", err)
	}
	return m, s, nil
}

func verifyRef(rawRef, identityOverride string) error {
	ref, err := seqref.Parse(rawRef)
	if err != nil {
		return err
	}
	if ref.Kind == seqref.KindVault {
		target, err := resolveVaultRefTarget(ref, "", identityOverride)
		if err != nil {
			return err
		}
		defer target.Close()

		for _, st := range target.vm.Streams {
			h := blake3.New()
			var length int64
			for _, seg := range st.Segments {
				plain, err := target.fetchSegment(seg)
				if err != nil {
					return fmt.Errorf("stream %s segment %s: %w", st.Name, seg.Hash, err)
				}
				_, _ = h.Write(plain)
				length += int64(len(plain))
			}
			gotHash := "blake3:" + hex.EncodeToString(h.Sum(nil))
			if gotHash != st.Hash {
				return fmt.Errorf("stream %s hash mismatch: got %s, want %s", st.Name, gotHash, st.Hash)
			}
			fmt.Printf("OK    %s (%d bp)\n", st.Name, length)
		}
		fmt.Printf("verified %s (blake3:%s)\n", ref.String(), ref.Digest)
		return nil
	}

	m, s, err := resolvePublicRefManifest(ref)
	if err != nil {
		return err
	}
	defer s.Close()
	for _, c := range m.Chromosomes {
		h := blake3.New()
		for _, seg := range c.Segments {
			hash := strings.TrimPrefix(seg.Hash, "blake3:")
			data, err := s.Get(hash)
			if err != nil {
				return fmt.Errorf("chromosome %s missing segment %s: %w", c.Name, hash, err)
			}
			if store.HashBytes(data) != hash {
				return fmt.Errorf("chromosome %s corrupted segment %s", c.Name, hash)
			}
			_, _ = h.Write(data)
		}
		if got := "blake3:" + hex.EncodeToString(h.Sum(nil)); got != c.Hash {
			return fmt.Errorf("chromosome %s hash mismatch", c.Name)
		}
		fmt.Printf("OK    %s (%d bp)\n", c.Name, c.Length)
	}
	fmt.Printf("verified %s (blake3:%s)\n", ref.String(), ref.Digest)
	return nil
}

func runRegionRef(_ *cobra.Command, _ []string) error {
	ref, err := seqref.Parse(regionRefFlag)
	if err != nil {
		return err
	}
	regions, err := loadRegions(regionSpecs, "")
	if err != nil {
		return err
	}
	if len(regions) == 0 {
		return fmt.Errorf("at least one --region is required")
	}

	var extracted []fasta.Chromosome
	if ref.Kind == seqref.KindVault {
		target, err := resolveVaultRefTarget(ref, "", regionIdentity)
		if err != nil {
			return err
		}
		defer target.Close()
		if target.vm.Format != vault.FormatFASTA {
			return fmt.Errorf("region extraction requires a FASTA dataset (got %q)", target.vm.Format)
		}
		byName := make(map[string]vault.VaultStream, len(target.vm.Streams))
		names := make([]string, 0, len(target.vm.Streams))
		for _, st := range target.vm.Streams {
			byName[st.Name] = st
			names = append(names, st.Name)
		}
		for _, r := range regions {
			st, ok := byName[r.Chrom]
			if !ok {
				return fmt.Errorf("chromosome %q not found (available: %s)", r.Chrom, strings.Join(names, ", "))
			}
			start, end, err := r.Resolve(int(st.Length))
			if err != nil {
				return err
			}
			segLens := make([]int, len(st.Segments))
			for i, seg := range st.Segments {
				segLens[i] = seg.PlainLen
			}
			fi, li, ss, se, err := fasta.OverlappingSegments(segLens, start, end)
			if err != nil {
				return err
			}
			var buf []byte
			for i := fi; i <= li; i++ {
				plain, err := target.fetchSegment(st.Segments[i])
				if err != nil {
					return err
				}
				buf = append(buf, plain...)
			}
			if se > len(buf) {
				return fmt.Errorf("decrypted segments shorter than expected (%d < %d)", len(buf), se)
			}
			seq := make([]byte, se-ss)
			copy(seq, buf[ss:se])
			extracted = append(extracted, fasta.Chromosome{
				Name:     r.Header(start, end),
				Sequence: seq,
			})
		}
	} else {
		m, s, err := resolvePublicRefManifest(ref)
		if err != nil {
			return err
		}
		defer s.Close()
		plans, _, err := planManifestRegions(m, regions)
		if err != nil {
			return err
		}
		extracted, err = assemblePlannedRegions(s, plans)
		if err != nil {
			return err
		}
	}

	var out io.Writer = os.Stdout
	if strings.TrimSpace(regionOutPath) != "" && regionOutPath != "-" {
		f, err := os.Create(regionOutPath)
		if err != nil {
			return err
		}
		defer f.Close()
		out = f
	}
	return fasta.WriteTo(out, extracted)
}
