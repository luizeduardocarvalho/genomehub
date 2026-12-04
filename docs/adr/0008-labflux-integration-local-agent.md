# ADR 0008 - LabFlux integration through a local genomehub agent

- Status: Proposed
- Date: 2026-12-03
- Related: [ADR 0002](0002-content-addressed-blobs-and-trust.md), [ADR 0005](0005-labs-and-vaults.md), [guides/lab-vaults.md](../guides/lab-vaults.md)

## Context

LabFlux is a multi-tenant management platform for small academic labs. It
tracks Samples, Projects, Papers and the lab calendar, and follows one rule for
external systems: the app owns workflow, the external system owns content (Google
Docs already works this way for Papers).

The same labs produce the data GenomeHub vaults hold: a Sample goes to a
sequencing provider, comes back as a sealed delivery, and is unsealed into a
vault under embargo. Today nothing connects the two. Researchers cannot see from
a Sample which sequence data belongs to it, cannot start an analysis from where
they track their work, and keep no record of what was run on which data.

Constraints that shape any integration:

- **LabFlux must never hold vault keys or plaintext.** Vault manifests and
  segments are encrypted and only members can decrypt them (ADR 0005). A
  multi-tenant cloud service that joins vaults as a member would void that threat
  model. Vault servers usually sit on a LAN or Tailscale anyway, out of the
  cloud's reach.
- **The decrypting party is already on the researcher's machine.** The genomehub
  binary holds the member identity and knows how to fetch, verify and decrypt.
- **Bench users do not live in a terminal.** Most LabFlux users are technicians,
  students and coordinators; asking them to copy commands between a web page and
  a shell loses most of them.
- **Embargoed metadata is sensitive.** ADR 0005 treats even assembly names as
  something not to leak into public channels.

## Decision

### 1. LabFlux stores references, never content

A LabFlux Sample (and later a Project or Paper) can carry Sequence References.
A reference is an opaque string genomehub produces and resolves:

```text
genomehub:vault/<vault-id>/<assembly>@blake3:<digest>
genomehub:public/<assembly>@blake3:<digest>
```

