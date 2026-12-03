package cmd

import (
	"fmt"
	"strings"

	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

var (
	downloadRegions    []string
	downloadBED        string
	reconstructRegions []string
	reconstructBED     string
)

func init() {
	downloadCmd.Flags().StringArrayVar(&downloadRegions, "region", nil, "download only specific 1-based inclusive interval(s), repeatable (e.g. --region chr1:1000-5000)")
	downloadCmd.Flags().StringVar(&downloadBED, "bed", "", "BED file of 0-based half-open intervals to extract (fetches only overlapping segments)")
	reconstructCmd.Flags().StringArrayVar(&reconstructRegions, "region", nil, "reconstruct only specific 1-based inclusive interval(s), repeatable (e.g. --region chr1:1000-5000)")
	reconstructCmd.Flags().StringVar(&reconstructBED, "bed", "", "BED file of 0-based half-open intervals to extract")
}

func loadRegions(regionSpecs []string, bedPath string) ([]fasta.Region, error) {
	var out []fasta.Region
	for _, spec := range regionSpecs {
		r, err := fasta.ParseRegion(spec)
		if err != nil {
			return nil, fmt.Errorf("parse --region %q: %w", spec, err)
		}
		out = append(out, r)
	}
	if strings.TrimSpace(bedPath) != "" {
		bedRegs, err := fasta.ReadBED(bedPath)
		if err != nil {
			return nil, fmt.Errorf("read --bed %q: %w", bedPath, err)
		}
		out = append(out, bedRegs...)
	}
	return out, nil
}

type plannedRegion struct {
	region     fasta.Region
	chrom      manifest.Chromosome
	start      int
	end        int
	firstIdx   int
	lastIdx    int
	sliceStart int
	sliceEnd   int
}

func planManifestRegions(m *manifest.Manifest, regions []fasta.Region) ([]plannedRegion, []string, error) {
	byName := make(map[string]manifest.Chromosome, len(m.Chromosomes))
	names := make([]string, 0, len(m.Chromosomes))
	for _, c := range m.Chromosomes {
		byName[c.Name] = c
		names = append(names, c.Name)
	}

	plans := make([]plannedRegion, 0, len(regions))
	var neededHashes []string
	for _, r := range regions {
		c, ok := byName[r.Chrom]
		if !ok {
			return nil, nil, fmt.Errorf("%s: chromosome %q not found (available: %s)", m.Assembly, r.Chrom, strings.Join(names, ", "))
		}
		start, end, err := r.Resolve(c.Length)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", m.Assembly, err)
		}
		segLens := make([]int, len(c.Segments))
		for i, seg := range c.Segments {
			segLens[i] = seg.Length
		}
		fi, li, ss, se, err := fasta.OverlappingSegments(segLens, start, end)
		if err != nil {
			return nil, nil, fmt.Errorf("%s (%s): %w", m.Assembly, c.Name, err)
		}
		for i := fi; i <= li; i++ {
			neededHashes = append(neededHashes, c.Segments[i].Hash)
		}
		plans = append(plans, plannedRegion{
			region:     r,
			chrom:      c,
			start:      start,
			end:        end,
			firstIdx:   fi,
			lastIdx:    li,
			sliceStart: ss,
			sliceEnd:   se,
		})
	}
	return plans, neededHashes, nil
}

func assemblePlannedRegions(s *store.Store, plans []plannedRegion) ([]fasta.Chromosome, error) {
	out := make([]fasta.Chromosome, 0, len(plans))
	for _, p := range plans {
		var buf []byte
		for i := p.firstIdx; i <= p.lastIdx; i++ {
			seg := p.chrom.Segments[i]
			hash := strings.TrimPrefix(seg.Hash, "blake3:")
			data, err := s.Get(hash)
			if err != nil {
				return nil, fmt.Errorf("segment %s missing after fetch: %w", hash, err)
			}
			buf = append(buf, data...)
		}
		if p.sliceEnd > len(buf) {
			return nil, fmt.Errorf("region %s: segment bytes shorter than manifest length (%d < %d)", p.region.Header(p.start, p.end), len(buf), p.sliceEnd)
		}
		seq := make([]byte, p.sliceEnd-p.sliceStart)
		copy(seq, buf[p.sliceStart:p.sliceEnd])
		out = append(out, fasta.Chromosome{
			Name:     p.region.Header(p.start, p.end),
			Sequence: seq,
		})
	}
	return out, nil
}

// fetchRegionsFromManifest fetches ONLY the segments overlapping d.regions and
// returns each requested interval as a FASTA record. Every fetched segment is
// verified by BLAKE3 hash on arrival inside d.ensureSegment.
func (d *downloader) fetchRegionsFromManifest(assembly string, m *manifest.Manifest) ([]fasta.Chromosome, error) {
	plans, neededHashes, err := planManifestRegions(m, d.regions)
	if err != nil {
		return nil, err
	}
	if err := d.fetchAll(assembly, neededHashes); err != nil {
		return nil, err
	}
	return assemblePlannedRegions(d.store, plans)
}

// sliceRegionsFromChroms extracts requested regions from already-reconstructed
// chromosomes (used for delta-encoded genomes).
func sliceRegionsFromChroms(assembly string, chroms []fasta.Chromosome, regions []fasta.Region) ([]fasta.Chromosome, error) {
	byName := make(map[string]fasta.Chromosome, len(chroms))
	names := make([]string, 0, len(chroms))
	for _, c := range chroms {
		byName[c.Name] = c
		names = append(names, c.Name)
	}
	out := make([]fasta.Chromosome, 0, len(regions))
	for _, r := range regions {
		c, ok := byName[r.Chrom]
		if !ok {
			return nil, fmt.Errorf("%s: chromosome %q not found (available: %s)", assembly, r.Chrom, strings.Join(names, ", "))
		}
		start, end, err := r.Resolve(len(c.Sequence))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", assembly, err)
		}
		seq := make([]byte, end-start)
		copy(seq, c.Sequence[start:end])
		out = append(out, fasta.Chromosome{
			Name:     r.Header(start, end),
			Sequence: seq,
		})
	}
	return out, nil
}

// reconstructRegionsFromManifest extracts only the segments overlapping regions
// from the local store without reading unrelated segments.
func reconstructRegionsFromManifest(manifestPath string, regions []fasta.Region) ([]fasta.Chromosome, error) {
	m, err := manifest.Read(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}
	plans, _, err := planManifestRegions(m, regions)
	if err != nil {
		return nil, err
	}
	s, err := store.Open(storeDir)
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	defer s.Close()
	return assemblePlannedRegions(s, plans)
}
