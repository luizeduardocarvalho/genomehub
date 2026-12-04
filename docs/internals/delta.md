# delta - reference-based genome patches

`internal/delta` stores a genome as a patch against a reference genome instead of
as deduplicated segments. That is the right model for near-identical genomes
(same-species accessions) whose roughly 1% novelty is spread across the whole
sequence. Why and when this path is chosen:
[ADR 0001](../adr/0001-delta-vs-segment-dedup-routing.md).

## Op model

Each query chromosome is an ordered list of operations:

```
copy(refChrom, a, b)   take reference[refChrom][a:b] verbatim
literal(bytes)         emit these bytes (divergent or novel sequence)
```

Reconstruction concatenates the output of every op. Only literal bytes cost
storage. Round-trips are exact: `Apply` verifies each chromosome's BLAKE3 hash
(`ChromDelta.Hash`, over the full query chromosome sequence) and fails on
mismatch. `Delta.ReferenceHash` is a BLAKE3 hash over the reference chromosomes
(name and sequence, in order), streamed without concatenating the genome.
`LiteralBases` is the cost metric: bases stored as literals out of `TotalBases`.

## Building a delta

`Build` takes alignment blocks (target = reference, query = the genome being
encoded):

1. Only `+`-strand blocks become copy ops. `-`-strand blocks, unaligned query
   regions and X/I operations become literals, so the result always round-trips and
   compression improves as more sequence becomes copy ops.
2. Blocks are grouped by query chromosome, then `selectLongestNonOverlapping`
   picks blocks greedily by query span, longest first (earlier `QueryStart` breaks
   ties), so a long alignment beats a short overlapping one. Winners are walked in
   query order.
3. `walkBlock` turns each block's CIGAR into ops:
   - `M` is an alignment match that may still contain SNPs, so bases are compared
     one by one: identical runs copy, mismatches become literals.
   - Soft clips do not advance the query position: PAF `QueryStart..QueryEnd`
     already excludes them, and unaligned flanks are emitted by `buildChrom`.
   - Hard clips consume neither query nor reference.
4. The op builder merges adjacent literals, and adjacent copies that are
   contiguous on the same reference chromosome, to keep the op list small.

## GHD1 binary format

`Write` emits the compact binary form, `Read` auto-detects binary or JSON, and
`WriteJSON` produces indented JSON for inspection. JSON costs about 80 bytes per op
(literals are base64, 1.33 B/base), which dominates for SNP-dense genomes with
millions of ops. GHD1 holds the same op model and is byte-for-byte equivalent
after a round-trip.

```
"GHD1"                   4-byte magic
version                  1 byte (formatVersion = 1)
meta                     uvarint length + JSON metaHeader
nRef                     uvarint
  refName * nRef         uvarint length + bytes   (interned reference names)
nChrom                   uvarint
  per chromosome:
    name                 uvarint length + bytes
    length               uvarint
    hash                 uvarint length + bytes
    nOps                 uvarint
    per op:
      tag                1 byte: opTagCopy (0) or opTagLiteral (1)
      copy:    refIndex uvarint, refStart - previousRefEnd zigzag varint, length uvarint
      literal: length uvarint, encoding byte, payload
               literalRaw (0):        length raw bytes
               literal2BitPacked (1): ceil(length/4) bytes, 4 bases per byte
```

- The metadata header stays JSON because it is tiny and benefits from being human
  readable.
- Copy offsets are relative to the previous copy's end within the chromosome, so
  monotonic walks along the reference cost about 1 byte.
- 2-bit packing maps A, C, G, T to 0..3, low bits first, at 0.25 B/base. Literals
  with any other byte (for example N) fall back to raw.

### Decoding untrusted input

GHD1 streams arrive from peers, so the reader bounds every count and length
before allocating, and a small crafted payload cannot panic or trigger
multi-gigabyte allocations:

| Limit | Value |
| --- | --- |
| metadata JSON | 1 MiB |
| chromosome name or hash string | 64 KiB |
| reference names | 1M |
| query chromosomes | 1M |
| ops per chromosome | 100M |
| single literal | 256 MiB |
| eager slice preallocation | 4096 elements |

Copy start and end are checked for signed overflow. `readExact` reads through a
`LimitReader` instead of allocating the declared length up front, so a truncated
stream that declares a huge length fails with `io.ErrUnexpectedEOF` instead of
exhausting memory. `FuzzReadBinary` enforces this.

## Recipes

A `Recipe` is the content-addressed network form of a delta: the GHD1 blob split
into segment-sized chunks, listed by raw hex hash (a segment-store key). Peers
fetch the recipe and pull the chunks they lack through the same `/segments/{hash}`
path as genome segments, so deltas swarm and dedup like everything else
([ADR 0002](../adr/0002-content-addressed-blobs-and-trust.md), section 1). Chunking
the blob rather than individual ops keeps chunks at segment scale and avoids the
micro-segment explosion described in
[ADR 0001](../adr/0001-delta-vs-segment-dedup-routing.md).
