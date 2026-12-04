# fmindex - native FM-index MEM finder

`internal/fmindex` finds maximal exact matches (MEMs) between a target and a query
sequence without external tools. `NativeFinder` implements `aligner.Aligner`. It is
meant for sequences up to roughly 50 MB; for whole genomes, call it per chromosome.

## Data flow

```
target (A), query (B)
        |
        v
text = A + 0x01 + B + 0x00
  0x00 (endOfText) < 0x01 (targetQuerySeparator) < 'A' (65)
        |
        v
suffix array SA            (SA-IS, O(n))
        |
        v
BWT[i] = text[SA[i]-1]     (text[n-1] when SA[i] == 0)
        |
        v
C[c]        = number of chars in text lexicographically smaller than c
Occ(c, pos) = number of c in BWT[0..pos), sampled every 128 rows (occSampleRate)
        |
        v
MEM finding, for each query start j
```

`endOfText` is the absolute lexicographic minimum. `targetQuerySeparator` keeps
matches from running across the target/query boundary, and the extension loop
stops when it reaches either sentinel.

## Target-hit lookup

`New` precomputes `targetRows`: every SA row whose suffix starts inside the target
(`SA[row] < targetLen`). Rows are visited in ascending order, so the list is sorted
for free. `hasTargetHit(lo, hi)` then answers "does this SA interval contain a
target suffix?" with one binary search, O(log n).

## MEM finding

For each query start `j`:

1. Extend rightward one base at a time (`r = 1, 2, ...`) while
   `backwardSearch(query[j:j+r])` returns a non-empty interval that contains at
   least one target hit.
2. Whenever the SA interval narrows from length `r-1` to `r`, the target hits that
   dropped out were right-maximal at length `r-1`. They are checked and emitted
   before being lost to a longer match. At the end of extension, the final
   interval is emitted too.
3. Each candidate is kept only if it is left-maximal
   (`text[tp-1] != query[j-1]`) and right-maximal
   (`text[tp+r] != query[j+r]`), with sequence boundaries counting as mismatches.

Candidates are deduplicated, then `filterMaximal` drops any match contained in a
longer one on both axes. Results are sorted by `TargetStart`, then `QueryStart`.

Only the forward strand is searched. For reverse-strand MEMs, reverse-complement
the query, run `FindMEMs` again, and map coordinates back.

## Complexity

- Suffix array construction: O(n) time and O(n) space, n = len(target) + len(query).
- Each `backwardSearch` is O(r), so extension at one start position is O(lce^2),
  and the whole search is O(qLen * lce^2). For genomic data with `minLen >= 50` and
  SNP density around 1/115 bp, typical lce is about 115, giving roughly
  qLen * 13000 operations. A bidirectional FM-index would bring this to
  O(qLen * lce).
- `filterMaximal` is O(k^2) in the MEM count k. Past about 100k MEMs, an interval
  tree would be the right replacement.

## SA-IS

`sais.go` is a pure-Go implementation of SA-IS (Suffix Array by Induced Sorting;
Nong, Zhang and Chan, 2009). It runs in O(n) worst-case time and O(n) space on
arbitrary byte slices, including embedded 0x00 bytes and highly repetitive DNA.

- Input bytes 0..255 are shifted to 1..256 and a virtual unique minimum sentinel 0
  is appended at index len(t), so the alphabet size is 257. The sentinel's suffix
  always sorts first, so `sa[0]` is dropped before returning.
- The top level (`saisBytes`) reads the `[]byte` directly instead of copying it to
  an int32 slice, which would cost 4n bytes. Recursion (`saisInt32`) runs on an
  integer alphabet `[0..K)` whose last element is the unique sentinel 0.
- Suffix types are stored one bit per position (`typeBits`, S = 1, L = 0), 8x
  smaller than `[]bool`.

Steps:

1. Classify every suffix as S-type or L-type.
2. Place LMS positions at the ends of their buckets and induce sort (L-type pass
   left to right, then S-type pass right to left).
3. Compact the sorted LMS positions into `sa[0..n1)`.
4. Name each distinct LMS substring, and compact the reduced string into
   `sa[n-n1:n]` in original text order.
5. If the names are not all unique, solve the reduced problem recursively.
6. Map the sorted LMS positions back to the original text and run the final
   induce.
