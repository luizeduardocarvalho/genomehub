---
title: Run your own mirror
summary: Publish your institution's genomes from any static host (R2, S3, a web server), signed with your own key.
order: 6
---

# Run your own mirror

The public network is one mirror plus a tracker, but nothing about it is
special: a mirror is just a folder of static files. Host one for your
institute, a consortium or a course, and genomehub clients download from it
with the same verification.

## 1. Make a signing key

```bash
genomehub keygen --out lab        # writes lab.key (keep secret) and lab.pub (share)
```

Clients trust what this key signs. Keep `lab.key` safe, and make a second,
offline backup key the same way: if you ever lose the first, you can sign with
the backup without asking everyone to change settings (see the
[key rotation notes](../custom-domain.md#4-key-rotation)).

## 2. Import your genomes

```bash
mkdir catalog
genomehub import --fasta mygenome.fa --assembly MyLab_v1 \
  --organism "Examplea labensis" --output catalog/MyLab_v1.manifest.json
```

`import` splits the FASTA into content-addressed pieces in your store and
writes a manifest. Related assemblies share pieces automatically. To pull a
genome from NCBI with its metadata instead, see `genomehub ingest --help`.

## 3. Export the mirror

```bash
genomehub mirror --catalog catalog --out site --sign-key lab.key
```

```text
mirrored 1 manifests, 0 deltas to site
  2 unique segments, 488.3 KB
  signed with d4f578f457cc…
```

`site/` now holds everything clients request: the pieces, the signed manifests,
`registry.json` (what `search` and the website list) and your public key.
Re-running it later only adds what changed.

## 4. Host it anywhere static

Any web server or bucket works. To try it locally:

```bash
cd site && python3 -m http.server 8000
```

For production, Cloudflare R2 has free egress; the step-by-step is in
[deploy-mirror.md](../deploy-mirror.md) (`rclone copy site r2:your-bucket`).

## 5. Point clients at it

```bash
genomehub search --server http://localhost:8000
genomehub download MyLab_v1 --server http://localhost:8000 --verify-key $(cat lab.pub)
```

```text
manifest MyLab_v1 signature verified
downloaded MyLab_v1 → MyLab_v1.fa
```

Save the settings so your users don't repeat them:

```bash
genomehub config set server https://data.yourlab.org
genomehub config set verify-key <contents of lab.pub>
```

For a whole institute, ship a read-only config file and set
`GENOMEHUB_CONFIG=/opt/genomehub/config.json`, or build genomehub with your
defaults baked in ([custom-domain.md](../custom-domain.md)).

## Optional: your own peer tracker

Peer-to-peer is optional; clients fall back to the mirror. If you want your own
swarm, run `genomehub tracker` on a server
([deploy-swarm.md](../deploy-swarm.md)) or deploy the Cloudflare Worker version
([deploy-tracker.md](../deploy-tracker.md)), and set
`genomehub config set tracker <url>`.

## Telling users to update

If you rotate keys or change formats, publish the minimum client version with
your mirror. Older clients then explain the problem instead of failing
cryptically:

```bash
genomehub mirror --catalog catalog --out site --sign-key lab.key \
  --min-client-version 0.7.0 --client-notice "We rotated our signing key."
```
