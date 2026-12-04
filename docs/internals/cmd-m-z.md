# cmd (m-z) - CLI commands

How the `cmd` package files from `mirror.go` to `z_groups.go`, plus
`scripts/resign`, behave where the code alone does not say why. User-facing
behaviour lives in [the guides](../guides/README.md); the trust model lives in
[ADR 0002](../adr/0002-content-addressed-blobs-and-trust.md).

## Build metadata (`version.go`)

`version`, `commit` and `date` are set at build time with `-ldflags`:

```
-X github.com/luizeduardocarvalho/genomehub/cmd.version=v1.2.3
-X github.com/luizeduardocarvalho/genomehub/cmd.commit=abc1234
-X github.com/luizeduardocarvalho/genomehub/cmd.date=2026-06-13T00:00:00Z
```

Built without ldflags (`go build`, `go install ...@latest`) they stay `dev`, and
`resolvedVersion` / `versionString` fill version and commit from
`debug.ReadBuildInfo` so installed binaries still report something useful.
Branded builds are covered in [custom-domain.md](../custom-domain.md).

## Help groups (`groups.go`)

`genomehub --help` is split into researcher, operator and plumbing sections so
the core commands are not lost in a flat list. `Execute` calls
`assignCommandGroups` right before running the root command, once every
command has been registered by its file's `init()`. A new top-level command
must be added to the map in `assignCommandGroups`; `TestRootCommandHelpGroups`
fails for any visible command left ungrouped. `help`, `completion` and `man`
stay under "Additional Commands" on purpose.

## Global HTTP behaviour (`root.go`, `work.go`)

- `--insecure` patches `http.DefaultTransport` to skip certificate checks, so
  every command using `http.Get`, `http.Post` or `http.DefaultClient` inherits
  it without wiring. It exists for self-signed development certs only.
  `update` deliberately builds its own client so it never inherits it.
- The control-plane token (`/actions/*`) comes from `GENOMEHUB_TOKEN` or
  `--auth-token`, then the persisted CLI config. The env var is preferred
  because flags are visible in `ps`. On `serve` and `node` it is the token
  enforced; on client commands it is the token sent. Empty disables auth.
- `cmdHTTP` bounds CLI and TUI calls so a dead node errors instead of hanging.
  Its transport attaches the token only to origins registered with
  `allowAuthFor`, so a saved token never leaks to third-party trackers,
  coordinators or peers.
- Once flags parse, usage text is silenced: a failure is operational, and
  reprinting usage would bury the message. When the mirror already said the
  binary is too old, the generic failure hint is suppressed so the user sees
  one message.

## Local state beside the store (`root.go`, `serve.go`)

- The event log (`eventsPath`) records imports and downloads and is tailed by
  a running node into `/status` and the TUI's recent panel.
- Manifests fetched by `download` are kept in `manifestCacheDir`. A node merges
  them into its catalog (`mergeManifestCache`) without overriding catalog
  entries, so a pure cache peer started with an empty catalog can still name
  the genomes whose segments it holds and show real coverage. A missing cache
  directory is a no-op.

## Store locking (`storeopen.go`)

Only one process can open a BadgerDB store at a time. `openStore` waits up to
`defaultStoreWait` (10 minutes) for its turn instead of failing, so parallel
pipeline jobs sharing a store (Snakemake `--cores N`, Nextflow) take turns.

## Mirror (`mirror.go`)

Hosting a mirror is covered in [own-mirror.md](../guides/own-mirror.md) and
[deploy-mirror.md](../deploy-mirror.md). Internals:

- **Incremental writes.** Segments are immutable and content addressed, so an
  existing regular file of the expected size is kept without reading BadgerDB
  or rewriting it (`--force` disables this). Each segment is written once even
  when many genomes share it.
- **Layout.** `registry.json` has the same shape as `GET /registry`, so a
  static front end can list genomes from the mirror alone. It is sorted so an
  unchanged re-mirror produces identical bytes. Manifests are followed by their
  segments and optional signatures. Raw delta blobs are skipped when a chunked
  recipe exists for the same assembly; recipe deltas publish the recipe and
  every chunk segment.
- **Pruning.** `--prune` removes anything under `segments/`, `genomes/` and
  `deltas/` not written by this run, then removes emptied assembly
  directories bottom-up.
- **Client requirement.** `--min-client-version` and `--client-notice` render
  `client.json`. A later run without the flag keeps the previously published
  requirement, since dropping it silently would stop warning outdated clients.
- **Signatures.** With `--sign-key`, every manifest gets a fresh signature
  over the exact served bytes. Without it, an existing `<manifest>.sig` is
  copied through, but only after `checkPassThroughSigs` verifies every one
  against the trusted keys before anything is written. A stale signature
  (manifest edited after signing) or one made by another key would be
  published as signed yet rejected by every client, so the run stops and names
  each one. Unsigned manifests are published unsigned and reported as such.

## Backfilling signatures (`scripts/resign`)

