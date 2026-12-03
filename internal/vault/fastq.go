package vault

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
)

// FormatFASTAReads is a streaming FASTA dataset produced by stripping quality
// scores from a raw Nanopore/PacBio FASTQ run (--strip-qual). Unlike
// FormatFASTA (which stores one VaultStream per chromosome), FormatFASTAReads
// stores chunked FASTA text in a single stream so millions of reads stream in
// O(1) memory.
const FormatFASTAReads = "fasta-reads"

// FASTQStripStats summarizes a FASTQ -> FASTA quality-stripping pass.
type FASTQStripStats struct {
	Reads       int64
	Bases       int64
	OutputBytes int64
}

// StripFASTQQuality streams FASTQ records (plain or gzip-compressed) from r
// and writes BLAST-ready FASTA records (>header\nsequence\n) to w, dropping
// '+' separator lines and quality-score strings. Uses line-oriented reading so
// arbitrarily long Nanopore/PacBio reads (100 KB–2 MB+) work in constant memory.
func StripFASTQQuality(r io.Reader, w io.Writer) (FASTQStripStats, error) {
	var stats FASTQStripStats
	br := bufio.NewReaderSize(r, 256*1024)

	// Auto-detect gzip stream via 0x1f 0x8b magic bytes.
	if magic, err := br.Peek(2); err == nil && len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		gz, err := gzip.NewReader(br)
		if err != nil {
			return stats, fmt.Errorf("open gzip fastq: %w", err)
		}
		defer gz.Close()
		br = bufio.NewReaderSize(gz, 256*1024)
	}

	bw := bufio.NewWriterSize(w, 256*1024)
	for {
		header, err := readTrimmedLine(br)
		if err == io.EOF && len(header) == 0 {
			break
		}
		if err != nil && err != io.EOF {
			return stats, fmt.Errorf("read fastq header: %w", err)
		}
		if len(header) == 0 {
			if err == io.EOF {
				break
			}
			continue
		}
		if header[0] != '@' {
			return stats, fmt.Errorf("invalid fastq record %d: expected '@' header, got %q", stats.Reads+1, truncateSnippet(header))
		}

		seq, err := readTrimmedLine(br)
		if err != nil && (err != io.EOF || len(seq) == 0) {
			return stats, fmt.Errorf("truncated fastq record %d: missing sequence line", stats.Reads+1)
		}
		plus, err := readTrimmedLine(br)
		if err != nil && (err != io.EOF || len(plus) == 0) {
			return stats, fmt.Errorf("truncated fastq record %d: missing '+' line", stats.Reads+1)
		}
		if len(plus) == 0 || plus[0] != '+' {
			return stats, fmt.Errorf("invalid fastq record %d: expected '+' separator, got %q", stats.Reads+1, truncateSnippet(plus))
		}
		qual, err := readTrimmedLine(br)
		if err != nil && err != io.EOF {
			return stats, fmt.Errorf("truncated fastq record %d: reading quality line: %w", stats.Reads+1, err)
		}
		if err == io.EOF && len(qual) == 0 && len(seq) > 0 {
			return stats, fmt.Errorf("truncated fastq record %d: missing quality line", stats.Reads+1)
		}

		if err := bw.WriteByte('>'); err != nil {
			return stats, err
		}
		if _, err := bw.Write(header[1:]); err != nil {
			return stats, err
		}
		if err := bw.WriteByte('\n'); err != nil {
			return stats, err
		}
		if _, err := bw.Write(seq); err != nil {
			return stats, err
		}
		if err := bw.WriteByte('\n'); err != nil {
			return stats, err
		}

		stats.Reads++
		stats.Bases += int64(len(seq))
		stats.OutputBytes += int64(1 + len(header[1:]) + 1 + len(seq) + 1)
	}

	if err := bw.Flush(); err != nil {
		return stats, err
	}
	return stats, nil
}

func readTrimmedLine(br *bufio.Reader) ([]byte, error) {
	line, err := br.ReadBytes('\n')
	line = bytes.TrimRight(line, "\r\n")
	return line, err
}

func truncateSnippet(b []byte) string {
	if len(b) > 32 {
		return string(b[:32]) + "..."
	}
	return string(b)
}
