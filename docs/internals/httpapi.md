# httpapi - the node HTTP API

The node-facing HTTP surface. One handler serves an origin and a peer alike: a
read-only, content-addressed API over the local segment store, a catalog of
manifests and deltas, a small authenticated write surface for publishers, and a
control plane the TUIs drive. A client cannot tell an origin from a peer,
because every segment is fetched by hash and re-verified by the receiver (see
[ADR 0002](../adr/0002-content-addressed-blobs-and-trust.md)). Transport is plain
HTTP/1.1; the routes are transport-agnostic, so h2c or QUIC can replace it behind
the same paths ([ADR 0004](../adr/0004-p2p-transport-libp2p.md),
[ADR 0006](../adr/0006-nat-traversal-and-p2p-transport.md)).

## Routes

### Public reads

| Route | Purpose |
| --- | --- |
| `GET /healthz`, `GET /metrics` | Liveness and Prometheus text metrics (no external dependency). |
| `GET /status` | The node's self-report for the status/top/control TUIs: per-genome seeding coverage, req/s and bytes/s over the last 10 s, the last 16 served requests, the last 8 import/download events from the local event log, and in-node downloads in progress. |
| `GET /registry`, `GET /registry.json` | Browsable summary of every genome in this node's catalog (no segment hashes, so cheap even for huge genomes). On the origin this is the network registry. The `.json` name lets a node stand in for a static mirror as a data source for the web portal. |
| `GET /discover` | Registry genomes annotated with this node's coverage and how many sources list them. |
| `GET /coverage/{assembly}` | Exact coverage for one genome, used when discover deferred it. |
| `GET /genomes/{assembly}/chromosomes` | Per-chromosome coverage for the download picker. |
| `GET /segments/{hash}` | Raw segment bytes. The client re-hashes to verify. |
| `GET /genomes/{assembly}/manifest` | The manifest. |
| `GET /genomes/{assembly}/manifest.sig` | Detached ed25519 signature over the manifest bytes. |
| `GET /genomes/{assembly}/summary.json` | Display summary: metadata plus sequence names and lengths. |
| `GET /pubkey` | The origin's signing public key, so clients can pin it. 404 on an unsigned node. |
| `GET /deltas/{assembly}` | The chunked delta recipe when one exists, else the raw delta blob. |
| `GET /catalog` | Human/debug view of what the node can serve. |

`GET /deltas/{assembly}` prefers the recipe because recipe chunks swarm across
peers. Clients tell the two apart by content: a recipe is JSON, a raw delta
starts with the `GHD1` magic.

### Publisher write surface

A publisher probes `HEAD /segments/{hash}` to skip segments the origin already
holds, uploads the rest with `POST /segments/{hash}`, then sends
`POST /genomes/{assembly}/manifest`.

- The uploader is untrusted. An uploaded segment must hash to the claimed hash or
  it is rejected, so a push cannot poison the store with mislabeled content.
  Re-uploading an existing segment is an idempotent 200.
- A manifest is accepted only once every segment it references is already in the
  store, so the catalog never gains a manifest that cannot be reconstructed.
  Segments must therefore be uploaded first.
- One upload body is capped at 64 MiB: generous for a large max-chunk setting,
  small enough that a single request cannot exhaust memory.

### Control plane (`/actions/*`)

| Route | Effect |
| --- | --- |
| `POST /actions/manifest` | Track or update a genome: fetch its manifest from the registry, persist it, start serving and reporting coverage. Backs the TUI's `[T]`/`[U]` keys. |
| `POST /actions/download[/pause\|/resume\|/cancel]` | Start or control an in-node download task. Progress appears in `/status`. |
| `POST /actions/delete` | Delete a genome from the local cache. |
| `POST /actions/unseed` | Stop seeding a genome without deleting its segments. |
| `POST /actions/reconstruct` | Rebuild a held genome to a FASTA on the node's filesystem, verifying integrity. |

Request bodies are capped at 1 MiB; remote manifest, delta and registry reads at
64 MiB.

## Authentication, CORS and throttling

`ControlAuth` requires a bearer token on mutating endpoints when a token is
configured: the `/actions/*` control plane and the publisher writes
(`POST /segments/{hash}`, `POST /genomes/{assembly}/manifest`). Reads are never
gated, including GET/HEAD on those same paths, because content is public and
content-addressed. With an empty token auth is off and the handler is returned
unchanged; the caller (`serve`/`node`) warns the operator that the control plane
is open. Token comparison is constant time.

CORS headers are sent only for safe read methods, so browsers can read the public
API (for example the web portal fetching `/registry`) but the mutating control
plane is never exposed cross-origin. Preflight `OPTIONS` short-circuits with 204.

`RateLimit` is a per-client-IP token bucket (burst of 2x rps, at least 1) applied
outermost, so a flood is rejected before auth and store work. Buckets idle for
10 minutes are pruned every 5 minutes, and the map is capped at 10,000 IPs: at the
cap, stale buckets are evicted first and then the oldest, so a distributed or IPv6
flood cannot exhaust memory. `rps <= 0` disables it.

`BandwidthLimit` is one shared token bucket for outbound bytes across all
concurrent data responses (GET under `/segments/`, `/deltas/`, `/genomes/`).
Burst is capped at about 250 ms of traffic (between 16 KiB and 256 KiB) so
throttling engages smoothly without a large initial spike. Control, status and
health routes stay unthrottled so monitoring and the TUI remain responsive.

