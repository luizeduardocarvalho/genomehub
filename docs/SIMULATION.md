# Server/Client Simulation

Slice 1 of the distribution layer: separate the **origin/serving** role from the
**downloading client** role using containers, over a real network boundary. This
is not the P2P network - it is the foundation it grows from. A peer, later, is
just a client container that also runs `serve`.

## Roles

Same binary, role = subcommand:

- `genomehub serve` - a node. Read-only HTTP over its local segment store plus a
  catalog of manifests/deltas. Origin is "the node that has everything".
- `genomehub download` - a client. Fetches a genome, pulling only segments it does
  not already have, re-hashing each on arrival (so the source is untrusted).

### Endpoints (`internal/httpapi`)

```
GET /segments/{hash}              raw content-addressed segment bytes
GET /genomes/{assembly}/manifest  manifest JSON
GET /deltas/{assembly}            delta blob
GET /catalog                      what this node can serve
GET /healthz
```

Transport is plain HTTP/1.1 for now (curl-friendly, zero-dependency). The routes
are transport-agnostic, so HTTP/2 (h2c) or QUIC is a later swap behind the same
paths.

## Run it

```bash
scripts/seed.sh            # host-side: import TAIR10, encode Ler0 as a delta → ./sim
docker compose up --build  # origin + client-cold + client-warm
```

`scripts/seed.sh` runs on the host (it needs `minimap2` to build the delta); the
containers only serve/download and need no aligner. It populates:

- `sim/origin-store/` - TAIR10 reference segments (badger)
- `sim/catalog/` - `TAIR10.manifest.json`, `Ler0.delta.ghd`

## What it demonstrates

`Ler0` is stored as a **delta against TAIR10**, not as its own segments.

- **client-cold** (empty store) downloads `Ler0`: must first pull the TAIR10
  reference segments, then the delta → **~130 MB** over the wire.
- **client-warm** downloads `TAIR10` (~114 MB) and then `Ler0`: the reference is
  already local, so `Ler0` costs only the **~16 MB delta** - 128 segments skipped.

A warm peer pays ~16 MB for a 130 MB genome it has a relative of. That is the
bandwidth thesis, measured across the container network rather than asserted.

## Multi-node swarm (built)

`docker-compose.swarm.yml` runs a real swarm: a stateless tracker, an origin
node, and two peer nodes, each in its own container with its own store volume.
Badger locks a store to one process, so each peer is filled by a one-shot init
container (it downloads TAIR10 from the swarm) that exits before the peer's node
starts on the same volume. The init containers mount all of `/data`, so cached
manifests and the activity log carry over into the node. The `client` service
then downloads Ler0 with segments spread across origin, peer1 and peer2.

```bash
scripts/seed.sh   # once, on the host

# One-shot: build, run the client download, tear down
docker compose -f docker-compose.swarm.yml up --build \
  --abort-on-container-exit --exit-code-from client

# Long-lived swarm to watch and drive by hand
docker compose -f docker-compose.swarm.yml up -d tracker origin peer1 peer2
docker compose -f docker-compose.swarm.yml run --rm --no-deps client
```

Running the client against a live swarm needs `--no-deps`: without it compose
re-runs `peer-init`, which collides with the running peer node on the same store
volume and fails.

Watch it from the host:

```bash
genomehub top    --tracker http://localhost:9000 --interval 1s   # the swarm
genomehub status --server  http://localhost:8081                 # one node (:8101 for scripts/swarm-up.sh)
genomehub dash --server http://localhost:8081 --tracker http://localhost:9000 --id http://peer1:8080
```

`scripts/swarm-up.sh` / `swarm-down.sh` bring an equivalent swarm up/down locally
without Docker: tracker on `:9000`, origin on `:8101` (TAIR10 plus the Ler0 delta
from `scripts/seed.sh`), and peers on `:8102` and `:8103`, each pre-filled with
TAIR10 while offline and then brought online, so all three seed TAIR10. Logs go to
`sim/logs/`. `swarm-down.sh` sends SIGINT first so nodes leave the tracker
cleanly, then kills anything left. For a Docker-free swarm of synthetic genomes
with uneven coverage, see `scripts/sim-host.sh` in
[internals/dev-tooling.md](internals/dev-tooling.md). If you also run a separate
`genomehub coordinator --addr :9100`, monitor it with
`genomehub jobs --coordinator http://localhost:9100 --watch`.
