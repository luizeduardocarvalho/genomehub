package delta

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestRecipeRoundTrip(t *testing.T) {
	want := &Recipe{
		Assembly:  "Ler0",
		Reference: "TAIR10",
		TotalSize: 12345,
		Chunks: []Chunk{
			{Hash: "aaaa1111", Length: 8000},
			{Hash: "bbbb2222", Length: 4345},
		},
	}

	p := filepath.Join(t.TempDir(), "Ler0.delta.json")
	if err := want.Write(p); err != nil {
		t.Fatalf("Recipe.Write: %v", err)
	}

	got, err := ReadRecipe(p)
	if err != nil {
		t.Fatalf("ReadRecipe: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ReadRecipe mismatch:\ngot:  %+v\nwant: %+v", got, want)
	}
}

func TestReadRecipeErrors(t *testing.T) {
	if _, err := ReadRecipe(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Fatal("expected error reading missing recipe file")
	}
	if _, err := ParseRecipe([]byte("{bad json")); err == nil {
		t.Fatal("expected error parsing invalid recipe JSON")
	}
}
