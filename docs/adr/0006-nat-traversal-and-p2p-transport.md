# ADR 0006 - Native NAT Traversal & P2P Transport Evaluation (`libp2p` vs. Direct `quic-go` vs. HTTP)

- Status: Accepted (Exploration Complete; Phased Path Defined)
- Date: 2026-12-03
- Related: [ADR 0003](0003-node-session-tracker-daemon.md), Issue `#51`, [`experiments/p2p-nat/`](../../experiments/p2p-nat/)

## Context

Today, GenomeHub nodes behind home or university NAT rely on `genomehub seed --tunnel`, which spawns an external `cloudflared` quick tunnel to obtain a public HTTPS URL. While practical for quick onboarding, `--tunnel` requires an external binary and funnels peer egress through a centralized third-party relay.

Before committing to adding `go-libp2p` or QUIC directly into the core `genomehub` binary, Issue `#51` called for a working prototype and empirical measurements of **binary size, transitive dependency/SBOM footprint, idle memory, connection establishment latency, and steady-state 64 KB segment throughput**.

## Prototype & Methodology

An isolated, self-contained prototype module lives in [`experiments/p2p-nat/`](../../experiments/p2p-nat/) (with its own `go.mod` so the root binary stays untouched). It implements the exact same BLAKE3-verified 64 KB segment-exchange framing (`/genomehub/segments/1.0.0`) across three transports:

1. **HTTP/1.1 baseline** (`net/http` stdlib - current GenomeHub transport).
2. **Direct `quic-go` (`v0.64.1`)** over UDP with an ephemeral self-signed Ed25519 TLS 1.3 certificate (content trust comes from BLAKE3-256 arrival hashing, matching GenomeHub's zero-trust model).
3. **Full `go-libp2p` (`v0.52.0`)** over QUIC with Circuit Relay v2 (`EnableRelayService` / `Reserve`) and DCUtR hole punching (`EnableHolePunching`).

Reproduce on any machine:

```bash
cd experiments/p2p-nat
go test -v -count=1 ./...
go test -bench=. -benchmem -benchtime=1s .
```

## Measured Results (Apple M2 Pro, `darwin/arm64`, Go 1.27.4)

| Metric | `net/http` (stdlib) | Direct `quic-go` (`v0.64.1`) | `go-libp2p` (`v0.52.0`, QUIC + Relay + DCUtR) |
| --- | --- | --- | --- |
| **Stripped static binary (`-s -w`)** | 16 MB *(entire `genomehub` CLI)* | 12 MB *(minimal standalone)* | 20 MB *(minimal standalone; ~+12–16 MB if linked into `genomehub`)* |
| **Go modules (`go list -m all`)** | 73 *(entire `genomehub` CLI)* | ~10 *(stdlib + `quic-go`)* | **140** *(pulls in Pion WebRTC/SCTP/SRTP/STUN/TURN, Uber `fx`/`zap`/`dig`, Prometheus, UPnP, `secp256k1`)* |
| **Idle server `HeapAlloc` delta** | ~0 KB | ~82 KB | ~326 KB |
| **Cold connect + first 64 KB BLAKE3 segment** | **0.32 ms** (`168 allocs`) | **1.42 ms** (`2,929 allocs`) | **4.24 ms** (`16,540 allocs`) |
| **Steady-state 64 KB BLAKE3 segment** | **0.21 ms** (**311.7 MB/s**, `89 allocs`) | **0.55 ms** (**118.4 MB/s**, `758 allocs`) | **0.58 ms** (**112.1 MB/s**, `891 allocs`) |
| **NAT traversal out of the box** | None (needs `--advertise` or `--tunnel`) | Requires tracker-assisted UDP rendezvous + STUN | AutoNAT + Circuit Relay v2 + DCUtR built-in |

All functional tests - including `TestLibp2pDirectAndRelayedSegmentFetch` (direct QUIC fetch + NATed seeder reached via Circuit Relay v2) and `TestQUICDirectSegmentFetch` - passed cleanly.

## Decision

1. **Keep HTTP as the primary universal transport.**
   - `net/http` delivers **~2.7× higher steady-state throughput** (`312 MB/s` vs. `112–118 MB/s`), **4–13× faster cold connections**, zero extra dependencies, and seamless compatibility with Cloudflare R2 static mirrors, CDNs, and browser clients.
2. **Do NOT link `go-libp2p` into the default `genomehub` binary.**
   - Importing `go-libp2p` nearly doubles the Go module graph (`73 → 140` modules), drags in WebRTC/Pion/Uber-fx transitive dependencies into every release's SPDX SBOM (increasing CVE audit surface for university HPC IT teams), and roughly doubles the compiled binary size (~16 MB → ~30+ MB).
3. **Recommended native NAT-traversal architecture when prioritized:**
   - **Option A (Preferred - lightweight tracker-assisted QUIC UDP hole punching):** Build directly on `github.com/quic-go/quic-go` (~10 deps, `1.4 ms` cold connect, `118 MB/s`), reusing GenomeHub's existing tracker (`/rendezvous`) and Ed25519 node identities to exchange observed UDP endpoints and coordinate simultaneous QUIC hole punches, with HTTP fallback for symmetric NATs.
   - **Option B (Optional sidecar / build tag):** If full Circuit Relay v2 + DCUtR is needed for volunteer swarms, package it behind a Go build tag (`-tags libp2p`) or standalone `genomehub-p2p` sidecar binary so the core researcher CLI stays small and clean.

## Consequences

- The default `genomehub` binary remains compact (~6.3 MB compressed tarball) with a minimal, auditable SPDX SBOM.
- `experiments/p2p-nat/` stays in the repository as a working, tested reference implementation and benchmark harness with zero impact on the root `go.mod`.
- Future NAT-traversal work has concrete baseline numbers and a clear architectural direction (tracker-assisted `quic-go` rendezvous or opt-in build tag).
