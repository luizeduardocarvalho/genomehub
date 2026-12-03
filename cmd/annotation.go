package cmd

import (
	"archive/zip"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
)

var (
	downloadWithAnnotation bool
	downloadAnnotationOut  string
	ingestWithAnnotation   bool
)

func init() {
	downloadCmd.Flags().BoolVar(&downloadWithAnnotation, "with-annotation", false, "also download the paired GFF3/GTF annotation from the manifest's annotation_url")
	downloadCmd.Flags().StringVar(&downloadAnnotationOut, "annotation-out", "", "output path for paired annotation (implies --with-annotation)")
	ingestCmd.Flags().BoolVar(&ingestWithAnnotation, "with-annotation", false, "for NCBI accessions, also download GENOME_GFF into --catalog and set annotation_url in the manifest")
}

// maybeDownloadAnnotation fetches the manifest's paired GFF3/GTF annotation
// when --with-annotation (or --annotation-out) is set on `download`.
func maybeDownloadAnnotation(assembly, fastaOut string) (string, error) {
	if !downloadWithAnnotation && strings.TrimSpace(downloadAnnotationOut) == "" {
		return "", nil
	}
	annURL, err := cachedManifestAnnotationURL(assembly)
	if err != nil {
		return "", err
	}
	if annURL == "" {
		return "", fmt.Errorf("assembly %q manifest has no annotation_url", assembly)
	}
	saved, nBytes, err := downloadPairedAnnotation(assembly, fastaOut, downloadAnnotationOut, annURL)
	if err != nil {
		return "", fmt.Errorf("download annotation: %w", err)
	}
	fmt.Fprintf(os.Stderr, "  annotation: %s (%s)\n", saved, fmtBytesInt(nBytes))
	return saved, nil
}

func cachedManifestAnnotationURL(assembly string) (string, error) {
	if !isSafeCacheName(assembly) {
		return "", fmt.Errorf("unsafe assembly name %q", assembly)
	}
	mPath := filepath.Join(manifestCacheDir(), assembly+".manifest.json")
	m, err := manifest.Read(mPath)
	if err != nil {
		return "", fmt.Errorf("read cached manifest for annotation_url: %w", err)
	}
	return strings.TrimSpace(m.AnnotationURL), nil
}

func defaultAnnotationPath(assembly, fastaOut, annURL string) string {
	ext := ".gff3"
	if u, err := url.Parse(annURL); err == nil {
		low := strings.ToLower(u.Path)
		switch {
		case strings.HasSuffix(low, ".gff3.gz"):
			ext = ".gff3.gz"
		case strings.HasSuffix(low, ".gtf.gz"):
			ext = ".gtf.gz"
		case strings.HasSuffix(low, ".gff.gz"):
			ext = ".gff.gz"
		case strings.HasSuffix(low, ".gtf"):
			ext = ".gtf"
		case strings.HasSuffix(low, ".gff3"):
			ext = ".gff3"
		case strings.HasSuffix(low, ".gff"):
			ext = ".gff3"
		}
	}

	base := assembly
	if fastaOut != "" && fastaOut != "-" {
		base = fastaOut
		low := strings.ToLower(base)
		if strings.HasSuffix(low, ".gz") {
			base = base[:len(base)-3]
		} else if strings.HasSuffix(low, ".bgz") {
			base = base[:len(base)-4]
		}
		for _, sfx := range []string{".fasta", ".fna", ".fa"} {
			if strings.HasSuffix(strings.ToLower(base), sfx) {
				base = base[:len(base)-len(sfx)]
				break
			}
		}
	}
	return base + ext
}

// downloadPairedAnnotation downloads an annotation file from annURL (direct
// GFF3/GTF/gzip or an NCBI Datasets ZIP package) and writes it atomically to
// dstPath (derived via defaultAnnotationPath when customOut is empty).
func downloadPairedAnnotation(assembly, fastaOut, customOut, annURL string) (string, int64, error) {
	u, err := url.Parse(annURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", 0, fmt.Errorf("invalid annotation_url %q: expected http:// or https://", annURL)
	}
	dstPath := strings.TrimSpace(customOut)
	if dstPath == "" {
		dstPath = defaultAnnotationPath(assembly, fastaOut, annURL)
	}
	dir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", 0, fmt.Errorf("create annotation dir: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".gh-ann-*.tmp")
	if err != nil {
		return "", 0, err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)

	if err := downloadToFile(annURL, tmpPath); err != nil {
		return "", 0, err
	}

	isZip, err := hasZipMagic(tmpPath)
	if err != nil {
		return "", 0, err
	}
	if isZip {
		extTmp, err := os.CreateTemp(dir, ".gh-ann-ext-*.tmp")
		if err != nil {
			return "", 0, err
		}
		extPath := extTmp.Name()
		_ = extTmp.Close()
		defer os.Remove(extPath)

		n, err := extractAnnotationFromZip(tmpPath, extPath)
		if err != nil {
			return "", 0, err
		}
		if err := os.Rename(extPath, dstPath); err != nil {
			return "", 0, err
		}
		return dstPath, n, nil
	}

	fi, err := os.Stat(tmpPath)
	if err != nil {
		return "", 0, err
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		return "", 0, err
	}
	return dstPath, fi.Size(), nil
}

// extractAnnotationFromZip extracts the primary GFF3/GTF annotation file from
// a downloaded ZIP archive (such as an NCBI Datasets package) to dstPath.
func extractAnnotationFromZip(zipPath, dstPath string) (int64, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return 0, fmt.Errorf("open annotation zip: %w", err)
	}
	defer zr.Close()

	var picked *zip.File
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		low := strings.ToLower(filepath.Base(f.Name))
		isAnn := strings.HasSuffix(low, ".gff") || strings.HasSuffix(low, ".gff3") ||
			strings.HasSuffix(low, ".gtf") || strings.HasSuffix(low, ".gff.gz") ||
			strings.HasSuffix(low, ".gff3.gz") || strings.HasSuffix(low, ".gtf.gz")
		if !isAnn {
			continue
		}
		if strings.HasPrefix(low, "genomic.") {
			picked = f
			break
		}
		if picked == nil {
			picked = f
		}
	}
	if picked == nil {
		return 0, fmt.Errorf("no GFF3/GTF annotation found inside downloaded ZIP archive")
	}

	rc, err := picked.Open()
	if err != nil {
		return 0, fmt.Errorf("open zip entry %s: %w", picked.Name, err)
	}
	defer rc.Close()

	out, err := os.Create(dstPath)
	if err != nil {
		return 0, err
	}
	defer out.Close()
	n, err := io.Copy(out, rc)
	if err != nil {
		return 0, err
	}
	if err := out.Close(); err != nil {
		return 0, err
	}
	return n, nil
}
