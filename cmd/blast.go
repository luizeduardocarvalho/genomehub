package cmd

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/seqref"
	"github.com/luizeduardocarvalho/genomehub/internal/sign"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
	"github.com/luizeduardocarvalho/genomehub/internal/vault"
	"github.com/spf13/cobra"
)

var (
	blastQuery         string
	blastMode          string
	blastServer        string
	blastTracker       string
	blastParallel      int
	blastVerifyKey     string
	blastNoVerify      bool
	blastCacheMax      string
	blastEvalue        string
	blastTask          string
	blastBin           string
	blastOut           string
	blastChroms        []string
	blastVaultServer   string
	blastVaultIdentity string
	blastVaultAdminKey string
	blastRefs          []string
)

var blastCmd = &cobra.Command{
	Use:   "blast --query <query.fa> <assembly> [assembly...]",
	Short: "Run BLAST across N genomes on a laptop using deduplicated segments or bounded streaming",
	Long: `Runs NCBI blastn against one or more GenomeHub assemblies without
materializing hundreds of GB of FASTAs on your laptop:

  --mode dedup   Searches each unique content-addressed segment ONCE across all
                 assemblies, then maps every hit back to exact 1-based
                 chromosome coordinates in every assembly that shares it. Cuts
                 both disk and BLAST runtime by up to 5-10x on related genomes.
  --mode stream  Streams each assembly one-by-one into 'blastn -subject -'
                 under a bounded --cache-max LRU cache (e.g. 10GB), ideal for
                 diverged genomes or large datasets on laptops with tight disk.
  --mode auto    Uses dedup when multiple manifest-backed assemblies share
                 segments; otherwise falls back to stream.

Output is tabular TSV (standard BLAST outfmt 6 with a leading 'assembly' column).

Examples:
  genomehub blast --query cold_gene.fa G1 G2 G3 --cache-max 10GB
  genomehub blast --query gene.fa --mode dedup TAIR10 Ler0 Cvi0 --out hits.tsv
  genomehub blast --query cold_gene.fa --vault http://lab-nas:8444 Sanionia_Run1 Polytrichum_Run2 --cache-max 10GB`,
	Args: cobra.ArbitraryArgs,
	RunE: runBlast,
}

func init() {
	blastCmd.Flags().StringVar(&blastQuery, "query", "", "query FASTA file for blastn (required)")
	blastCmd.Flags().StringVar(&blastMode, "mode", "auto", "execution mode: auto, dedup, or stream")
	blastCmd.Flags().StringVar(&blastServer, "server", "", "origin/mirror base URL (default: config/env or public GenomeHub R2 mirror)")
	blastCmd.Flags().StringVar(&blastTracker, "tracker", "", "tracker URL for P2P segment fetches ('none' to disable)")
	blastCmd.Flags().IntVar(&blastParallel, "parallel", 8, "number of segments to fetch concurrently")
	blastCmd.Flags().StringVar(&blastVerifyKey, "verify-key", "", "trusted ed25519 public key(s): hex, comma-separated list, or trust-bundle file")
	blastCmd.Flags().BoolVar(&blastNoVerify, "no-verify", false, "skip ed25519 signature verification even when a verify-key is configured")
	blastCmd.Flags().StringVar(&blastCacheMax, "cache-max", "", "bounded local LRU cache cap, e.g. 10GB (empty = unbounded)")
	blastCmd.Flags().StringVar(&blastEvalue, "evalue", "1e-5", "blastn expectation value (-evalue)")
	blastCmd.Flags().StringVar(&blastTask, "task", "", "optional blastn -task (e.g. megablast, dc-megablast, blastn)")
	blastCmd.Flags().StringVar(&blastBin, "blastn", "blastn", "path to the blastn binary")
	blastCmd.Flags().StringVar(&blastOut, "out", "", "output TSV file (default: stdout)")
	blastCmd.Flags().StringSliceVar(&blastChroms, "chrom", nil, "restrict search to specific chromosome(s)")
	blastCmd.Flags().StringVar(&blastVaultServer, "vault", "", "encrypted lab vault server URL (e.g. http://lab-nas:8444) to BLAST private genomes/reads directly")
	blastCmd.Flags().StringVar(&blastVaultIdentity, "vault-identity", "", "researcher private identity file for --vault (default: ~/.genomehub/researcher.key)")
	blastCmd.Flags().StringVar(&blastVaultAdminKey, "vault-admin-key", "", "expected vault admin Ed25519 sign_pub hex or researcher.pub path for --vault")
	blastCmd.Flags().StringArrayVar(&blastRefs, "ref", nil, "GenomeHub Sequence Reference(s) to BLAST (repeatable, e.g. genomehub:vault/... or genomehub:public/...)")
	blastCmd.MarkFlagRequired("query")
	rootCmd.AddCommand(blastCmd)
}