## Catalog and coverage

The catalog maps assembly names to manifest, raw delta (`.ghd`) and delta recipe
paths, scanned from `*.manifest.json` and `*.delta.{ghd,json}` in the catalog
directory; a missing directory is an empty catalog. It is held behind an atomic
pointer and swapped copy-on-write when a manifest is tracked, published, updated or
unseeded. A mutex serializes those read-modify-write updates so concurrent
operations cannot clobber each other.

Seeding coverage is held-segments intersected with manifest segments, over the
total. `Have == Total` is a full seed; anything less is a useful partial cache.
Recipe-backed deltas report chunks held over total chunks. Raw delta blobs are
file-served from disk and always report 1/1 once tracked. Manifest segment sets
are parsed once and cached, so each status poll is only a set intersection.
Installing a manifest invalidates that cache, so an update that adds segments
correctly drops a full seed back to partial. A segment-hash to assembly reverse
index attributes `/segments/{hash}` hits in the activity feed. Only content
(`/segments/`, `/genomes/`, `/deltas/`) counts as served traffic, in the feed,
the req/s and bytes/s rates and `bytes_served`; the `requests` counter still
counts everything. Otherwise a dashboard polling `/status`, `/discover` and
`/registry` every second drowns the pieces actually given to peers.

The registry's `signed` flag is checked per request, not cached with the parsed
manifest, because a tracked manifest's `.sig` is relayed after the manifest
itself is installed.

## Discover

Discover aggregates the registries of every online node the tracker knows plus
the configured origin, keeping the newest version of each genome and counting
sources. Discovery therefore survives the origin going down and surfaces genomes
only peers hold. Live nodes serve `/registry`; static object-storage mirrors serve
`/registry.json`, and both are tried. If nothing is reachable, the node at least
describes itself.

Exact coverage is computed eagerly only for genomes already held or with small
manifests. Larger ones are deferred (`coverage_known: false`) and fetched via
`/coverage/{assembly}` when the row is selected, so a giant manifest (CVI0 is
about 349 MB) never stalls a browse. For delta genomes, `/deltas/{a}` is tried
when `/manifest` 404s; a raw blob has no granular hashes.

Remote manifests are looked up at the configured mirror first, then at online
peers, never at the node itself (`WithSelfURL`, set from the node's advertised
address). The mirror has every public genome, so peers are only asked about
genomes it lacks; asking peers first sent `404`-bound requests to the whole
swarm on every coverage refresh. Hash sets are cached up to 2048 entries. A
miss is remembered for a minute (`discMissTTL`, same 2048 cap) so a dashboard
refresh does not repeat the lookup every second; the short TTL bounds the cost
of a transient error, and installing a manifest clears both entries.

## Signing and relaying

With `WithSigner`, the node is an origin: every manifest it installs is signed
over the exact bytes GET will serve, and `SignCatalogManifests` (re)signs any
manifest, recipe or raw delta whose signature is missing or stale, for example
after an update or key rotation. Signatures live in a `.sig` file beside the
manifest. A non-signing node that tracks a manifest relays the upstream
signature into that file (or removes a stale one), so authenticity survives the
peer hop.

## Downloads

Downloads run inside the node because the node owns the store lock and is the
only process that can write the store while it serves. A download first tracks
the manifest, so the genome enters the catalog and its coverage climbs live in
the Seeding tab. Missing segments are fetched by a small worker pool, peers
first (from the tracker, shuffled so load spreads across holders instead of
always hitting the origin) and then the origin registry. Every segment is
verified before `Put`, so pause (a flag checked between segments) and cancel (a
context) can never leave broken data.

A delta genome downloads its recipe chunks through the same pool and then starts
a separate download task for its reference genome, so it is available for
reconstruction and re-serving. A raw delta blob has no chunks to fetch.

## Delete and unseed

Segments are shared across genomes, including between manifests and delta
recipes, so delete removes only hashes no other held genome references; blind
deletion would corrupt others. Any in-flight download for the genome is
cancelled and awaited first so workers cannot put segments back afterwards.
Unseed removes the genome from the catalog and deletes the manifest/recipe and
`.sig` files the node owns under its manifest directory, so it does not reappear
on restart. Files outside that directory (origin files) are never deleted.

## Reconstruct

Reconstruct gives the same guarantee as the CLI `reconstruct`/`verify`: each
chromosome's hash for a manifest genome, and the reference hash plus each query
chromosome's hash for a delta (checked by `delta.Apply`). Output always goes to a
single file inside the node's managed `reconstructed` directory beside the
manifest directory. The caller may pass only a filename; path separators, drive
prefixes, NUL bytes, `.`/`..` and symlinks are rejected so the HTTP API can never
overwrite arbitrary files on the host.

## Outbound requests and SSRF

Every outbound call (registry pulls, manifest and segment fetches) uses a client
with a timeout, so one slow or dead peer cannot stall discover or download.
Redirects are not followed. Tracker-advertised peer URLs must be http/https with
no userinfo, query, fragment or path traversal, and the dialer refuses
link-local and cloud-metadata addresses (for example `169.254.169.254`) even
when reached through DNS, while still allowing public, LAN and localhost peers.
