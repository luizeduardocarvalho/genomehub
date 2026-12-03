// GenomeHub tracker on Cloudflare: the same HTTP API as `genomehub tracker`
// (internal/tracker/tracker.go), served by a Worker in front of one Durable
// Object that holds the registry.
//
// The Worker does everything stateless (parsing, size limits, address checks,
// ed25519 verification, spot-checking that a node serves what it announces)
// so the single-threaded Durable Object only updates and queries the index.

import { DurableObject } from 'cloudflare:workers';
import { Registry, type Announce, type BatchPeers, type NodeView } from './registry';
import { BloomFilter, HttpError, isValidHash, MAX_BATCH_HASHES, validateAddress, verifyRequest, type AnnounceRequest } from './protocol';

export interface Env {
  REGISTRY: DurableObjectNamespace<TrackerRegistry>;
  /** "true": reject unsigned announce/heartbeat/leave (Go: --require-identity). */
  REQUIRE_IDENTITY?: string;
  /** "true": probe a sample of announced segments at the node (Go: --verify-announce). */
  VERIFY_ANNOUNCE?: string;
  /** Seconds without an announce/heartbeat before a node is offline (Go: --timeout). */
  NODE_TIMEOUT_SECONDS?: string;
}

const MAX_ANNOUNCE_BODY = 16 << 20; // hundreds of thousands of hashes
const MAX_SMALL_BODY = 64 << 10; // heartbeat / leave
const MAX_BATCH_BODY = 2 << 20; // MAX_BATCH_HASHES hex hashes plus JSON
const VERIFY_SAMPLE = 3;
const PROBE_TIMEOUT_MS = 3000;

// ── Durable Object: the registry ──────────────────────────────────────────

export class TrackerRegistry extends DurableObject<Env> {
  private registry: Registry;

  constructor(ctx: DurableObjectState, env: Env) {
    super(ctx, env);
    const seconds = Number(env.NODE_TIMEOUT_SECONDS ?? '90');
    this.registry = new Registry((Number.isFinite(seconds) && seconds > 0 ? seconds : 90) * 1000);
  }

  announce(a: Announce): void {
    this.registry.announce(a, Date.now());
  }
  heartbeat(nodeId: string): boolean {
    return this.registry.heartbeat(nodeId, Date.now());
  }
  leave(nodeId: string): void {
    this.registry.leave(nodeId);
  }
  peers(hash: string): string[] {
    return this.registry.peers(hash, Date.now());
  }
  peersMany(hashes: string[]): BatchPeers {
    return this.registry.peersMany(hashes, Date.now());
  }
  nodes(): NodeView[] {
    this.registry.sweep(Date.now());
    return this.registry.nodeViews(Date.now());
  }
  metrics(): string {
    return this.registry.metrics(Date.now());
  }
}

// ── Worker: the HTTP API ──────────────────────────────────────────────────

const CORS = { 'Access-Control-Allow-Origin': '*', 'Access-Control-Allow-Methods': 'GET, HEAD, OPTIONS', 'Access-Control-Allow-Headers': '*' };

function text(status: number, body: string, extra: Record<string, string> = {}): Response {
  return new Response(body, { status, headers: { 'Content-Type': 'text/plain; charset=utf-8', 'X-Content-Type-Options': 'nosniff', ...extra } });
}

function json(value: unknown, extra: Record<string, string> = {}): Response {
  return new Response(JSON.stringify(value) + '\n', { headers: { 'Content-Type': 'application/json', ...extra } });
}

/** Read a JSON body of at most `limit` bytes; malformed input is a 400 with `what`. */
async function readJSON<T>(req: Request, limit: number, what: string): Promise<T> {
  const declared = Number(req.headers.get('Content-Length') ?? '0');
  if (declared > limit) throw new HttpError(413, 'http: request body too large');
  if (!req.body) throw new HttpError(400, what);
  const reader = req.body.getReader();
  const chunks: Uint8Array[] = [];
  let size = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    size += value.byteLength;
    if (size > limit) {
      await reader.cancel();
      throw new HttpError(413, 'http: request body too large');
    }
    chunks.push(value);
  }
  const buf = new Uint8Array(size);
  let off = 0;
  for (const c of chunks) {
    buf.set(c, off);
    off += c.byteLength;
  }
  try {
    const v = JSON.parse(new TextDecoder().decode(buf));
    if (!v || typeof v !== 'object' || Array.isArray(v)) throw new Error();
    return v as T;
  } catch {
    throw new HttpError(400, what);
  }
}

const str = (v: unknown): string => (typeof v === 'string' ? v : '');

/** Probe a random sample of announced hashes at the node (Go: verifyHeld). */
async function verifyHeld(address: string, hashes: string[]): Promise<void> {
  const sample = [...hashes];
  for (let i = sample.length - 1; i > 0; i--) {
    const j = Math.floor(Math.random() * (i + 1));
    [sample[i], sample[j]] = [sample[j], sample[i]];
  }
  const base = address.replace(/\/+$/, '');
  await Promise.all(
    sample.slice(0, VERIFY_SAMPLE).map(async h => {
      const bare = h.startsWith('blake3:') ? h.slice(7) : h;
      let status: number;
      try {
        const res = await fetch(`${base}/segments/${bare}`, { method: 'HEAD', redirect: 'manual', signal: AbortSignal.timeout(PROBE_TIMEOUT_MS) });
        status = res.status;
      } catch {
        throw new HttpError(422, `probe ${h} failed`);
      }
      if (status !== 200) throw new HttpError(422, `node does not serve announced segment ${h} (status ${status})`);
    }),
  );
}

