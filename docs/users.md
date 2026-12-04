# Using GenomeHub (for researchers)

> Step-by-step guides (getting started, download recipes, pipelines, seeding,
> lab vaults, running a mirror) are at
> [genomehub.netlify.app/docs](https://genomehub.netlify.app/docs), from
> [`docs/guides/`](guides/). This page is the compact reference.

GenomeHub distributes genomes as content-addressed segments: you download only
what you don't already have, and every segment is re-hashed + the manifest
signature verified on arrival. No account, no token — reads are open.

The reference deployment serves content from a static R2 mirror (always-up,
no origin process); the tracker coordinates the optional peer swarm:

- mirror (read backbone): `https://pub-0d606518eb99438ea971b92f0721f593.r2.dev`
- tracker: `https://genomehub-tracker.genomehub-tracker-worker.workers.dev`
- verify keys (origin's signing public key, then its offline backup; built
  into the CLI, so you never pass them by hand):
  `96ce13dea10cac4446b5ce45222186f76cda7254b45f0f400cf2eb233728764a`
  `65e6372c3568e6202a4b8e55a93ab46be3efbe97482a91276d2b442bb57bab70`

> Replace these with your own mirror/tracker values if you run a different network.

---

## 1. Install

**One-liner (recommended):**

macOS / Linux:
```bash
curl -fsSL https://raw.githubusercontent.com/luizeduardocarvalho/genomehub/main/install.sh | sh
```
Windows (PowerShell):
```powershell
irm https://raw.githubusercontent.com/luizeduardocarvalho/genomehub/main/install.ps1 | iex
```
Each detects your OS/arch, downloads the latest release, and puts `genomehub` on
your PATH. Then `genomehub version` confirms it.

<details><summary>Manual install (if you prefer)</summary>

Download the archive for your OS/arch (`darwin_arm64`, `darwin_amd64`,
`linux_amd64`, `linux_arm64`, `windows_amd64`, `windows_arm64`) from the
[releases page](https://github.com/luizeduardocarvalho/genomehub/releases/latest):

**macOS / Linux:**
```bash
tar xzf genomehub_*_<os>_<arch>.tar.gz
sudo mv genomehub /usr/local/bin/
genomehub version
```

**Windows (PowerShell):**
```powershell
Expand-Archive genomehub_*_windows_<arch>.zip -DestinationPath $env:USERPROFILE\genomehub
cd $env:USERPROFILE\genomehub
.\genomehub.exe version
```
Use **Windows Terminal / PowerShell 7** for the TUI.

**With the Go toolchain (any OS):**
```bash
go install github.com/luizeduardocarvalho/genomehub@latest
```
</details>

No external dependencies for downloading. (`minimap2` is only needed for
contributor commands like `reindex`/`align`, not for downloading.)

---

## 2. Browse what's available

```bash
# browse or search the public registry straight from your terminal
genomehub search
genomehub search arabidopsis
genomehub search GCF_000001735

# interactive TUI (requires a running local node, e.g. from `genomehub seed`)
genomehub dash --server http://localhost:8080 \
  --tracker https://genomehub-tracker.genomehub-tracker-worker.workers.dev
```

The dash is for **browsing and monitoring**. To save a genome FASTA to your
disk, use `download` (next).

---

## 3. Download a genome

With built-in defaults, downloading a verified genome is one short command:

```bash
genomehub download Phypa_V3                       # writes Phypa_V3.fa
genomehub download Phypa_V3 --output ppatens.fa.gz  # transparent gzip output
```

You can override defaults permanently with `genomehub config set server/tracker/verify-key`
(inspect effective values with `genomehub config defaults`) or pass explicit flags:

```bash
genomehub download \
  --server https://pub-0d606518eb99438ea971b92f0721f593.r2.dev \
  --tracker https://genomehub-tracker.genomehub-tracker-worker.workers.dev \
  --assembly Phypa_V3 --output ppatens.fa \
  --verify-key 96ce13dea10cac4446b5ce45222186f76cda7254b45f0f400cf2eb233728764a,65e6372c3568e6202a4b8e55a93ab46be3efbe97482a91276d2b442bb57bab70
```

What happens: peers are tried first (the mirror as fallback), only segments you
don't already hold are fetched, each is re-hashed (BLAKE3), and the origin's
ed25519 signature on the manifest/delta is verified. Both uncompressed `.fa` and
gzipped `.fa.gz` / `.fna.gz` / `.bgz` files are supported transparently.

If a download is interrupted, just run it again — it resumes (already-fetched
segments are skipped). Inspect local disk usage and cached genomes anytime with
`genomehub info`, or reclaim space from unreferenced segments with
`genomehub gc --dry-run` / `genomehub gc`.

Windows is identical with `.\genomehub.exe` and backtick line-continuations.

---

## 4. (Optional) Become a seeder — one command

`genomehub seed` sets everything up (data dir, identity key, sane defaults) and
runs a node that serves what you hold.

**Laptop / behind NAT** — auto-create a public tunnel (needs
[`cloudflared`](https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/)
on PATH):
```bash
genomehub seed --tunnel
```

**Public host (lab server / VPS)** — advertise your reachable URL:
```bash
genomehub seed --advertise https://your-host:8080
```

That's it. It announces to the tracker and serves your held segments; download a
genome (section 3) and you're seeding it. (Without `--tunnel`/`--advertise` you
still cache genomes locally but won't serve others. The control plane is
auto-locked with a random token so a tunneled node isn't exposed.)

Why a tunnel is needed: peers fetch over HTTP, so a seeder must be reachable —
a NAT'd laptop can't accept inbound. In practice the swarm leans on a few
**public institutional seeders** (origin + partner labs); laptops seed via tunnel
while online. Frictionless "download = seed from anywhere" needs a true P2P
transport (see [ADR 0004](adr/0004-p2p-transport-libp2p.md)) — future work.

---

## Staying up to date

genomehub tells you when to update, so you don't have to watch releases:

- **Before a download**, it reads the mirror's `client.json`. If the mirror
  needs a newer release (for example after the origin's signing key was
  rotated), you get a warning naming the version you need before anything is
  fetched. If the download then fails, it repeats why.
- **About once a day**, it checks GitHub for a newer release and prints a
  one-line notice after the command finishes. This only happens in an
  interactive terminal, never in scripts, pipes or CI (`CI` set), and never for
  long-running `serve`/`node`/`tracker`. Turn it off with
  `GENOMEHUB_NO_UPDATE_CHECK=1`.

Both checks are best effort: offline or blocked, they stay silent and never
slow down or fail a command. To update, use the command the notice prints:

| Installed with | Update with |
| --- | --- |
| install script / release archive | `genomehub update` |
| Homebrew | `brew upgrade genomehub` |
| conda (Bioconda) | `conda update -c conda-forge -c bioconda genomehub` |

`genomehub update` refuses to overwrite a Homebrew or conda install, since that
would leave the package manager out of sync.

---

## Troubleshooting

- **`tls: ... timeout` / connection hangs** — the tracker runs on a small VM that
  can stall under load; downloads still work from the mirror (`--server`), so
  retry, or drop `--tracker` to read straight from the mirror.
- **`signature does not match`** or **`is not signed`** — usually an outdated
  genomehub after the origin rotated its signing key: run `genomehub version`
  and update (see above). Otherwise you passed the wrong `--verify-key` or are
  pointed at the wrong mirror; use the origin's published public key (above).
  The error names the key it trusted, where that came from, and the key the
  mirror advertises. Releases before v0.6.1 do not know the current key; if you
  cannot update yet, pass
  `--verify-key 96ce13dea10cac4446b5ce45222186f76cda7254b45f0f400cf2eb233728764a,65e6372c3568e6202a4b8e55a93ab46be3efbe97482a91276d2b442bb57bab70`.
- **Windows TUI looks garbled** — use Windows Terminal / PowerShell 7, not legacy
  `cmd.exe`.
