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
