package cmd

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/chunker"
	"github.com/luizeduardocarvalho/genomehub/internal/events"
	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/index"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/sign"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
	"github.com/spf13/cobra"
)

const defaultNCBIAPIBase = "https://api.ncbi.nlm.nih.gov/datasets/v2"

var (
	ingestAccession     string
	ingestURL           string
	ingestNCBIAPI       string
	ingestCatalog       string
	ingestAssembly      string
	ingestOrganism      string
	ingestTaxonomyID    int
	ingestSource        string
	ingestLicense       string
	ingestAnnotationURL string
	ingestNotes         string
	ingestSignKey       string
	ingestMirrorOut     string
	ingestMinChunk      int
	ingestMaxChunk      int
)

var ingestCmd = &cobra.Command{
	Use:   "ingest [accession-or-url]",
	Short: "Fetch a genome from NCBI or URL, auto-fill metadata, import, and optionally sign/mirror",
	Long: `One-command catalog ingestion: downloads a genome by NCBI accession
(GCF_* / GCA_*) via the NCBI Datasets v2 API or from a direct FASTA/gzip URL,
auto-populates organism/taxonomy/accession metadata, chunks and imports it into
the local store, writes the manifest into --catalog, and optionally signs it
(--sign-key) and updates a static mirror (--mirror-out).

Examples:
  genomehub ingest GCF_000001735.4 --catalog ./catalog
  genomehub ingest --accession GCF_000001735.4 --catalog ./catalog --sign-key origin.key --mirror-out ./static
  genomehub ingest --url https://example.org/ecoli.fa.gz --assembly K12 --organism "Escherichia coli"`,
	Args: cobra.MaximumNArgs(1),
	RunE: runIngest,
}

func init() {
	ingestCmd.Flags().StringVar(&ingestAccession, "accession", "", "NCBI assembly accession (e.g. GCF_000001735.4 or GCA_000001405.29)")
	ingestCmd.Flags().StringVar(&ingestURL, "url", "", "direct HTTP(S) URL to a FASTA (.fa, .fna, .fa.gz, .fa.bgz) or ZIP archive")
	ingestCmd.Flags().StringVar(&ingestNCBIAPI, "ncbi-api", defaultNCBIAPIBase, "NCBI Datasets v2 API base URL")
	ingestCmd.Flags().StringVar(&ingestCatalog, "catalog", ".", "output directory for the generated manifest (and .sig)")
	ingestCmd.Flags().StringVar(&ingestAssembly, "assembly", "", "assembly name override (default: NCBI assembly name or URL filename)")
	ingestCmd.Flags().StringVar(&ingestOrganism, "organism", "", "organism name override (auto-filled from NCBI metadata)")
	ingestCmd.Flags().IntVar(&ingestTaxonomyID, "taxonomy-id", 0, "NCBI taxonomy ID override (auto-filled from NCBI metadata)")
	ingestCmd.Flags().StringVar(&ingestSource, "source", "", "source label override (default: NCBI RefSeq/GenBank or URL host)")
	ingestCmd.Flags().StringVar(&ingestLicense, "license", "", "data license, e.g. CC0-1.0")
	ingestCmd.Flags().StringVar(&ingestAnnotationURL, "annotation-url", "", "optional paired GFF3/GTF annotation URL")
	ingestCmd.Flags().StringVar(&ingestNotes, "notes", "", "optional release notes or assembly level")
	ingestCmd.Flags().StringVar(&ingestSignKey, "sign-key", "", "ed25519 private key file (from `keygen`); writes <manifest>.sig")
	ingestCmd.Flags().StringVar(&ingestMirrorOut, "mirror-out", "", "optional static mirror output directory to update incrementally")
	ingestCmd.Flags().IntVar(&ingestMinChunk, "min-chunk", chunker.DefaultMinSize, "minimum chunk size in bytes")
	ingestCmd.Flags().IntVar(&ingestMaxChunk, "max-chunk", chunker.DefaultMaxSize, "maximum chunk size in bytes")
	rootCmd.AddCommand(ingestCmd)
}

var ingestHTTP = &http.Client{Timeout: 30 * time.Minute}

type ncbiDatasetReport struct {
	Reports []struct {
		Accession string `json:"accession"`
		Organism  struct {
			TaxID        int    `json:"tax_id"`
			OrganismName string `json:"organism_name"`
		} `json:"organism"`
		AssemblyInfo struct {
			AssemblyName  string `json:"assembly_name"`
			AssemblyLevel string `json:"assembly_level"`
			Submitter     string `json:"submitter"`
		} `json:"assembly_info"`
	} `json:"reports"`
}

