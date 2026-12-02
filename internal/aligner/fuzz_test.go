package aligner

import (
	"strings"
	"testing"
)

func FuzzStreamPAF(f *testing.F) {
	f.Add("q1\t100\t0\t100\t+\tt1\t100\t0\t100\t95\t100\t60\tdv:f:0.05\tcg:Z:50=2X48=\n")
	f.Add("q1\t100\t10\t90\t-\tt1\t100\t5\t85\t80\t80\t60\tcg:Z:40=1I39=\n")
	f.Add("short\tline\n")
	f.Add("")
	f.Add("a\tb\tc\td\t+\tf\tg\th\ti\tj\tk\tl\tdv:f:notfloat\tcg:Z:999999999999999999999999=\n")

	f.Fuzz(func(t *testing.T, input string) {
		blocks, err := streamPAF(strings.NewReader(input))
		if err != nil {
			return
		}
		_ = Summarise(blocks)
		for _, b := range blocks {
			_ = ExtractExactMatches(b, 1)
		}
	})
}

func FuzzParseCIGAR(f *testing.F) {
	f.Add("50=2X10I5D48=")
	f.Add("100M5S2H3N")
	f.Add("")
	f.Add("0=999999999999999999999X")
	f.Add("====")
	f.Add("12345")

	f.Fuzz(func(t *testing.T, cigar string) {
		_ = ParseCIGAR(cigar)
		_ = ExtractExactMatches(Block{
			Strand:      "+",
			TargetStart: 0,
			QueryStart:  0,
			QueryEnd:    100,
			CIGAR:       cigar,
		}, 1)
		_ = ExtractExactMatches(Block{
			Strand:      "-",
			TargetStart: 0,
			QueryStart:  0,
			QueryEnd:    100,
			CIGAR:       cigar,
		}, 1)
	})
}
