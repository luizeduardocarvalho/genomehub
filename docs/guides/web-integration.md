---
title: Integrate with web apps (Beta)
summary: Connect any web app (ELN, LIMS, lab portal) to a user's local genomehub agent over loopback without ever sending vault keys or sequence data to your server.
order: 8
---

# Integrate with web apps (Beta)

> **Beta feature:** `genomehub agent` is gated behind the `agent` build tag
> (`make build-beta` or `-beta` GitHub prereleases). Official stable releases do
> not include the agent yet. See [ADR 0008](../adr/0008-labflux-integration-local-agent.md)
> for the threat model and rollout plan.

Any web application (an ELN, a LIMS, a lab portal, or a custom internal tool)
can run read-only GenomeHub actions (`status`, `verify`, `region`, `blast`) on
a researcher's machine while keeping vault keys, LAN/Tailscale addresses, and
embargoed sequence data completely off your cloud servers.

## How it works

```text
Your web app (browser tab)  ──►  127.0.0.1:17444 (genomehub agent)  ──►  Lab vault (LAN/Tailscale)
  live SSE logs, results           decrypts with local researcher.key
Your backend API: stores opaque Sequence References + RunRecords, never sequence data
```

- **No OAuth app registration or cloud API keys.** Each browser origin pairs
  directly with the user's local agent after the user confirms a one-time code
  in a non-framed local approval page.
- **Typed read-only actions only.** Browsers can run `status`, `verify`,
  `region`, and `blast` (with query FASTA posted directly from the browser to
  `127.0.0.1`). Vault admin mutations (`publish`, `add-member`, `remove-member`,
  `rekey`, `seal`) stay CLI-only.
- **Zero-trust provenance.** Every finished job returns a versioned `RunRecord`
  pinned by BLAKE3 digests (no sequence bytes, no internal vault URLs, no local
  paths). Your page posts that record to your own API using the user's existing
  login session.

## 1. Create and store Sequence References

A **Sequence Reference** is an opaque string your app stores on a sample,
project, or record:

```text
genomehub:vault/<vault-id>/<assembly>@blake3:<digest>
genomehub:vault/<vault-id>@blake3:<digest>          # digest-only (hides assembly name)
genomehub:public/<assembly>@blake3:<digest>
```

Print a reference from the CLI:

```bash
# Private vault dataset (stays valid across `vault rekey` and matches after `vault publish`)
genomehub vault ref --vault antarctic-moss-2026 Sanionia_Run01

# Hide embargoed assembly names from your web app completely
genomehub vault ref --vault antarctic-moss-2026 --digest-only Sanionia_Run01

# Public genome from a locally cached manifest
genomehub ref ASM294v2
```

Researchers register where each `<vault-id>` lives locally (never in your app):

```bash
genomehub agent vault-add antarctic-moss-2026 \
  --server https://lab-nas:8444 \
  --admin-key pi.pub
```

## 2. Start the local beta agent

Build a beta binary (or download a `-beta` prerelease) and start the loopback
agent:

```bash
make build-beta
./genomehub agent
```

To unlock an encrypted `researcher.key` without keeping a plaintext passphrase
in a service unit, enroll it in the OS keychain once:

```bash
export GENOMEHUB_VAULT_PASSPHRASE="your-key-passphrase"
./genomehub agent keychain-set
```

You can also test browser loopback behavior immediately against the built-in
throwaway HTTPS page (`./genomehub agent spike-page`, then open
`https://localhost:18443`).

## 3. Connect from your frontend

Use the zero-dependency TypeScript client in
[`sdk/agent-client`](../../sdk/agent-client/README.md) (works with React,
Preact, Vue, Svelte, or plain JS, with no framework or runtime dependencies):

```ts
import {
  GenomeHubAgentClient,
  isValidReference,
  openRunURL,
} from '@genomehub/agent-client';

const agent = new GenomeHubAgentClient();

// 1. Check whether the local agent is reachable (tries 127.0.0.1, then localhost)
const probe = await agent.probe();
if (!probe.reachable) {
  // Show a button linking to probe.startUrl (`genomehub://start`)
  // or fall back to degraded copy-paste CLI commands.
}

// 2. Pair this web origin once
if (!agent.isPaired()) {
  const challenge = await agent.startPairing();
  // Display challenge.code in your UI and open challenge.approvalUrl
  // (or challenge.protocolUrl when the genomehub:// URL handler is installed)
  await agent.waitForPairing(challenge);
}

// 3. Validate a stored reference and stream a typed job over fetch() SSE
const ref = 'genomehub:vault/antarctic-moss-2026/Sanionia_Run01@blake3:...';
if (!isValidReference(ref)) throw new Error('invalid reference');

