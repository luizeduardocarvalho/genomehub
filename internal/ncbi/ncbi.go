package ncbi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
)

const DefaultBase = "https://api.ncbi.nlm.nih.gov/datasets/v2"

var ErrNotFound = errors.New("not found in NCBI Datasets")

type Client struct {
	Base string
	HTTP *http.Client
}

func New(base string) *Client {
	if base == "" {
		base = DefaultBase
	}
	return &Client{Base: strings.TrimRight(base, "/"), HTTP: &http.Client{Timeout: 60 * time.Second}}
}

type Assembly struct {
	Accession     string
	AssemblyName  string
	AssemblyLevel string
	Submitter     string
	Organism      string
	TaxonomyID    int
	TotalLength   int64
	Paired        string
}

func (a Assembly) Source() string {
	switch {
	case strings.HasPrefix(strings.ToUpper(a.Accession), "GCF_"):
		return "NCBI RefSeq"
	case strings.HasPrefix(strings.ToUpper(a.Accession), "GCA_"):
		return "NCBI GenBank"
	}
	return "NCBI Datasets"
}

type datasetReport struct {
	Reports []struct {
		Accession       string `json:"accession"`
		PairedAccession string `json:"paired_accession"`
		Organism        struct {
			TaxID        int    `json:"tax_id"`
			OrganismName string `json:"organism_name"`
		} `json:"organism"`
		AssemblyInfo struct {
			AssemblyName  string `json:"assembly_name"`
			AssemblyLevel string `json:"assembly_level"`
			Submitter     string `json:"submitter"`
		} `json:"assembly_info"`
		AssemblyStats struct {
			TotalSequenceLength flexInt `json:"total_sequence_length"`
		} `json:"assembly_stats"`
	} `json:"reports"`
}

type flexInt int64

func (f *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		n = 0
	}
	*f = flexInt(n)
	return nil
}

func (r datasetReport) assemblies() []Assembly {
	out := make([]Assembly, 0, len(r.Reports))
	for _, x := range r.Reports {
		out = append(out, Assembly{
			TotalLength:   int64(x.AssemblyStats.TotalSequenceLength),
			Paired:        x.PairedAccession,
			Accession:     x.Accession,
			AssemblyName:  x.AssemblyInfo.AssemblyName,
			AssemblyLevel: x.AssemblyInfo.AssemblyLevel,
			Submitter:     x.AssemblyInfo.Submitter,
			Organism:      x.Organism.OrganismName,
			TaxonomyID:    x.Organism.TaxID,
		})
	}
	return out
}

func (c *Client) AssemblyByAccession(accession string) (Assembly, error) {
	var rep datasetReport
	if err := c.getJSON("/genome/accession/"+url.PathEscape(accession)+"/dataset_report", &rep); err != nil {
		return Assembly{}, err
	}
	as := rep.assemblies()
	if len(as) == 0 {
		return Assembly{}, fmt.Errorf("accession %q: %w", accession, ErrNotFound)
	}
	return as[0], nil
}

func (c *Client) AssemblyByName(name string) (Assembly, error) {
	var rep datasetReport
	if err := c.getJSON("/genome/assembly_name/"+url.PathEscape(name)+"/dataset_report", &rep); err != nil {
		return Assembly{}, err
	}
	var exact []Assembly
	for _, a := range rep.assemblies() {
		if strings.EqualFold(a.AssemblyName, name) {
			exact = append(exact, a)
		}
	}
	if len(exact) == 0 {
		return Assembly{}, fmt.Errorf("assembly name %q: %w", name, ErrNotFound)
	}
	twins := func(a, b Assembly) bool { return a.Paired == b.Accession || b.Paired == a.Accession }
	best := exact[0]
	for _, a := range exact[1:] {
		if !twins(a, best) {
			return Assembly{}, fmt.Errorf("assembly name %q is ambiguous (%s, %s); pass an accession", name, best.Accession, a.Accession)
		}
		if strings.HasPrefix(a.Accession, "GCF_") {
			best = a
		}
	}
	return best, nil
}

type taxonReport struct {
	Reports []struct {
		Taxonomy struct {
			Classification map[string]struct {
				Name string `json:"name"`
			} `json:"classification"`
		} `json:"taxonomy"`
	} `json:"reports"`
}

func (c *Client) Lineage(taxid int) (*manifest.Lineage, error) {
	var rep taxonReport
	if err := c.getJSON(fmt.Sprintf("/taxonomy/taxon/%d/dataset_report", taxid), &rep); err != nil {
		return nil, err
	}
	if len(rep.Reports) == 0 {
		return nil, fmt.Errorf("taxid %d: %w", taxid, ErrNotFound)
	}
	cl := rep.Reports[0].Taxonomy.Classification
	domain := cl["domain"].Name
	if domain == "" {
		domain = cl["acellular_root"].Name
	}
	l := &manifest.Lineage{
		Domain:  domain,
		Kingdom: cl["kingdom"].Name,
		Phylum:  cl["phylum"].Name,
		Class:   cl["class"].Name,
		Order:   cl["order"].Name,
		Family:  cl["family"].Name,
		Genus:   cl["genus"].Name,
		Species: cl["species"].Name,
	}
	if *l == (manifest.Lineage{}) {
		return nil, fmt.Errorf("taxid %d has no classification: %w", taxid, ErrNotFound)
	}
	return l, nil
}

func (c *Client) getJSON(path string, v any) error {
	resp, err := c.HTTP.Get(c.Base + path)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("NCBI API status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(v); err != nil {
		return fmt.Errorf("decode NCBI response: %w", err)
	}
	return nil
}
