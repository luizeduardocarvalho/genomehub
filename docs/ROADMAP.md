# GenomeHub Roadmap & Architectural Decisions

This document records the product positioning, architectural decisions, honest
constraints, and phased build plan agreed on after `v0.3.0`, so any contributor
or future session can pick up seamlessly with full context.

## Product Positioning

GenomeHub is built around four concrete advantages over ad-hoc FTP/HTTP mirrors
and manual browser downloads:

1. **Multi-accession & pangenome deduplication**: Storing shared sequence once
   across related assemblies, populations, and haplotypes cuts disk and transfer
   size by up to 80–90%.
2. **Laptop-scale streaming & interval extraction**: Researchers can fetch only
   overlapping segments (`--region`, `--bed`) or stream verified sequence
   directly into pipelines (`--output -`, `stream`, `blast`) under a bounded
   `--cache-max` budget without needing 250 GB of local laptop storage.
3. **Zero-trust verification decoupled from hosting**: Ed25519-signed manifests
   and BLAKE3 content-addressed segments allow zero-egress R2 mirrors and
   community peer seeders without trusting the host.
4. **Hard-isolated Labs & Vaults ([ADR 0005](adr/0005-labs-and-vaults.md))**:
   Research teams under 1–2 year sequencing NDAs can receive vendor deliveries
   (`vault seal`), share encrypted genomes and raw reads privately, enforce
   `embargo_until` locks, and still seed public references on the same hardware
   with zero risk of cross-leakage.

## Key Real-World Constraints (Honesty Notes)

- **Assembled related FASTAs vs. raw Nanopore FASTQs**:
  - Same-species populations / haplotypes (97–99.8% identity) deduplicate
    heavily (80–95%) via Gear CDC, MEM reindexing, and delta encoding.
  - Diverged genera (e.g., distinct moss genera *Bryum*, *Sanionia*,
    *Syntrichia*, *Polytrichum*) and noisy raw Nanopore `FASTQ` reads have
    near-zero exact 64 KB chunk overlap. For those datasets, GenomeHub's value
    comes from **one-time lab Vault ingestion + laptop streaming under
    `--cache-max` (e.g., 10 GB peak disk to BLAST across 250 GB)**, optional
    **quality-score stripping for BLAST (~6× smaller)**, and **NDA-safe
    encrypted Vault sharing**, not false dedup claims.
- **Browser-only sequencing portals**: Someone still downloads the raw files
  from a browser portal once (unless the sequencing vendor runs `vault seal`
  directly). The payoff is that the whole lab never clicks the browser portal
  again, never juggles USB drives, and every subsequent BLAST across 20+
  candidate genes over a 2-year project runs from a single command on a laptop.
- **Hard isolation for NDA Vaults**: Private vault stores live under
  `~/.genomehub/vaults/<vault-id>/` (`0700`) and are **never opened** by public
  `node`, `seed`, `mirror`, `/status`, `/metrics`, `events.jsonl`, or
  `sketches/`. Vaults default to `mode: "private"` (member-authenticated
  dedicated listener, never announced to public tracker); `mode: "relay"` is an
  explicit opt-in displaying only `🔒 opaque` on untrusted relays.
- **Zero new crypto dependencies**: Vault cryptography uses Go 1.24 stdlib
  (`crypto/ecdh` X25519, hardware-accelerated `AES-256-GCM`, `crypto/ed25519`)
  plus existing `github.com/zeebo/blake3` (`BLAKE3_Keyed`) with 4 KB padding.

## Decisions & Status

- **Core CLI license**: Relicensed to **Apache-2.0** (`LICENSE` + `NOTICE`) for
  unrestricted academic, hospital, commercial sequencing vendor (`vault seal`),
  and Bioconda adoption.
