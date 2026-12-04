# Build, release and helper scripts

How the repository's build files and `scripts/` work, for maintainers. User-facing
setup lives in the guides; the simulations are described in
[SIMULATION.md](../SIMULATION.md) and mirror seeding in
[deploy-mirror.md](../deploy-mirror.md).

## Makefile

`make build` stamps version metadata into the binary with `-ldflags -X`
(`cmd.version`, `cmd.commit`, `cmd.date`) so `genomehub version` reports the real
tag and commit. A plain `go install ...@latest` skips these flags; the binary then
backfills its version from Go module build info (`cmd/version.go`).

`DEFAULT_REGISTRY`, `DEFAULT_TRACKER` and `DEFAULT_VERIFY_KEY` override the
compiled-in network defaults when set.

| Target | What it does |
| --- | --- |
| `build` | Compile `./genomehub` with version metadata |
| `install` / `uninstall` | Copy the binary to (or remove it from) `$(PREFIX)/bin` |
| `test`, `vet`, `fmt` | `go test ./...`, `go vet ./...`, `gofmt -w .` |
| `clean` | Remove the binary and `dist/` |
| `release-snapshot` | Local GoReleaser snapshot, nothing published |
| `version` | Print the version, commit and date a build would stamp |

## Releases (`.goreleaser.yaml`)

Pushing a git tag makes GoReleaser cross-compile static binaries for linux,
darwin and windows on amd64 and arm64, stamp the same `-ldflags` version
metadata as `make build`, and publish archives with checksums and SPDX SBOMs.
Windows archives are `.zip` because that is what Windows users expect; every
other platform gets `.tar.gz`. `make release-snapshot` (or
`goreleaser release --snapshot --clean`) runs the whole pipeline locally
without publishing.

The Homebrew cask is pushed to the `luizeduardocarvalho/homebrew-tap` repo
using the `HOMEBREW_TAP_TOKEN` secret. When the secret is missing,
`skip_upload` evaluates to `true`, so a tag release still succeeds and the cask
is only generated in `dist/`. The cask's post-install hook strips the macOS
quarantine attribute because the binaries are unsigned, which lets
`brew install --cask luizeduardocarvalho/tap/genomehub` run without Gatekeeper
warnings. `zap.trash` is listed explicitly to avoid `zap :not_required`, which
only Homebrew 7.0.11+ understands, and it only removes the cache directory,
never `~/.genomehub/vaults/` or researcher keys.

## Dockerfile

All dependencies (badger, blake3) are pure Go, so the build stage produces a
static `CGO_ENABLED=0` binary and the Alpine runtime needs no libc. The runtime
image adds `curl` only for compose health checks and manual poking, and
`ca-certificates` for TLS. Nodes keep their store and catalog under `/data`.

## Installers

`install.sh` (macOS, Linux) detects OS and architecture, downloads the latest
release, verifies its checksum and installs it to `/usr/local/bin` when that is writable or `sudo` is
available, otherwise to `~/.local/bin`. `install.ps1` (Windows) installs to
`%USERPROFILE%\genomehub` and adds that directory to the user `PATH` if it is
not already there.

## scripts/seed-catalog.sh

Seeds a running origin (`genomehub publish`) from a genome list, one row at a
time: download FASTA, decompress if gzipped (the importer takes plain FASTA
only), import into the local store, publish, delete the FASTA. `publish` sends
only segments the origin is missing, so re-running for a published genome
transfers almost nothing. A genome is skipped when its manifest already exists in
`WORKDIR`; delete the manifest to force a re-import.

```bash
GENOMEHUB_SERVER=https://origin:8443 scripts/seed-catalog.sh
GENOMEHUB_SERVER=https://origin:8443 scripts/seed-catalog.sh GRCh38 R64-1-1   # subset
```

| Variable | Meaning |
| --- | --- |
| `GENOMEHUB_SERVER` | Origin base URL (required) |
| `GENOMEHUB_TOKEN` | Publish token, or set it once with `genomehub config set auth-token <T>` |
| `LIST` | Genome list TSV (`assembly`, `organism`, `url`), default `scripts/genomes.tsv` |
| `WORKDIR` | Scratch directory for downloads and manifests, default `tmp/seed` |

## scripts/seed-r2.sh

The static-mirror counterpart, documented for operators in
[deploy-mirror.md](../deploy-mirror.md#automated-seeding-many-genomes). Design
points that are not visible from the outside:

- Each genome gets its own throwaway segment store, so peak disk stays at about
  one genome.
- The published manifest, copied to `WORKDIR/manifests/`, is the done-marker: a
  re-run skips genomes that have one.
- An exclusive `flock` on `WORKDIR/.seed.lock` refuses a second concurrent run,
  which would otherwise fight over the per-genome Badger store lock and stall.
- Per-genome uploads exclude `registry.json` (a single-genome mirror lists only
  that genome). `pubkey` is constant and segments, manifests and signatures are
  content-addressed, so re-uploading them is harmless. The bucket-wide catalog
  metadata is rebuilt once at the end with `mirror --metadata-only`.
- Before each genome the script checks bucket usage with `rclone size` and stops
  publishing once it reaches `BUDGET_GB`.

## scripts/gen-genomes.py and scripts/sim-host.sh

`gen-genomes.py <outdir>` writes deterministic synthetic genomes (fixed seed,
`CHROM_BP` bases per chromosome, default 80,000) with engineered relationships:

| Assembly | Content |
| --- | --- |
| `ATHENA` | Base genome, 5 random chromosomes |
| `ATHENA2` | Related strain: chr1-chr3 are ATHENA's verbatim (byte-identical segments that dedupe), chr4-chr5 are novel |
| `ECOLI` | Unrelated, one longer chromosome |
| `HSAP` | Unrelated, 3 chromosomes |

`sim-host.sh` uses them to run a Docker-free, minimap2-free swarm for exploring
the TUI (tracker on `:19000`, nodes on `:18080`-`:18082`, state under
`sim/host/`). Each node has its own store and catalog so coverage differs:

| Node | Holds | Coverage shown |
| --- | --- | --- |
| origin | everything | all four genomes at 100% |
| peer1 | downloaded ATHENA, carries ATHENA2's manifest | ATHENA 100%, ATHENA2 about 60% (shared chr1-chr3) |
| peer2 | downloaded ECOLI, carries ATHENA's manifest | ECOLI 100%, ATHENA 0% (knows the genome, holds none of it) |

```bash
scripts/sim-host.sh up      # build, generate, import, launch; prints dash commands
scripts/sim-host.sh fetch   # a client downloads ATHENA2 from the swarm
scripts/sim-host.sh down    # stop everything
```

## scripts/demo-lab-vault.sh

A self-contained demo of lab vaults and vault BLAST
([demo-lab-vault.md](../demo-lab-vault.md)). It runs in a temporary directory
and never touches `~/.genomehub`.

## tracker-worker/test/e2e.sh

Runs the Worker tracker in Cloudflare's own runtime (`wrangler dev`, local
workerd, production settings) against real genomehub binaries. It checks that
unsigned and link-local announces are refused, a signed seeder's exact-hash
announce passes the spot check and serves a download, `GET /nodes` carries CORS
for the portal, leaving empties the swarm, Bloom-filter announces work, the
legacy `GET /peers/{hash}` route still answers, and metrics report the node.

```bash
tracker-worker/test/e2e.sh [path/to/genomehub]   # builds the binary when omitted
```
