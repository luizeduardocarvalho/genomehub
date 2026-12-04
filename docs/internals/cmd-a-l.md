# cmd (a-l) - CLI commands

Design notes for the commands implemented in `cmd/` files whose names start
with a-l (`align` through `keygen`). The code carries no comments; the reasoning
that the code cannot express lives here.

## Network defaults and config precedence (`config.go`)

`defaultRegistry`, `defaultTracker` and `defaultVerifyKey` are package `var`s,
not constants, so institutional or custom-domain builds can replace them at link
time with `-ldflags` (see the Makefile and [custom-domain.md](../custom-domain.md)).
They are what let `genomehub download <assembly>`, `search` and `seed` work with
no flags at all.

`defaultVerifyKey` lists two keys: the public mirror's origin key and an offline
backup key. Shipping the backup in every release means a lost origin key is
recovered by signing with the backup, with no client update. The recovery
procedure is in [custom-domain.md](../custom-domain.md#4-key-rotation).

`resolveNetwork` resolves server, tracker and verify-key with this precedence:

    CLI flag > GENOMEHUB_* env var > ~/.genomehub/config.json > built-in defaults

The built-in tracker and verify-key apply only when the resolved server is the
official `defaultRegistry`. Pointing `--server` at a local or private node
therefore never fails verification against the public signing key and never
leaks lookups to the public tracker. Passing `none` for tracker or verify-key
disables it explicitly.

The config file (`GENOMEHUB_CONFIG` overrides its path) is optional: a missing or
unreadable file is treated as empty. It may hold an auth token, so it is always
written with mode `0600`, and the mode is re-tightened on every save even if the
file already existed with looser permissions.

## Download trust model (`download.go`)

Trust rests on detached ed25519 signatures, as described in
[ADR 0002](../adr/0002-content-addressed-blobs-and-trust.md). The CLI-side rules:

- **Manifests.** The client fetches `<manifest>.sig` and, when `--verify-key` is
  set (explicitly or by default), verifies it against the pinned key list
  before any segment is fetched. This is what makes a manifest relayed by an
  untrusted peer trustworthy. A missing signature is fatal only when
  verification was requested. The signature is cached beside the manifest in
  the manifest cache dir, named to match the server's `<manifest>.sig` lookup,
  so a node serving that cache relays the origin's signature unchanged.
- **Assembly binding.** A validly signed manifest for one assembly must not be
  accepted when the client asked for another (a peer replaying the `REF`
  manifest in answer to `VICTIM`). The same check applies to signed delta
  recipes.
- **Deltas.** Deltas carry their own signature at `/deltas/{assembly}.sig`.
  Without verifying it, an untrusted peer could answer `/deltas/{assembly}` with
  an unsigned forged delta that references a validly signed reference genome
  and so bypass `--verify-key` entirely.
- **Segments.** Every fetched segment (from a peer or the origin) is re-hashed
  before it is stored. A peer that returns bad bytes is treated like a miss and
  the next source is tried.
- `verifyPubs` is a list so key rotation and multi-institution trust bundles
  work; `trustSource` records where the list came from for error messages.
  `verifyPub` is the legacy single-key field kept for existing callers and tests.

## Genome lookup: deltas before manifests (`download.go`, `delta.go`)

`fetchGenome` (shared by `download` and `work`) first asks the node for a delta
at `/deltas/{assembly}` and falls back to a segment manifest. Static hosts
(object storage, CDNs) sometimes answer a missing key with `403` instead of
`404`, so both mean "no delta here".

The `/deltas/{assembly}` payload can be one of three things:

- a raw binary delta, recognised by its `GHD1` magic;
- a raw JSON `delta.Delta` (`.delta.json`);
- a chunked `delta.Recipe` (`.deltarecipe.json`).

A recipe is reassembled by fetching its chunks exactly like genome segments
(peer-parallel), concatenating them in order into the delta blob and then
proceeding as for a raw delta. This is what lets deltas swarm across peers.

A delta needs its reference, resolved in this order:

1. an explicit `--reference` FASTA;
2. an explicit `--reference-manifest`, reconstructed from the store;
3. the reference manifest recorded in the delta itself, reconstructed from the store.

The full reference is reconstructed even when only some chromosomes are
requested, because `delta.Apply` verifies `ReferenceHash` over the whole
reference. Requested chromosome filters are validated against the delta before
the reference is fetched, so a typo fails fast.

`parseNamePath` splits `name:path` arguments without mistaking a Windows drive
path (`C:\data\ref.fa`, `C:/data/ref.fa`) for `name="C"`.

## Partial downloads stay visible

The manifest (or delta recipe) is written to the manifest cache dir immediately
after verification and before any segment is fetched. An interrupted download
therefore already shows as partial in `info` and `dash`, and a co-located node
can attribute and serve the segments it has right away. Caching the manifest is
best-effort: a failure there never fails the download.

## Peer selection and tracker lookups (`download.go`)

See [ADR 0007](../adr/0007-tracker-on-cloudflare-workers.md) for the tracker
protocol.

- Missing hashes are resolved in a few batched `POST /peers` calls
  (`tracker.MaxBatchHashes` hashes each) instead of one request per segment.
  The batch has its own timeout: a slow or dead tracker must not stall a
  download the mirror can serve on its own.
- When the tracker reports no online nodes, fails, or is unreachable, every hash
  resolves to "no peers" and segments come straight from the mirror. Once a
  batch shows nobody is seeding, the remaining batches are skipped.
- A tracker without the batch route (`404`/`405`) switches the downloader to
  per-segment `GET /peers/{hash}` lookups. So does a `200` whose body is not a
  batch answer: that comes from an old tracker that routes every path to the
  per-hash handler.
- Holders are returned in random order to spread load across them. Peers are
  tried first, ordered by EWMA latency and skipping peers in cooldown after
  errors or repeated misses, then the origin.
- A peer `404` is expected occasionally because nodes announce compact Bloom
  filters, which have false positives. It counts as a `bloomMisses` and the
  next peer or the origin is tried.
- `mirrorFallback`, when set, serves segments the server answers `404` for: the
  server is then a node holding part of a genome and the mirror has the rest.
  Plain downloads leave it empty, since their server is the mirror.
- `fetchAll` uses a bounded worker pool so different segments stream from
  different peers at once; the genome is then assembled in order from the
  local store.

## Annotations (`annotation.go`)

`--with-annotation` (or `--annotation-out`) on `download` also fetches the
manifest's paired GFF3/GTF annotation. The URL may point at a plain or gzipped
GFF3/GTF file or at an NCBI Datasets ZIP package, from which the primary
annotation file is extracted. Only HTTP(S) URLs are accepted, and the file is
written atomically.

## Streaming FASTA to stdout (`fai.go`)

With `--output -` the FASTA goes to stdout and every status line goes to stderr,
so pipelines like `genomehub download TAIR10 -o - | minimap2 ...` receive pure
FASTA. `fastaStdout` is a variable so tests can capture it without replacing
`os.Stdout`.

## Deduplicated BLAST (`blast.go`)

In `auto` and `dedup` modes `blast` loads every manifest first and, when
assemblies share segments, writes each unique segment once into a temporary
subject FASTA. Hits are mapped back to every assembly that contains the
segment through each segment's 0-based offset within its chromosome. A delta
genome or a missing manifest makes the command fall back to streaming the
reconstructed genome.

For lab vaults ([ADR 0005](../adr/0005-labs-and-vaults.md)), keyed convergent
encryption gives identical segments identical ciphertext hashes inside one
vault, so related assemblies still deduplicate. Decrypted vault data is streamed
into `blastn -subject -` over an in-memory pipe, so no plaintext NDA sequence
ever touches `/tmp`. FASTQ inputs are always converted to FASTA because `blastn`
requires FASTA.

## Disk usage reporting (`disksize_*.go`, `info.go`)

`info` reports the space files actually occupy on disk, like `du`, not their
apparent size. The segment store's Badger value log is a large sparse,
preallocated file (about 2 GB apparent), so its apparent size says nothing about
real usage. On unix the allocated size is `st_blocks * 512` (the block unit is
512 bytes on every unix). Where `os.FileInfo` exposes no block count (Windows)
the apparent size is used.

## Garbage collection (`gc.go`)

`gc` collects every hash referenced by manifests and delta recipes in the
manifest cache dir and any explicitly passed files; a file that does not parse
as a manifest is retried as a delta recipe. If it finds no manifests at all it
refuses to run without `--force`, because deleting every segment of a store
whose manifests live elsewhere is unrecoverable. After deleting, it updates the
local segment index if one exists.

## Import and ingest (`import.go`, `ingest.go`)

`import` persists a MinHash sketch for each genome under `sketchDir()` so
similarity and delta routing are lookups rather than re-scans (see
[ADR 0001](../adr/0001-delta-vs-segment-dedup-routing.md)). The default
assembly name is the FASTA filename with any `.gz`/`.bgz` suffix and then the
FASTA extension stripped.

`ingest` resolves NCBI metadata for an accession; explicit flags override what
is detected. The taxonomic lineage lookup is best-effort: a failure is reported
but never blocks the ingest.

## Metadata enrichment (`enrich.go`)

`enrich` fills catalog manifests with NCBI metadata. A match is accepted only if
NCBI's total sequence length is within `enrichMaxLengthDrift` of the manifest's
total bases; otherwise it is a different genome with the same name. That length
check is the only thing that makes a match trustworthy, so when NCBI omits the
length the match is refused rather than accepted on the name alone. NCBI is
rate-limited only for manifests that actually trigger a request.

Because enrichment rewrites a signed manifest, the old `.sig` is removed before
the manifest changes. No failure or crash can then leave a signature beside
bytes it does not sign; if the `.sig` cannot be removed, the manifest is left
untouched. With `--sign-key` the rewritten manifest is re-signed.

## Manifest diff (`diff.go`)

`diff` compares two manifests per chromosome. Each `ChromDiff.Status` in the
JSON output is one of `unchanged`, `modified`, `added` or `removed`. The shared
percentage (`shared_pct_of_b`) is shared bytes over the unique bytes of B, and the
upgrade cost is the wire bytes needed to go from A to B.

## Coordinator (`coordinator.go`)

The coordinator's resolver reconstructs genomes from a manifest and the local
store to verify submitted MEMs. Calls are serialised by `resolveMu` because
concurrent HTTP requests would otherwise collide on BadgerDB's exclusive `LOCK`
file.

## Dashboards (`dash.go`, `dash_local.go`, `control.go`)

- Coverage of very large genomes is deferred by the node. `dash` fetches exact
  coverage on demand for the selected Discover genome and keeps it in
  `covCache`, which is overlaid on every discover poll so the 2-second refresh
  does not wipe it. The cache is cleared after downloads, deletes and unseeds.
- The Overview shows library coverage as a percentage of the genomes you track
  that you actually hold. It is deliberately not shown as "held / cap": the
  store has no cap, and X/Y reads like a quota.
- Destructive actions (delete, stop seeding) arm a confirmation; the next key
  confirms only if it is `y`.
- `[R]` reconstructs a genome on the node's own filesystem. `[L]` (save locally)
  downloads the genome from the connected node, plus swarm peers when
  `--tracker` is set, verifies every segment and chromosome hash and writes
  `<outDir>/<assembly>.fa` on this machine, so it works when `dash` drives a
  remote node.
- `[L]` must not wait for the store it caches into. `dash` usually watches a
  node on the same machine that holds that very store open (a default
  `genomehub seed` and `dash` share `~/.genomehub/segments`), and the node never
  releases it. When the store is locked, `[L]` fetches into a throwaway
  temporary store instead; the pieces come from the node over localhost.
- A seeder often holds only part of a genome, so `[L]` sets the downloader's
  `mirrorFallback` to the mirror the CLI would use itself (flag, env, config or
  the public default). Pieces the node answers `404` for come from there.
- The chromosome picker preselects chromosomes you do not fully hold.
- Table cells are padded before they are styled: ANSI color codes are invisible
  but count toward `%-Ns` widths, so padding a styled cell leaves no visible
  padding and shifts every later column. Header widths match the cells under
  them (the coverage bar is 12 columns).
- `control` fetches its three panels concurrently so one slow or dead endpoint
  never stalls the frame past a single refresh interval.
