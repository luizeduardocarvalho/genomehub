# 5-Minute Lab Demo: NDA Encrypted Vaults & Laptop-Scale BLAST

This walkthrough demonstrates how a research lab working with **multi-hundred-GB unpublished genomes or raw Nanopore FASTQ runs under a 2-year NDA** (e.g., *Bryum*, *Sanionia*, *Syntrichia*, and *Polytrichum* Antarctic mosses) uses GenomeHub to:

1. Receive encrypted sequencing deliveries without giving vendors access to existing lab projects (`vault seal` → `vault unseal`).
2. Store raw runs **once** on a lab server/NAS inside a physically isolated `0700` encrypted Vault.
3. Let researchers **BLAST all 250 GB from a normal laptop** using a bounded cache (`--cache-max 10GB`) and **zero plaintext `/tmp` files**.
4. Keep seeding public reference genomes on the same hardware with zero risk of cross-leakage.
5. Immediately revoke departing members (`vault remove-member`), optionally purge prior key epochs (`vault rekey`), and publish cleanly once the embargo clears (`vault publish`).

> **Run it live in 30 seconds:** [`scripts/demo-lab-vault.sh`](../scripts/demo-lab-vault.sh) runs this entire workflow inside an isolated temporary directory without touching `~/.genomehub`.

---

## Honest Storage & Speed Expectations

| Dataset type | Naive laptop disk | With GenomeHub Vault + BLAST | Where the win comes from |
| --- | --- | --- | --- |
| **10 raw Nanopore FASTQ runs across 4 diverged genera (~250 GB)** | ~250–300 GB per laptop (+ manual browser downloads / USB drives) | **≤ 10 GB** bounded laptop cache (or ~40 GB total on lab server with `--strip-qual`) | One-time server ingestion + zero-disk streaming `blast --vault` + optional FASTQ quality stripping (~6× smaller for BLAST). *(Raw Nanopore reads & diverged genera have ~0% exact 64 KB chunk overlap.)* |
| **10 assembled same-species accessions / haplotypes (~1.2 GB each)** | ~12 GB + 10× redundant BLAST runtime | **~1.5–2.5 GB** stored + **5–10× faster** deduplicated BLAST | 80–95% intra-vault convergent chunk deduplication + `blast --mode dedup` searching each shared segment **once** and mapping exact chromosome coordinates. |

---

## Step-by-Step Walkthrough

### 1. Generate passphrase-protected researcher identities

Each lab member generates a local Ed25519 + X25519 identity. Setting `GENOMEHUB_VAULT_PASSPHRASE` (or `--passphrase-file`) encrypts `researcher.key` at rest with PBKDF2-HMAC-SHA512 + AES-256-GCM:

```bash
export GENOMEHUB_VAULT_PASSPHRASE="strong-lab-passphrase"

# PI / Lab admin
genomehub vault keygen --name "PI" --out ~/.genomehub/pi.key

# Researcher laptop
genomehub vault keygen --name "Postdoc" --out ~/.genomehub/postdoc.key
```

Only the `.pub` files are shared (safe to email or post in Slack).

### 2. Initialize a private Lab Vault and add members

```bash
genomehub vault init antarctic-moss-2026 --lab "Antarctic Moss Lab" --identity ~/.genomehub/pi.key
genomehub vault add-member --vault antarctic-moss-2026 \
  --pubkey postdoc.pub --role member --identity ~/.genomehub/pi.key
```

The vault lives strictly under `~/.genomehub/vaults/antarctic-moss-2026/` (`0700`) and is **never opened** by public `genomehub node`, `seed`, `mirror`, `/status`, or `/metrics`.

### 3. Sequencing vendor drop-box (`vault seal` → `vault unseal`)

The sequencing facility only needs the lab's public key (`pi.pub`) — they never join the vault and cannot read any existing lab data:

```bash
# On sequencing company machine:
genomehub vault seal --to-pubkey pi.pub \
  --input sanionia_run01.fastq.gz \
  --out sanionia_run01.ghseal \
  --notes "ONT PromethION run 01"

# On lab server (streams directly into encrypted vault with zero plaintext /tmp files):
genomehub vault unseal --vault antarctic-moss-2026 \
  --in sanionia_run01.ghseal \
  --assembly Sanionia_Run01 \
  --organism "Sanionia uncinata" \
  --embargo-until 2028-12-01 \
  --identity ~/.genomehub/pi.key
```

If the lab also wants a compact BLAST-only copy without Nanopore quality scores (~2–6× smaller):

```bash
genomehub vault import --vault antarctic-moss-2026 \
  --input sanionia_run01.fastq.gz \
  --assembly Sanionia_Run01_FA \
  --strip-qual \
  --embargo-until 2028-12-01 \
  --identity ~/.genomehub/pi.key
```

### 4. Serve the vault over Tailscale / LAN TLS

```bash
genomehub vault serve --vault antarctic-moss-2026 \
  --addr 100.64.0.10:8444 \
  --tls-cert lab-nas.crt --tls-key lab-nas.key
```

- Every read requires a fresh Ed25519 member signature (reloaded dynamically from `vault.json` so revocations take effect immediately).
- Repeated unauthorized requests are automatically throttled (`429 Too Many Requests`).
- Never announces to any public tracker and exposes no `--tunnel` flag.

Meanwhile, the same lab server can safely seed public references (`genomehub seed --schedule "22:00-06:00"`) without any overlap.

### 5. Laptop-scale BLAST directly from the encrypted vault

On a researcher's laptop (even with only 15 GB free disk):

```bash
genomehub blast \
  --query cold_tolerance_gene.fa \
  --vault https://lab-nas:8444 \
  --vault-identity ~/.genomehub/postdoc.key \
  --vault-admin-key pi.pub \
  --cache-max 10GB \
  Sanionia_Run01 Polytrichum_Run02 Bryum_Run03 Syntrichia_Run04 \
  --out cold_gene_hits.tsv
```

- Pins the PI's admin key and blocks roster rollback attacks (`trust.json`).
- Automatically strips FASTQ quality scores on-the-fly for `blastn` and pipes decrypted FASTA straight into `blastn -subject -` (**zero plaintext temp files on disk**).
- For related assembled FASTA genomes inside the vault, automatically switches to **deduplicated BLAST** — searching each shared encrypted segment once and mapping exact 1-based chromosome coordinates back to every assembly.

Generate a visual Naive vs. GenomeHub disk-footprint report for grant proposals or lab meetings:

```bash
genomehub viz TAIR10.manifest.json Ler0.manifest.json --cache-max 10GB --svg report.svg
```

### 6. Offboarding, cryptographic rekey, and post-embargo publication

```bash
# Revoke a departing member immediately (rotates to KeyEpoch+1; HTTP access cut instantly):
genomehub vault remove-member --vault antarctic-moss-2026 \
  --pubkey departing.pub --identity ~/.genomehub/pi.key

# Optional strict NDA cleanup: re-encrypt all datasets under a fresh epoch and purge prior keys:
genomehub vault rekey --vault antarctic-moss-2026 --identity ~/.genomehub/pi.key

# Two years later, once the embargo date has passed, publish one FASTA to the public catalog
# (vault key stays private — other embargoed species remain encrypted):
genomehub vault publish --vault antarctic-moss-2026 \
  --assembly Bryum_Assembly_v1 \
  --catalog ./public-catalog \
  --sign-key origin.key \
  --identity ~/.genomehub/pi.key
```