type segPlacement struct {
	Assembly    string
	Chrom       string
	ChromOffset int
}

func runBlast(_ *cobra.Command, args []string) error {
	if _, err := os.Stat(blastQuery); err != nil {
		return fmt.Errorf("query file %q: %w", blastQuery, err)
	}
	if _, err := exec.LookPath(blastBin); err != nil {
		return fmt.Errorf("%q not found in PATH (install NCBI BLAST+ or pass --blastn /path/to/blastn)", blastBin)
	}

	mode := strings.ToLower(strings.TrimSpace(blastMode))
	switch mode {
	case "auto", "dedup", "stream":
	default:
		return fmt.Errorf("invalid --mode %q (expected auto, dedup, or stream)", blastMode)
	}

	var out io.Writer = os.Stdout
	if strings.TrimSpace(blastOut) != "" {
		f, err := os.Create(blastOut)
		if err != nil {
			return fmt.Errorf("create output %q: %w", blastOut, err)
		}
		defer f.Close()
		out = f
	}

	if len(blastRefs) > 0 {
		return runSeqRefBlast(blastRefs, out)
	}
	if len(args) == 0 {
		return fmt.Errorf("pass at least one <assembly> argument or --ref <ref>")
	}
	if strings.TrimSpace(blastVaultServer) != "" {
		return runVaultBlast(mode, args, out)
	}

	server, tracker, verifyKey := resolveNetwork(blastServer, blastTracker, blastVerifyKey, blastNoVerify)
	checkServerCompat(server)

	s, err := openStore(storeDir)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer s.Close()

	if err := applyCacheLimit(s, blastCacheMax); err != nil {
		return err
	}

	var pubs []string
	if verifyKey != "" {
		pubs, err = sign.ResolvePublicKeys(verifyKey)
		if err != nil {
			return fmt.Errorf("verify key: %w", err)
		}
	}

	d := &downloader{
		server:      server,
		tracker:     tracker,
		store:       s,
		parallel:    blastParallel,
		verifyPubs:  pubs,
		trustSource: verifyKeySource(blastVerifyKey),
		chroms:      parseChromFilter(blastChroms),
		quiet:       true,
	}

	if mode == "dedup" || (mode == "auto" && len(args) > 1) {
		manifests, ok, err := d.tryLoadManifests(args)
		if err != nil && mode == "dedup" {
			return err
		}
		if ok {
			uniqueHashes, placements, naiveSegs := buildSegmentIndex(manifests, d.chroms)
			if mode == "dedup" || len(uniqueHashes) < naiveSegs {
				savedPct := 0.0
				if naiveSegs > 0 {
					savedPct = float64(naiveSegs-len(uniqueHashes)) * 100 / float64(naiveSegs)
				}
				fmt.Fprintf(os.Stderr, "dedup BLAST: searching %d unique segments (vs. %d across %d assemblies - %.1f%% deduplicated)\n",
					len(uniqueHashes), naiveSegs, len(args), savedPct)
				return runDedupBlast(d, uniqueHashes, placements, out)
			}
			fmt.Fprintf(os.Stderr, "auto mode: no shared segments across %d assemblies; switching to bounded stream mode\n", len(args))
		} else if mode == "dedup" {
			return fmt.Errorf("--mode dedup requires manifest-backed assemblies (one or more assemblies is a delta; use --mode stream)")
		}
	}

	return runStreamBlast(d, args, out)
}