type ingestMeta struct {
	Assembly      string
	Organism      string
	Accession     string
	TaxonomyID    int
	Source        string
	AnnotationURL string
	Notes         string
}

func runIngest(_ *cobra.Command, args []string) error {
	acc := strings.TrimSpace(ingestAccession)
	srcURL := strings.TrimSpace(ingestURL)
	if len(args) == 1 {
		arg := strings.TrimSpace(args[0])
		if strings.HasPrefix(strings.ToLower(arg), "http://") || strings.HasPrefix(strings.ToLower(arg), "https://") {
			if srcURL == "" {
				srcURL = arg
			}
		} else if acc == "" {
			acc = arg
		}
	}
	if (acc == "") == (srcURL == "") {
		return fmt.Errorf("specify exactly one of --accession (e.g. GCF_000001735.4) or --url (https://...)")
	}

	tmpDir, err := os.MkdirTemp("", "gh-ingest-*")
	if err != nil {
		return fmt.Errorf("create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	var meta ingestMeta
	var downloadURL string
	if acc != "" {
		meta.Accession = acc
		apiBase := strings.TrimRight(ingestNCBIAPI, "/")
		fmt.Fprintf(os.Stderr, "fetching NCBI metadata for %s...\n", acc)
		fetched, merr := fetchNCBIMeta(apiBase, acc)
		if merr != nil {
			return fmt.Errorf("fetch NCBI metadata for %s: %w", acc, merr)
		}
		meta = fetched
		incTypes := "GENOME_FASTA"
		if ingestWithAnnotation {
			incTypes = "GENOME_FASTA,GENOME_GFF"
			meta.AnnotationURL = fmt.Sprintf("%s/genome/accession/%s/download?include_annotation_type=GENOME_GFF",
				apiBase, url.PathEscape(acc))
		}
		downloadURL = fmt.Sprintf("%s/genome/accession/%s/download?include_annotation_type=%s",
			apiBase, url.PathEscape(acc), incTypes)
	} else {
		u, err := url.Parse(srcURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("invalid --url %q: expected http:// or https:// URL", srcURL)
		}
		meta.Source = u.Host
		meta.Assembly = sanitizeAssemblyName(defaultAssemblyFromPath(u.Path))
		downloadURL = srcURL
	}

	// Explicit flags override auto-detected metadata.
	if ingestAssembly != "" {
		meta.Assembly = ingestAssembly
	}
	if ingestOrganism != "" {
		meta.Organism = ingestOrganism
	}
	if ingestTaxonomyID != 0 {
		meta.TaxonomyID = ingestTaxonomyID
	}
	if ingestSource != "" {
		meta.Source = ingestSource
	}
	if ingestNotes != "" {
		meta.Notes = ingestNotes
	}
	if ingestAnnotationURL != "" {
		meta.AnnotationURL = ingestAnnotationURL
	}
	meta.Assembly = sanitizeAssemblyName(meta.Assembly)
	if meta.Assembly == "" {
		if meta.Accession != "" {
			meta.Assembly = sanitizeAssemblyName(meta.Accession)
		} else {
			return fmt.Errorf("could not derive assembly name; pass --assembly explicitly")
		}
	}

	fmt.Fprintf(os.Stderr, "downloading %s...\n", downloadURL)
	rawFile := filepath.Join(tmpDir, "download.bin")
	if err := downloadToFile(downloadURL, rawFile); err != nil {
		return fmt.Errorf("download genome: %w", err)
	}

	fastaPath := rawFile
	isZip, err := hasZipMagic(rawFile)
	if err != nil {
		return err
	}
	if isZip {
		extracted, err := extractGenomicFASTAFromZip(rawFile, tmpDir)
		if err != nil {
			return err
		}
		fastaPath = extracted
	}

	chromosomes, err := fasta.Read(fastaPath)
	if err != nil {
		return fmt.Errorf("read fasta: %w", err)
	}
	if len(chromosomes) == 0 {
		return fmt.Errorf("downloaded FASTA contained no sequences")
	}

	s, err := store.Open(storeDir)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	idx, err := index.Open(indexDir())
	if err != nil {
		s.Close()
		return fmt.Errorf("open index: %w", err)
	}

	cfg := chunker.Config{MinSize: ingestMinChunk, MaxSize: ingestMaxChunk}
	var manifestChroms []manifest.Chromosome
	totalBases := 0
	totalSegments := 0

	for _, chrom := range chromosomes {
		chunks := chunker.Split(chrom.Sequence, cfg)
		chromHash := "blake3:" + store.HashBytes(chrom.Sequence)
		segments := make([]manifest.Segment, 0, len(chunks))
		for _, chunk := range chunks {
			hash, err := s.Put(chunk)
			if err != nil {
				idx.Close()
				s.Close()
				return fmt.Errorf("store segment: %w", err)
			}
			segments = append(segments, manifest.Segment{
				Hash:   "blake3:" + hash,
				Length: len(chunk),
			})
			if err := idx.Put(hash, len(chunk), meta.Assembly); err != nil {
				idx.Close()
				s.Close()
				return fmt.Errorf("index segment: %w", err)
			}
			totalSegments++
		}
		manifestChroms = append(manifestChroms, manifest.Chromosome{
			Name:     chrom.Name,
			Length:   len(chrom.Sequence),
			Hash:     chromHash,
			Segments: segments,
		})
		totalBases += len(chrom.Sequence)
	}
	idx.Close()
	s.Close()

	if err := os.MkdirAll(ingestCatalog, 0o755); err != nil {
		return fmt.Errorf("create catalog dir: %w", err)
	}

	m := &manifest.Manifest{
		Version:       1,
		GraphVersion:  1,
		Organism:      meta.Organism,
		Assembly:      meta.Assembly,
		Accession:     meta.Accession,
		TaxonomyID:    meta.TaxonomyID,
		Source:        meta.Source,
		License:       ingestLicense,
		AnnotationURL: meta.AnnotationURL,
		Notes:         meta.Notes,
		TotalBases:    totalBases,
		Encoding:      "raw-ascii",
		Chunking: manifest.Chunking{
			Algorithm: "gear",
			MinSize:   cfg.MinSize,
			MaxSize:   cfg.MaxSize,
		},
		CreatedAt:    time.Now().UTC(),
		SegmentsRoot: manifest.ComputeSegmentsRoot(manifestChroms),
		Chromosomes:  manifestChroms,
	}

	manifestPath := filepath.Join(ingestCatalog, meta.Assembly+".manifest.json")
	if err := m.Write(manifestPath); err != nil {
		return fmt.Errorf("write manifest: %w", err)
	}
	if isZip && ingestWithAnnotation {
		annPath := filepath.Join(ingestCatalog, meta.Assembly+".gff3")
		if n, aerr := extractAnnotationFromZip(rawFile, annPath); aerr == nil {
			fmt.Printf("  annotation: %s (%s)\n", annPath, fmtBytesInt(n))
		} else {
			fmt.Fprintf(os.Stderr, "warning: --with-annotation set but no GFF3 found in package: %v\n", aerr)
		}
	}

	if err := persistSketch(meta.Assembly, chromosomes); err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not write sketch: %v\n", err)
	}

	if ingestSignKey != "" {
		signer, err := sign.LoadSigner(ingestSignKey)
		if err != nil {
			return fmt.Errorf("load sign key: %w", err)
		}
		raw, err := os.ReadFile(manifestPath)
		if err != nil {
			return fmt.Errorf("read manifest for signing: %w", err)
		}
		sigPath := manifestPath + ".sig"
		if err := os.WriteFile(sigPath, signer.Sign(raw), 0o644); err != nil {
			return fmt.Errorf("write signature: %w", err)
		}
		fmt.Printf("signed:   %s (key %s)\n", sigPath, signer.PublicHex())
	}

	events.Append(eventsPath(), events.Event{
		Op:       events.Import,
		Assembly: meta.Assembly,
		Bytes:    int64(totalBases),
		Segments: totalSegments,
		Note:     meta.Source,
	})

	fmt.Printf("ingested %s (%d chromosomes, %d bp, %d segments)\n",
		meta.Assembly, len(manifestChroms), totalBases, totalSegments)
	if meta.Organism != "" {
		fmt.Printf("  organism: %s (taxid %d)\n", meta.Organism, meta.TaxonomyID)
	}
	fmt.Printf("  manifest: %s\n", manifestPath)

	if ingestMirrorOut != "" {
		prevCat, prevOut, prevKey := mirrorCatalog, mirrorOut, mirrorSignKey
		defer func() {
			mirrorCatalog, mirrorOut, mirrorSignKey = prevCat, prevOut, prevKey
		}()
		mirrorCatalog = ingestCatalog
		mirrorOut = ingestMirrorOut
		mirrorSignKey = ingestSignKey
		if err := runMirror(nil, nil); err != nil {
			return fmt.Errorf("mirror: %w", err)
		}
	}
	return nil
}

func fetchNCBIMeta(apiBase, accession string) (ingestMeta, error) {
	u := fmt.Sprintf("%s/genome/accession/%s/dataset_report", apiBase, url.PathEscape(accession))
	resp, err := ingestHTTP.Get(u)
	if err != nil {
		return ingestMeta{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return ingestMeta{}, fmt.Errorf("NCBI API status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var report ncbiDatasetReport
	if err := json.NewDecoder(resp.Body).Decode(&report); err != nil {
		return ingestMeta{}, fmt.Errorf("decode NCBI report: %w", err)
	}
	if len(report.Reports) == 0 {
		return ingestMeta{}, fmt.Errorf("accession %q not found in NCBI Datasets", accession)
	}
	r := report.Reports[0]
	source := "NCBI Datasets"
	switch {
	case strings.HasPrefix(strings.ToUpper(accession), "GCF_"):
		source = "NCBI RefSeq"
	case strings.HasPrefix(strings.ToUpper(accession), "GCA_"):
		source = "NCBI GenBank"
	}
	asm := r.AssemblyInfo.AssemblyName
	if asm == "" {
		asm = accession
	}
	var notes []string
	if r.AssemblyInfo.AssemblyLevel != "" {
		notes = append(notes, r.AssemblyInfo.AssemblyLevel+" level")
	}
	if r.AssemblyInfo.Submitter != "" {
		notes = append(notes, r.AssemblyInfo.Submitter)
	}
	return ingestMeta{
		Assembly:   asm,
		Organism:   r.Organism.OrganismName,
		Accession:  accession,
		TaxonomyID: r.Organism.TaxID,
		Source:     source,
		Notes:      strings.Join(notes, "; "),
	}, nil
}

func downloadToFile(rawURL, dstPath string) error {
	resp, err := ingestHTTP.Get(rawURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	f, err := os.Create(dstPath)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := io.Copy(f, resp.Body); err != nil {
		return err
	}
	return f.Close()
}

func hasZipMagic(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	var hdr [4]byte
	n, err := io.ReadFull(f, hdr[:])
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return false, err
	}
	return n == 4 && hdr[0] == 'P' && hdr[1] == 'K' && hdr[2] == 0x03 && hdr[3] == 0x04, nil
}

func extractGenomicFASTAFromZip(zipPath, dstDir string) (string, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", fmt.Errorf("open zip: %w", err)
	}
	defer zr.Close()

	var picked *zip.File
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		low := strings.ToLower(filepath.Base(f.Name))
		if strings.Contains(low, "cds_from_genomic") || strings.Contains(low, "rna_from_genomic") {
			continue
		}
		isFasta := strings.HasSuffix(low, ".fna") || strings.HasSuffix(low, ".fa") ||
			strings.HasSuffix(low, ".fasta") || strings.HasSuffix(low, ".fna.gz") ||
			strings.HasSuffix(low, ".fa.gz")
		if !isFasta {
			continue
		}
		if strings.Contains(low, "_genomic.") {
			picked = f
			break
		}
		if picked == nil {
			picked = f
		}
	}
	if picked == nil {
		return "", fmt.Errorf("no genomic FASTA (.fna/.fa/.fasta) found inside downloaded ZIP archive")
	}

	rc, err := picked.Open()
	if err != nil {
		return "", fmt.Errorf("open zip entry %s: %w", picked.Name, err)
	}
	defer rc.Close()

	outPath := filepath.Join(dstDir, "extracted.fna")
	out, err := os.Create(outPath)
	if err != nil {
		return "", err
	}
	defer out.Close()
	if _, err := io.Copy(out, rc); err != nil {
		return "", err
	}
	if err := out.Close(); err != nil {
		return "", err
	}
	return outPath, nil
}

func sanitizeAssemblyName(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "._-")
	if out == "" || out == "." || out == ".." {
		return ""
	}
	return out
}
