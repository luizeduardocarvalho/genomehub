# aligner - alignment types and the minimap2 wrapper

`internal/aligner` defines the types shared by every alignment backend. Every MEM
finder implements `Aligner`, so the rest of the pipeline does not care whether
minimap2 or the native FM-index (`internal/fmindex`, see [fmindex.md](fmindex.md))
produced the matches.

## Conventions

- All coordinates are 0-based and half-open: an `ExactMatch` covers
  `[Start, End)` on both target and query.
- `Aligner.FindMEMs` returns every exact match of length `>= minLen`, sorted by
  `TargetStart`, then `QueryStart`.

## Running minimap2

- `Config.Preset`: `asm5` for same-species pairs, `asm20` for cross-species.
- `Config.WithCIGAR` adds `-c --eqx`, so the CIGAR distinguishes `=` (match)
  from `X` (mismatch) and exact matches can be extracted.
- `RunRaw` returns every parsed PAF block unfiltered. Only `Preset`, `Threads` and
  `WithCIGAR` reach the minimap2 command line, so the raw result can be cached
  independently of the `MinLength` / `MinIdentity` thresholds, which `Filter`
  applies afterwards. `Run` is `RunRaw` plus `Filter`.
- The `...Context` variants kill the subprocess when the context is cancelled, so
  a worker shutting down does not orphan minimap2.
- Stdout is drained and closed before `cmd.Wait`. If PAF parsing stops early,
  minimap2 would otherwise block on a full pipe and `Wait` would never return.

## Identity

PAF column 10 / column 11 (`matches / block_len`) understates identity, because
`block_len` also spans the gaps between chains. When the `dv:f:` divergence tag
is present, identity is `1 - dv` instead.

## Exact matches from a CIGAR

`ExtractExactMatches` turns `=` runs of at least `minLen` bases into
`ExactMatch` values, for both strands:

| Op | Target | Query |
| --- | --- | --- |
| `=` | advances, extends the run | advances, extends the run |
| `X`, `M` | advances, ends the run | advances, ends the run |
| `I`, `S` | - | advances, ends the run |
| `D`, `N` | advances, ends the run | - |
| `H` | - | -, ends the run |

On the `-` strand, PAF query coordinates are on the forward strand while the
CIGAR walks in target direction, so the query position starts at `QueryEnd` and
decreases. A run that started at query position `p` with length `L` therefore
covers query `[p-L, p)`.