func (d *downloader) tryLoadManifests(assemblies []string) ([]*manifest.Manifest, bool, error) {
	out := make([]*manifest.Manifest, 0, len(assemblies))
	for _, raw := range assemblies {
		asm := strings.TrimSpace(raw)
		body, status, err := d.get("/genomes/" + asm + "/manifest")
		if err != nil {
			return nil, false, fmt.Errorf("fetch manifest %s: %w", asm, err)
		}
		if status != http.StatusOK {
			return nil, false, nil
		}
		if err := d.handleManifestSig(asm, body); err != nil {
			return nil, false, err
		}
		var m manifest.Manifest
		if err := json.Unmarshal(body, &m); err != nil {
			return nil, false, fmt.Errorf("parse manifest %s: %w", asm, err)
		}
		if m.Assembly != asm {
			return nil, false, fmt.Errorf("manifest assembly %q does not match requested %q", m.Assembly, asm)
		}
		saveManifestCache(asm, body)
		out = append(out, &m)
	}
	return out, true, nil
}

func buildSegmentIndex(manifests []*manifest.Manifest, chromFilter map[string]struct{}) (uniqueHashes []string, placements map[string][]segPlacement, naiveCount int) {
	placements = map[string][]segPlacement{}
	seen := map[string]struct{}{}

	for _, m := range manifests {
		for _, c := range m.Chromosomes {
			if len(chromFilter) > 0 {
				if _, ok := chromFilter[c.Name]; !ok {
					continue
				}
			}
			offset := 0
			for _, seg := range c.Segments {
				naiveCount++
				hash := strings.TrimPrefix(seg.Hash, "blake3:")
				if _, ok := seen[hash]; !ok {
					seen[hash] = struct{}{}
					uniqueHashes = append(uniqueHashes, hash)
				}
				placements[hash] = append(placements[hash], segPlacement{
					Assembly:    m.Assembly,
					Chrom:       c.Name,
					ChromOffset: offset,
				})
				offset += seg.Length
			}
		}
	}
	return uniqueHashes, placements, naiveCount
}

func runDedupBlast(d *downloader, uniqueHashes []string, placements map[string][]segPlacement, out io.Writer) error {
	if len(uniqueHashes) == 0 {
		return nil
	}
	if err := d.fetchAll("dedup-blast", uniqueHashes); err != nil {
		return err
	}

	tmp, err := os.CreateTemp("", "gh-dedup-blast-*.fa")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	bw := bufio.NewWriterSize(tmp, 4*1024*1024)
	for _, hash := range uniqueHashes {
		data, err := d.store.Get(hash)
		if err != nil {
			tmp.Close()
			return fmt.Errorf("read segment %s: %w", hash, err)
		}
		if err := fasta.WriteTo(bw, []fasta.Chromosome{{Name: hash, Sequence: data}}); err != nil {
			tmp.Close()
			return err
		}
	}
	if err := bw.Flush(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	rawOut, err := execBlastn(tmpPath)
	if err != nil {
		return err
	}
	return mapDedupBlastHits(bytes.NewReader(rawOut), placements, out)
}

func mapDedupBlastHits(r io.Reader, placements map[string][]segPlacement, out io.Writer) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	hits := 0
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) < 12 {
			continue
		}
		segHash := strings.TrimPrefix(fields[1], "blake3:")
		sstart, err1 := strconv.Atoi(fields[8])
		send, err2 := strconv.Atoi(fields[9])
		if err1 != nil || err2 != nil {
			continue
		}
		locs := placements[segHash]
		for _, loc := range locs {
			row := make([]string, len(fields))
			copy(row, fields)
			row[1] = loc.Chrom
			row[8] = strconv.Itoa(loc.ChromOffset + sstart)
			row[9] = strconv.Itoa(loc.ChromOffset + send)
			if _, err := fmt.Fprintf(out, "%s\t%s\n", loc.Assembly, strings.Join(row, "\t")); err != nil {
				return err
			}
			hits++
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "mapped %d hit(s) across assemblies\n", hits)
	return nil
}

