# index - segment reference counts

`internal/index` keeps a reference-count index over content-addressed segments in
BadgerDB. It can share a database with the segment store: the store uses plain
hex keys, which never collide with the prefixed keys below.

## Key layout

```
seg:{hash}            8-byte little-endian int64: segment length in bytes
ref:{hash}:{genome}   empty value; presence means genome references hash
```

- Hashes are BLAKE3 hex digests, always 64 characters (`hashLen`). An optional
  `blake3:` prefix is stripped on input. Because the hash length is fixed, the
  genome ID in a `ref:` key starts right after `ref:` + 64 characters + `:`, and
  genome IDs may themselves contain `:`.
- Splitting into two key families avoids read-modify-write contention: each genome
  writes its own `ref:` key, so concurrent imports never conflict, and writing the
  same `ref:` key twice is a no-op, which makes `Put` idempotent.
- When the last `ref:` key for a hash is deleted, its `seg:` key is removed too.

## Concurrency

`Put`, `Delete`, `RemoveGenome` and `Rebuild` are serialized by a mutex to avoid
BadgerDB SSI phantom-write conflicts. `Summary` scans `ref:` and then `seg:` inside
a single read snapshot, so concurrent updates cannot skew reference counts.

## Summary metrics

With N genomes indexed, each stored segment is classified by how many genomes
reference it:

| Field | Meaning |
| --- | --- |
| `CoreBytes` | referenced by all N genomes |
| `PartialBytes` | referenced by 2 to N-1 genomes |
| `UniqueBytes` / `UniquePerGenome` | referenced by exactly one genome |
| `StoredBytes` | one copy per distinct hash |
| `NaiveBytes` | sum over every genome's references |

## Rebuild

`Rebuild` reads and validates every manifest before dropping the existing `seg:`
and `ref:` keys, so a missing or malformed manifest never leaves the index wiped.
`RemoveGenome` is O(total `ref:` keys), which is fine for hundreds of genomes.
