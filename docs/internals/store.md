# store - the BadgerDB segment store

Package `internal/store` is the content-addressed segment store on BadgerDB.
Keys are BLAKE3 segment hashes; see
[ADR 0002](../adr/0002-content-addressed-blobs-and-trust.md) for why everything
is a content-addressed blob.

## Sharing a database with the index

`internal/index` may share the same BadgerDB instance and stores its metadata
under prefixed keys (`seg:`, `ref:`). Any key containing `:` is therefore not a
segment, and segment iteration (`ListHashes`, `SegmentSizes`, `Fsck`) skips it.

Badger allows one process per directory. `IsLocked` recognises that error, and
`OpenWait` retries until a deadline instead of failing immediately.

## Deleting segments

Segments are shared between genomes, so the store does not reference-count.
Callers of `Delete` must ensure no still-held genome references the hash.
Deleted data is reclaimed from the value log only by `GC`, which repeats Badger
value-log GC until no file meets the discard ratio (default 0.5).

## Bounded cache mode

An origin is the source of truth and runs unbounded. A cache node calls
`SetCacheLimit` to become a bounded LRU cache. The LRU is an in-memory index of
each key's size and recency only; segment bytes stay in Badger. On enable it is
rebuilt from the keys already present and evicts down to the cap at once.

- A `Put` records the key as most recent and evicts least recently used keys
  until the store fits under the cap. The key just written is never evicted, so
  one segment larger than the whole cap is kept rather than thrashing.
- A `Get` marks the segment recently used.
- If an eviction delete fails in Badger, the entry is restored at the back of
  the LRU so the accounting keeps matching what is on disk.
- Badger writes and LRU updates are serialised by one mutex so concurrent puts
  and deletes cannot drift the byte count.

## Integrity scrub (`fsck`)

`Fsck` recomputes the BLAKE3 hash of every segment and reports mismatches
(bit rot). In repair mode it deletes the corrupt keys, so later downloads
re-fetch verified copies from peers or the origin.
