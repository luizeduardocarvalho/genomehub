# sign - manifest signatures and trust bundles

Package `internal/sign` signs and verifies manifests with Ed25519. The trust
model is in [ADR 0002](../adr/0002-content-addressed-blobs-and-trust.md).

## Why manifests carry a detached signature

The origin holds a private key and signs every manifest it serves; clients pin
the origin's public key. TLS only authenticates one transport hop, so a manifest
relayed by an untrusted peer or mirror would otherwise be unauthenticated.
Because the signature travels with the manifest, a peer can relay an
origin-signed manifest but cannot forge one.

## Trust specifications

`--verify-key` and similar flags accept a trust specification, resolved by
`ResolvePublicKeys` into deduplicated lowercase hex keys:

- a single 64-character hex Ed25519 public key,
- a comma-separated list of hex keys and/or file paths, or
- a path to a multi-line trust bundle file. Blank lines and lines starting with
  `#` are ignored, and anything after the key on a line (separated by
  whitespace) is treated as a label.

`VerifyAny` accepts a signature if any trusted key verifies it and reports
which key matched.
