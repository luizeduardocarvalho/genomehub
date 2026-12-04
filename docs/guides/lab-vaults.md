---
title: Lab vaults
summary: Keep unpublished genomes and raw reads encrypted, receive deliveries from a sequencing provider, share with lab members, BLAST from a laptop, and revoke access instantly.
order: 5
---

# Lab vaults

A vault is an encrypted store for data you can't publish yet: unpublished
assemblies, raw FASTQ runs under an NDA, embargoed projects. It lives on a lab
server or NAS, only members can read it, and nothing in it is ever seeded,
announced or mirrored.

This guide follows one lab through a project. Run the whole story on your
machine in a few seconds (it uses a temporary folder and never touches your
real data):

```bash
git clone https://github.com/luizeduardocarvalho/genomehub && cd genomehub
scripts/demo-lab-vault.sh
```

## The idea in one paragraph

Each person has an **identity**: a private key that stays on their machine and
a public key (`.pub`) they can share freely. A **vault** belongs to a lab and
lists its **members** by public key. Data inside is cut into pieces, padded and
encrypted, so the server stores only opaque blobs. Members read through
`vault serve`, signing every request with their key, and decrypt on their own
machine. Remove a member and their next request is refused.

## 1. Everyone makes an identity

```bash
export GENOMEHUB_VAULT_PASSPHRASE="a strong passphrase"   # encrypts the key at rest
genomehub vault keygen --name "PI" --out ~/.genomehub/pi.key            # writes pi.key + pi.pub
genomehub vault keygen --name "Postdoc" --out ~/.genomehub/postdoc.key
```

Only `.pub` files are shared (by email, chat, anything). Private keys never
leave their owner's machine.

## 2. The PI creates the vault and adds members

On the lab server:

```bash
genomehub vault init moss-2026 --lab "Antarctic Moss Lab" --identity ~/.genomehub/pi.key
genomehub vault add-member --vault moss-2026 --pubkey postdoc.pub --role member \
  --identity ~/.genomehub/pi.key
```

The vault lives under `~/.genomehub/vaults/moss-2026/`, readable only by its
owner. Public `seed`, `node` and `mirror` never open it.

## 3. A sequencing provider delivers data, sealed

The provider never joins the vault. They only need the PI's public key, and
can't read anything already in it:

```bash
# at the sequencing provider
genomehub vault seal --to-pubkey pi.pub \
  --input run01.fastq.gz --out run01.ghseal --notes "PromethION run 01"
```

The lab imports the sealed file straight into the vault. No plaintext copy is
written along the way:

```bash
# on the lab server
genomehub vault unseal --vault moss-2026 --in run01.ghseal \
  --assembly Run01 --organism "Sanionia uncinata" \
  --embargo-until 2028-12-31 --identity ~/.genomehub/pi.key

genomehub vault list --vault moss-2026 --identity ~/.genomehub/pi.key
```

```text
vault moss-2026 (mode=private, epoch=1, 2 member(s)):

  DATASET        FORMAT EPOCH       SIZE  EMBARGO       OPAQUE ID
  🔒 Run01       fastq      1      216 B  2028-12-31    e432815f53324ddcf9bb15f8fb2b669c
```

Data the lab already has goes in with `vault import --vault moss-2026 --input
file.fa --assembly Name`. Add `--strip-qual` for a FASTQ to keep a smaller,
BLAST-ready copy without quality scores.

## 4. Serve it to members

```bash
genomehub vault serve --vault moss-2026 --addr 0.0.0.0:8444 \
  --tls-cert server.crt --tls-key server.key
```

Every request must carry a fresh signature from a current member; repeated bad
attempts are throttled. Keep it on your lab network or VPN (Tailscale works
well). It is never announced anywhere, and there is deliberately no `--tunnel`.

## 5. A member reads it from a laptop

Stream a dataset, decrypting on the laptop. Here as FASTA, with quality scores
stripped on the fly, using at most 10 GB of local cache:

```bash
genomehub vault pull --server https://lab-nas:8444 --assembly Run01 \
  --strip-qual --cache-max 10GB --output run01.fa \
  --identity ~/.genomehub/postdoc.key
```

Or BLAST against one or many vault datasets without ever writing them to disk:

```bash
genomehub blast --query cold_gene.fa \
  --vault https://lab-nas:8444 --vault-identity ~/.genomehub/postdoc.key \
  --cache-max 10GB Run01 Run02 Run03
```

The first connection pins the vault admin's key, so a server that later swaps
the member list is detected.

## 6. Someone leaves

```bash
genomehub vault remove-member --vault moss-2026 --pubkey postdoc.pub \
  --identity ~/.genomehub/pi.key
```

Their next request is refused, and the vault moves to a new key epoch. For a
strict NDA cleanup, re-encrypt everything under fresh keys and drop the old
ones:

```bash
genomehub vault rekey --vault moss-2026 --identity ~/.genomehub/pi.key
```

## 7. The embargo ends

Publish one dataset to a public catalog, signed by your origin key. The rest of
the vault stays encrypted:

```bash
genomehub vault publish --vault moss-2026 --assembly Bryum_v1 \
  --catalog ./public-catalog --sign-key origin.key \
  --identity ~/.genomehub/pi.key
```

Publishing before the embargo date is refused unless you add
`--override-embargo --confirm-public Bryum_v1` (repeating the name on purpose).
Then serve that catalog from a mirror: [Run your own mirror](own-mirror.md).

## What to expect

| Data | Without GenomeHub | With a vault |
| --- | --- | --- |
| Raw nanopore runs from distant species | every laptop copies hundreds of GB | stored once on the server; laptops stream with a bounded cache. Raw reads barely deduplicate, so the win is access, not size. |
| Several assemblies of one species | each copy stored in full | shared sequence stored once (often 80-95% less), and `blast` searches shared pieces once |

More background, including the security design, is in the
[full lab demo write-up](../demo-lab-vault.md).
