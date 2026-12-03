# Custom Domain & Institutional Network Guide

By default, GenomeHub ships preconfigured for the public reference network (`r2.dev` mirror + Cloudflare Worker tracker). When attaching a dedicated domain (e.g. `genomehub.org`) or operating a private/institutional consortium network (`genomes.example.edu`), you can migrate cleanly without forcing users to pass flags on every command.

## Recommended DNS Layout

| Hostname | Target | Purpose |
| --- | --- | --- |
| `data.<domain>` | Cloudflare R2 / S3 custom domain | Static mirror (`registry.json`, `genomes/*`, `segments/*`, `deltas/*`, `pubkey`) |
| `tracker.<domain>` | VPS / Reverse proxy (Caddy/Nginx) | Peer tracker (`genomehub tracker --addr 127.0.0.1:9000`) |
| `coord.<domain>` | VPS / Reverse proxy (optional) | Distributed alignment coordinator (`genomehub coordinate --addr 127.0.0.1:9100`) |

## 1. Static Data Mirror (`data.<domain>`)

Attach a Cloudflare R2 Custom Domain directly to your bucket so browsers and CLIs fetch from `https://data.<domain>` with zero egress fees and no intermediate web proxy (e.g. removing any Netlify `/r2` rewrite rule).

Configure a CORS policy on the R2 bucket so web clients can read `registry.json` and manifests directly:

```json
[
  {
    "AllowedOrigins": ["*"],
    "AllowedMethods": ["GET", "HEAD"],
    "AllowedHeaders": ["*"],
    "ExposeHeaders": ["Content-Length", "ETag"],
    "MaxAgeSeconds": 86400
  }
]
```

## 2. TLS-Terminated Tracker (`tracker.<domain>`)

Run the tracker bound to localhost (see `deploy/systemd/genomehub-tracker.service`) and terminate TLS with Caddy:

```caddyfile
tracker.example.org {
    reverse_proxy 127.0.0.1:9000
}
```

## 3. Pointing Clients at Your Domain

### Option A: Shared or Per-User Config (No Rebuild)

Set defaults once per workstation:

```bash
genomehub config set server https://data.example.org
genomehub config set tracker https://tracker.example.org
genomehub config set verify-key <64-hex-ed25519-pubkey-or-trust-bundle-path>
genomehub config defaults
```

On shared HPC clusters, place a read-only `config.json` in a module directory and export:

```bash
export GENOMEHUB_CONFIG=/opt/genomehub/config.json
```

### Option B: Compile-Time Branded Binary (`-ldflags`)

Build a standalone binary whose built-in defaults point straight to your custom domain:

```bash
make build \
  DEFAULT_REGISTRY=https://data.example.org \
  DEFAULT_TRACKER=https://tracker.example.org \
  DEFAULT_VERIFY_KEY=<64-hex-ed25519-pubkey>
```

Verify the baked-in defaults:

```bash
./genomehub config defaults
```

## 4. Key Rotation

Clients verify manifests against the key(s) built into their release (or set
with `--verify-key` / `genomehub config set verify-key`). Planned rotation
without breaking anyone:

1. Generate the new keypair (`genomehub keygen --out next`).
2. Ship a release whose built-in `defaultVerifyKey` (`cmd/config.go`) lists both
   keys, comma-separated, and give users time to update. Self-hosted clients can
   instead point `verify-key` at a trust bundle (one 64-hex key per line, `#`
   comments allowed).
3. Re-mirror with the new key and tell outdated clients what they need:
   `genomehub mirror --catalog ./catalog --out ./meta --metadata-only --sign-key next.key --min-client-version X.Y.Z --client-notice "The signing key was rotated; older releases cannot verify downloads."`
   Clients from v0.6.1 on read `client.json` before every download, warn when
   they are older, and repeat the reason if verification then fails. The portal
   shows the same requirement next to every download command.
4. Once clients trust the new key, drop the retired key from the next release.

**Lost origin key.** Every release since v0.6.1 also trusts an offline backup
key (the second entry of `defaultVerifyKey`). Re-sign the catalog with the
backup (`mirror --metadata-only --sign-key backup.key`) and upload: clients keep
working with no update. Then generate a new backup, ship it in the next release,
and keep it offline. Only if both keys are lost does the catalog need a
release-gated rotation: release with the new key, re-sign, and publish
`client.json` with that release as the minimum.