Usage is in [deploy-mirror.md](../deploy-mirror.md). A `.sig` covers the
manifest bytes, not the segments, so manifests can be fetched straight from a
public mirror and signed without re-downloading any genome. The script first
checks that the key matches the mirror's advertised `pubkey` (otherwise every
`download --verify-key` would reject the result), signs every assembly in
`registry.json`, skips manifests that already have a valid signature, and
writes `pubkey` into the output tree so one `rclone copy` also fixes a mirror
that never uploaded one.

## Signature error messages (`sigerrors.go`)

Users get stuck on signature failures after a key rotation, so the errors say
which key was trusted and where it came from (flag, env, config file or
built-in default, in `resolveNetwork` precedence), which key the mirror
advertises, and what to do next, including how to stop overriding the
built-in key for each source.

The mirror's advertised key proves nothing: whoever serves a forged manifest
can serve a matching pubkey. It is shown only because, in the common honest
case, it tells a rotated key apart from tampering. When the mirror advertises
a key we trust and the bytes still fail, the message says so.

## Out-of-date clients (`versioncheck.go`, `update.go`)

Two signals, both best effort: network or parse failures are silent, and
neither ever blocks or fails a command.

1. **Compatibility.** A mirror may publish `/client.json` with the oldest
   working client (`min_version` as `X.Y.Z`, leading `v` accepted) and a
   one-sentence reason. Commands that read from a mirror fetch it first and
   warn before doing work; if the run then fails, `printCompatFailureHint`
   names the outdated binary as the likely cause, because the error itself
   (often a signature mismatch after a key rotation) does not.
2. **Newer release.** At most once per `releaseCheckInterval` (a day), a
   background check asks GitHub for the latest release. State is persisted
   beside the store; a failed check still records the attempt, so an offline
   machine does not retry on every command, but keeps the last known release.
   After the command finishes the notice is printed, giving an in-flight
   refresh a moment to land. Only interactive terminals see it, and never for
   `update`, version output, shell completion, or long-running services whose
   stderr is a log. Dev builds never nag.

`detectInstall` guesses how the binary was installed so the notice names the
right upgrade command (a conda environment is recognised by `conda-meta/`
beside `bin/`). `update` refuses to replace a binary a package manager owns,
since that would desync the manager's next upgrade or uninstall.

Self-update hardening: strict TLS on a dedicated client, only regular files
are extracted from the release archive (tar.gz on unix, zip on Windows), the
download is checked against the release checksums, and the swap goes through
an unpredictable temp file in the target directory (avoiding symlink attacks).
On Windows the running binary is first moved aside to `.old` and restored if
the final rename fails.

## Node announces (`node.go`)

The tracker side is in [ADR 0003](../adr/0003-node-session-tracker-daemon.md),
[ADR 0007](../adr/0007-tracker-on-cloudflare-workers.md) and
[deploy-tracker.md](../deploy-tracker.md).

- **Identity.** With an identity key the node id is its Ed25519 public key and
  announce and leave are signed over the tracker's canonical message with a
  timestamp, so no other node can announce or leave as it. Without a key,
  announces are unsigned (backward compatible).
- **Payload.** Above `bloomThreshold` held hashes, the announce switches from
  the exact hash list to a compact Bloom filter with a 1% false-positive rate,
  signed via `AnnounceDigest`. Threshold 0 always sends exact hashes.
- **First announce.** Until the first announce succeeds the node retries every
  `nodeFirstAnnounceRetry` (10s), then settles into the heartbeat interval. A
  fresh Cloudflare quick tunnel (`seed --tunnel`) takes a minute or two to
  become reachable, and the tracker spot-checks segments at the node's
  address, so early "can't reach you" rejections are explained rather than
  shown as failures. Tracker errors carry the tracker's own explanation.
- **Heartbeat.** Inside the schedule window content is re-announced every tick
  so the tracker reflects segments gained since startup. The held count is
  logged only when it changes. Sleeping until a window boundary adds 100ms so
  `time.Now()` is strictly past it.

## Seeding (`seed.go`)

Network defaults live in `config.go`. User-facing flow is in
[seeding.md](../guides/seeding.md).

- `seed` uses the standard store layout (`segments/` plus sibling
  `manifests/`) so it reuses anything already imported or downloaded, unless
  `--store` is passed explicitly.
- The identity is generated once and reused, giving a stable node id.
- A tunneled node is internet reachable, so the mutating control plane
  (download, delete, stop seeding) is locked behind a random token stored with
  mode 0600 in the data directory. It survives restarts and `genomehub dash`
  can read it. Reads stay open. `serve` and `node` print a loud warning when
  no token gates `/actions/*`.
- The node announces to the tracker only with a reachable public URL
  (`--tunnel` or `--advertise`), so local runs do not pollute the public
  tracker with localhost.
- `cloudflared` output is drained after the URL is found so the tunnel does
  not block on a full pipe.

## Peer selection (`peer_health.go`)