const job = await agent.blast(
  {
    refs: [ref],
    query_name: 'cold_tolerance.fa',
    query_fasta: '>probe1\nCCCCGGGGTTTT\n',
    evalue: '1e-5',
  },
  {
    scope: currentLabId, // isolates runs.jsonl replay per tenant/lab
    callbacks: {
      onLog: (line) => appendToTerminalPanel(line),
      onResult: (res) => renderHitsTable(res.tsv),
      onRunRecord: async (rec) => {
        // Persist provenance to your backend using the user's existing session
        await fetch('/api/analysis-runs', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(rec),
        });
        await agent.ackRuns(currentLabId, [rec.id]);
      },
    },
  },
);

// Users can cancel mid-run
cancelButton.onclick = () => job.cancel();

const outcome = await job.done;
if (outcome.runRecord) {
  // Optional handoff back to the user's local terminal
  openInTerminalLink.href = openRunURL(outcome.runRecord.id);
}
```

### Replaying runs if a tab closes mid-job

Every finished job (other than `status`) is written to the user's local
`~/.genomehub/agent/runs.jsonl` tagged with `(origin, scope)`. On page load,
replay anything your backend hasn't saved yet:

```ts
await agent.syncUnackedRuns(currentLabId, async (rec) => {
  await fetch('/api/analysis-runs', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(rec),
  });
});
```

## 4. Handle common local states

Inspect `agent.status()` and `outcome.errorCode` to guide bench users without
exposing raw errors:

| State / `errorCode` | Meaning | Suggested UI |
| --- | --- | --- |
| `probe.reachable === false` | Agent not running or browser blocked loopback | Offer `genomehub://start` link + degraded copy-paste command (`genomehub verify --ref ...`) |
| `locked` | Researcher's key is encrypted and not unlocked | Prompt user to enroll in keychain (`genomehub agent keychain-set`) or unlock locally |
| `vault_not_configured` | `<vault-id>` missing from `~/.genomehub/vaults.json` | Show `genomehub agent vault-add <vault-id> --server <url>` setup instructions |
| `origin_not_paired` / `unauthorized` | Token revoked (`genomehub agent pairs revoke`) or cleared | Clear local token (`agent.clearToken()`) and re-run pairing |

## 5. Raw HTTP & SSE wire contract

If you prefer calling the agent without the TypeScript client, all endpoints
listen strictly on `127.0.0.1:17444` (or `localhost:17444`), validate the
`Host` header against DNS rebinding, and send `Access-Control-Allow-Private-Network: true`
for Chrome's Private Network Access preflight. Never pass bearer tokens in query
strings: use `Authorization: Bearer <token>` and consume SSE via `fetch()`
(`ReadableStream`) instead of `EventSource`.

| Method & Path | Auth | Purpose |
| --- | --- | --- |
| `GET /healthz` | Public | Reachability & API version probe |
| `POST /v1/pair/start` | Origin | Start a 5-minute pairing challenge (`{ "code": "XXXX-XXXX" }`) |
| `GET /pair/approve?id=...` | Loopback browser | Non-framed approval page (`X-Frame-Options: DENY`, `frame-ancestors 'none'`) |
| `POST /v1/pair/exchange` | Origin | Poll (`202 pending`) until approved (`200` with bearer token) |
| `GET /v1/status` | Bearer + Origin | Key lock state, configured vaults, active job count |
| `POST /v1/jobs` | Bearer + Origin | Start a typed action (`status`, `verify`, `region`, `blast`) |
| `GET /v1/jobs/{id}/events` | Bearer + Origin | SSE stream (`log`, `result`, `error`, `run_record`, `done`) |
| `DELETE /v1/jobs/{id}` | Bearer + Origin | Cancel a queued or running job |
| `GET /v1/runs?scope=...&unacked=true` | Bearer + Origin | Fetch unacknowledged `RunRecord`s for `(origin, scope)` |
| `POST /v1/runs/ack` | Bearer + Origin | Acknowledge saved run IDs (`{ "scope": "...", "ids": [...] }`) |

The Sequence Reference format and `RunRecord` (`version: 1`) JSON schema are
pinned by shared golden fixtures in
[`sdk/agent-client/test/golden.json`](../../sdk/agent-client/test/golden.json)
(verified by both Go and TypeScript tests).

## Security note for integrators

Decrypted sequence returned by `region` or `blast` lives in the browser tab's
memory, where installed browser extensions can read it. Pair only HTTPS origins
you trust, keep vault administration on the CLI, and see [Lab vaults](lab-vaults.md)
for the underlying vault threat model.
