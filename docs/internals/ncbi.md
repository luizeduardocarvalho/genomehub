# ncbi - NCBI Datasets client

`internal/ncbi` is a small client for the
[NCBI Datasets v2 API](https://www.ncbi.nlm.nih.gov/datasets/docs/v2/): assembly
metadata by accession or name, and taxonomic lineage by taxid.

## API behaviour worth knowing

- Unknown assembly names return HTTP 200 with an error message and no reports, not
  a 404. The client maps an empty report list to `ErrNotFound`.
- Counts such as `total_sequence_length` usually arrive as JSON strings
  (`"29828291"`), sometimes as numbers, and sometimes empty. `flexInt` accepts all
  three and treats anything unusable as 0.
- An assembly normally has a GenBank (`GCA_`) record and a RefSeq (`GCF_`) record,
  linked only by `paired_accession`. Their versions can differ
  (`GCA_000002445.1` / `GCF_000002445.2`), so the accessions cannot be matched by
  string.

## Name lookups

`AssemblyByName` keeps the reports whose assembly name matches exactly. If they
are all twins of one another through `paired_accession`, the RefSeq (`GCF_`)
record wins because it is the curated reference. Any other record sharing the
name is a different genome, so the lookup fails as ambiguous and asks for an
accession instead of guessing.

`Assembly.Source` labels a record by accession prefix: `GCF_` is NCBI RefSeq,
`GCA_` is NCBI GenBank, anything else NCBI Datasets. `Assembly.Paired` holds the
twin accession, if any.
