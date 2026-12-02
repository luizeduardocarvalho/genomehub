package fasta

import (
	"bytes"
	"testing"
)

func FuzzRead(f *testing.F) {
	f.Add([]byte(">chr1 desc\nACGTacgt\nNNNN\n>chr2\nTTGG\r\n"))
	f.Add([]byte(""))
	f.Add([]byte("orphan sequence without header\nACGT"))
	f.Add([]byte(">only_header"))
	f.Add([]byte(">\n\n>\nACGT"))

	f.Fuzz(func(t *testing.T, data []byte) {
		chroms, err := readReader(bytes.NewReader(data))
		if err != nil {
			return
		}
		for _, c := range chroms {
			for _, b := range c.Sequence {
				if b >= 'a' && b <= 'z' {
					t.Fatalf("lowercase byte %q leaked into chromosome %q", b, c.Name)
				}
			}
		}
	})
}
