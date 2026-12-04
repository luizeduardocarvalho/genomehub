# Deploy the content backbone on Cloudflare R2 (~$0, no server)

The read API is immutable + content-addressed, so the origin doesn't need a
running server: `genomehub mirror` exports the whole catalog as a static object
tree, and any object store with free egress serves it. **Cloudflare R2** is the
recommended backbone — free egress, a global CDN, no compute to babysit.

Result: clients download from a rock-solid `https://…` endpoint that costs
effectively nothing, even at hundreds of users. The live P2P swarm (tracker +
nodes) becomes an optional bonus on top, not the critical path.

---

## What you need

- A **Cloudflare account** (free): <https://dash.cloudflare.com/sign-up>
- **rclone** to upload: <https://rclone.org/downloads/> (`brew install rclone`)
- The genome data to mirror: a **segment store** + **catalog** (manifests), and
  the **origin signing key** (`origin.key`) so manifests are signed in the tree.
  Run `mirror` wherever you have all three (your origin box or operator machine).

## 1. Create the R2 bucket + public URL

1. Cloudflare dashboard → **R2** → **Create bucket** (e.g. `genomehub`).
2. Bucket → **Settings → Public access**:
   - enable the **r2.dev** managed subdomain → you get `https://pub-XXXX.r2.dev`, **or**
   - **Connect a custom domain** (e.g. `cdn.yourlab.org`) for a clean URL + caching.
3. Note that public URL — it becomes the client `--server`.

## 2. R2 API token for uploads

R2 → **Manage R2 API Tokens** → **Create** (Object Read & Write). Save:
- Access Key ID, Secret Access Key
- Account ID → endpoint is `https://<ACCOUNT_ID>.r2.cloudflarestorage.com`

## 3. Configure rclone for R2

Add to `~/.config/rclone/rclone.conf`:

```ini
[r2]
type = s3
provider = Cloudflare
access_key_id = <ACCESS_KEY_ID>
secret_access_key = <SECRET_ACCESS_KEY>
endpoint = https://<ACCOUNT_ID>.r2.cloudflarestorage.com
region = auto
```

## 4. Mirror + upload

```bash
genomehub mirror --catalog ./catalog --store ./store --out ./static --sign-key origin.key
rclone copy ./static r2:genomehub --progress
```

`mirror` writes `segments/{hash}`, `genomes/{a}/manifest(.sig)`, `deltas/{a}`,
and `pubkey`, keyed exactly as clients request them, deduping segments across
genomes. `rclone copy` is incremental — re-running only uploads new objects.

## 5. Point clients at it

```bash
genomehub download --server https://pub-XXXX.r2.dev \
  --assembly Phypa_V3 --output ppatens.fa \
  --verify-key <origin.pub hex>
```

No token, no compute, free egress. The manifest signature is in the tree, so the
download is verified end-to-end even though the host is "dumb" static storage.

## 6. (Optional) Combine with the swarm

Use R2 as the always-available fallback and the swarm for peer offload:

```bash
genomehub download --server https://pub-XXXX.r2.dev \
  --tracker https://genomehub-tracker.genomehub-tracker-worker.workers.dev \
  --assembly Phypa_V3 --output ppatens.fa --verify-key <origin.pub>
```

Peers are tried first; R2 backs everything when no peer holds a segment. Best of
both: P2P offload when available, a bulletproof backbone always.

## 7. Updating the catalog

Add genomes to your store/catalog (via `import`, or `publish` to your origin then
mirror that origin's store), then re-run:

```bash
genomehub mirror --catalog ./catalog --store ./store --out ./static --sign-key origin.key
rclone copy ./static r2:genomehub --progress
```

Only new content-addressed objects upload. Old ones are immutable, so nothing
re-transfers.

To fill in NCBI metadata (accession, taxonomy, lineage, assembly level) for the
web portal, and to publish it without re-uploading segments:

```bash
genomehub enrich --catalog ./catalog --sign-key origin.key
genomehub mirror --catalog ./catalog --out ./meta --sign-key origin.key --metadata-only
rclone copy ./meta r2:genomehub --progress
```

See [web-portal.md](web-portal.md) for details, including accession pins for
genomes whose names NCBI does not index.

Without `--sign-key`, `mirror` publishes the `.sig` files already beside the
catalog's manifests and deltas, but only after verifying each one against
genomehub's built-in keys (or `--verify-key <key>` for another origin). A
signature that does not verify, because the manifest changed after signing or
another key made it, stops the run before anything is written: publishing it
would mark the genome signed while every client rejects it. Re-sign with
`--sign-key`, or delete the stale `.sig` to publish that genome unsigned.

### Automated seeding (many genomes)

`scripts/seed-r2.sh` runs the whole pipeline one genome at a time (download →
import → mirror → rclone → delete local), so peak disk stays at ~one genome —
ideal for a small VM. It rebuilds a bucket-wide `registry.json` from every
published manifest at the end with `mirror --metadata-only` (a single-genome
mirror's registry lists only that genome). **Always pass `SIGN_KEY`** so manifests are signed:

```bash
RCLONE_REMOTE=r2:genomehub SIGN_KEY=~/origin.key scripts/seed-r2.sh
RCLONE_REMOTE=r2:genomehub SIGN_KEY=~/origin.key scripts/seed-r2.sh R64-1-1 lambda   # subset
```

| Variable | Meaning |
| --- | --- |
| `RCLONE_REMOTE` | rclone destination, e.g. `r2:genomehub` (required) |
| `SIGN_KEY` | ed25519 private key from `genomehub keygen`; empty publishes unsigned manifests |
| `LIST` | Genome list TSV, default `scripts/genomes-models.tsv` |
| `WORKDIR` | Scratch directory, default `tmp/seed` |
| `BUDGET_GB` | Stop publishing once the bucket reaches this size, default 9 (the free tier is 10) |
| `BIN` | genomehub binary to use, default: built from source |

A genome whose manifest is in `WORKDIR/manifests/` counts as published and is
skipped; delete that file to redo it. Only one run per `WORKDIR` can be active.

> **Trap:** if you mirror/upload *without* `--sign-key` (or `SIGN_KEY`), the
> bucket has no `manifest.sig` files, and every `download --verify-key` aborts.
> To recover without re-downloading, backfill signatures from the manifests
> already on the mirror:
>
> ```bash
> go run ./scripts/resign --key origin.key --base https://<mirror-url> --out tmp/sigs
> rclone copy tmp/sigs r2:genomehub
> ```
>
> It signs each served manifest, self-verifies against the bucket's `pubkey`,
> and skips any already-valid sig.

---

## Notes

- **R2 free tier**: 10 GB storage, 10M reads/month, **egress free**. Plenty for
  100 genomes / hundreds of users; storage is ~$0.015/GB beyond 10 GB.
- **Custom domain** (step 1) adds Cloudflare CDN caching in front — hot segments
  served from the edge, even faster.
- This makes the weak/free origin VM **non-critical**: it can be a swarm seeder or
  go away entirely; downloads never depend on it.
- Recommended `--server` for your users once live: the R2 URL (document it on
  your web page / user guide alongside `--verify-key`).
