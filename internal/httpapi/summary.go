package httpapi

import (
	"strings"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
)

type ChromSummary struct {
	Name     string `json:"name"`
	Length   int    `json:"length"`
	Segments int    `json:"segments"`
}

type GenomeSummary struct {
	RegistryEntry
	Notes        string            `json:"notes,omitempty"`
	SegmentsRoot string            `json:"segments_root,omitempty"`
	Chunking     manifest.Chunking `json:"chunking"`
	Sequences    []ChromSummary    `json:"sequences"`
}

func UniqueSegments(m *manifest.Manifest) int {
	seen := map[string]struct{}{}
	for _, c := range m.Chromosomes {
		for _, s := range c.Segments {
			seen[strings.TrimPrefix(s.Hash, "blake3:")] = struct{}{}
		}
	}
	return len(seen)
}

func NewRegistryEntry(m *manifest.Manifest, uniqueSegs int) RegistryEntry {
	var created *time.Time
	if !m.CreatedAt.IsZero() {
		t := m.CreatedAt.UTC()
		created = &t
	}
	return RegistryEntry{
		Assembly: m.Assembly, Organism: m.Organism, Accession: m.Accession,
		TaxonomyID: m.TaxonomyID, Source: m.Source, License: m.License,
		AnnotationURL: m.AnnotationURL, AssemblyLevel: m.AssemblyLevel,
		Lineage: m.Lineage, Version: m.Version, Segments: uniqueSegs,
		Bases: m.TotalBases, Chromosomes: len(m.Chromosomes), CreatedAt: created,
		Kind: "manifest",
	}
}

func NewGenomeSummary(m *manifest.Manifest, uniqueSegs int) GenomeSummary {
	seqs := make([]ChromSummary, 0, len(m.Chromosomes))
	for _, c := range m.Chromosomes {
		seqs = append(seqs, ChromSummary{Name: c.Name, Length: c.Length, Segments: len(c.Segments)})
	}
	return GenomeSummary{
		RegistryEntry: NewRegistryEntry(m, uniqueSegs),
		Notes:         m.Notes,
		SegmentsRoot:  m.SegmentsRoot,
		Chunking:      m.Chunking,
		Sequences:     seqs,
	}
}
