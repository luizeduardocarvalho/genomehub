# ADR 0005 — Labs, Encrypted Vaults, and Dual Public/Private Participation

- Status: Proposed
- Date: 2026-12-02
- Related: [ADR 0002](0002-content-addressed-blobs-and-trust.md), [ADR 0003](0003-node-session-tracker-daemon.md)

## Context

Academic labs, breeding programs, and sequencing consortia routinely hold
pre-publication assemblies under strict 1–2 year embargoes or commercial
sequencing NDAs where an unauthorized disclosure carries serious academic or
legal consequences. During that embargo window:

1. **5–20 collaborating researchers** (and eventually **peer reviewers**) need
   fast, deduplicated, integrity-verified access to the unpublished assemblies
   and related strains/haplotypes.
2. **External sequencing vendors** need a safe way to deliver multi-gigabyte
   assemblies directly to a lab without gaining read access to the lab's other
   unpublished projects.
3. **Those same labs still want to contribute to the public GenomeHub network**
   — seeding public references (`TAIR10`, `hg38`, `B73`) and donating off-hours
   compute — on the exact same workstations and servers, with zero risk of
   leaking private genomes across the boundary.

Simply hiding a manifest while storing plaintext segments in the shared store is
**not sufficient**:

- Any raw 64 KB DNA segment can be BLASTed to identify species and locus.
- An adversary with a candidate allele can hash the 64 KB window and query the
  public tracker (`/peers/{hash}`) to test whether a lab holds it (a
  **confirmation attack**).
- Mixing private and public segments in one BadgerDB store relies on soft
  allowlist filtering — a single bug in `node`, `mirror`, `/status`, or
  `events.jsonl` could leak NDA hashes or assembly names.

## Threat Model & Non-Goals

### Protected Against
- **Plaintext exposure on disk, in transit, or on relays**: All vault segments
  and manifests are end-to-end encrypted (`AES-256-GCM`) before leaving the
  author's process.
- **Confirmation & cross-vault correlation attacks**: Segment keys are derived
  using a secret vault key (`BLAKE3_Keyed`), so outsiders cannot test candidate
  sequences against hashes and two vaults holding identical DNA produce
  completely unrelated ciphertexts.
- **Chunk-size fingerprinting**: Plaintext segments are length-prefixed and
  padded to 4,096-byte multiples before encryption.
- **Accidental leakage into public telemetry or public swarm**: Private vault
  storage is physically separated from the public store; public `node`/`seed`
  processes never open vault directories.
- **Accidental premature publication**: Vault manifests carry an
  `embargo_until` timestamp enforced by `vault publish`.
- **Vendor over-privilege**: Sequencing companies deliver sealed assemblies
  using only a lab's public key, with zero visibility into existing vault data.

### Explicit Non-Goals & Compliance Notice
- **Post-decryption endpoint security**: Once an authorized member decrypts a
  FASTA to disk, cryptography cannot erase their local file; removing a member
  and rotating the vault key revokes access to *future* data and updates only.
- **Traffic analysis in `relay` mode**: Vaults that explicitly opt into public
  `relay` mode expose coarse metadata (IPs, sync timing, approximate total
  encrypted bytes) to the relay/tracker, though never DNA, species, or names.
- **Regulatory certification**: Vaults provide strong cryptographic
  confidentiality, but organizations bound by HIPAA, GDPR, dbGaP, or strict
  commercial NDAs should keep vaults in `private` mode on compliant
  infrastructure and perform an independent security review before relying on
  GenomeHub for legally binding compliance.

## Decision

### 1. Hard Physical Isolation (Two Walls, Never One Filter)

Private vault data is **never** written to the public store
(`~/.genomehub/segments`), public manifest cache, public `events.jsonl`, public
`sketches/`, or public Prometheus `/metrics`:

```text
~/.genomehub/
  segments/                  # public store (served by `node` / `seed`)
  manifests/                 # public manifest cache
  events.jsonl               # public activity feed (exposed by /status)
  sketches/                  # public MinHash sketches
  researcher.key             # 0600 — researcher Ed25519 + X25519 private keys
  researcher.pub             # 0644 — researcher public identity bundle
  vaults/                    # 0700 — NEVER opened by public `node`/`seed`/`mirror`
    <vault-id>/
      vault.json             # signed roster + per-member wrapped K_vault
      segments/              # 0700 — isolated BadgerDB of ciphertext blobs
      manifests/             # 0700 — encrypted *.manifest.enc files
      audit.jsonl            # 0600 — local-only private audit log
```

Because the public `node` and `seed` binaries never open `~/.genomehub/vaults/`,
a lab workstation can run `genomehub seed --schedule "22:00-06:00"` to seed
public genomes to the world while simultaneously holding NDA-protected genomes
with zero possibility of accidental cross-announcement.

