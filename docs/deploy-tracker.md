# The public tracker on Cloudflare

The reference network's tracker runs as a Cloudflare Worker in front of one
Durable Object ([`tracker-worker/`](../tracker-worker/)), at
`https://genomehub-tracker.genomehub-tracker-worker.workers.dev`. It speaks the
same HTTP API as `genomehub tracker`, so any genomehub release works with it, and
`genomehub tracker` stays the way to self-host one ([deploy-swarm.md](deploy-swarm.md)).
The decision is recorded in [ADR 0007](adr/0007-tracker-on-cloudflare-workers.md).

## How it works

```
nodes, downloaders, portal ──HTTPS──▶ Worker (stateless)
                                       parse + size limits, address checks,
                                       ed25519 identity, spot-check announced
                                       segments at the node
                                          │ RPC
                                          ▼
                                     Durable Object "global"
                                       in-memory registry: nodes, hash -> nodes,
                                       Bloom filters, liveness (90 s timeout)
```

| Route | Purpose |
| --- | --- |
| `POST /announce` | A node reports what it holds (exact hashes, or a Bloom filter above 5,000 segments). Nodes re-announce every 30 s. |
| `POST /heartbeat`, `POST /leave` | Liveness and a clean exit |
| `POST /peers` | `{hashes: [...]}` → holders of up to 10,000 hashes plus the online count. genomehub 0.7+ makes one call per download and skips the tracker when nobody is online. |
| `GET /peers/{hash}` | One hash (genomehub before 0.7) |
| `GET /nodes`, `/metrics`, `/healthz` | Portal Network page, Prometheus, liveness |

The registry is deliberately in memory, like the Go tracker: every node
re-announces its full holdings every 30 s, so after a deploy or an eviction the
swarm is complete again within one interval. Nothing is written to storage.

Production settings live in `tracker-worker/wrangler.jsonc`:
`REQUIRE_IDENTITY=true` (unsigned announces are refused), `VERIFY_ANNOUNCE=true`
(three announced segments are fetched back from the node with `HEAD`), and
`NODE_TIMEOUT_SECONDS=90`. The Durable Object class is declared as a SQLite-backed
class only because that is what the Workers Free plan offers; it never writes to
storage.

The split keeps the single-threaded Durable Object cheap: everything stateless
(body size limits, parsing, address checks, ed25519 verification, the spot check)
runs in the Worker, and the object only updates and queries the index. It drops
timed-out nodes at most once every half timeout.

An announced address must be a clean `http(s)` origin: no userinfo, query,
fragment or `..`, and not a link-local, multicast or unspecified IP, including
IPv4-mapped IPv6 forms such as `::ffff:169.254.1.1`. These are the Go tracker's
`ValidateAddress` rules.

## Deploy

```bash
cd tracker-worker
npm ci
npx wrangler login        # once, opens the browser
npm run deploy
```

CI deploys automatically on every push to `main` that touches `tracker-worker/`
(`.github/workflows/tracker-worker.yml`), using the repository secret
`CLOUDFLARE_API_TOKEN` (Cloudflare: My Profile → API Tokens → "Edit Cloudflare
Workers" template). Without the secret the deploy job is skipped.

Logs and metrics: Cloudflare dashboard → Workers & Pages → `genomehub-tracker`
(Observability is enabled), or `npx wrangler tail` for a live stream.

## Test

```bash
cd tracker-worker
npm run typecheck && npm test   # protocol + registry, incl. golden vectors from Go
test/e2e.sh                     # Worker in local workerd + real genomehub binaries
```

Unit tests run the pure modules (`protocol.ts`, `registry.ts`) on Node, which has
the same WebCrypto Ed25519 as the Workers runtime; the Worker itself is covered
only by `test/e2e.sh` ([what it checks](internals/dev-tooling.md#tracker-workerteste2esh)).

`test/golden.json` pins the signed-announce digest, canonical message, ed25519
signatures and Bloom filter to the Go implementation. The Go test
`TestWorkerGolden` fails when they drift; regenerate with
`GOLDEN_UPDATE=1 go test ./internal/tracker -run TestWorkerGolden`.

## Cost

Workers Free covers 100,000 requests a day. Each online node costs one request
per 30 s (2,880 a day) and each download one batched lookup, so the free plan
holds roughly 30 always-on seeders plus thousands of downloads a day. Beyond
that, Workers Paid is $5/month for 10 million requests. Lengthening the node
announce interval is the first lever if seeders grow.

## Limits

- The spot check runs from Cloudflare's network, so a node's advertised address
  must be publicly reachable (`genomehub seed --tunnel` handles that).
- One Durable Object holds the whole index in memory (128 MB). That is millions
  of exact hashes; nodes above 5,000 segments announce compact Bloom filters.
