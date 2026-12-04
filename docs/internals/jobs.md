# jobs - the distributed MEM-finding queue

Package `internal/jobs` is the distributed MEM-finding queue described in
[ADR 0002 section 5](../adr/0002-content-addressed-blobs-and-trust.md). A
coordinator holds pending alignment jobs; workers claim them, run minimap2 and
submit the MEMs they found.

## Workers are untrusted

The coordinator re-verifies every submitted MEM by exact byte comparison
against its own copy of the genomes, reconstructed through a `Resolver` and
cached per assembly. A MEM is rejected if it is shorter than the job's
`MinExact`, lies outside the job's `QueryChrom` for a tiled job, has a strand
other than `+` or `-`, or has coordinates that overflow or fall outside the
sequence. Duplicates are dropped. Reputation only ever rewards useful work; it
never gates correctness.

The submit handler checks that the job is claimed by the calling worker before
reconstructing genomes or checking MEMs, so a stranger cannot make the
coordinator do expensive verification work. Request bodies are capped at 1 MiB
for control calls and 32 MiB for MEM submissions.

## Jobs and tiles

A job aligns one target against one query. With `QueryChrom` set it is a tile:
only that query chromosome is aligned, so a genome pair splits into
independent, parallel jobs. Enqueueing in tiled mode creates one job per query
chromosome, and each tile's validated MEMs are written to their own file.
Overlapping windows inside a chromosome are a later refinement behind the same
queue.

## Leases and persistence

A claim is a lease. Workers heartbeat to extend it; jobs whose lease expired
return to pending when the queue is garbage collected or on the next claim.

The queue can persist to a JSON state file. Each save writes a temp file in the
same directory and renames it over the state file, so a crash never leaves a
half-written queue. On restart the job history and ID sequence continue, and
expired claims are reclaimed.

Metrics (queue counts and MEM verification counters) are exposed in Prometheus
text format.