- **Web Portal v2** (#52, PR #86): Vite + TypeScript + Preact catalog, genome
  pages with a download command builder, and a live swarm view, served by
  Netlify from `main` (https://genomehub.netlify.app). See [web-portal.md](web-portal.md).
- **Origin signing key rotated + offline backup key** (PR #87, v0.6.1): the
  previous origin key was lost and 52 of 53 public manifests were unsigned. The
  catalog is re-signed with a new key, and every release trusts a second,
  offline backup key, so losing the origin key again needs no client release.
  The mirror's `client.json` tells outdated clients which release they need,
  and signature errors name the trusted keys, their source and the next step.
- **Public tracker on Cloudflare Workers** ([ADR 0007](adr/0007-tracker-on-cloudflare-workers.md),
  PR #89, v0.7.0): the tracker moved from an Oracle VM to a Worker + Durable
  Object with the same API ([deploy-tracker.md](deploy-tracker.md)), and the CLI
  resolves peers with one batched `POST /peers` per download. The VM and its
  DuckDNS name were retired on 2026-12-04; the reference network now runs on
  R2, a Worker and Netlify only, all deployed from CI.

## Active Build Plan (Post-`v0.3.0`)

| Phase | Scope | Status |
| --- | --- | --- |
| **Section 1** | `#53` `--region`/`--bed`, `#54` `--output -` stdout streaming, `#55` paired GFF3/GTF annotations | ✅ Merged on `main` |
| **ADR 0005** | `#56` `docs/adr/0005-labs-and-vaults.md` (including FASTA + raw FASTQ/blob vaults) | ✅ Merged on `main` |
| **PR A** | `#57` CLI command groups (`z_groups.go`), `README.md` pitch refresh, `docs/ROADMAP.md` | ✅ Merged on `main` |
| **PR B** | `#58` `genomehub viz` Naive vs. GenomeHub + BLAST laptop disk comparison (`--markdown`, `--svg`, `--json`) | ✅ Merged on `main` |
| **PR C** | `#59` `genomehub stream` (bounded `--cache-max`) and `genomehub blast` (`dedup` + `stream` modes) | ✅ Merged on `main` |
| **PR D** | `#60` `internal/vault` core crypto (identity, X25519 wrap, 4 KB pad, keyed convergent AES-256-GCM, `vault.json` roster, `SealPackage`, `embargo_until`) | ✅ Merged on `main` |
| **PR E** | `#61` `cmd/vault.go` CLI (`keygen`, `init`, `add-member`, `remove-member`, `import`, `extract`, `seal`, `unseal`, `publish`, `list`) | ✅ Merged on `main` |
| **PR F** | `#63` `genomehub vault serve` (Ed25519 member auth), `genomehub vault pull` (streaming decrypt), and `🔒 opaque` / unlocked `dash` integration | ✅ Merged on `main` |
| **Vault BLAST** | `#64` `genomehub blast --vault <server-url>` (dedup + streaming) and FASTQ `--strip-qual` on `vault import` / `vault pull` | ✅ Merged on `main` |
| **Key Epochs** | `#65` Multi-epoch key history (`prior_keys`) in signed `vault.json` so earlier-epoch datasets stay decryptable across member rotations | ✅ Merged on `main` |
| **Vault hardening** | `#74` passphrase-encrypted `researcher.key`, `#75` zero-disk streaming, `#76` admin key pinning + roster anti-rollback, `#77` HTTP auth throttling, `#78` `vault rekey` | ✅ Merged on `main` |
| **Web Portal v2** | `#52` catalog + genome pages + swarm view, `genomehub enrich`, `mirror --metadata-only`, per-genome `summary.json` | ✅ Merged on `main` (`#86`) |
| **Signing & updates** | Key rotation + offline backup key, `client.json` minimum version, update notices, actionable signature errors | ✅ Merged on `main` (`#87`) |
| **Tracker on Cloudflare** | Batched `POST /peers`, `tracker-worker/` (Worker + Durable Object), CI deploy, ADR 0007 | ✅ Merged on `main` (`#89`) |

### Releases

Every release ships via `.github/workflows/release.yml` (GoReleaser binaries,
multi-arch GHCR image, SLSA provenance, SPDX SBOMs, Homebrew cask).

| Release | Date | Highlights |
| --- | --- | --- |
| `v0.4.0`, `v0.5.0`, `v0.5.1` | 2026-12-03 | Vaults, streaming BLAST, release pipeline |
| `v0.6.0` | 2026-12-03 | Web Portal v2, `enrich`, `mirror --metadata-only` |
| `v0.6.1` | 2026-12-03 | Rotated origin key + backup key, update notices, clearer signature errors |
| `v0.7.0` | 2026-12-04 | Cloudflare tracker as default, batched peer lookups (3.8 s vs 16.3 s for a 34-segment genome with an empty swarm) |

Bioconda: recipe in [`packaging/bioconda/`](../packaging/bioconda/); the
submission ([bioconda-recipes#72788](https://github.com/bioconda/bioconda-recipes/pull/72788))
is in review.

## Backlog Tracked in GitHub Issues

- **#42** - Auto-switch `node` to compact Bloom filter announces above `--bloom-threshold` - ✅ Merged (`#67`)
- **#43** - Peer health scoring & automatic Bloom false-positive fallback in `download` - ✅ Merged (`#68`)
- **#44** - Publish Bioconda recipe and activate `luizeduardocarvalho/homebrew-tap` - ✅ Merged (`#80`, `#85`)
- **#45** - Nextflow & Snakemake starter modules (`integrations/`) - ✅ Merged (`#71`)
- **#46** - Turnkey `deploy/docker-compose.yml` stack (tracker + node + coordinator + Prometheus + Grafana) - ✅ Merged (`#72`)
- **#47** - Store integrity scrubber (`genomehub fsck [--repair]`) - ✅ Merged (`#69`)
- **#48** - Manifest comparison command (`genomehub diff <m1> <m2>`) - ✅ Merged (`#70`)
- **#49** - Keyless SLSA build provenance & SPDX SBOM attestations - ✅ Merged (`#73`)
- **#50** - Pure-Go linear-time SA-IS suffix array construction (`internal/fmindex`) - ✅ Merged (`#83`)
- **#51** - `libp2p` transport & NAT hole-punching exploration - ✅ Completed ([ADR 0006](adr/0006-nat-traversal-and-p2p-transport.md) + `experiments/p2p-nat/`)
- **#52** - Web Portal v2 - ✅ Merged (`#86`)

No GitHub issues are open.

## Open Follow-ups (not yet filed)

- Pin NCBI accessions for `ASM294v2` and `Phypa_V3` (superseded assemblies the
  Datasets API no longer serves), so they get lineage and assembly level.
- Custom domain for the R2 bucket (removes the `r2.dev` rate limit and the
  Netlify `/r2` proxy) once usage outgrows a few hundred users.
- Lengthen the node announce interval if seeders grow past ~30, to stay within
  the Workers Free request budget ([deploy-tracker.md](deploy-tracker.md#cost)).
