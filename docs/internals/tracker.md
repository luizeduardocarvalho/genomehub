# tracker - peer discovery

The Go tracker: a `hash -> [nodes]` content index plus node liveness. It knows
nothing about genome structure ([ADR 0003](../adr/0003-node-session-tracker-daemon.md)
section 3). State is in memory and rebuilt from announces, so the tracker can
restart without durable storage; nodes re-announce on their next heartbeat
cycle. The public tracker is the TypeScript port described in
[deploy-tracker.md](../deploy-tracker.md) and
[ADR 0007](../adr/0007-tracker-on-cloudflare-workers.md); the routes and
environment knobs are listed there.

## Signed announces

`CanonicalMessage` is the exact byte string a signed announce or leave covers. It
binds the operation, the node identity (its ed25519 public key, which is also the
node ID), the advertised address, a freshness timestamp and a digest of the held
set. A captured signature therefore cannot be replayed as a different operation,
under another identity, or with a tampered hash list. Timestamps more than 5
minutes from the tracker's clock are rejected.

`HashesDigest` is a BLAKE3 digest over the sorted hash set, with each entry
length-prefixed so embedded newlines cannot make two different sets collide.
`AnnounceDigest` returns exactly `HashesDigest(hashes)` when no Bloom filter is
sent, which keeps older signed nodes valid.

With `RequireIdentity` off, unsigned announces are accepted, but any request
that is signed is still verified.

## Announce verification

With `VerifyAnnounce`, the tracker probes `HEAD /segments/{hash}` at the node's
advertised address for a random sample of 3 announced hashes. Any sampled hash
the node does not serve fails the announce, so a node cannot draw fetch traffic
it would only answer with 404. Sampling keeps the cost bounded for nodes holding
millions of segments. Probes do not follow redirects, hashes are validated
before probing, and advertised addresses must be clean http/https origins
without userinfo, query, fragment, path traversal or link-local/cloud-metadata
IPs.

## Bloom filters

Large nodes announce a Bloom filter of held hashes instead of the exact list.
The filter has no false negatives and a bounded false-positive rate. Probe
positions use double hashing over a BLAKE3 digest; the second hash is forced odd
so the stride never degenerates into a short cycle. Incoming filters are capped
at 32 Mi bits (4 MiB, enough for over 3M segments at about 1% false positives)
and 16 probes per lookup, which bounds memory and CPU per request. On the wire
the bitset is standard base64 alongside `m` (bits), `k` (probes) and the
inserted count.

## Limits and liveness

A node is dropped from peer lists after 90 s without a heartbeat (lazily on
lookup, and by a periodic GC). `POST /peers` resolves up to 10,000 hashes under
one lock and returns the online node count, so a client that sees 0 can skip
the tracker. Body caps: 16 MiB for announces, 2 MiB for batch lookups, 64 KiB
for heartbeat and leave.

## Cross-language golden file

The Worker reimplements the announce digest, canonical message and Bloom filter.
`TestWorkerGolden` writes the contract from the Go implementation to
`tracker-worker/test/golden.json` and fails when the checked-in copy drifts.
Regenerate it with:

```bash
GOLDEN_UPDATE=1 go test ./internal/tracker -run TestWorkerGolden
```
