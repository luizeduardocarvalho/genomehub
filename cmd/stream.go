package cmd

import (
	"fmt"
	"os"
	"strings"

	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/sign"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
	"github.com/spf13/cobra"
)

var (
	streamServer    string
	streamTracker   string
	streamParallel  int
	streamVerifyKey string
	streamNoVerify  bool
	streamCacheMax  string
	streamChroms    []string
	streamRegions   []string
	streamBED       string
	streamPrefix    bool
	streamNoPrefix  bool
)

var streamCmd = &cobra.Command{
	Use:   "stream <assembly> [assembly...]",
	Short: "Stream one or more verified genomes sequentially to stdout with a bounded laptop cache",
	Long: `Fetches one or more assemblies from a node/mirror/swarm, verifies every
segment and chromosome hash, and streams pure 60-column FASTA to stdout without
writing full FASTA files to disk.

Pair with --cache-max (e.g. 10GB) to stream through 250+ GB of genomes on a
laptop with limited free disk — old cached segments are automatically evicted
as you move from one genome to the next.

Examples:
  genomehub stream G1 G2 G3 --cache-max 10GB | blastn -query gene.fa -subject -
  genomehub stream TAIR10 Ler0 --chrom chr1 | minimap2 -a - reads.fq`,
	Args: cobra.MinimumNArgs(1),
	RunE: runStream,
}

func init() {
	streamCmd.Flags().StringVar(&streamServer, "server", "", "origin/mirror base URL (default: config/env or public GenomeHub R2 mirror)")
	streamCmd.Flags().StringVar(&streamTracker, "tracker", "", "tracker URL for P2P segment fetches ('none' to disable)")
	streamCmd.Flags().IntVar(&streamParallel, "parallel", 8, "number of segments to fetch concurrently")
	streamCmd.Flags().StringVar(&streamVerifyKey, "verify-key", "", "trusted ed25519 public key(s): hex, comma-separated list, or trust-bundle file")
	streamCmd.Flags().BoolVar(&streamNoVerify, "no-verify", false, "skip ed25519 signature verification even when a verify-key is configured")
	streamCmd.Flags().StringVar(&streamCacheMax, "cache-max", "", "bounded local LRU cache cap while streaming, e.g. 10GB (empty = unbounded)")
	streamCmd.Flags().StringSliceVar(&streamChroms, "chrom", nil, "stream only specific chromosome(s), comma-separated or repeated")
	streamCmd.Flags().StringArrayVar(&streamRegions, "region", nil, "stream only specific 1-based inclusive interval(s), repeatable")
	streamCmd.Flags().StringVar(&streamBED, "bed", "", "BED file of 0-based half-open intervals to stream")
	streamCmd.Flags().BoolVar(&streamPrefix, "prefix-assembly", false, "prefix FASTA headers with <assembly>| (default: true when streaming >1 assembly)")
	streamCmd.Flags().BoolVar(&streamNoPrefix, "no-prefix-assembly", false, "do not prefix FASTA headers with <assembly>| even for multiple assemblies")
	rootCmd.AddCommand(streamCmd)
}

func runStream(_ *cobra.Command, args []string) error {
	regions, err := loadRegions(streamRegions, streamBED)
	if err != nil {
		return err
	}
	if len(regions) > 0 && len(streamChroms) > 0 {
		return fmt.Errorf("cannot combine --chrom with --region or --bed")
	}

	server, tracker, verifyKey := resolveNetwork(streamServer, streamTracker, streamVerifyKey, streamNoVerify)
	checkServerCompat(server)

	s, err := store.Open(storeDir)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer s.Close()

	if err := applyCacheLimit(s, streamCacheMax); err != nil {
		return err
	}

	var pubs []string
	if verifyKey != "" {
		pubs, err = sign.ResolvePublicKeys(verifyKey)
		if err != nil {
			return fmt.Errorf("verify key: %w", err)
		}
	}

	prefix := streamPrefix || (len(args) > 1 && !streamNoPrefix)
	chromFilter := parseChromFilter(streamChroms)

	var totalBases int64
	var totalWire int64
	for i, rawAsm := range args {
		assembly := strings.TrimSpace(rawAsm)
		if assembly == "" {
			continue
		}
		fmt.Fprintf(os.Stderr, "[%d/%d] streaming %s...\n", i+1, len(args), assembly)
		d := &downloader{
			server:      server,
			tracker:     tracker,
			store:       s,
			parallel:    streamParallel,
			verifyPubs:  pubs,
			trustSource: verifyKeySource(streamVerifyKey),
			chroms:      chromFilter,
			regions:     regions,
			quiet:       true,
		}
		chroms, err := d.fetchGenome(assembly)
		if err != nil {
			return fmt.Errorf("stream %s: %w", assembly, err)
		}
		if prefix {
			for j := range chroms {
				chroms[j].Name = assembly + "|" + chroms[j].Name
			}
		}
		if err := fasta.WriteTo(fastaStdout, chroms); err != nil {
			return fmt.Errorf("write %s to stdout: %w", assembly, err)
		}
		for _, c := range chroms {
			totalBases += int64(len(c.Sequence))
		}
		totalWire += d.wire.Load()
	}

	fmt.Fprintf(os.Stderr, "streamed %d assembly(ies), %d bp (%s over the wire)\n",
		len(args), totalBases, fmtBytesInt(totalWire))
	return nil
}
