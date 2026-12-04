package delta

import (
	"encoding/json"
	"os"
)

type Recipe struct {
	Assembly  string  `json:"assembly"`
	Reference string  `json:"reference"`
	TotalSize int     `json:"total_size"`
	Chunks    []Chunk `json:"chunks"`
}

type Chunk struct {
	Hash   string `json:"hash"`
	Length int    `json:"length"`
}

func (r *Recipe) Write(path string) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func ReadRecipe(path string) (*Recipe, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseRecipe(data)
}

func ParseRecipe(data []byte) (*Recipe, error) {
	var r Recipe
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, err
	}
	return &r, nil
}
