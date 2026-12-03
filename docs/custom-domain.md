# Custom Domain & Institutional Network Guide

By default, GenomeHub ships preconfigured for the public reference network (`r2.dev` mirror + `duckdns.org` tracker). When attaching a dedicated domain (e.g. `genomehub.org`) or operating a private/institutional consortium network (`genomes.example.edu`), you can migrate cleanly without forcing users to pass flags on every command.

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

## 4. Zero-Downtime Key Rotation

When rotating signing keys during a domain or institutional handover:

1. Generate the new keypair (`genomehub keygen --out next.key`).
2. Publish a multi-line trust bundle containing both the old and new public keys (one 64-hex key per line, `#` comments allowed) and point clients' `verify-key` to it.
3. Re-mirror with `--sign-key next.key` (`genomehub mirror --catalog ./catalog --out ./static --sign-key next.key`).
4. Once all clients trust the new key, remove the retired key from the trust bundle.
