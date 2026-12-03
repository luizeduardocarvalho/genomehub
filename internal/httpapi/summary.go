package httpapi

import (
	"strings"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
)

// ChromSummary describes one sequence of a genome without its segment hashes.
type ChromSummary struct {
	Name     string `json:"name"`
	Length   int    `json:"length"`
	Segments int    `json:"segments"`
}

// GenomeSummary is everything a browser needs to describe one genome and build
// download commands for it (chromosome names and lengths for --chrom/--region),
// at a few KB instead of a manifest's full segment list. Served by a node at
// /genomes/{assembly}/summary.json and written there by `mirror`.
//
// It is derived from the signed manifest but is not itself signed: it is for
// display only. Clients that fetch data still verify the manifest.
type GenomeSummary struct {
	RegistryEntry
	Notes        string            `json:"notes,omitempty"`
	SegmentsRoot string            `json:"segments_root,omitempty"`
	Chunking     manifest.Chunking `json:"chunking"`
	Sequences    []ChromSummary    `json:"sequences"`
}

// UniqueSegments counts the distinct segment hashes a manifest references.
func UniqueSegments(m *manifest.Manifest) int {
	seen := map[string]struct{}{}
	for _, c := range m.Chromosomes {
		for _, s := range c.Segments {
			seen[strings.TrimPrefix(s.Hash, "blake3:")] = struct{}{}
		}
	}
	return len(seen)
}

// NewRegistryEntry summarises a manifest for the registry listing. uniqueSegs
// is UniqueSegments(m), passed in because callers usually already have it.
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

// NewGenomeSummary builds the per-genome summary document for m.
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
