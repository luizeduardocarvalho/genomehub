# vault - encrypted lab vaults

Package `internal/vault` implements Labs and Encrypted Vaults. The design and
threat model live in [ADR 0005](../adr/0005-labs-and-vaults.md); the user
walkthrough is in [the lab vaults guide](../guides/lab-vaults.md). This page
records implementation details that neither of those spells out.

All primitives come from the Go standard library (`crypto/ed25519`,
`crypto/ecdh`, `crypto/aes`, `crypto/cipher`, `crypto/pbkdf2`) plus
`github.com/zeebo/blake3`.

## Segment encryption

Padding, keyed convergent key and nonce derivation, the blob layout and the
manifest encryption are specified in ADR 0005 section 4. Padding every segment
to a 4 KiB multiple exists to blunt chunk-size fingerprinting: an observer of
ciphertext sizes learns only the size rounded up to 4 KiB.

The opaque manifest ID is `BLAKE3_Keyed(K_vault, "genomehub-vault-manifest-id-v1\0" || assembly)`,
so relays and untrusted mirrors never see assembly or species names.

## Researcher identities

An identity is an Ed25519 signing keypair plus an X25519 key-agreement keypair.
The shareable public bundle (`researcher.pub`) holds both public keys as
hex-encoded 32-byte values.

The private file (`researcher.key`, mode 0600) has two on-disk versions:

- **v1**: private keys stored as hex, unencrypted.
- **v2**: private keys encrypted at rest. The key is PBKDF2-HMAC-SHA512 over the
  passphrase with a 16-byte random salt and 210,000 iterations (the OWASP 2024
  minimum for PBKDF2-HMAC-SHA512), then AES-256-GCM with AAD
  `genomehub-identity-v2`. Loading a v2 file without a passphrase fails with
  `ErrPassphraseRequired`.

## Key wrapping

`WrapKey` wraps a symmetric secret to one recipient's X25519 public key:

1. Generate an ephemeral X25519 keypair and run ECDH with the recipient.
2. Derive the key-encryption key as
   `BLAKE3("genomehub-vault-wrap-v1\0" || shared || ephemeral_pub || recipient_pub)`.
3. Seal the secret with AES-256-GCM under that KEK.

The JSON form carries the hex ephemeral public key, a base64 12-byte nonce and
the base64 ciphertext with tag.

## Roster (`vault.json`)

The roster lists members, their roles and each member's wrapped copy of the
current `K_vault`. It is signed by an admin's Ed25519 key over a canonical
payload: the roster with the signature cleared, members sorted by signing key,
and each member's prior keys sorted by epoch. Sorting makes the signature
independent of map or append order.

### Key epochs and prior keys

`K_vault` is versioned by `KeyEpoch`. Datasets imported under an older epoch
stay encrypted under that epoch's key, so members keep a `PriorKeys` list of
`(epoch, wrapped key)` entries:

- **Removing a member** (`RemoveMemberAndRotate`) generates a fresh `K_vault` at
  `KeyEpoch+1`, moves each remaining member's previous wrapped key into their
  `PriorKeys`, wraps the new key for them, and re-signs. The removed member
  cannot unwrap any epoch.
- **Adding a member** wraps the current key and also every historical key the
  signing admin holds, so a new member can read datasets imported before
  earlier rotations.
- **Strict retirement** (`RotateAndPurgePriorKeys`) rotates and clears every
  `PriorKeys` entry. It is meant to be paired with full dataset re-encryption
  (`genomehub vault rekey`) when old epochs must disappear entirely.

Readers try keys newest epoch first (`UnwrapVaultKeysOrdered`,
`OpenManifestAnyKey`) and report which key opened the manifest.

Rosters are written into an isolated 0700 directory. `IsSafeVaultID` rejects
identifiers that could escape `~/.genomehub/vaults/`.

## Client trust pinning (`trust.json`)

A client fetching a roster from a remote vault server stores
`~/.genomehub/vaults/<vault-id>/trust.json` (mode 0600) with the pinned admin
keys, the minimum key epoch and the last roster timestamp. `VerifyAndPinRoster`
applies these rules in order:

1. The roster signature must verify.
2. If `--admin-key` was given (hex key or path to a `researcher.pub`), the
   signer must match it, even on first connect.
3. With no trust record, trust on first use: pin the admin set, epoch and
   timestamp.
4. With a trust record, reject a signer that is not a pinned admin (forged
   roster or MITM), a `KeyEpoch` below the pinned minimum, or an older
   `UpdatedAt` within the same epoch. Each of those is a rollback: replaying an
   old, validly signed roster would resurrect a removed member.
5. A valid forward update advances the epoch and timestamp high-water marks and
   adopts the roster's current admin list.

If admins rotate legitimately, the user deletes `trust.json` after verifying
the change out of band; the error message says so.

## Vault HTTP server

In `private` mode every route except `/healthz` requires member authentication.
Clients send `X-GH-Member` (signing public key), `X-GH-Timestamp` (Unix
seconds) and `X-GH-Signature`, an Ed25519 signature over

```text
gh-vault-http-v1\n<METHOD uppercased>\n<path>\n<timestamp>
```

Requests more than 5 minutes off the server clock are rejected. The server
reloads `vault.json` on every request so a revocation takes effect immediately,
without a restart; do not cache the roster across requests.

Failed authentications are counted per client IP over a sliding one-minute
window. After 10 failures in the window the server answers 429 with
`Retry-After` until the oldest failure ages out.

`GET /status` returns only opaque metadata (vault ID, mode, key epoch, member
and dataset counts, encrypted segment count and bytes, label). It never reveals assembly names, species or plaintext, even
in `relay` mode.

## Vendor drop-box archives (`.ghseal`)

A `.ghseal` file is created with only the lab's X25519 public key (ADR 0005
section 6). Layout:

```text
"GHSEAL01"                       8-byte magic
uint32_le header_len
header JSON                      version, format, file name, notes, created_at, wrapped package key
frames...
```

Each frame is `uint32_le frame_len || final_flag (1 byte) || nonce (12) || ciphertext`.
The plaintext is read in 64 KiB chunks, each 4 KiB-padded and sealed with
AES-256-GCM under a random one-time package key with a fresh random nonce. The
AAD is `"gh-seal-v1-chk:" || uint64_le(chunk_index) || final_flag`, which binds
every chunk to its position and marks the last one, so frames cannot be
reordered, dropped or truncated without failing authentication.

`OpenSealedReader` streams plaintext without writing temporary files. Callers
must read to `io.EOF` and close the reader: an archive that ends before a frame
marked final returns an error instead of a clean EOF, and that error is the only
signal of truncation.

## FASTQ quality stripping

`StripFASTQQuality` (`--strip-qual`) turns a raw Nanopore or PacBio FASTQ run,
plain or gzip (detected by the `0x1f 0x8b` magic), into FASTA by dropping the
`+` separator and quality lines. It reads line by line rather than with a
`bufio.Scanner`, because long reads (100 KB to several MB) exceed the scanner's
64 KB token limit.

The result is stored as `FormatFASTAReads`: one chunked stream of FASTA text,
unlike `FormatFASTA`, which stores one stream per chromosome. A single stream
lets millions of reads stream through in constant memory.
