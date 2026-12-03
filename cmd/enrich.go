package cmd

import (
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/ncbi"
	"github.com/luizeduardocarvalho/genomehub/internal/sign"
	"github.com/spf13/cobra"
)

var (
	enrichCatalog    string
	enrichAssemblies []string
	enrichAccessions []string
	enrichNCBIAPI    string
	enrichSignKey    string
	enrichForce      bool
	enrichDryRun     bool
	enrichDelay      time.Duration
)

// enrichMaxLengthDrift is how far NCBI's total sequence length may differ from
// the manifest's total bases before the match is rejected as a different genome.
const enrichMaxLengthDrift = 0.01

var enrichCmd = &cobra.Command{
	Use:   "enrich",
	Short: "Backfill NCBI metadata (accession, taxonomy, lineage, level) into catalog manifests",
	Long: `Looks up each catalog manifest in NCBI Datasets and fills in the metadata the
web portal and search use: accession, taxonomy ID, source, assembly level, and
taxonomic lineage (domain through species).

A manifest is matched by its accession when it has one, otherwise by its
assembly name. A match is only accepted when NCBI's total sequence length is
within 1% of the manifest's total bases, so a name collision can never attach
the wrong organism's metadata. Pass --accession ASSEMBLY=GCF_... to resolve
names NCBI reports as ambiguous or unknown.

The organism name, license, notes, and annotation URL are never overwritten.
Sequence data, segments, and version are untouched.

Editing a manifest invalidates its detached signature. With --sign-key the
manifest is re-signed in place; without it, a stale <manifest>.sig is removed
so 'mirror' cannot publish a signature that no longer verifies. Re-sign by
running 'mirror --sign-key' afterwards.

Examples:
  genomehub enrich --catalog ./catalog --dry-run
  genomehub enrich --catalog ./catalog --sign-key origin.key
  genomehub enrich --catalog ./catalog --assembly TAIR10 --accession TAIR10=GCF_000001735.4`,
	Args: cobra.NoArgs,
	RunE: runEnrich,
}

func init() {
	enrichCmd.Flags().StringVar(&enrichCatalog, "catalog", ".", "directory of *.manifest.json files to enrich")
	enrichCmd.Flags().StringSliceVar(&enrichAssemblies, "assembly", nil, "only enrich these assemblies (repeatable; default: all)")
	enrichCmd.Flags().StringArrayVar(&enrichAccessions, "accession", nil, "pin an assembly to an NCBI accession, as ASSEMBLY=ACCESSION (repeatable)")
	enrichCmd.Flags().StringVar(&enrichNCBIAPI, "ncbi-api", ncbi.DefaultBase, "NCBI Datasets v2 API base URL")
	enrichCmd.Flags().StringVar(&enrichSignKey, "sign-key", "", "ed25519 private key; re-sign each enriched manifest in place")
	enrichCmd.Flags().BoolVar(&enrichForce, "force", false, "re-query manifests that already have complete metadata")
	enrichCmd.Flags().BoolVar(&enrichDryRun, "dry-run", false, "show what would change without writing anything")
	enrichCmd.Flags().DurationVar(&enrichDelay, "delay", 400*time.Millisecond, "pause between NCBI requests (NCBI allows ~3 req/s without an API key)")
	rootCmd.AddCommand(enrichCmd)
}

type enrichResult struct {
	assembly string
	status   string // "enriched", "unchanged", "skipped", "failed"
	detail   string
}

func runEnrich(cmd *cobra.Command, _ []string) error {
	pins, err := parseAccessionPins(enrichAccessions)
	if err != nil {
		return err
	}
	cat, err := httpapi.ScanCatalog(enrichCatalog)
	if err != nil {
		return fmt.Errorf("scan catalog: %w", err)
	}
	var signer *sign.Signer
	if enrichSignKey != "" && !enrichDryRun {
		if signer, err = sign.LoadSigner(enrichSignKey); err != nil {
			return fmt.Errorf("load sign key: %w", err)
		}
	}

	only := map[string]bool{}
	for _, a := range enrichAssemblies {
		only[a] = true
	}
	names := make([]string, 0, len(cat.Manifests))
	for a := range cat.Manifests {
		if len(only) == 0 || only[a] {
			names = append(names, a)
		}
	}
	sort.Strings(names)
	for a := range only {
		if _, ok := cat.Manifests[a]; !ok {
			return fmt.Errorf("assembly %q not found in catalog %s", a, enrichCatalog)
		}
	}

	client := ncbi.New(enrichNCBIAPI)
	out := cmd.OutOrStdout()
	var results []enrichResult
	queried := false
	for _, a := range names {
		path := cat.Manifests[a]
		if queried && enrichDelay > 0 {
			time.Sleep(enrichDelay)
		}
		res, didQuery := enrichOne(client, a, path, pins[a], signer)
		queried = queried || didQuery
		results = append(results, res)
		fmt.Fprintf(out, "%-10s %-28s %s\n", res.status, a, res.detail)
	}

	counts := map[string]int{}
	for _, r := range results {
		counts[r.status]++
	}
	verb := "enriched"
	if enrichDryRun {
		verb = "would enrich"
	}
	fmt.Fprintf(out, "\n%d %s, %d unchanged, %d skipped, %d failed\n",
		counts["enriched"], verb, counts["unchanged"], counts["skipped"], counts["failed"])
	if counts["enriched"] > 0 && !enrichDryRun && signer == nil {
		fmt.Fprintln(out, "manifests changed: re-sign them with 'genomehub mirror --sign-key <key>' before publishing")
	}
	if counts["failed"] > 0 {
		return fmt.Errorf("%d manifest(s) could not be enriched", counts["failed"])
	}
	return nil
}

