---
title: Share genomes (seeding)
summary: Serve the genomes you already have so others download faster, watch it in the terminal dashboard, and see yourself on the network map.
order: 4
---

# Share genomes (seeding)

Every genome is always available from the public mirror, so seeding is never
required. It helps when many people fetch the same data: a lab server, a
course, or a cluster can serve pieces to each other instead of all pulling from
the mirror.

A seeder serves the pieces it already holds. It never uploads anything you
didn't download, and private [lab vaults](lab-vaults.md) are never served or
announced.

## Seed from a laptop

Laptops sit behind routers that block incoming connections, so `--tunnel`
opens a free Cloudflare quick tunnel and gives you a public address. Install
`cloudflared` first:

```bash
brew install cloudflared        # macOS; see Cloudflare's docs for Linux/Windows
genomehub seed --tunnel
```

```text
tunnel: serving publicly at https://sample-words-here.trycloudflare.com
control token: /Users/you/.genomehub/control.token
  open the TUI: GENOMEHUB_TOKEN=$(cat /Users/you/.genomehub/control.token) genomehub dash --server http://127.0.0.1:8080 --tracker https://...
waiting for the tracker to reach https://sample-words-here.trycloudflare.com: new Cloudflare tunnels usually take 1-2 minutes to become reachable; retrying every 10s
tracker reached https://sample-words-here.trycloudflare.com after 1m11s
announced 22 held segments
```

The wait is normal: the tracker checks that you really serve what you claim,
and a brand-new tunnel takes a minute or two to become reachable. Keep it
running; you are in the swarm once it prints `announced`.

Press `Ctrl-C` to stop. The seeder tells the tracker it is leaving, so it
disappears from the swarm at once.

## Seed from a server

A machine with a public address doesn't need the tunnel:

```bash
genomehub seed --advertise https://seeder.yourlab.org:8080
```

Useful limits for shared machines:

| Flag | Example | Effect |
| --- | --- | --- |
| `--schedule` | `"22:00-06:00"`, `"weekdays 22:00-06:00"` | only seed in that window |
| `--max-bandwidth` | `10MB/s` | cap total upload speed |
| `--max-cpu` | `50%` or `2` | cap CPU use |
| `--dir` | `/data/genomehub` | where the store, identity and token live |

## Watch it

**On the website.** The [Network](https://genomehub.netlify.app/network) page
lists every online seeder, what it holds and how long it has been up.

**In the terminal.** `genomehub dash` is a full-screen dashboard. Run the
command `seed` printed (it includes your control token):

```bash
GENOMEHUB_TOKEN=$(cat ~/.genomehub/control.token) genomehub dash \
  --server http://127.0.0.1:8080 \
  --tracker https://genomehub-tracker.genomehub-tracker-worker.workers.dev
```

Its tabs show an overview, the genomes you seed (searchable), what you are
serving right now, the swarm, and your recent activity. From it you can also
download a genome or single chromosomes, update to a newer version, delete
from your cache, and stop seeding. The keys are listed at the bottom; `q`
quits.

The control token protects those actions: seed's address is public, so without
it anyone could tell your machine to download or delete. Reads stay open.

## What gets shared

- **Shared:** the pieces in your store, your seeder's public key (its identity)
  and its address (with `--tunnel`, a Cloudflare address, not your home IP).
- **Never shared:** files outside the store, vaults, or anything you didn't
  download.

Downloaders re-hash every piece they get from you, so a seeder can never
corrupt anyone's genome.