### 2. Identity Hierarchy: `Lab` → `Vault` → `Member`

All cryptography uses **Go 1.24 standard library** primitives (`crypto/ed25519`,
`crypto/ecdh` X25519, `crypto/aes` + `crypto/cipher` AES-256-GCM) plus the
existing `github.com/zeebo/blake3` dependency — zero new third-party
cryptographic libraries.

- **Researcher identity**: Each researcher generates a local keypair bundle
  (`researcher.key` / `researcher.pub`) containing an Ed25519 signing key and
  an X25519 key-agreement key.
- **Lab**: Identified by its admin Ed25519 public key. A lab owns **1..N
  Vaults** (for example, `carvalho-lab/wheat-embargo-2026` and
  `carvalho-lab/vendor-run-042`).
- **Vault (`vault.json`)**:
  - Has a random 256-bit symmetric master key `K_vault` (per-vault, not
    per-lab, so sharing one paper with a collaborator or peer reviewer never
    exposes other embargoed projects in the same lab).
  - Lists authorized members with roles (`admin`, `member`, `reviewer`) and
    stores `K_vault` **wrapped individually** for each member's X25519 public
    key using ephemeral X25519 ECDH + `BLAKE3` key derivation + `AES-256-GCM`.
  - Signed by a lab `admin`'s Ed25519 key so members verify roster authenticity.
- **Adding a collaborator or peer reviewer**: Wraps `K_vault` for their X25519
  public key and re-signs `vault.json` — zero segment re-encryption required.
- **Revoking a member**: Removes their wrapped entry and rotates to a fresh
  `K_vault` (incrementing `key_epoch`) for all subsequent imports and updates.

### 3. Two Vault Access Modes (`private` Default, `relay` Explicit Opt-In)

| Property | `private` (default) | `relay` (explicit opt-in) |
| --- | --- | --- |
| On-disk & wire payload | 4 KB-padded AES-256-GCM ciphertext | 4 KB-padded AES-256-GCM ciphertext |
| Read authentication | Required (Ed25519 signed request headers from a `vault.json` member) | Open (untrusted relays / R2 may cache & serve ciphertext) |
| Public tracker announce | **Forbidden** (private lab tracker or direct peer URLs only) | Allowed (opaque ciphertext hashes only) |
| `--tunnel` exposure | **Refused** | Allowed |
| Primary use case | Sequencing NDAs, strict 2-year embargoes, clinical cohorts | Open-academic preprints riding on free R2 / volunteer seeders |

Every vault defaults to `mode: "private"`. Enabling `mode: "relay"` requires an
explicit operator flag (`--mode relay`) and prints a clear notice documenting
the coarse metadata visible to relays (IPs, sync timing, approximate byte
volume — never DNA, species, or assembly names).

### 4. Cryptographic Construction: 4 KB-Padded Keyed Convergent Encryption

To preserve **90%+ deduplication across genomes inside the same vault** while
keeping every segment blob indistinguishable from random bytes to outsiders:

1. **4 KB Unambiguous Padding**:
   ```text
   padded = uint32_le(len(plaintext)) || plaintext || 0x00...0x00
   ```
   Zero bytes are appended until `len(padded)` is a multiple of **4,096 bytes**
   (~3% average overhead on 64 KB Gear chunks). Unpadding verifies
   `origLen <= len(padded)-4` and that every trailing padding byte is `0x00`.

2. **Keyed Convergent Derivation (BLAKE3 Keyed XOF)**:
   ```text
   xof      = BLAKE3_Keyed(K_vault, "genomehub-vault-seg-v1\x00" || padded)
   K_seg    = xof[0:32]   // 256-bit AES-GCM key
   Nonce    = xof[32:44]  // 96-bit AES-GCM nonce
   ```
   - Identical plaintext chunks within the **same vault** derive identical
     `(K_seg, Nonce)` → identical ciphertext → identical content hash → **full
     intra-vault deduplication**.
   - Distinct chunks (or identical chunks in **different vaults**) derive
     independent 256-bit keys and 96-bit nonces → **zero cross-vault
     correlation** and **zero nonce-reuse risk**.

3. **Ciphertext Blob & Content Addressing**:
   ```text
   blob        = 0x01 || Nonce[12] || AES-256-GCM.Seal(K_seg, Nonce, padded, AAD="genomehub-vault-seg-v1")
   cipher_hash = BLAKE3(blob)
   ```
   The blob is stored and transferred under `cipher_hash`, so standard
   content-addressed BLAKE3 arrival verification works identically to public
   segments.