// enrichOne enriches a single manifest. It reports whether NCBI was queried so
// the caller only rate-limits real requests.
func enrichOne(client *ncbi.Client, assembly, path, pinned string, signer *sign.Signer) (enrichResult, bool) {
	fail := func(format string, args ...any) enrichResult {
		return enrichResult{assembly: assembly, status: "failed", detail: fmt.Sprintf(format, args...)}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return fail("read: %v", err), false
	}
	m, err := manifest.Parse(raw)
	if err != nil {
		return fail("parse: %v", err), false
	}
	if !enrichForce && pinned == "" && m.Accession != "" && m.TaxonomyID > 0 && m.AssemblyLevel != "" && m.Lineage != nil {
		return enrichResult{assembly: assembly, status: "skipped", detail: "metadata complete (use --force to refresh)"}, false
	}

	var asm ncbi.Assembly
	switch {
	case pinned != "":
		asm, err = client.AssemblyByAccession(pinned)
	case m.Accession != "":
		asm, err = client.AssemblyByAccession(m.Accession)
	default:
		asm, err = client.AssemblyByName(m.Assembly)
	}
	if err != nil {
		if errors.Is(err, ncbi.ErrNotFound) && pinned == "" && m.Accession == "" {
			return fail("no NCBI assembly named %q; pin one with --accession %s=GCF_...", m.Assembly, assembly), true
		}
		return fail("%v", err), true
	}
	// The length check is what makes a match trustworthy, so a match that
	// cannot be checked is refused rather than accepted on the name alone.
	if asm.TotalLength <= 0 || m.TotalBases <= 0 {
		return fail("%s: cannot compare lengths (NCBI %d bp, manifest %d bp); refusing an unverified match", asm.Accession, asm.TotalLength, m.TotalBases), true
	}
	drift := math.Abs(float64(asm.TotalLength-int64(m.TotalBases))) / float64(m.TotalBases)
	if drift > enrichMaxLengthDrift {
		return fail("%s is %d bp but the manifest has %d bp: not the same genome", asm.Accession, asm.TotalLength, m.TotalBases), true
	}

	var lineage *manifest.Lineage
	if asm.TaxonomyID > 0 {
		lineage, err = client.Lineage(asm.TaxonomyID)
		if err != nil {
			return fail("lineage for taxid %d: %v", asm.TaxonomyID, err), true
		}
	}

	before := *m
	m.Accession = asm.Accession
	m.TaxonomyID = asm.TaxonomyID
	m.AssemblyLevel = asm.AssemblyLevel
	m.Lineage = lineage
	if m.Source == "" {
		m.Source = asm.Source()
	}
	if m.Organism == "" {
		m.Organism = asm.Organism
	}
	changes := describeEnrichChanges(&before, m)
	if len(changes) == 0 {
		return enrichResult{assembly: assembly, status: "unchanged", detail: asm.Accession}, true
	}
	detail := strings.Join(changes, ", ")
	if enrichDryRun {
		return enrichResult{assembly: assembly, status: "enriched", detail: detail}, true
	}

	// Remove the old signature before the manifest changes, so no failure or
	// crash can ever leave a .sig beside bytes it does not sign.
	sigPath := path + ".sig"
	hadSig := false
	if _, err := os.Stat(sigPath); err == nil {
		hadSig = true
		if err := os.Remove(sigPath); err != nil {
			return fail("remove stale signature: %v", err), true
		}
	}
	if err := writeManifestAtomic(path, m); err != nil {
		return fail("write: %v", err), true
	}
	if signer != nil {
		data, err := os.ReadFile(path)
		if err != nil {
			return fail("re-read for signing (manifest left unsigned): %v", err), true
		}
		if err := writeFileAtomic(sigPath, signer.Sign(data)); err != nil {
			return fail("write signature (manifest left unsigned): %v", err), true
		}
		detail += " (re-signed)"
	} else if hadSig {
		detail += " (stale .sig removed)"
	}
	return enrichResult{assembly: assembly, status: "enriched", detail: detail}, true
}

func describeEnrichChanges(before, after *manifest.Manifest) []string {
	var c []string
	if before.Accession != after.Accession {
		c = append(c, "accession="+after.Accession)
	}
	if before.TaxonomyID != after.TaxonomyID {
		c = append(c, fmt.Sprintf("taxid=%d", after.TaxonomyID))
	}
	if before.AssemblyLevel != after.AssemblyLevel {
		c = append(c, "level="+after.AssemblyLevel)
	}
	if before.Source != after.Source {
		c = append(c, "source="+after.Source)
	}
	if before.Organism != after.Organism {
		c = append(c, "organism="+after.Organism)
	}
	if !lineageEqual(before.Lineage, after.Lineage) {
		if after.Lineage != nil && after.Lineage.Family != "" {
			c = append(c, "lineage=…/"+after.Lineage.Family)
		} else {
			c = append(c, "lineage")
		}
	}
	return c
}

func lineageEqual(a, b *manifest.Lineage) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func parseAccessionPins(specs []string) (map[string]string, error) {
	pins := map[string]string{}
	for _, s := range specs {
		a, acc, ok := strings.Cut(s, "=")
		a, acc = strings.TrimSpace(a), strings.TrimSpace(acc)
		if !ok || a == "" || acc == "" {
			return nil, fmt.Errorf("--accession %q: want ASSEMBLY=ACCESSION", s)
		}
		pins[a] = acc
	}
	return pins, nil
}

func writeManifestAtomic(path string, m *manifest.Manifest) error {
	tmp := path + ".tmp"
	if err := m.Write(tmp); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
