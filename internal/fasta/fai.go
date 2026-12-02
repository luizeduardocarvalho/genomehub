package fasta

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
)

const lineWrap = 60

// FAIEntry represents one line of a samtools faidx (.fai) FASTA index:
// NAME, LENGTH, OFFSET, LINEBASES, LINEWIDTH (tab-separated).
type FAIEntry struct {
	Name      string
	Length    int
	Offset    int64
	LineBases int
	LineWidth int
}

// WriteWithFAI writes chromosomes in 60-column FASTA format to path and emits
// a samtools faidx-compatible index at path+".fai" in the same pass (zero extra
// disk scan). Compressed paths (.gz / .bgz) are rejected because standard gzip
// streams are not random-access seekable by byte offset.
func WriteWithFAI(path string, chroms []Chromosome) (faiPath string, retErr error) {
	if isGzipPath(path) {
		return "", fmt.Errorf("cannot write .fai index for compressed FASTA %q (write uncompressed .fa for samtools faidx compatibility)", path)
	}

	f, err := os.Create(path)
	if err != nil {
		return "", err
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && retErr == nil {
			retErr = cerr
		}
	}()

	w := bufio.NewWriterSize(f, 4*1024*1024)
	entries := make([]FAIEntry, 0, len(chroms))
	var offset int64

	for _, c := range chroms {
		hdr := ">" + c.Name + "\n"
		if _, err := w.WriteString(hdr); err != nil {
			return "", err
		}
		offset += int64(len(hdr))
		seqOffset := offset

		lineBases := 0
		lineWidth := 0
		if len(c.Sequence) > 0 {
			lineBases = min(lineWrap, len(c.Sequence))
			lineWidth = lineBases + 1 // LF newline
		}

		for i := 0; i < len(c.Sequence); i += lineWrap {
			end := min(i+lineWrap, len(c.Sequence))
			if _, err := w.Write(c.Sequence[i:end]); err != nil {
				return "", err
			}
			if err := w.WriteByte('\n'); err != nil {
				return "", err
			}
			offset += int64(end-i) + 1
		}

		entries = append(entries, FAIEntry{
			Name:      c.Name,
			Length:    len(c.Sequence),
			Offset:    seqOffset,
			LineBases: lineBases,
			LineWidth: lineWidth,
		})
	}
	if err := w.Flush(); err != nil {
		return "", err
	}

	faiPath = path + ".fai"
	var sb strings.Builder
	for _, e := range entries {
		fmt.Fprintf(&sb, "%s\t%d\t%d\t%d\t%d\n", e.Name, e.Length, e.Offset, e.LineBases, e.LineWidth)
	}
	if err := os.WriteFile(faiPath, []byte(sb.String()), 0o644); err != nil {
		return "", fmt.Errorf("write fai index: %w", err)
	}
	return faiPath, nil
}

// ReadFAI parses a 5-column tab-separated samtools faidx (.fai) file.
func ReadFAI(path string) ([]FAIEntry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []FAIEntry
	for _, line := range strings.Split(strings.TrimRight(string(data), "\r\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 5 {
			return nil, fmt.Errorf("malformed .fai line %q: expected 5 fields", line)
		}
		length, err := strconv.Atoi(f[1])
		if err != nil {
			return nil, fmt.Errorf("parse length in %q: %w", line, err)
		}
		off, err := strconv.ParseInt(f[2], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("parse offset in %q: %w", line, err)
		}
		lb, err := strconv.Atoi(f[3])
		if err != nil {
			return nil, fmt.Errorf("parse linebases in %q: %w", line, err)
		}
		lw, err := strconv.Atoi(f[4])
		if err != nil {
			return nil, fmt.Errorf("parse linewidth in %q: %w", line, err)
		}
		out = append(out, FAIEntry{
			Name:      f[0],
			Length:    length,
			Offset:    off,
			LineBases: lb,
			LineWidth: lw,
		})
	}
	return out, nil
}