Downloads score candidate peers so they prefer fast, healthy ones and do not
stall on Bloom false positives or broken connections.

- Success updates an EWMA latency and clears error and 404 streaks.
- A hard failure (transport error, 5xx, hash mismatch) puts the peer in an
  exponential cooldown so the next segments route around it immediately.
- A single 404 is expected under Bloom announces and does not penalise the
  peer. Only `peerMaxNotFoundStreak` (5) consecutive 404s start a short,
  growing cooldown.
- Ranking drops peers in cooldown and orders the rest healthiest first, with
  ties broken randomly to spread load.

## Schedules (`schedule_flag.go`)

While waiting for a schedule window, each sleep is capped at one minute so
wall-clock jumps and DST changes are noticed promptly.

## Region extraction (`region.go`)

Region requests fetch only the segments overlapping the requested intervals,
each verified by its BLAKE3 hash on arrival. Delta-encoded genomes are sliced
from fully reconstructed chromosomes instead. Locally, only overlapping
segments are read from the store.

## Routing sketches (`route.go`)

`loadOrComputeSketch` uses a persisted sketch under `sketchDir()` when one
exists, so routing is a lookup; otherwise it sketches the FASTA.

## Multi-way reindex (`reindex.go`)

Background on segment dedup routing is in
[ADR 0001](../adr/0001-delta-vs-segment-dedup-routing.md).

`reindex` aligns every pair of genomes with minimap2 and rechunks each genome
at cut points chosen so related genomes produce identical segments.

- **Cuts and coverage.** Each exact-match block contributes its endpoints to
  both genomes' cut sets and its interval to their coverage maps. Coverage is
  used only for statistics and to mark sub-intervals as shared.
- **Propagation.** For a match `A[a:b]` to `B[c:d]`, a cut at `x` inside A's
  interval maps to `c + (x - a)` in B (mirrored for reverse-strand matches),
  and vice versa. Without this, different pairwise alignments extend a
  genome's interval beyond what its partner sees, chunks get different lengths
  and therefore different hashes. Propagation is a worklist over individual
  cuts: each cut is dequeued once and only the pairs touching its (genome,
  chromosome) are inspected via an index, so the cost is
  O(new cuts x pairs per chromosome) rather than O(rounds x P x C^2) for a
  naive fixpoint.
- **Alignment cache.** Raw minimap2 output is cached under a key covering only
  what changes it: file contents (BLAKE3, memoised across pairs), preset and
  CIGAR flag. Minimum length and identity are applied afterwards with
  `aligner.Filter`, so tuning `--min-exact` never forces a re-align. A corrupt
  cache entry is recomputed; writes are atomic.
- Stale index entries for the genomes are cleared before rechunking.
  Chromosome names follow minimap2's convention: the first word of the FASTA
  header.

## Compute worker (`work.go`)

- The worker runs under a signal-cancelled context so Ctrl-C kills the running
  minimap2 instead of orphaning it.
- The job lease is refreshed while minimap2 runs so long alignments are never
  reclaimed mid-flight.
- Inputs use fixed file names inside a per-job temp directory, so untrusted
  remote assembly and chromosome names (including contigs containing `/`)
  cannot escape it. A tiled job (`QueryChrom` set) writes and aligns only that
  query chromosome.

## Publish (`publish.go`)

`publish` probes `HEAD /segments/{hash}` for each unique segment (200 present,
404 missing), uploads what is missing, and only then posts the manifest, so
the origin never holds a manifest whose segments are absent. Non-2xx replies
surface the server's body, such as `422 N referenced segments missing`.

## Storage report (`viz_report.go`)

The report compares naive FASTA plus `makeblastdb` against the deduplicated
store and streaming BLAST cache. `blastDBRatio` estimates `makeblastdb
-dbtype nucl` as about 0.28x the FASTA bytes: 2-bit packed bases (about 0.25x)
plus header and index tables (about 0.03x).

## Vaults (`vault.go`, `vault_rekey.go`, `vault_serve.go`)

The model is in [ADR 0005](../adr/0005-labs-and-vaults.md) and the workflow in
[lab-vaults.md](../guides/lab-vaults.md).

- **Unseal** streams decrypted chunks from the `.ghseal` file straight into
  the vault encryptor in memory, so no plaintext touches `/tmp`. Raw
  Nanopore/PacBio FASTQ and arbitrary blobs use streaming chunked encryption.
- **Embargo override** on `vault publish` additionally requires the admin role.
  Publishing writes plaintext segments into the public store, index and sketch.
- **Rekey ordering** is what keeps a crash from losing data: verify the admin
  role and decrypt every manifest before touching disk; rotate the roster key
  and purge `prior_keys` in memory; re-encrypt each unique segment once
  (preserving intra-vault dedup); commit the rotated roster; only then delete
  the old opaque manifests and ciphertext blobs.
- **Pull** with `--strip-qual` strips FASTQ quality scores on the fly so the
  output is BLAST-ready FASTA; FASTA datasets are written as 60-column FASTA.