async function handleAnnounce(req: Request, env: Env, registry: DurableObjectStub<TrackerRegistry>): Promise<Response> {
  const a = await readJSON<AnnounceRequest>(req, MAX_ANNOUNCE_BODY, 'bad announce');
  if (!str(a.node_id) || !str(a.address)) throw new HttpError(400, 'bad announce');
  const hashes = a.hashes ?? [];
  if (!Array.isArray(hashes) || !hashes.every(isValidHash)) throw new HttpError(400, 'bad announce: invalid hash');
  const addrErr = validateAddress(a.address);
  if (addrErr) throw new HttpError(400, `invalid announce address: ${addrErr}`);
  const bloom = a.bloom ? BloomFilter.decode(a.bloom) : undefined;
  await verifyRequest('announce', a, env.REQUIRE_IDENTITY === 'true', Math.floor(Date.now() / 1000));
  if (env.VERIFY_ANNOUNCE === 'true' && hashes.length > 0) await verifyHeld(a.address, hashes);
  await registry.announce({
    nodeId: a.node_id,
    address: a.address,
    kind: str(a.kind),
    hashes,
    bloom: bloom && { m: bloom.m, k: bloom.k, bits: bloom.bits, count: bloom.count },
  });
  return new Response(null, { status: 204 });
}

async function handleSmall(op: 'heartbeat' | 'leave', req: Request, env: Env, registry: DurableObjectStub<TrackerRegistry>): Promise<Response> {
  const a = await readJSON<AnnounceRequest>(req, MAX_SMALL_BODY, `bad ${op}`);
  if (!str(a.node_id)) throw new HttpError(400, `bad ${op}`);
  if (a.hashes !== undefined && (!Array.isArray(a.hashes) || !a.hashes.every(h => typeof h === 'string'))) throw new HttpError(400, `bad ${op}`);
  await verifyRequest(op, a, env.REQUIRE_IDENTITY === 'true', Math.floor(Date.now() / 1000));
  if (op === 'heartbeat') {
    if (!(await registry.heartbeat(a.node_id))) throw new HttpError(404, 'unknown node, re-announce');
  } else {
    await registry.leave(a.node_id);
  }
  return new Response(null, { status: 204 });
}

async function handleBatch(req: Request, registry: DurableObjectStub<TrackerRegistry>): Promise<Response> {
  const b = await readJSON<{ hashes?: unknown }>(req, MAX_BATCH_BODY, 'bad peers request');
  if (!Array.isArray(b.hashes)) throw new HttpError(400, 'bad peers request');
  if (b.hashes.length > MAX_BATCH_HASHES) throw new HttpError(413, `too many hashes (max ${MAX_BATCH_HASHES} per request)`);
  for (const h of b.hashes) if (!isValidHash(h)) throw new HttpError(400, `invalid hash ${JSON.stringify(h)}`);
  return json(await registry.peersMany(b.hashes as string[]));
}

type Route = { method: string; match: (path: string) => Record<string, string> | undefined; handle: (req: Request, env: Env, params: Record<string, string>) => Promise<Response> | Response };

function registryStub(env: Env): DurableObjectStub<TrackerRegistry> {
  return env.REGISTRY.get(env.REGISTRY.idFromName('global'));
}

const exact = (p: string) => (path: string) => (path === p ? {} : undefined);

const routes: Route[] = [
  { method: 'GET', match: exact('/healthz'), handle: () => text(200, 'ok\n') },
  { method: 'GET', match: exact('/metrics'), handle: async (_r, env) => text(200, await registryStub(env).metrics(), { 'Content-Type': 'text/plain; version=0.0.4; charset=utf-8' }) },
  { method: 'POST', match: exact('/announce'), handle: (r, env) => handleAnnounce(r, env, registryStub(env)) },
  { method: 'POST', match: exact('/heartbeat'), handle: (r, env) => handleSmall('heartbeat', r, env, registryStub(env)) },
  { method: 'POST', match: exact('/leave'), handle: (r, env) => handleSmall('leave', r, env, registryStub(env)) },
  { method: 'POST', match: exact('/peers'), handle: (r, env) => handleBatch(r, registryStub(env)) },
  {
    method: 'GET',
    match: path => {
      const m = path.match(/^\/peers\/([^/]+)$/);
      return m ? { hash: decodeURIComponent(m[1]) } : undefined;
    },
    handle: async (_r, env, p) => json({ peers: await registryStub(env).peers(p.hash) }),
  },
  { method: 'GET', match: exact('/nodes'), handle: async (_r, env) => json(await registryStub(env).nodes()) },
];

export async function handle(req: Request, env: Env): Promise<Response> {
  const path = new URL(req.url).pathname;
  const readOnly = req.method === 'GET' || req.method === 'HEAD' || req.method === 'OPTIONS';
  const withCors = (res: Response): Response => {
    if (!readOnly) return res;
    const out = new Response(res.body, res);
    for (const [k, v] of Object.entries(CORS)) out.headers.set(k, v);
    return out;
  };
  if (req.method === 'OPTIONS') return withCors(new Response(null, { status: 204 }));

  const method = req.method === 'HEAD' ? 'GET' : req.method;
  const matching = routes.map(r => ({ r, params: r.match(path) })).filter(x => x.params);
  if (!matching.length) return withCors(text(404, '404 page not found\n'));
  const hit = matching.find(x => x.r.method === method);
  if (!hit) return withCors(text(405, 'Method Not Allowed\n', { Allow: [...new Set(matching.map(x => x.r.method))].join(', ') }));
  try {
    const res = await hit.r.handle(req, env, hit.params!);
    return withCors(req.method === 'HEAD' ? new Response(null, res) : res);
  } catch (e) {
    if (e instanceof HttpError) return withCors(text(e.status, e.message + '\n'));
    console.error('tracker error', e);
    return withCors(text(500, 'internal error\n'));
  }
}

export default { fetch: handle } satisfies ExportedHandler<Env>;
