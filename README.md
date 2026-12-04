<p align="center">
  <img src="docs/images/banner.svg" alt="GenomeHub: verified reference genomes, downloaded only once" width="100%" />
</p>

**GenomeHub** gets reference genomes onto your machine quickly and safely. Think
of it as Git for genomes: you download a genome once, later versions and related
assemblies only fetch the parts that changed, and every download is checked
against the publisher's signature so a corrupted or tampered file is caught
before you use it.

- **Fetch only what you need:** a whole genome, a few chromosomes, a gene region
  or a BED file of loci, or stream the sequence straight into BLAST, minimap2 or
  your pipeline without filling your disk.
- **Share the load:** labs and clusters can serve genomes to each other, so
  popular references don't all come from one server.
- **Keep unpublished data private:** encrypted **lab vaults** hold embargoed
  assemblies and raw reads, receive data from sequencing providers, and let
  members stream and BLAST from a laptop.

One download, nothing else to install. Guides: [genomehub.netlify.app/docs](https://genomehub.netlify.app/docs).

```text
A 32 GB genome, 90% similar to one you already have:
  naive download ........ 32 GB
  with GenomeHub ........ ~3.2 GB   (only the 10% that's new)
```

> [Apache License 2.0](LICENSE): OSI-approved open source. Free for academic labs,
> hospitals, commercial sequencing vendors, and redistribution.

---

## Contents

- [Install](#install)
- [Quickstart](#quickstart-5-minutes-fully-offline) - offline round-trip + dedup payoff
- [Just want to download a genome?](#just-want-to-download-a-genome)
- [Run a network](#run-a-network) - serve, peers, tracker, TLS, auth, signing
- [Command reference](#command-reference)
- [How it works](#how-it-works)
- [Documentation](#documentation)
- [Status](#status)
- [License](#license)

---

## Install

**One-liner** (auto-detects OS/arch, grabs the latest release):

```bash
# macOS / Linux
curl -fsSL https://raw.githubusercontent.com/luizeduardocarvalho/genomehub/main/install.sh | sh
```
```powershell
# Windows (PowerShell)
irm https://raw.githubusercontent.com/luizeduardocarvalho/genomehub/main/install.ps1 | iex
```

<details>
<summary>Other install methods (Homebrew, Bioconda, prebuilt archive, <code>go install</code>, from source)</summary>

**Homebrew** (macOS / Linux):

```bash
brew install --cask luizeduardocarvalho/tap/genomehub
```

**Bioconda** (Linux / macOS, HPC clusters): in review at
[bioconda-recipes#72788](https://github.com/bioconda/bioconda-recipes/pull/72788);
`conda install -c bioconda genomehub` works once it is merged.

**Prebuilt archive** - from the [releases page](https://github.com/luizeduardocarvalho/genomehub/releases):

```bash
tar xzf genomehub_*_<os>_<arch>.tar.gz
sudo mv genomehub /usr/local/bin/
```

**With the Go toolchain** (Go 1.24+):

```bash
go install github.com/luizeduardocarvalho/genomehub@latest
```

**From source:**

```bash
git clone https://github.com/luizeduardocarvalho/genomehub
cd genomehub
make install        # builds with version metadata → /usr/local/bin
# or: make build    # just produces ./genomehub
```
</details>

Verify: `genomehub version` prints a version, commit, and build date.

**Verify supply-chain provenance & SPDX SBOMs** (GitHub keyless Sigstore attestations):

```bash
gh attestation verify genomehub_*_<os>_<arch>.tar.gz --repo luizeduardocarvalho/genomehub
gh attestation verify oci://ghcr.io/luizeduardocarvalho/genomehub:latest --repo luizeduardocarvalho/genomehub
```

Each GitHub release also attaches per-archive SPDX JSON SBOMs (`*.spdx.json`).

**Dependencies:** none for the researcher workflow (`import`, `reconstruct`, `verify`,
`download`, `viz`). `minimap2` is only needed for contributor/server commands
(`align`, `reindex`, `work`) - install it with `brew install minimap2` if you run those.

---

## Quickstart (5 minutes, fully offline)

No server, no network, no minimap2. This proves the core round-trip and the
deduplication payoff on genomes you already have. All state lives under `~/.genomehub`
(override with `--store`).

**1. Ingest a FASTA** - chunk it into content-addressed segments + write a manifest:

```bash
genomehub import --fasta genome.fa --organism "Arabidopsis thaliana" \
  --assembly TAIR10 --output TAIR10.manifest.json
```

**2. Reconstruct it** - rebuild the FASTA from the manifest + stored segments:

```bash
genomehub reconstruct --manifest TAIR10.manifest.json --output rebuilt.fa
```

**3. Verify** - confirm the round-trip is byte-identical at the sequence level:

```bash
genomehub verify --original genome.fa --reconstructed rebuilt.fa   # exits non-zero on mismatch
```

**4. See the dedup** - import a *related* genome (same species, a prior version,
anything sharing sequence). Shared segments are stored once:

```bash
genomehub import --fasta other.fa --organism "Arabidopsis thaliana" \
  --assembly Ler0 --output Ler0.manifest.json
genomehub viz TAIR10.manifest.json Ler0.manifest.json
# bar chart of shared vs unique, bytes stored vs naive, savings %
```

> For **near-identical genomes** (same-species accessions), `delta` encoding beats
> segment dedup - Ler0 (130 MB) compresses to **13.1 MB** against TAIR10, byte-identical.
> See the delta / similarity-routing commands in the [command reference](#command-reference).

---

## Just want to download a genome?

```bash
genomehub search                        # browse the public catalog
genomehub download TAIR10               # writes TAIR10.fa (ed25519 + BLAKE3 verified)
genomehub download TAIR10 --output TAIR10.fa.gz   # transparent gzip output
```

`download` uses the default public mirror, tracker, and signing key out of the box (override
via `genomehub config set` or `--server` / `--tracker` / `--verify-key`). It checks which
segments you already hold, pulls only missing ones from peers first (falling back to the
mirror), and verifies every ed25519 signature and BLAKE3 segment hash on arrival.

Step-by-step guides live at **[genomehub.netlify.app/docs](https://genomehub.netlify.app/docs)** (source: [docs/guides/](docs/guides/)): getting started, download recipes, pipelines, seeding, lab vaults and running your own mirror. [docs/users.md](docs/users.md) is the compact reference.

---

## Run a network

<p align="center">
  <img src="docs/images/architecture.svg" alt="GenomeHub network and cryptographic trust architecture" width="100%" />
</p>

GenomeHub scales from a single read-only server to a peer swarm. The read API is
immutable and content-addressed, so an "origin" can even be **static files on free
object storage** - no running server required.

> **Deploy guides:**
> - [docs/deploy-mirror.md](docs/deploy-mirror.md) - **recommended backbone:** static
>   mirror on Cloudflare R2 (free egress, no server to run, ~$0–5/mo for 100 genomes).
> - [docs/deploy-swarm.md](docs/deploy-swarm.md) - optional live P2P swarm (tracker +
>   origin node) for peer offload.

### Serve, peers, tracker

```bash
genomehub serve --catalog ./catalog --addr :8080            # read-only node
genomehub tracker --addr :9000                              # stateless hash→nodes index
genomehub node --tracker http://tracker:9000 --addr :8080 \ # long-lived peer
  --advertise http://me:8080 --catalog ./catalog
genomehub download --server http://origin:8080 --tracker http://tracker:9000 \
  --assembly Ler0 --output Ler0.fa --parallel 8             # peer-first, parallel
```

Want to help host with one command? `genomehub seed` auto-configures and runs a node
(add `--tunnel` for a public URL via Cloudflare).

### Static mirror (near-zero-cost hosting)

```bash
genomehub mirror --catalog ./catalog --store ./store --out ./static --sign-key origin.key
rclone copy ./static r2:my-bucket    # or: aws s3 sync / wrangler
```

Egress - normally ~90% of a cloud bill - is the part this design eliminates.

### Security

Set these on any network-reachable node. **Details and rationale in
[DESIGN.md](DESIGN.md#distribution---server-peers-tracker).**

| Concern | Flag | What it does |
|---|---|---|
| Transport | `--tls-cert` / `--tls-key` | HTTPS; authenticates the origin. `--insecure` on clients for self-signed dev certs only. |
| Control plane | `GENOMEHUB_TOKEN` env | Bearer token gates writes/deletes. **Set one, or anyone reachable can unseed your data.** |
| Manifest trust | `--sign-key` / `--verify-key` | Origin signs manifests (ed25519); downloads verify even when relayed by an untrusted peer. |
| Node identity | `--identity` (+ tracker `--require-identity`) | Signed announces - no one else can announce as your node. |
| Abuse | `--cache-max <size>`, `--rate <n>` | Bounded LRU cache (cache nodes only) + per-IP rate limit. |

```bash
export GENOMEHUB_TOKEN=$(openssl rand -hex 32)
genomehub keygen --out origin       # origin.key (secret) + origin.pub
genomehub serve --catalog ./catalog --addr :8443 \
  --tls-cert cert.pem --tls-key key.pem --sign-key origin.key
```

### Contribute / publish a genome

```bash
genomehub import --fasta my-soybean.fa --organism "Glycine max" \
  --assembly MySoy --output MySoy.manifest.json
genomehub publish --manifest MySoy.manifest.json --server https://origin:8443
```

Only segments the origin is **missing** are uploaded; it re-hashes every one (a
mislabeled segment is rejected), and accepts the manifest only once all segments are
present - so the catalog never gains an unreconstructable genome.

---

## Command reference

`--store <path>` is accepted everywhere (default `~/.genomehub/segments`).
Run `genomehub <command> --help` for full flags. Internals in [DESIGN.md](DESIGN.md#cli-reference).

**Researcher (no dependencies)**

| Command | Purpose |
|---|---|
| `search` | Browse and search published genomes by assembly, organism, or accession (`--kind`, `--json`) |
| `download` | Fetch a genome (`genomehub download TAIR10`), pulling only missing segments; supports `.fa.gz` output |
| `import` | Chunk a FASTA (`.fa` or `.fa.gz` / `.bgz`) into segments + write a manifest (supports `--accession`, `--taxonomy-id`, `--source`, `--license`) |
| `reconstruct` | Rebuild a FASTA (`.fa` or `.fa.gz`) from a manifest + stored segments (verifies per-chromosome hash) |
| `verify` | Confirm a reconstructed FASTA matches the original (sequence-level; handles `.fa` and `.fa.gz`) |
| `viz` | Visualize shared vs unique segments across manifests + savings % |
| `info` / `gc` | Inspect offline local store disk usage & coverage · prune unreferenced segments & compact BadgerDB |
| `update` | Self-update `genomehub` to the latest GitHub release (verifies SHA-256 `checksums.txt`) |

**Storage strategy (delta + similarity routing)**

| Command | Purpose |
|---|---|
| `sketch` / `similarity` / `similar` | MinHash fingerprints; nearest-neighbour lookup from cache |
| `route` | Pick strategy by similarity: delta (>0.95) / reindex (0.5–0.95) / skip |
| `delta` / `reconstruct-delta` / `delta-publish` | Encode a near-identical genome as a patch; rebuild; chunk it so it swarms |

**Server / contributor (needs `minimap2`)**

| Command | Purpose |
|---|---|
| `serve` / `node` / `tracker` | Read-only server · long-lived peer · stateless hash→nodes index |
| `seed` | Become a seeder in one command (auto-setup + run a node; `--tunnel` for a public URL) |
| `mirror` | Export the catalog as a static tree for object-storage hosting |
| `publish` | Push a locally-imported genome to an origin (uploads only missing segments) |
| `align` / `reindex` | Find aligned blocks (minimap2) · rechunk N genomes at shared MEM boundaries |
| `coordinator` / `work` / `job-enqueue` / `jobs` | Distributed MEM-finding: queue · worker · enqueue · monitor |
| `keygen` / `config` | ed25519 keypairs · persist config (e.g. `config set auth-token`) |

**Monitoring (live TUIs)**

<p align="center">
  <img src="docs/guides/images/tui-seeding.png" alt="genomehub dash: the Seeding tab, listing the genomes a node holds with coverage and species" width="100%" />
</p>

Every tab and key: [the terminal dashboard guide](https://genomehub.netlify.app/docs/terminal-dashboard).

| Command | Purpose |
|---|---|
| `control` | Operator pane: origin + tracker + coordinator on one screen |
| `top` / `status` / `dash` | The swarm · one node + its swarm standing · control dashboard |

---

## How it works

<p align="center">
  <img src="docs/images/how-it-works.svg" alt="GenomeHub content-addressed deduplication and similarity routing" width="100%" />
</p>

- **Content-addressable segments** - every segment is identified by the BLAKE3 hash of
  its content. Identical sequence in two genomes → identical hash → stored once. No
  coordination needed.
- **Manifests** - a manifest is the recipe for a genome: an ordered list of segment
  hashes per chromosome. Reconstruction = fetch each hash in order, concatenate.
- **Content-defined chunking** - a rolling gear hash cuts boundaries by content, so an
  insertion shifts only the chunks around it. For diverged genomes, `minimap2` alignment
  finds the true shared boundaries (MEM-boundary reindexing).
- **Right tool per similarity** - segment dedup for diverged genomes; delta encoding for
  near-identical same-species accessions; the system routes automatically by sketch.

Full design - architecture, manifest format, chunking, the integrity/trust chain,
distributed MEM-finding, and the empirical findings behind these choices - is in
**[DESIGN.md](DESIGN.md)** and the [ADRs](docs/adr/).

---

## Documentation

| Doc | What's in it |
|---|---|
| [docs/guides/](docs/guides/) | Step-by-step guides, published at [genomehub.netlify.app/docs](https://genomehub.netlify.app/docs) |
| [docs/users.md](docs/users.md) | User guide: install, browse, download, seed |
| [docs/deploy-mirror.md](docs/deploy-mirror.md) | Static mirror on R2 (recommended backbone) |
| [docs/deploy-swarm.md](docs/deploy-swarm.md) | Live P2P swarm deployment |
| [docs/SIMULATION.md](docs/SIMULATION.md) | Local docker simulation (origin + peers) |
| [DESIGN.md](DESIGN.md) | Full design document - concepts, architecture, internals |
| [docs/ROADMAP.md](docs/ROADMAP.md) | Product positioning, architectural decisions, and active build roadmap |
| [docs/custom-domain.md](docs/custom-domain.md) | Custom domain & institutional network build/deployment guide |
| [docs/demo-lab-vault.md](docs/demo-lab-vault.md) | 5-minute Lab Demo: NDA Encrypted Vaults, vendor drop-box & laptop BLAST |
| [integrations/](integrations/README.md) | Nextflow (DSL2) & Snakemake starter modules with shared `--store` caching |
| [docs/internals/](docs/internals/) | How each package works and why: the knowledge that would otherwise be code comments |
| [docs/adr/](docs/adr/) | Architecture Decision Records (including [ADR 0005: Labs & Vaults](docs/adr/0005-labs-and-vaults.md)) |
| [web/](web/) | Landing page and web portal: genome catalog, download command builder, live swarm view ([docs](docs/web-portal.md), deployed via [netlify.toml](netlify.toml)) |
| [tracker-worker/](tracker-worker/) | The public peer tracker as a Cloudflare Worker + Durable Object, same API as `genomehub tracker` ([docs](docs/deploy-tracker.md)) |

---

## Status

Milestones 1–2c complete: local store + CLI, cross-genome dedup, delta + similarity
routing, server/client, peer swarm, and distributed MEM-finding (all verified on real
*Arabidopsis* genomes). Next: incremental graph updates. Full breakdown in
[DESIGN.md](DESIGN.md#implementation-status).

---

## License

[Apache License 2.0](LICENSE) (see also [`NOTICE`](NOTICE)).

GenomeHub is **OSI-approved open source** with an explicit patent grant. Use, modify,
fork, and redistribute freely across academic labs, hospitals, commercial sequencing
vendors, and HPC clusters.
