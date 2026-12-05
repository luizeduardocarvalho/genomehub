import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import {
  AgentError,
  GenomeHubAgentClient,
  RUN_RECORD_VERSION,
  formatReference,
  isValidReference,
  openRunURL,
  pairAgentURL,
  parseReference,
  startAgentURL,
  toDigestOnly,
  type RunRecord,
  type SequenceReference,
} from '../src/index.ts';

interface GoldenContract {
  contract_version: number;
  valid_refs: Array<{
    raw: string;
    parsed: SequenceReference;
    canonical: string;
    digest_only: string;
  }>;
  invalid_refs: string[];
  digest_vectors: Array<{
    name: string;
    vault_id: string;
    assembly: string;
    digest: string;
    vault_ref: string;
    digest_only_ref: string;
    public_ref: string;
  }>;
  run_records: RunRecord[];
}

const golden: GoldenContract = JSON.parse(
  readFileSync(new URL('./golden.json', import.meta.url), 'utf8'),
);

test('golden contract: parseReference, formatReference, and toDigestOnly match Go', () => {
  assert.equal(golden.contract_version, RUN_RECORD_VERSION);

  for (const tc of golden.valid_refs) {
    assert.equal(isValidReference(tc.raw), true, `expected valid: ${tc.raw}`);
    const parsed = parseReference(tc.raw);
    assert.deepEqual(parsed, tc.parsed);
    assert.equal(formatReference(parsed), tc.canonical);
    assert.equal(formatReference(toDigestOnly(parsed)), tc.digest_only);
  }

  for (const bad of golden.invalid_refs) {
    assert.equal(isValidReference(bad), false, `expected invalid: ${bad}`);
    assert.throws(() => parseReference(bad));
  }

  for (const vec of golden.digest_vectors) {
    const vr = parseReference(vec.vault_ref);
    const dr = parseReference(vec.digest_only_ref);
    const pr = parseReference(vec.public_ref);
    assert.equal(vr.digest, vec.digest);
    assert.equal(dr.digest, vec.digest);
    assert.equal(pr.digest, vec.digest);
    assert.equal(dr.assembly, undefined);
  }
});

test('golden contract: RunRecord schema invariants', () => {
  assert.ok(golden.run_records.length >= 3);
  for (const rec of golden.run_records) {
    assert.equal(rec.version, RUN_RECORD_VERSION);
    assert.ok(rec.id.startsWith('run_'));
    assert.ok(Array.isArray(rec.inputs));
    assert.ok(Array.isArray(rec.outputs));
    assert.equal(typeof rec.command, 'string');
    assert.ok(rec.command.includes('--ref genomehub:'));
    for (const inp of rec.inputs) {
      if (inp.ref) {
        assert.equal(isValidReference(inp.ref), true);
      }
    }
  }
});

function sseResponse(chunks: string[]): Response {
  const enc = new TextEncoder();
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      for (const c of chunks) {
        controller.enqueue(enc.encode(c));
      }
      controller.close();
    },
  });
  return new Response(stream, {
    status: 200,
    headers: { 'Content-Type': 'text/event-stream; charset=utf-8' },
  });
}

