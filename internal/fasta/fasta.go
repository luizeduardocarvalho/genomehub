package fasta

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
)

type Chromosome struct {
	Name     string
	Sequence []byte
}

func Read(path string) ([]Chromosome, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readReader(f)
}

func readReader(src io.Reader) ([]Chromosome, error) {
	var chroms []Chromosome
	var current *Chromosome
	r := bufio.NewReaderSize(src, 1024*1024)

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
	if current != nil {
		chroms = append(chroms, *current)
	}
	return chroms, nil
}

func Write(path string, chroms []Chromosome) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()

	w := bufio.NewWriterSize(f, 4*1024*1024)
	for _, c := range chroms {
		fmt.Fprintf(w, ">%s\n", c.Name)
		for i := 0; i < len(c.Sequence); i += 60 {
			end := min(i + 60, len(c.Sequence))
			w.Write(c.Sequence[i:end])
			w.WriteByte('\n')
		}
	}
	return w.Flush()
}