func runStreamBlast(d *downloader, assemblies []string, out io.Writer) error {
	totalHits := 0
	for i, rawAsm := range assemblies {
		asm := strings.TrimSpace(rawAsm)
		if asm == "" {
			continue
		}
		fmt.Fprintf(os.Stderr, "[%d/%d] streaming %s into %s...\n", i+1, len(assemblies), asm, blastBin)
		chroms, err := d.fetchGenome(asm)
		if err != nil {
			return fmt.Errorf("fetch %s: %w", asm, err)
		}

		tmp, err := os.CreateTemp("", "gh-stream-blast-*.fa")
		if err != nil {
			return err
		}
		tmpPath := tmp.Name()
		if err := fasta.WriteTo(tmp, chroms); err != nil {
			tmp.Close()
			os.Remove(tmpPath)
			return err
		}
		if err := tmp.Close(); err != nil {
			os.Remove(tmpPath)
			return err
		}

		rawOut, err := execBlastn(tmpPath)
		os.Remove(tmpPath)
		if err != nil {
			return fmt.Errorf("blast %s: %w", asm, err)
		}

		sc := bufio.NewScanner(bytes.NewReader(rawOut))
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if _, err := fmt.Fprintf(out, "%s\t%s\n", asm, line); err != nil {
				return err
			}
			totalHits++
		}
		if err := sc.Err(); err != nil {
			return err
		}
	}
	fmt.Fprintf(os.Stderr, "stream BLAST done: %d hit(s) across %d assembly(ies)\n", totalHits, len(assemblies))
	return nil
}

func execBlastn(subjectPath string) ([]byte, error) {
	return execBlastnWithStdin(subjectPath, nil)
}

func execBlastnFromReader(r io.Reader) ([]byte, error) {
	return execBlastnWithStdin("-", r)
}