The digest pins the canonical plaintext dataset content (computed from the inner
manifest's content hashes, not the ciphertext envelope), so a reference stays
valid across `vault rekey` and manifest re-encryption, and matches the
corresponding `public/...` reference after `vault publish`. Unlike per-chunk
hashes (ADR 0005), a whole-dataset digest only tests whether an attacker already
holds the exact complete assembly or FASTQ run.

`genomehub vault ref <assembly>` (and `genomehub ref <assembly>` for public
genomes) prints a reference. LabFlux parses it only to display its parts and
treats it otherwise as opaque. A Laboratory that does not want assembly names in
LabFlux can store the vault id and digest only.

References intentionally omit vault server URLs so internal LAN/Tailscale
addresses stay out of LabFlux and references survive server moves. Locally, the
agent resolves `<vault-id>` through a user-local registry (`~/.genomehub/vaults.json`,
alongside `trust.json`) mapping each vault id to its server URL, pinned admin
public key and identity path. If a page requests an unconfigured vault, the
agent returns a `vault_not_configured` status so LabFlux can guide local setup.

### 2. `genomehub agent`: a loopback service that runs typed actions

`genomehub agent` listens on a fixed, configurable loopback port (`127.0.0.1`
only, never a routable interface). The LabFlux web app talks to it directly from
the browser:

```text
LabFlux page (browser) --> 127.0.0.1 genomehub agent --> vault server (LAN/Tailscale)
   live log, results        decrypts with the member key
LabFlux API: receives references and run records, never sequence data
```

- **Typed actions only.** The agent accepts a fixed set of actions with typed
  parameters and never runs a shell string it receives. v1 actions are `status`
  (membership, lock state, cache state), `verify`, `region` and `blast`. For
  `blast`, query sequences or files chosen in the browser are posted directly
  from the page to `127.0.0.1` and never sent to LabFlux's servers. Pipelines
  (Snakemake, Nextflow) join later only as workflows the user registered
  locally, by name.
- **Never from the browser:** `vault publish`, `add-member`, `remove-member`,
  `rekey`, `seal` and anything else that changes a vault or sends data outward.
  These stay CLI-only and are signed by the admin key on the admin's machine.
- **Pairing and loopback hardening.** The agent answers only paired origins.
  LabFlux opens `genomehub://pair?origin=<origin>&code=<code>`; the agent
  presents the origin and code in a local approval surface (a native OS dialog
  or an agent-served loopback page with `X-Frame-Options: DENY` and
  `frame-ancestors 'none'`) and requires the user to confirm the code shown in
  LabFlux before the page exchanges it for a bearer token. Every request must
  carry a valid `Host` header (`127.0.0.1:<port>` or `localhost:<port>`, to
  block DNS rebinding), a matching `Origin` header and an `Authorization: Bearer`
  header (triggering CORS preflight; tokens are never passed in query strings).
  Tokens can be listed and revoked with `genomehub agent pairs`.
- **Key unlock lifecycle.** Researcher keys are encrypted at rest (ADR 0005),
  and the agent must never store a plaintext passphrase in a launchd/systemd
  unit. By default it reads the passphrase from the OS keychain (macOS Keychain,
  Linux Secret Service, Windows Credential Manager) when enrolled, or holds the
  decrypted key in memory for a bounded TTL after an explicit local unlock; when
  locked, `status` reports `locked` so LabFlux can prompt the user to unlock
  locally.
- **Streaming and job control.** A started job returns an id; progress and
  output stream as Server-Sent Events consumed via `fetch()` (`ReadableStream`)
  rather than `EventSource` so the `Authorization` header stays out of URLs.
  LabFlux chooses how to render the stream (a terminal-style panel is the
  intent). The agent supports job cancellation (`DELETE /jobs/<id>`) and
  enforces bounded concurrency and cache limits (`--cache-max`).
- **Port assumption.** v1 uses one configurable loopback port per user; shared
  multi-user workstations override the port per user until port discovery is
  needed.

### 3. Run records: "I did this, then this"

Every finished job produces a run record:

```json
{
  "version": 1,
  "id": "01JE...",
  "action": "blast",
  "inputs":  [{"role": "subject", "ref": "genomehub:vault/antarctic-moss-2026/Sanionia_Run01@blake3:9f2c..."},
              {"role": "query", "name": "cold_tolerance.fa", "digest": "blake3:1a7e..."}],
  "outputs": [{"name": "hits.tsv", "digest": "blake3:c41d...", "bytes": 18234}],
  "params": {"evalue": "1e-10"},
  "command": "genomehub blast --ref genomehub:vault/antarctic-moss-2026/Sanionia_Run01@blake3:9f2c... --evalue 1e-10",
  "genomehub_version": "0.7.0",
  "started_at": "2026-12-03T14:05:00Z",
  "finished_at": "2026-12-03T14:07:12Z",
  "exit_code": 0
}
```

Inputs and outputs are pinned by digest and the canonical reference-based
command is kept, so the record is a reproducible provenance trail, not a diary.
Records carry no sequence data, no output contents, no internal vault URLs and
no local filesystem paths. When a Laboratory opts into digest-only references
(hiding assembly names), the agent emits digest-only references in `inputs` and
`command` as well.

**The agent never holds LabFlux credentials.** It returns the record to the
page, and the page posts it to the LabFlux API with the user's existing session.
LabFlux treats browser-submitted records as user-attested (signing records with
the researcher's Ed25519 key is an optional follow-up if cryptographic
attribution is needed later). The agent also appends every record to a local
journal (`~/.genomehub/agent/runs.jsonl`), tagged with the paired `origin` and
an opaque `scope` (e.g. Laboratory id) supplied by the page when starting the
job. On connect, the page asks only for unacknowledged records matching its
`(origin, scope)`, so a tab closed mid-run loses nothing and records never leak
between Laboratories or paired origins.

### 4. No copy-paste to get started

- `genomehub agent install` registers a login service (launchd, systemd user
  unit, Windows Startup task) and the `genomehub://` URL handler.
- When the page cannot reach the agent, it offers a `genomehub://start` link; the
  OS launches the agent and the page waits for it to answer.
- Each run record's command can also be opened in the user's terminal through
  `genomehub://open?run=<id>`, for people who prefer the shell.

### 5. Degraded mode is still useful

If a browser blocks the loopback call, or the user has no agent, LabFlux still
shows references and offers `genomehub://` links that start actions locally. It
only loses the live log and the automatic run record.

### 6. Rollout

The agent is gated behind the Go build tag `agent` (`//go:build agent`), so
official stable releases (`vX.Y.Z`, Homebrew cask, Docker `:latest`) do not
compile or ship the agent at all. Beta prerelease tags (`vX.Y.Z-beta.N`, built
with `GENOMEHUB_BUILD_TAGS=agent` and marked as GitHub Pre-releases with
Homebrew and Docker `:latest` skipped) and local `make build-beta` builds
include it and report `[beta: agent]` in `genomehub version`. CI vets, builds
and tests both variants so the gated code stays healthy on `main`. LabFlux
ships its side behind a per-Laboratory feature flag, default off, enforced by
the API and not only hidden in the UI.

## Consequences

- Neither product's trust model changes: keys and plaintext stay on member
  machines, LabFlux stays a workflow system, and vault admin operations stay
  signed on the CLI.
- genomehub gains a long-running local service with an HTTP surface, which needs
  its own hardening: loopback-only binding, `Host`/`Origin`/token checks,
  non-framed pairing approval, a closed action set, request size and concurrency
  limits, OS-keychain or TTL key unlock, and tests for each.
- Decrypted sequence shown in a LabFlux page (a region view, BLAST hits) lives in
  that tab's memory, where browser extensions can read it. This extends the
  existing non-goal in ADR 0005 (post-decryption endpoint security) to the
  browser, and the lab-vaults guide must say so.
- Storing a whole-dataset plaintext BLAKE3 digest in LabFlux keeps references
  stable across `vault rekey` and `vault publish`, at the cost of allowing an
  attacker who already holds the exact full dataset to confirm a match; this is
  distinct from per-chunk confirmation attacks blocked by ADR 0005 and must be
  documented in the lab-vaults guide.
- Browsers restrict public pages calling loopback addresses (Chrome's local
  network access prompt, Safari's mixed-content rules, which can treat
  `http://127.0.0.1` and `http://localhost` differently from an `https://`
  page). A spike must confirm behaviour in Chrome, Firefox and Safari before
  LabFlux builds on it; degraded mode covers browsers that refuse.
- The reference format and run-record schema become a contract between two
  repositories. Changes to them are versioned (`"version"` field on records) and
  pinned by golden fixtures on both sides, as ADR 0007 did for the tracker.
- LabFlux must settle its own terms in `CONTEXT.md` ("Sequence Reference" and
  "Analysis Run" are working names; "Run" may clash with Routine runs).

## Considered options

- **LabFlux as a vault member** that decrypts server-side: rejected, it puts vault
  keys in a multi-tenant cloud and cannot reach LAN vaults.
- **Decryption in the browser** with WebCrypto and the member key in the web app:
  rejected, it moves long-lived keys into a web origin.
- **A LabFlux desktop app** (Tauri or Electron): rejected for now. It avoids the
  browser's loopback rules but adds signing, updates and distribution to a
  product built as a PWA, to solve a problem the agent already solves.
- **Copy-paste commands only**: kept as the degraded mode, but on its own it loses
  bench users and records nothing.
- **Agent posts run records to LabFlux directly**: rejected, it would need a
  LabFlux credential on disk; going through the page reuses the user's session.

## Plan

1. Spike: `genomehub agent` with pairing approval UI, OS-keychain/TTL key
   unlock, `status`/`verify`/`region`/`blast`, `fetch`-based SSE logs, job
   cancellation and scoped run records; a throwaway HTTPS page standing in for
   LabFlux to test Chrome, Firefox and Safari (`127.0.0.1` vs `localhost`) and
   the `genomehub://start` handoff. macOS first.
2. `genomehub vault ref` / `genomehub ref`, local `<vault-id>` connection config
   (`~/.genomehub/vaults.json`) and the reference format, with golden fixtures.
3. `genomehub agent install` for macOS, Linux and Windows.
4. LabFlux side (tracked in LabFlux): references on Sample, pairing, triggering
   actions, live log and Analysis Run history, behind a per-Laboratory flag.
5. Later: registered pipelines, forwarding jobs to an agent on the lab server over
   Tailscale, links from Projects and Papers.
