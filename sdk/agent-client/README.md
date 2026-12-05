# `@genomehub/agent-client` (Beta)

Zero-dependency TypeScript/JavaScript browser client for talking to a user's local `genomehub agent` over loopback (`127.0.0.1:17444`, [ADR 0008](../../docs/adr/0008-labflux-integration-local-agent.md)).

- **Zero runtime dependencies** — uses standard browser `fetch()`, `ReadableStream`, and `crypto.getRandomValues()`.
- **App-agnostic** — works in React, Preact, Vue, Svelte, vanilla JS, or any web app (ELNs, LIMS, lab portals).
- **Contract-tested** — reference parsing and `RunRecord` (`version: 1`) shapes are pinned against [`test/golden.json`](test/golden.json) shared with Go (`internal/seqref`).

## Quick example

```ts
import { GenomeHubAgentClient, parseReference } from './src/index.ts';

const agent = new GenomeHubAgentClient();

// 1. Probe local agent (tries 127.0.0.1 then localhost)
const probe = await agent.probe();
if (!probe.reachable) {
  // Show a link to probe.startUrl (`genomehub://start`) or degraded mode
}

// 2. Pair once per browser origin
if (!agent.isPaired()) {
  const challenge = await agent.startPairing();
  // Show challenge.code and open challenge.approvalUrl (or challenge.protocolUrl)
  await agent.waitForPairing(challenge);
}

// 3. Stream a typed action (`verify`, `region`, `blast`, `status`)
const ref = 'genomehub:vault/moss-2026/Bryum_v1@blake3:...';
parseReference(ref); // validate before storing

const job = await agent.verify(ref, {
  scope: 'lab-moss-2026',
  callbacks: {
    onLog: (line) => console.log(line),
    onRunRecord: async (rec) => {
      await fetch('/api/runs', { method: 'POST', body: JSON.stringify(rec) });
      await agent.ackRuns('lab-moss-2026', [rec.id]);
    },
  },
});
const outcome = await job.done;
```

## Tests

Requires Node 24+ (zero `npm install` needed):

```bash
npm test
```

See the full walkthrough in [`docs/guides/web-integration.md`](../../docs/guides/web-integration.md).