func execBlastnWithStdin(subjectPath string, stdin io.Reader) ([]byte, error) {
	args := []string{
		"-query", blastQuery,
		"-subject", subjectPath,
		"-outfmt", "6",
	}
	if strings.TrimSpace(blastEvalue) != "" {
		args = append(args, "-evalue", blastEvalue)
	}
	if strings.TrimSpace(blastTask) != "" {
		args = append(args, "-task", blastTask)
	}
	c := exec.Command(blastBin, args...)
	if stdin != nil {
		c.Stdin = stdin
	}
	var stdout, stderr bytes.Buffer
	c.Stdout = &stdout
	c.Stderr = &stderr
	if err := c.Run(); err != nil {
		return nil, fmt.Errorf("%s failed: %w: %s", blastBin, err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

func runVaultBlast(mode string, assemblies []string, out io.Writer) error {
	idPath := strings.TrimSpace(blastVaultIdentity)
	if idPath == "" {
		idPath = defaultResearcherKeyPath()
	}
	id, err := loadVaultIdentityFrom(idPath)
	if err != nil {
		return err
	}
	sess, err := openRemoteVaultSessionWithAdmin(blastVaultServer, id, blastCacheMax, blastVaultAdminKey)
	if err != nil {
		return err
	}
	defer sess.Close()

	chromFilter := parseChromFilter(blastChroms)

	manifests := make([]*vault.VaultManifest, 0, len(assemblies))
	allFASTA := true
	for _, rawAsm := range assemblies {
		asm := strings.TrimSpace(rawAsm)
		if asm == "" {
			continue
		}
		vm, err := sess.fetchManifest(asm)
		if err != nil {
			return err
		}
		if vm.Format != vault.FormatFASTA {
			allFASTA = false
		}
		manifests = append(manifests, vm)
	}
	if len(manifests) == 0 {
		return nil
	}

	if mode == "dedup" || (mode == "auto" && len(manifests) > 1 && allFASTA) {
		if !allFASTA {
			if mode == "dedup" {
				return fmt.Errorf("--mode dedup requires assembled FASTA vault datasets (use --mode stream or --mode auto for FASTQ/raw reads)")
			}
		} else {
			uniqueSegs, placements, naiveSegs := buildVaultSegmentIndex(manifests, chromFilter)
			if mode == "dedup" || len(uniqueSegs) < naiveSegs {
				savedPct := 0.0
				if naiveSegs > 0 {
					savedPct = float64(naiveSegs-len(uniqueSegs)) * 100 / float64(naiveSegs)
				}
				fmt.Fprintf(os.Stderr, "vault dedup BLAST (🔒 %s): searching %d unique segments (vs. %d across %d assemblies - %.1f%% deduplicated)\n",
					sess.roster.VaultID, len(uniqueSegs), naiveSegs, len(manifests), savedPct)
				return runVaultDedupBlast(sess, uniqueSegs, placements, out)
			}
		}
	}

	totalHits := 0
	for i, vm := range manifests {
		fmt.Fprintf(os.Stderr, "[%d/%d] streaming 🔒 %s (%s) from vault %s into %s (zero-disk pipe)...\n",
			i+1, len(manifests), vm.Assembly, vm.Format, sess.roster.VaultID, blastBin)
		if vm.Format == vault.FormatBlob {
			return fmt.Errorf("vault dataset %q has format %q which is not a FASTA/FASTQ sequence", vm.Assembly, vm.Format)
		}

		pr, pw := io.Pipe()
		streamErrCh := make(chan error, 1)
		go func(vm *vault.VaultManifest) {
			var err error
			if vm.Format == vault.FormatFASTA && len(chromFilter) > 0 {
				filtered := *vm
				filtered.Streams = nil
				for _, st := range vm.Streams {
					if _, ok := chromFilter[st.Name]; ok {
						filtered.Streams = append(filtered.Streams, st)
					}
				}
				err = sess.streamDatasetToWriter(&filtered, pw, false)
			} else {
				err = sess.streamDatasetToWriter(vm, pw, vm.Format == vault.FormatFASTQ)
			}
			_ = pw.CloseWithError(err)
			streamErrCh <- err
		}(vm)

		rawOut, blastErr := execBlastnFromReader(pr)
		_ = pr.Close()
		streamErr := <-streamErrCh
		if streamErr != nil {
			return fmt.Errorf("stream vault dataset %s: %w", vm.Assembly, streamErr)
		}
		if blastErr != nil {
			return fmt.Errorf("blast %s: %w", vm.Assembly, blastErr)
		}

		sc := bufio.NewScanner(bytes.NewReader(rawOut))
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if _, err := fmt.Fprintf(out, "%s\t%s\n", vm.Assembly, line); err != nil {
				return err
			}
			totalHits++
		}
		if err := sc.Err(); err != nil {
			return err
		}
	}
	fmt.Fprintf(os.Stderr, "vault stream BLAST done: %d hit(s) across %d dataset(s) (%s over the wire)\n",
		totalHits, len(manifests), fmtBytes(sess.wireBytes))
	return nil
}

func buildVaultSegmentIndex(manifests []*vault.VaultManifest, chromFilter map[string]struct{}) (unique []vault.VaultSegment, placements map[string][]segPlacement, naiveCount int) {
	placements = map[string][]segPlacement{}
	seen := map[string]struct{}{}
	for _, vm := range manifests {
		for _, st := range vm.Streams {
			if len(chromFilter) > 0 {
				if _, ok := chromFilter[st.Name]; !ok {
					continue
				}
			}
			offset := 0
			for _, seg := range st.Segments {
				naiveCount++
				hash := strings.TrimPrefix(seg.Hash, "blake3:")
				if _, ok := seen[hash]; !ok {
					seen[hash] = struct{}{}
					unique = append(unique, seg)
				}
				placements[hash] = append(placements[hash], segPlacement{
					Assembly:    vm.Assembly,
					Chrom:       st.Name,
					ChromOffset: offset,
				})
				offset += seg.PlainLen
			}
		}
	}
	return unique, placements, naiveCount
}

func runVaultDedupBlast(sess *remoteVaultSession, unique []vault.VaultSegment, placements map[string][]segPlacement, out io.Writer) error {
	if len(unique) == 0 {
		return nil
	}
	pr, pw := io.Pipe()
	streamErrCh := make(chan error, 1)
	go func() {
		bw := bufio.NewWriterSize(pw, 256*1024)
		var werr error
		for _, seg := range unique {
			plain, err := sess.fetchSegment(seg)
			if err != nil {
				werr = fmt.Errorf("fetch vault segment %s: %w", seg.Hash, err)
				break
			}
			hash := strings.TrimPrefix(seg.Hash, "blake3:")
			if err := fasta.WriteTo(bw, []fasta.Chromosome{{Name: hash, Sequence: plain}}); err != nil {
				werr = err
				break
			}
		}
		if werr == nil {
			werr = bw.Flush()
		}
		_ = pw.CloseWithError(werr)
		streamErrCh <- werr
	}()

	rawOut, blastErr := execBlastnFromReader(pr)
	_ = pr.Close()
	streamErr := <-streamErrCh
	if streamErr != nil {
		return streamErr
	}
	if blastErr != nil {
		return blastErr
	}
	return mapDedupBlastHits(bytes.NewReader(rawOut), placements, out)
}

func runSeqRefBlast(rawRefs []string, out io.Writer) error {
	chromFilter := parseChromFilter(blastChroms)
	totalHits := 0
	for i, rawRef := range rawRefs {
		ref, err := seqref.Parse(rawRef)
		if err != nil {
			return err
		}
		label := ref.Assembly
		if label == "" {
			label = "blake3:" + ref.Digest[:12]
		}
		fmt.Fprintf(os.Stderr, "[%d/%d] streaming %s into %s...\n", i+1, len(rawRefs), ref.String(), blastBin)

		pr, pw := io.Pipe()
		streamErrCh := make(chan error, 1)

		if ref.Kind == seqref.KindVault {
			target, err := resolveVaultRefTarget(ref, blastCacheMax, blastVaultIdentity)
			if err != nil {
				_ = pr.Close()
				_ = pw.Close()
				return err
			}
			if target.vm.Format == vault.FormatBlob {
				target.Close()
				_ = pr.Close()
				_ = pw.Close()
				return fmt.Errorf("vault dataset format %q cannot be BLASTed", target.vm.Format)
			}
			go func() {
				defer target.Close()
				serr := target.streamToWriter(pw, target.vm.Format == vault.FormatFASTQ, chromFilter)
				_ = pw.CloseWithError(serr)
				streamErrCh <- serr
			}()
		} else {
			m, s, err := resolvePublicRefManifest(ref)
			if err != nil {
				_ = pr.Close()
				_ = pw.Close()
				return err
			}
			go func() {
				defer s.Close()
				var serr error
				for _, c := range m.Chromosomes {
					if len(chromFilter) > 0 {
						if _, ok := chromFilter[c.Name]; !ok {
							continue
						}
					}
					var seq []byte
					for _, seg := range c.Segments {
						hash := strings.TrimPrefix(seg.Hash, "blake3:")
						data, gerr := s.Get(hash)
						if gerr != nil {
							serr = gerr
							break
						}
						seq = append(seq, data...)
					}
					if serr != nil {
						break
					}
					if got := "blake3:" + store.HashBytes(seq); got != c.Hash {
						serr = fmt.Errorf("chromosome %s integrity check failed", c.Name)
						break
					}
					if err := fasta.WriteTo(pw, []fasta.Chromosome{{Name: c.Name, Sequence: seq}}); err != nil {
						serr = err
						break
					}
				}
				_ = pw.CloseWithError(serr)
				streamErrCh <- serr
			}()
		}

		rawOut, blastErr := execBlastnFromReader(pr)
		_ = pr.Close()
		streamErr := <-streamErrCh
		if streamErr != nil {
			return fmt.Errorf("stream %s: %w", ref.String(), streamErr)
		}
		if blastErr != nil {
			return fmt.Errorf("blast %s: %w", ref.String(), blastErr)
		}

		sc := bufio.NewScanner(bytes.NewReader(rawOut))
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if _, err := fmt.Fprintf(out, "%s\t%s\n", label, line); err != nil {
				return err
			}
			totalHits++
		}
		if err := sc.Err(); err != nil {
			return err
		}
	}
	fmt.Fprintf(os.Stderr, "ref BLAST done: %d hit(s) across %d ref(s)\n", totalHits, len(rawRefs))
	return nil
}
