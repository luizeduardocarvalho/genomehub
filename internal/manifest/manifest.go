package manifest

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/zeebo/blake3"
)

type Segment struct {
	Hash   string `json:"hash"`
	Length int    `json:"length"`
}

type Chromosome struct {
	Name     string    `json:"name"`
	Length   int       `json:"length"`
	Hash     string    `json:"hash"`
	Segments []Segment `json:"segments"`
}

type Chunking struct {
	Algorithm string `json:"algorithm"`
	MinSize   int    `json:"min_size"`
	MaxSize   int    `json:"max_size"`
}

type Manifest struct {
	Version       int          `json:"version"`
	GraphVersion  int          `json:"graph_version"`
	Organism      string       `json:"organism"`
	Assembly      string       `json:"assembly"`
	Accession     string       `json:"accession,omitempty"`
	TaxonomyID    int          `json:"taxonomy_id,omitempty"`
	Source        string       `json:"source,omitempty"`
	License       string       `json:"license,omitempty"`
	AnnotationURL string       `json:"annotation_url,omitempty"`
	Notes         string       `json:"notes,omitempty"`
	AssemblyLevel string       `json:"assembly_level,omitempty"` // NCBI level: Complete Genome, Chromosome, Scaffold, Contig
	Lineage       *Lineage     `json:"lineage,omitempty"`
	TotalBases    int          `json:"total_bases"`
	Encoding      string       `json:"encoding"`
	Chunking      Chunking     `json:"chunking"`
	CreatedAt     time.Time    `json:"created_at"`
	SegmentsRoot  string       `json:"segments_root"`
	Chromosomes   []Chromosome `json:"chromosomes"`
}

// Lineage is the organism's NCBI taxonomic classification at the major ranks.
// Every rank is optional: NCBI omits ranks a taxon does not have.
type Lineage struct {
	// Domain is the top-level group: Eukaryota, Bacteria or Archaea, and
	// "Viruses" for acellular organisms, which NCBI files under an acellular
	// root instead of a domain.
	Domain  string `json:"domain,omitempty"`
	Kingdom string `json:"kingdom,omitempty"`
	Phylum  string `json:"phylum,omitempty"`
	Class   string `json:"class,omitempty"`
	Order   string `json:"order,omitempty"`
	Family  string `json:"family,omitempty"`
	Genus   string `json:"genus,omitempty"`
	Species string `json:"species,omitempty"`
}

func (m *Manifest) Write(path string) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}

func Read(path string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

// Parse decodes a manifest from its JSON bytes.
func Parse(data []byte) (*Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

func ComputeSegmentsRoot(chroms []Chromosome) string {
	h := blake3.New()
	for _, c := range chroms {
		fmt.Fprintf(h, "%d:%s\x00%d:", len(c.Name), c.Name, len(c.Segments))
		for _, s := range c.Segments {
			fmt.Fprintf(h, "%d:%s\x00", len(s.Hash), s.Hash)
		}
	}
	return fmt.Sprintf("blake3:%x", h.Sum(nil))
}
