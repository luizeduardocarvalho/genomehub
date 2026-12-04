# P2P & NAT Traversal Prototype (`#51`)

Isolated Go module benchmarking BLAKE3-verified 64 KB GenomeHub segment transfer across:

- **`net/http`** (stdlib HTTP/1.1 baseline)
- **`github.com/quic-go/quic-go`** (raw QUIC streams with ephemeral Ed25519 TLS 1.3 cert)
- **`github.com/libp2p/go-libp2p`** (QUIC + Circuit Relay v2 + DCUtR hole punching)

Kept in its own `go.mod` so the main `genomehub` binary and SPDX SBOM stay lean.

See **[ADR 0006](../../docs/adr/0006-nat-traversal-and-p2p-transport.md)** for full measured results and architectural conclusions.

## Run tests & benchmarks

```bash
cd experiments/p2p-nat
go test -v -count=1 ./...
go test -bench=. -benchmem -benchtime=1s .
```

## Segment protocol

Peers speak a minimal request/response protocol, registered on libp2p under
`ProtocolID`:

- Request: the lowercase hex BLAKE3-256 hash followed by `\n`.
- Response: one status byte (`0` ok, `1` not found), a big-endian `uint32`
  length, then the payload.

The client re-hashes every payload, so transport authentication is not what
provides trust. The raw QUIC server uses an ephemeral self-signed Ed25519 TLS 1.3
certificate and clients dial with `InsecureSkipVerify`; content-addressed BLAKE3
verification replaces CA trust. After writing a request, the QUIC client closes
its write half (a QUIC FIN) so the server releases the stream slot immediately.

The libp2p variant runs a Circuit Relay v2 host over QUIC, standing in for a
public tracker/relay that helps NATed seeders hole-punch via DCUtR. Seeders
reserve a slot on the relay and advertise the relayed multiaddr.
