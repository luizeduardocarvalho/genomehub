# Internals

How each part of the codebase works and why it is built that way. The code
carries almost no comments on purpose: design rationale, security reasoning,
formats and algorithms live here instead. When you change a package, update
its page in the same change.

Broader decisions live in the [ADRs](../adr/); user-facing behaviour lives in
the [guides](../guides/).

## CLI

- [cmd (a-l)](cmd-a-l.md) - download trust model, peer selection, BLAST, gc, import, enrich, dashboards
- [cmd (m-z)](cmd-m-z.md) - mirror, node announces, seeding, reindex, vault commands, self-update

## Network and trust

- [httpapi](httpapi.md) - the node HTTP API: routes, auth, throttling, downloads, SSRF rules
- [tracker](tracker.md) - signed announces, Bloom filters, liveness
- [sign](sign.md) - manifest signatures and trust bundles
- [vault](vault.md) - encrypted lab vaults: identities, key wrapping, rosters, sealed files

## Storage and formats

- [store](store.md) - the BadgerDB segment store
- [index](index.md) - segment reference counts
- [manifest](manifest.md) - the genome manifest format
- [chunker](chunker.md) - content-defined chunking
- [delta](delta.md) - reference-based genome patches and the GHD1 format
- [fasta](fasta.md) - FASTA, BGZF and faidx
- [events](events.md) - the local event log

## Genomics

- [fmindex](fmindex.md) - native FM-index MEM finder
- [aligner](aligner.md) - alignment types and the minimap2 wrapper
- [sketch](sketch.md) - MinHash genome fingerprints
- [jobs](jobs.md) - the distributed MEM-finding queue
- [schedule](schedule.md) - off-hours activity windows
- [ncbi](ncbi.md) - NCBI Datasets client

## Tooling

- [Build, release and helper scripts](dev-tooling.md)