4. **Encrypted Manifest (`<opaque-id>.manifest.enc`)**:
   - Supports `format: "fasta" | "fastq" | "blob"` so a vault can hold both
     assembled genomes (`fasta`) and raw sequencing deliveries (`fastq`, e.g.,
     Nanopore/PacBio/Illumina runs) or annotations (`blob`) under the exact
     same chunked encryption and access-control model.
   - The inner manifest JSON holds normal dataset metadata, `format`,
     `embargo_until`, chromosome/stream hashes, and per-segment `{hash:
     cipher_hash, key: K_seg, plain_len: len(plaintext), cipher_len: len(blob)}`.
   - The manifest JSON is encrypted under `K_vault` using a fresh CSPRNG 96-bit
     nonce (`0x01 || nonce || AES-256-GCM`) and addressed by an opaque ID
     (`BLAKE3_Keyed(K_vault, "manifest-id:" || assembly)`), hiding assembly
     names, species, accessions, and chromosome structures from any relay.

### 5. Hybrid Public Reference + Private Delta (Opt-In Guidance)

A vault may store either:

- **Standalone encrypted genomes** (recommended for confidential/novel species
  or strict NDAs — leaks zero reference correlation).
- **Encrypted deltas against a public reference** (for strains/individuals of an
  already-public species like `hg38` or `TAIR10`): the public reference streams
  normally from the public swarm while only the ~2% delta recipe and delta
  chunks live encrypted inside the vault.

### 6. Write-Only Sequencing Vendor Drop-Box (`genomehub vault seal`)

To support external sequencing companies under NDA without granting them vault
membership:

```bash
# Sequencing vendor (needs ONLY the lab's public key — works for FASTA or raw FASTQ):
genomehub vault seal --to-pubkey lab.pub --input run042.fastq.gz --out run042.ghseal

# Lab researcher (decrypts with researcher.key and imports into the vault):
genomehub vault unseal --vault antarctic-moss-2026 --in run042.ghseal --embargo-until 2028-12-01
```

`vault seal` generates a fresh random 256-bit one-time key `K_pkg`, encrypts the
input file (FASTA, raw Nanopore/PacBio FASTQ, or any binary artifact) in
4 KB-padded AES-256-GCM chunks, wraps `K_pkg` to the lab's X25519
public key via ephemeral ECDH, and writes a self-contained authenticated archive
(or streams to a lab drop-box endpoint). The vendor cannot read any existing
vault data, and no intermediary in transit can inspect the delivery.

### 7. Embargo Guardrail & Controlled Publication

Each vault manifest supports an optional `embargo_until` RFC 3339 date (e.g.
`2028-12-01`).

- `genomehub vault publish --vault <id> --assembly <name>` decrypts the genome
  locally, re-chunks/stores plaintext segments into the **public** store, writes
  a signed public manifest, and optionally prunes the encrypted copy.
- If `time.Now() < embargo_until`, `vault publish` **fails closed** unless a lab
  `admin` explicitly passes `--override-embargo --confirm-public <assembly>`.
- Because `K_vault` itself is never released on publication, publishing one
  genome never compromises other genomes remaining in the vault.

### 8. Opaque Observability & `dash` Integration

- On any `relay` node that does **not** hold `K_vault`, `/status` and `dash`
  display encrypted holdings strictly as `🔒 opaque (142 segments, 9.1 MB)` —
  never species, assembly name, or sequence content.
- On a lab member's machine (when connected to `genomehub vault serve` with
  their local `researcher.key`), `dash` decrypts vault headers client-side and
  renders `🔒 <assembly>` alongside its embargo date and member coverage.

## Phased Implementation Plan

1. **PR 1 (this ADR)**: `docs/adr/0005-labs-and-vaults.md` — lock threat model,
   isolation invariants, and wire formats.
2. **PR 2 (`internal/vault`)**: Researcher keypairs, X25519 key wrapping, 4 KB
   padding, keyed convergent AES-256-GCM segment & manifest codec, signed
   `vault.json` roster, sealed vendor drop-box archive format, and unit/fuzz
   tests.
3. **PR 3 (`cmd/vault*.go`)**: `genomehub vault init|add-member|remove-member|
   rotate|import|download|seal|unseal|publish|list` with `embargo_until`
   enforcement and isolated `0700` vault stores.
4. **PR 4 (`vault serve` & `dash`)**: Dedicated Ed25519-authenticated private
   vault server (`genomehub vault serve`), optional `relay` zero-knowledge
   opaque streaming display, and `🔒` vault view in `dash`.

## Consequences

- Labs under strict 2-year sequencing NDAs can safely participate in and donate
  bandwidth/storage to the public GenomeHub network on the same hardware without
  risking cross-store leaks.
- Zero new third-party cryptographic dependencies are introduced (all primitives
  come from Go 1.24 stdlib + existing `blake3`).
- `relay` vaults incur ~3% ciphertext size overhead (4 KB padding) and ~0.05%
  manifest overhead (32-byte per-segment keys) while retaining full intra-vault
  deduplication.
- Public `node`/`seed`/`mirror` code stays simple and untouched by private key
  material.