test('GenomeHubAgentClient: probe fallback, pairing, SSE streaming, cancel, and run sync', async () => {
  const calls: Array<{ url: string; method: string; auth: string | null }> = [];
  let exchangePolls = 0;
  let cancelledId = '';
  let ackedPayload: { scope: string; ids: string[] } | null = null;
  const sampleRecord = golden.run_records[0]!;

  const mockFetch: typeof globalThis.fetch = async (input, init) => {
    const url = typeof input === 'string' ? input : input.toString();
    const method = init?.method ?? 'GET';
    const headers = new Headers(init?.headers);
    calls.push({ url, method, auth: headers.get('Authorization') });

    // Simulate 127.0.0.1 failing (e.g. Safari quirk) and localhost succeeding.
    if (url === 'http://127.0.0.1:17444/healthz') {
      throw new TypeError('Load failed');
    }
    if (url === 'http://localhost:17444/healthz') {
      return Response.json({ status: 'ok', agent_api: 1, version: '0.8.0-beta.1' });
    }

    if (url === 'http://localhost:17444/v1/pair/start' && method === 'POST') {
      const body = JSON.parse(String(init?.body)) as { code: string };
      return Response.json(
        {
          pair_id: 'pair-abc',
          origin: 'https://labflux.example',
          status: 'pending',
          expires_at: '2026-12-05T02:00:00Z',
          approval_url: 'http://localhost:17444/pair/approve?id=pair-abc',
          code_echo_unused: body.code,
        },
        { status: 201 },
      );
    }

    if (url === 'http://localhost:17444/v1/pair/exchange' && method === 'POST') {
      exchangePolls++;
      if (exchangePolls === 1) {
        return Response.json({ status: 'pending' }, { status: 202 });
      }
      return Response.json({
        status: 'approved',
        pair_id: 'pair-abc',
        origin: 'https://labflux.example',
        token: 'gha_test_bearer_token',
      });
    }

    if (headers.get('Authorization') !== 'Bearer gha_test_bearer_token') {
      return Response.json({ code: 'unauthorized', error: 'bad token' }, { status: 401 });
    }

    if (url === 'http://localhost:17444/v1/status' && method === 'GET') {
      return Response.json({
        agent_api: 1,
        version: '0.8.0-beta.1',
        origin: 'https://labflux.example',
        key_state: 'unlocked',
        configured_vaults: ['antarctic-moss-2026'],
        active_jobs: 0,
      });
    }

    if (url === 'http://localhost:17444/v1/jobs' && method === 'POST') {
      return Response.json(
        {
          id: sampleRecord.id,
          action: 'verify',
          state: 'queued',
          started_at: sampleRecord.started_at,
          exit_code: 0,
        },
        { status: 202 },
      );
    }

    if (url === `http://localhost:17444/v1/jobs/${sampleRecord.id}/events` && method === 'GET') {
      // Split an SSE frame across chunks to verify incremental framing.
      return sseResponse([
        'id: 1\nevent: log\ndata: {"line":"verifying ',
        'streams..."}\n\n',
        `id: 2\nevent: result\ndata: {"verified":true,"ref":"${sampleRecord.inputs[0]!.ref}","digest":"blake3:${golden.digest_vectors[0]!.digest}","segments":2}\n\n`,
        `id: 3\nevent: run_record\ndata: ${JSON.stringify(sampleRecord)}\n\n`,
        'id: 4\nevent: done\ndata: {"state":"done","exit_code":0,"error_code":"","error":""}\n\n',
      ]);
    }

    if (url === `http://localhost:17444/v1/jobs/${sampleRecord.id}` && method === 'DELETE') {
      cancelledId = sampleRecord.id;
      return Response.json({
        id: sampleRecord.id,
        action: 'verify',
        state: 'cancelled',
        started_at: sampleRecord.started_at,
        exit_code: 130,
      });
    }

    if (url === 'http://localhost:17444/v1/runs?scope=lab-1&unacked=true' && method === 'GET') {
      return Response.json({ origin: 'https://labflux.example', scope: 'lab-1', runs: [sampleRecord] });
    }

    if (url === 'http://localhost:17444/v1/runs/ack' && method === 'POST') {
      ackedPayload = JSON.parse(String(init?.body)) as { scope: string; ids: string[] };
      return Response.json({ acknowledged: ackedPayload.ids.length });
    }

    return Response.json({ code: 'error', error: `unhandled ${method} ${url}` }, { status: 404 });
  };

  const client = new GenomeHubAgentClient({
    origin: 'https://labflux.example',
    fetch: mockFetch,
  });

  // 1. Probe falls back from 127.0.0.1 -> localhost.
  const probe = await client.probe();
  assert.equal(probe.reachable, true);
  assert.equal(probe.baseUrl, 'http://localhost:17444');
  assert.equal(probe.startUrl, startAgentURL());
  assert.equal(client.getBaseUrl(), 'http://localhost:17444');

  // 2. Pair + poll exchange (202 -> 200).
  const challenge = await client.startPairing('MOSS-1234');
  assert.equal(challenge.pairId, 'pair-abc');
  assert.equal(challenge.protocolUrl, pairAgentURL('https://labflux.example', 'MOSS-1234'));
  const paired = await client.waitForPairing(challenge, { pollIntervalMs: 5 });
  assert.equal(paired.token, 'gha_test_bearer_token');
  assert.equal(client.isPaired(), true);

  // 3. Status check.
  const status = await client.status();
  assert.equal(status.key_state, 'unlocked');
  assert.deepEqual(status.configured_vaults, ['antarctic-moss-2026']);

  // 4. Verify job with chunked SSE streaming + cancel helper.
  const logs: string[] = [];
  let streamedRecord: RunRecord | undefined;
  const handle = await client.verify(sampleRecord.inputs[0]!.ref!, {
    scope: 'lab-1',
    callbacks: {
      onLog: (l) => logs.push(l),
      onRunRecord: (r) => {
        streamedRecord = r;
      },
    },
  });
  const outcome = await handle.done;
  assert.equal(outcome.state, 'done');
  assert.equal(outcome.exitCode, 0);
  assert.deepEqual(logs, ['verifying streams...']);
  assert.equal(outcome.result?.verified, true);
  assert.equal(streamedRecord?.id, sampleRecord.id);

  await handle.cancel();
  assert.equal(cancelledId, sampleRecord.id);

  // 5. syncUnackedRuns persists then acks.
  const persisted: string[] = [];
  const synced = await client.syncUnackedRuns('lab-1', (r) => {
    persisted.push(r.id);
  });
  assert.equal(synced.length, 1);
  assert.deepEqual(persisted, [sampleRecord.id]);
  assert.deepEqual(ackedPayload, { scope: 'lab-1', ids: [sampleRecord.id] });
  assert.equal(openRunURL(sampleRecord.id), `genomehub://open?run=${encodeURIComponent(sampleRecord.id)}`);
});

test('GenomeHubAgentClient surfaces structured AgentError codes from SSE and HTTP', async () => {
  const mockFetch: typeof globalThis.fetch = async (input) => {
    const url = typeof input === 'string' ? input : input.toString();
    if (url.endsWith('/v1/jobs')) {
      return Response.json({ id: 'run_locked', action: 'verify', state: 'queued', started_at: '', exit_code: 0 }, { status: 202 });
    }
    if (url.endsWith('/v1/jobs/run_locked/events')) {
      return sseResponse([
        'id: 1\nevent: error\ndata: {"code":"locked","message":"researcher identity is locked"}\n\n',
        'id: 2\nevent: done\ndata: {"state":"failed","exit_code":1,"error_code":"locked","error":"researcher identity is locked"}\n\n',
      ]);
    }
    return Response.json({ code: 'vault_not_configured', error: 'vault missing' }, { status: 400 });
  };

  const client = new GenomeHubAgentClient({ fetch: mockFetch });
  client.setToken('gha_tok');

  let seenErr: AgentError | undefined;
  const handle = await client.verify(golden.digest_vectors[0]!.vault_ref, {
    callbacks: { onError: (e) => (seenErr = e) },
  });
  const outcome = await handle.done;
  assert.equal(outcome.state, 'failed');
  assert.equal(outcome.errorCode, 'locked');
  assert.equal(seenErr?.code, 'locked');
});
