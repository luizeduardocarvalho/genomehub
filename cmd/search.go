package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
	"github.com/spf13/cobra"
)

var (
	searchServer string
	searchKind   string
	searchJSON   bool
)

var searchCmd = &cobra.Command{
	Use:     "search [query]",
	Aliases: []string{"catalog", "ls-remote"},
	Short:   "Browse and search genomes published on the registry",
	Long: `Lists genomes available on the configured GenomeHub registry (default: public
R2 mirror, or your saved 'genomehub config' server) and filters by assembly or
organism substring.

Examples:
  genomehub search                  # list all available genomes
  genomehub search arabidopsis      # filter by organism or assembly name
  genomehub search --kind delta     # list only delta-encoded genomes
  genomehub search --json           # machine-readable output`,
	Args: cobra.MaximumNArgs(1),
	RunE: runSearch,
}

func init() {
	searchCmd.Flags().StringVar(&searchServer, "server", "", "registry/mirror base URL (default: config/env or public GenomeHub R2 mirror)")
	searchCmd.Flags().StringVar(&searchKind, "kind", "", "filter by kind: manifest or delta")
	searchCmd.Flags().BoolVar(&searchJSON, "json", false, "output matching entries as JSON")
	rootCmd.AddCommand(searchCmd)
}

func fetchRegistry(baseURL string) ([]httpapi.RegistryEntry, error) {
	base := strings.TrimRight(baseURL, "/")
	var lastErr error
	for _, suffix := range []string{"/registry", "/registry.json"} {
		resp, err := cmdHTTP.Get(base + suffix)
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("GET %s%s: status %d", base, suffix, resp.StatusCode)
			continue
		}
		var entries []httpapi.RegistryEntry
		if err := json.Unmarshal(body, &entries); err != nil {
			lastErr = fmt.Errorf("decode %s%s: %w", base, suffix, err)
			continue
		}
		return entries, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("empty registry URL")
	}
	return nil, lastErr
}

func runSearch(_ *cobra.Command, args []string) error {
	server, _, _ := resolveNetwork(searchServer, "", "", true)
	checkServerCompat(server)
	entries, err := fetchRegistry(server)
	if err != nil {
		return fmt.Errorf("fetch registry from %s: %w", server, err)
	}

	kindFilter := strings.ToLower(strings.TrimSpace(searchKind))
	if kindFilter != "" && kindFilter != "manifest" && kindFilter != "delta" {
		return fmt.Errorf("invalid --kind %q (expected manifest or delta)", searchKind)
	}

	q := ""
	if len(args) == 1 {
		q = strings.ToLower(strings.TrimSpace(args[0]))
	}

	matches := make([]httpapi.RegistryEntry, 0, len(entries))
	for _, e := range entries {
		k := strings.ToLower(e.Kind)
		if k == "" {
			k = "manifest"
		}
		if kindFilter != "" && k != kindFilter {
			continue
		}
		if q != "" {
			hay := strings.ToLower(strings.Join([]string{e.Assembly, e.Organism, e.Accession, e.Source}, " "))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		matches = append(matches, e)
	}

	sort.Slice(matches, func(i, j int) bool {
		oi := strings.ToLower(matches[i].Organism)
		oj := strings.ToLower(matches[j].Organism)
		if oi != oj {
			return oi < oj
		}
		return strings.ToLower(matches[i].Assembly) < strings.ToLower(matches[j].Assembly)
	})

	if searchJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(matches)
	}

	if len(matches) == 0 {
		if q != "" || kindFilter != "" {
			fmt.Println("no matching genomes found")
		} else {
			fmt.Println("no genomes published on this registry")
		}
		return nil
	}

	showAccession := false
	for _, e := range matches {
		if e.Accession != "" {
			showAccession = true
			break
		}
	}

	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	if showAccession {
		fmt.Fprintln(tw, "ASSEMBLY\tACCESSION\tORGANISM\tKIND\tSEGMENTS\tSIZE\tVER")
	} else {
		fmt.Fprintln(tw, "ASSEMBLY\tORGANISM\tKIND\tSEGMENTS\tSIZE\tVER")
	}
	for _, e := range matches {
		kind := e.Kind
		if kind == "" {
			kind = "manifest"
		}
		ver := e.Version
		if ver == 0 {
			ver = 1
		}
		org := e.Organism
		if org == "" {
			org = "-"
		}
		if showAccession {
			acc := e.Accession
			if acc == "" {
				acc = "-"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\tv%d\n",
				e.Assembly, acc, org, kind, e.Segments, fmtBytes(int64(e.Bases)), ver)
		} else {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\tv%d\n",
				e.Assembly, org, kind, e.Segments, fmtBytes(int64(e.Bases)), ver)
		}
	}
	tw.Flush()
	fmt.Printf("\n%d genome(s) shown · download with: genomehub download <ASSEMBLY>\n", len(matches))
	return nil
}
