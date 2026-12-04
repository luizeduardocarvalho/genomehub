# chunker - content-defined chunking

Package `internal/chunker` does content-defined chunking with a gear rolling
hash, in the style of FastCDC. Why segments are content-defined is covered in
[ADR 0001](../adr/0001-delta-vs-segment-dedup-routing.md).

## Boundaries

A boundary is cut when the rolling hash ANDed with a mask is zero, but never
before `MinSize`, and a cut is forced at `MaxSize`. The defaults are 256 KiB
and 1 MiB. After each cut the hash resets, so an insertion only changes the one
or two chunks around it and later chunks resynchronise.

The mask targets an average chunk size of `(MinSize+MaxSize)/2`. It sets the top
`floor(log2(avg))` bits of the hash, matching FastCDC: the gear hash shifts
left, so the low bits depend only on the last few bytes while the high bits
depend on a wide window. An earlier LCG-filled table with a low-bit mask
produced over 90% forced `MaxSize` cuts on random DNA; the chunker tests now
require natural cuts near the target average and resynchronisation after an
insertion.

## Gear table

The 256-entry gear table is fixed and deterministic so every node chunks
identically. It is filled with SplitMix64 output so all 64 bits are uniformly
distributed for every byte value. This matters for genomes, whose input is
dominated by four byte values (`A`, `C`, `G`, `T`).
