---
title: The terminal dashboard
summary: Watch and control a seeder from a full-screen terminal app (genomehub dash) - what it holds, what it serves, the swarm, and one-key downloads.
order: 5
---

# The terminal dashboard

`genomehub dash` is a full-screen app for the terminal. It connects to a
running node (usually the seeder from [Share genomes](seeding.md)) and shows
what it holds, what it is serving and who else is in the swarm. You can also
drive it: download genomes or single chromosomes, save a FASTA, update to a
newer version, stop seeding, or free disk.

## Start it

You need a node to watch. In one terminal, start a seeder (add `--tunnel` to
also serve the public swarm):

```bash
genomehub seed
```

It prints the exact command to open the dashboard, including the control
token that authorizes its actions:

```text
control token: /Users/you/.genomehub/control.token
  open the TUI: GENOMEHUB_TOKEN=$(cat /Users/you/.genomehub/control.token) genomehub dash --server http://127.0.0.1:8080 --tracker https://...
```

Run that line in a second terminal. Without the token everything still shows,
but actions are refused.

![The Overview tab of genomehub dash](images/tui-overview.png "Overview: the node is online, holds 27 pieces covering 6 complete genomes, and has served 11.8 MB")

Useful options:

| Option | What it does |
| --- | --- |
| `--server URL` | The node to watch (required) |
| `--tracker URL` | Enables the Swarm tab |
| `--output-dir DIR` | Where `L` saves FASTA files (default: the current folder) |
| `--interval 5s` | How often it refreshes (default 2s) |

## The tabs

Switch with `Tab` / `Shift-Tab`, the arrow keys, or jump with `1` to `6`.

| # | Tab | Shows |
| --- | --- | --- |
| 1 | **Overview** | node status, uptime, pieces held, how much of its library is complete, upload rate, bytes served, genomes complete / partial |
| 2 | **Seeding** | every genome the node holds, with coverage (how many of its pieces), role and species; searchable |
| 3 | **Discover** | the whole public catalog, with what you already have, newer versions and running downloads; searchable |
| 4 | **Serving** | requests the node answered recently (which piece, for which genome, size, status) and its current upload rate |
| 5 | **Swarm** | every online seeder in the network (needs `--tracker`) |
| 6 | **Activity** | recent imports, downloads and publishes on this machine |

In the Seeding and Discover tabs, press `/` and type to filter (by name or
species); `Enter` keeps the filter, `Esc` clears it.

![The Seeding tab of genomehub dash](images/tui-seeding.png "Seeding: every genome this node holds, with its coverage and species")

![The Discover tab of genomehub dash](images/tui-discover.png "Discover: the public catalog. The footer shows what the selected genome needs and the key to get it.")

![The Swarm tab of genomehub dash](images/tui-swarm.png "Swarm: the seeders online in the network")

![The Serving tab of genomehub dash](images/tui-serving.png "Serving: pieces this node handed out, for which genome, and how big")

## Keys

Moving around:

| Key | Action |
| --- | --- |
| `Tab` / `→` / `l`, `Shift-Tab` / `←` / `h` | next / previous tab |
| `1` ... `6` | jump to a tab |
| `↑` `↓` (or `k` `j`) | select a row |
| `g` / `G` | first / last row |
| `/` | search (Seeding, Discover) |
| `r` | refresh now |
| `q` | quit |

Acting on the selected genome (Seeding and Discover):

| Key | Action |
| --- | --- |
| `D` | the node downloads the genome (or the rest of it); it then seeds it |
| `c` | pick chromosomes: `↑↓` move, `Space` toggle, `a` all, `Enter` download the selection |
| `p` / `x` | pause or resume / cancel a running download |
| `L` | save the genome as a FASTA file in `--output-dir` on this machine |
| `R` | the node rebuilds and verifies the FASTA on its side, and shows where it wrote it |
| `T` | track a genome (add it to the node's list without downloading yet) |
| `U` | update to the newer version when one is published |
| `S` | stop seeding it (keeps the data; asks first) |
| `X` | delete it from the cache, freeing the pieces only it uses (asks first) |

![The chromosome picker in genomehub dash](images/tui-picker.png "The chromosome picker (c): tick chromosomes with Space, then Enter downloads just those")

The bottom line always lists the keys that work where you are, and shows the
result of the last action (for example `saved R64-1-1 → ./R64-1-1.fa`).

## Good to know

- **Partial genomes are fine.** A seeder often holds only some pieces of a
  genome. `L` still saves the whole thing: pieces the node has come from it,
  the rest from the mirror.
- **Same machine, same store.** The dashboard and a default `seed` share
  `~/.genomehub`. That's expected; saving with `L` doesn't need the node to
  stop.
- **Watching a remote node.** Point `--server` at any node you run elsewhere,
  e.g. a lab server, with that node's control token. Keep the token private:
  it lets its holder download to and delete from that node.
- **Vaults.** `--vault-server` and `--vault-identity` add a vault's status to
  the Overview, locked unless your identity is a member.
