package manifest

import "testing"

func FuzzParse(f *testing.F) {
	f.Add([]byte(`{"version":1,"assembly":"TAIR10","organism":"Arabidopsis thaliana","total_bases":4,"chromosomes":[{"name":"chr1","length":4,"hash":"blake3:abcd","segments":[{"hash":"blake3:1234","length":4}]}]}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`null`))
	f.Add([]byte(`{broken`))
	f.Add([]byte{})

	f.Fuzz(func(t *testing.T, data []byte) {
		m, err := Parse(data)
		if err != nil {
			return
		}
		_ = ComputeSegmentsRoot(m.Chromosomes)
	})
}
