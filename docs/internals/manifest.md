# manifest - the genome manifest format

Package `internal/manifest` defines the genome manifest JSON.

## Lineage

`Lineage` holds the organism's NCBI taxonomic classification at the major
ranks. Every rank is optional because NCBI omits ranks a taxon does not have.

`Domain` is `Eukaryota`, `Bacteria` or `Archaea`, or `Viruses` for acellular
organisms, which NCBI files under an acellular root instead of a domain.

`AssemblyLevel` uses NCBI's levels: `Complete Genome`, `Chromosome`,
`Scaffold` or `Contig`.
