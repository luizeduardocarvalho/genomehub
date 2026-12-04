# fasta - FASTA, BGZF and faidx

`internal/fasta` reads and writes FASTA, compressed or not, and produces the
indexes `samtools faidx` uses for random access. User-facing usage is in
[download recipes](../guides/download-recipes.md).

## Reading and writing

- `Read` / `ReadFrom` detect gzip and BGZF from the magic bytes `0x1f 0x8b`,
  regardless of file extension. Go's `gzip.Reader` is multistream by default, so
  concatenated gzip members (which is what BGZF is) decode as one stream.
- Output is 60-column FASTA. Paths ending in `.bgz` are written as BGZF, paths
  ending in `.gz` as plain gzip.
- `WriteWithFAI` writes the `.fai` in the same pass as the FASTA (no second scan).
  For `.bgz` it also writes the `.gzi`. Plain `.gz` is rejected there, because a
  gzip stream cannot be seeked, so an index over it would be useless.

## .fai

One tab-separated line per sequence: `NAME LENGTH OFFSET LINEBASES LINEWIDTH`.
`OFFSET` is the byte offset of the first base in the uncompressed file,
`LINEBASES` the bases per line (60) and `LINEWIDTH` the bytes per line including
the `\n`.

## BGZF

BGZF ([SAMv1 spec](https://samtools.github.io/hts-specs/SAMv1.pdf), section 4.1)
is a series of independent gzip members, each carrying its own size so readers can
jump between blocks. Each block written by `BGZFWriter`:

```
offset  size  field
0       1     ID1   = 0x1f
1       1     ID2   = 0x8b
2       1     CM    = 0x08 (deflate)
3       1     FLG   = 0x04 (FEXTRA)
4       4     MTIME = 0
8       1     XFL   = 0
9       1     OS    = 0xff (unknown)
10      2     XLEN  = 6
12      1     SI1   = 'B'
13      1     SI2   = 'C'
14      2     SLEN  = 2
16      2     BSIZE = total block size - 1
18      ...   deflate data
-8      4     CRC32 of the uncompressed data
-4      4     ISIZE = uncompressed length
```

All integers are little-endian.

- A block holds at most 65280 uncompressed bytes (`bgzfMaxUncompressed`), which
  keeps even incompressible data, stored as raw deflate plus the 26-byte header and
  trailer, under the 65536-byte BSIZE limit. If a compressed block still exceeds
  the limit, the chunk is split in half and retried.
- `Close` flushes the buffer and appends the standard 28-byte empty block that
  marks end of stream. It does not close the underlying writer.

## .gzi

The htslib `.gzi` index maps compressed block offsets to uncompressed offsets:

```
uint64 count
count * { uint64 compressed_offset, uint64 uncompressed_offset }
```

All little-endian. The first block at `(0, 0)` is implicit, so one entry is
recorded for every data block after it, and the EOF block is not listed.
`samtools faidx` combines `.gzi` and `.fai` to seek straight to a region.

## Regions and BED

- `Region` uses internal 0-based half-open coordinates `[Start, End)`;
  `End == -1` means "to the end of the chromosome". `Resolve` checks the region
  against the chromosome length and rejects out-of-bounds or empty regions.
- `ParseRegion` takes samtools-style 1-based inclusive strings:

  | Input | Result |
  | --- | --- |
  | `chr1:100-200` | `[99, 200)` |
  | `chr1:1,000-5,000` | `[999, 5000)` |
  | `chr1:100-` | `[99, chromLen)` |
  | `chr1:100` | `[99, 100)` (single base) |
  | `chr1` | `[0, chromLen)` |

- `Header` names an output record with `Label` when set (BED column 4), otherwise
  the 1-based inclusive `chrom:start-end`.
- `ReadBED` reads BED3+ (0-based half-open). Blank lines, `#` comments and
  `track` / `browser` lines are ignored. Column 4, when present and not `.`,
  becomes `Label`.
- `OverlappingSegments` returns the smallest contiguous run of segment indices
  `[firstIdx..lastIdx]` covering `[start, end)`, plus the `[sliceStart:sliceEnd]`
  offsets inside the concatenation of only those segments, so a region read
  fetches just the segments it needs.
