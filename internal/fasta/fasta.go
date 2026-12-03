package fasta

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"strings"
)

type Chromosome struct {
	Name     string
	Sequence []byte
}

// Read parses a FASTA file from path. Gzip- and BGZF-compressed files are
// detected automatically via magic bytes (0x1f 0x8b), regardless of extension.
func Read(path string) ([]Chromosome, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readReader(f)
}

// ReadFrom parses a FASTA stream from src, auto-detecting gzip/BGZF magic bytes.
func ReadFrom(src io.Reader) ([]Chromosome, error) {
	return readReader(src)
}

func readReader(src io.Reader) ([]Chromosome, error) {
	br := bufio.NewReaderSize(src, 1024*1024)
	r := br
	var gz *gzip.Reader
	if hdr, err := br.Peek(2); err == nil && hdr[0] == 0x1f && hdr[1] == 0x8b {
		gz, err = gzip.NewReader(br)
		if err != nil {
			return nil, fmt.Errorf("gzip header: %w", err)
		}
		defer gz.Close()
		// Multistream is true by default, supporting concatenated gzip / BGZF blocks.
		r = bufio.NewReaderSize(gz, 1024*1024)
	}

	var chroms []Chromosome
	var current *Chromosome

	for {
		line, rerr := r.ReadBytes('\n')
		if len(line) > 0 {
			line = bytes.TrimRight(line, "\r\n ")
			if len(line) > 0 && line[0] == '>' {
				if current != nil {
					chroms = append(chroms, *current)
				}
				name := strings.TrimPrefix(string(line), ">")
				if i := strings.IndexAny(name, " \t"); i != -1 {
					name = name[:i]
				}
				current = &Chromosome{Name: name}
			} else if current != nil {
				for _, b := range line {
					if b >= 'a' && b <= 'z' {
						b -= 'a' - 'A'
					}
					current.Sequence = append(current.Sequence, b)
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return nil, rerr
		}
	}
	if gz != nil {
		if err := gz.Close(); err != nil {
			return nil, fmt.Errorf("gzip stream: %w", err)
		}
	}
	if current != nil {
		chroms = append(chroms, *current)
	}
	return chroms, nil
}

func isGzipPath(path string) bool {
	low := strings.ToLower(path)
	return strings.HasSuffix(low, ".gz") || strings.HasSuffix(low, ".bgz")
}

// WriteTo serialises chromosomes in 60-column FASTA format directly to dst.
func WriteTo(dst io.Writer, chroms []Chromosome) error {
	w := bufio.NewWriterSize(dst, 4*1024*1024)
	for _, c := range chroms {
		if _, err := fmt.Fprintf(w, ">%s\n", c.Name); err != nil {
			return err
		}
		for i := 0; i < len(c.Sequence); i += 60 {
			end := min(i+60, len(c.Sequence))
			if _, err := w.Write(c.Sequence[i:end]); err != nil {
				return err
			}
			if err := w.WriteByte('\n'); err != nil {
				return err
			}
		}
	}
	return w.Flush()
}

// Write serialises chromosomes in 60-column FASTA format. Paths ending in .bgz
// are written as BGZF (block gzip); paths ending in .gz are gzip-compressed.
func Write(path string, chroms []Chromosome) (retErr error) {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && retErr == nil {
			retErr = cerr
		}
	}()

	var dst io.Writer = f
	var closer io.Closer
	switch {
	case isBGZFPath(path):
		bgz := NewBGZFWriter(f)
		dst = bgz
		closer = bgz
	case isGzipPath(path):
		gz := gzip.NewWriter(f)
		dst = gz
		closer = gz
	}

	if err := WriteTo(dst, chroms); err != nil {
		return err
	}
	if closer != nil {
		if err := closer.Close(); err != nil {
			return err
		}
	}
	return nil
}
