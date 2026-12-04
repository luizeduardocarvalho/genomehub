# ADR 0007 - Run the public tracker on Cloudflare Workers

- Status: Accepted
- Date: 2026-12-03
- Related: [ADR 0003](0003-node-session-tracker-daemon.md), [ADR 0006](0006-nat-traversal-and-p2p-transport.md), [deploy-tracker.md](../deploy-tracker.md)

## Context

The public tracker ran as `genomehub tracker` on a single Oracle Always-Free VM
behind Caddy and DuckDNS. In practice:

- It drifted: the VM ran an old build (`/nodes` returned `null`), upgrades needed
  SSH access nobody had at hand, and the checked-in systemd unit passed flags the
  binary does not accept.
- Every download asked it once per segment before falling back to R2. With an
  empty swarm that made a 34-segment genome take 16 s instead of 4 s, and a hung
  tracker could stall a download.
- Everything else in the reference network (R2 mirror, DNS, portal proxy) already
  lives on Cloudflare.

Replacing the tracker with BitTorrent trackers/DHT or IPFS was rejected: they
work per torrent or pull in libp2p, losing segment-level dedup across genomes
(ADR 0001) or doubling the binary (ADR 0006).

## Decision

1. Keep the tracker protocol; add `POST /peers` (batched lookup with an online
   count). genomehub resolves all of a download's segments in one call, skips the
   tracker when nobody is online or it is unreachable (10 s timeout), and falls
   back to per-segment lookups against trackers without the route.
2. Run the public tracker as a Cloudflare Worker + one Durable Object
   (`tracker-worker/`), with the same API and rules as the Go tracker, deployed
   from CI.
3. Keep the registry in memory, as the Go tracker does: nodes re-announce every
   30 s, so no storage writes are needed and a restart heals within one interval.
4. Pin the cross-language contract (signatures, digests, Bloom filter) with golden
   vectors written by the Go code and checked on both sides.
5. `genomehub tracker` remains the self-hosted option.

## Consequences

- No VM to patch or log in to; deploys are a push to `main`.
- Free up to ~100,000 requests/day (about 30 always-on seeders plus thousands of
  downloads), then $5/month.
- Announced addresses must be reachable from Cloudflare for the spot check.
- The Worker is a second implementation of the tracker; the golden vectors and
  `tracker-worker/test/e2e.sh` (real genomehub binaries against workerd) guard
  against divergence.
