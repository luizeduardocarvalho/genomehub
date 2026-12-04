# sketch - MinHash genome fingerprints

`internal/sketch` implements bottom-k MinHash fingerprinting (the Mash model) in
pure Go, so GenomeHub stays a single binary with no external dependency. Sketch
similarity is the cheap signal that routes a genome pair to delta encoding or
segment dedup: [ADR 0001](../adr/0001-delta-vs-segment-dedup-routing.md).

## Model

- A sketch is the `Size` smallest hash values among all canonical k-mers of a
  genome, sorted ascending. Defaults: k = 21 (`DefaultKmer`), 1000 hashes
  (`DefaultSize`), about 8 KB regardless of genome size.
- Canonical k-mer: the smaller of the forward and reverse-complement 2-bit
  encodings, computed with a rolling encoding for both strands. A sequence and its
  reverse complement therefore produce the same sketch. Windows containing any
  non-ACGT byte (for example N) are skipped.
- Each canonical k-mer is mixed with the SplitMix64 finalizer (`hash64`) so
  neighbouring k-mers land far apart in hash space.
- The bottom-k set is a bounded max-heap of distinct hashes: the largest kept hash
  sits at the root, so a smaller incoming hash evicts it in O(log k).

## Similarity

- `Jaccard` uses the bottom-k merge estimator. Both sketches must use the same k;
  `Similarity` returns 0 when they do not.
- `Similarity` converts Jaccard j to approximate sequence identity (ANI) with the
  Mash distance:

  ```
  d        = -1/k * ln(2j / (1 + j))
  identity = 1 - d          (clamped to [0, 1]; j = 0 -> 0, j = 1 -> 1)
  ```

Around 1% divergence lands above 0.95 (the same-species delta range); around 15%
lands well below it (the segment-dedup range).
