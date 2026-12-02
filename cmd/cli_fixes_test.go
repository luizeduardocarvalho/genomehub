package cmd

import (
	"testing"
	"unicode/utf8"
)

func TestParseNamePathWindowsDrivePath(t *testing.T) {
	if _, _, err := parseNamePath(`C:\data\TAIR10.fa`); err == nil {
		t.Fatal("expected bare Windows drive path to fail name:path split")
	}
	if _, _, err := parseNamePath(`D:/data/TAIR10.fa`); err == nil {
		t.Fatal("expected slash Windows drive path to fail name:path split")
	}
	name, path, err := parseNamePath(`TAIR10:C:\data\TAIR10.fa`)
	if err != nil || name != "TAIR10" || path != `C:\data\TAIR10.fa` {
		t.Fatalf("got (%q, %q, %v), want (TAIR10, C:\\data\\TAIR10.fa, nil)", name, path, err)
	}
}

func TestTruncUTF8RuneSafe(t *testing.T) {
	s := "TAIR10×Ler0×Col0"
	got := trunc(s, 8)
	if !utf8.ValidString(got) {
		t.Fatalf("trunc produced invalid UTF-8: %q", got)
	}
	if len([]rune(got)) != 8 {
		t.Fatalf("trunc rune len = %d, want 8 (%q)", len([]rune(got)), got)
	}
}

func TestCompareSemver(t *testing.T) {
	cases := []struct {
		a, b string
		want int
		ok   bool
	}{
		{"0.1.6", "0.1.6", 0, true},
		{"0.1.7", "0.1.6", 1, true},
		{"0.1.5", "0.1.6", -1, true},
		{"1.0.0", "0.9.9", 1, true},
		{"dev", "0.1.6", 0, false},
	}
	for _, tc := range cases {
		got, ok := compareSemver(tc.a, tc.b)
		if ok != tc.ok || got != tc.want {
			t.Errorf("compareSemver(%q,%q) = (%d,%v), want (%d,%v)", tc.a, tc.b, got, ok, tc.want, tc.ok)
		}
	}
}

func TestIsJSONDeltaVsRecipe(t *testing.T) {
	rawDelta := []byte(`{"assembly":"A","reference":"R","chromosomes":[{"name":"chr1"}]}`)
	rawRecipe := []byte(`{"assembly":"A","reference":"R","chunks":[{"hash":"abc","length":10}]}`)
	if !isJSONDelta(rawDelta) {
		t.Fatal("expected raw .delta.json to be recognized as JSON delta")
	}
	if isJSONDelta(rawRecipe) {
		t.Fatal("expected .deltarecipe.json NOT to be recognized as raw JSON delta")
	}
}

func TestPropagateCutsReverseStrand(t *testing.T) {
	genomes := []genomeEntry{
		{name: "A", cuts: map[string]map[int]bool{"chr1": {100: true, 120: true, 200: true}}},
		{name: "B", cuts: map[string]map[int]bool{"chr1": {500: true, 600: true}}},
	}
	pairs := []matchPair{{
		iIdx: 0, iChrom: "chr1", iStart: 100, iEnd: 200,
		jIdx: 1, jChrom: "chr1", jStart: 500, jEnd: 600,
		rev: true,
	}}
	propagateCuts(genomes, pairs)
	// Offset +20 from iStart (100→120) on a reverse-strand match must map to jEnd-20 = 580, NOT jStart+20 = 520.
	if !genomes[1].cuts["chr1"][580] {
		t.Fatalf("expected mirrored cut at 580 on reverse strand, got cuts: %v", genomes[1].cuts["chr1"])
	}
	if genomes[1].cuts["chr1"][520] {
		t.Fatalf("unexpected forward-strand cut at 520 on reverse strand: %v", genomes[1].cuts["chr1"])
	}
}
