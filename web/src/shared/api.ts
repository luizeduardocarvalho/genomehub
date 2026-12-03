import { DATA_BASE, TRACKER } from './config';
import { LINEAGE_RANKS } from './types';
import type { ClientCompat, GenomeSummary, Lineage, NodeStatus, NodeView, RegistryEntry, SequenceSummary } from './types';

export class HttpError extends Error {
  constructor(public readonly status: number, url: string) {
    super(`${url} returned HTTP ${status}`);
    this.name = 'HttpError';
  }
}

/** GET a JSON document with a timeout; aborts early if `signal` fires. */
export async function fetchJSON(url: string, { signal, timeoutMs = 15000 }: { signal?: AbortSignal; timeoutMs?: number } = {}): Promise<unknown> {
  const ctrl = new AbortController();
  const timer = setTimeout(() => ctrl.abort(new DOMException('timed out', 'TimeoutError')), timeoutMs);
  const onAbort = () => ctrl.abort(signal?.reason);
  signal?.addEventListener('abort', onAbort, { once: true });
  try {
    const res = await fetch(url, { signal: ctrl.signal, headers: { Accept: 'application/json' } });
    if (!res.ok) throw new HttpError(res.status, url);
    return await res.json();
  } finally {
    clearTimeout(timer);
    signal?.removeEventListener('abort', onAbort);
  }
}

// ── Defensive decoding ──────────────────────────────────────────────────
// Everything below treats network JSON as untrusted: wrong types are dropped
// rather than rendered, so a malformed or hostile registry cannot break pages.

const str = (v: unknown): string | undefined => (typeof v === 'string' && v.trim() !== '' ? v : undefined);
const num = (v: unknown): number | undefined => (typeof v === 'number' && Number.isFinite(v) && v >= 0 ? v : undefined);
/** An absolute http(s) URL, or undefined: registry data must never yield javascript: links. */
export function safeUrl(v: unknown): string | undefined {
  const s = str(v);
  if (!s) return undefined;
  try {
    const u = new URL(s);
    return u.protocol === 'https:' || u.protocol === 'http:' ? u.href : undefined;
  } catch {
    return undefined;
  }
}
const obj = (v: unknown): Record<string, unknown> | undefined =>
  v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : undefined;

function decodeLineage(v: unknown): Lineage | undefined {
  const o = obj(v);
  if (!o) return undefined;
  const out: Lineage = {};
  for (const rank of LINEAGE_RANKS) {
    const name = str(o[rank]);
    if (name) out[rank] = name;
  }
  return Object.keys(out).length ? out : undefined;
}

export function decodeEntry(v: unknown): RegistryEntry | undefined {
  const o = obj(v);
  const assembly = str(o?.assembly);
  if (!o || !assembly) return undefined;
  const created = str(o.created_at);
  return {
    assembly,
    organism: str(o.organism),
    accession: str(o.accession),
    taxonomy_id: num(o.taxonomy_id) || undefined,
    source: str(o.source),
    license: str(o.license),
    annotation_url: safeUrl(o.annotation_url),
    assembly_level: str(o.assembly_level),
    lineage: decodeLineage(o.lineage),
    version: num(o.version) || 1,
    segments: num(o.segments) ?? 0,
    bases: num(o.bases) ?? 0,
    chromosomes: num(o.chromosomes),
    created_at: created && !Number.isNaN(Date.parse(created)) ? created : undefined,
    signed: o.signed === true,
    kind: o.kind === 'delta' ? 'delta' : 'manifest',
  };
}

export function decodeRegistry(v: unknown): RegistryEntry[] {
  if (!Array.isArray(v)) return [];
  const seen = new Set<string>();
  const out: RegistryEntry[] = [];
  for (const raw of v) {
    const e = decodeEntry(raw);
    if (e && !seen.has(e.assembly)) {
      seen.add(e.assembly);
      out.push(e);
    }
  }
  return out;
}

export function decodeSummary(v: unknown): GenomeSummary | undefined {
  const entry = decodeEntry(v);
  const o = obj(v);
  if (!entry || !o) return undefined;
  const sequences: SequenceSummary[] = [];
  if (Array.isArray(o.sequences)) {
    for (const s of o.sequences) {
      const so = obj(s);
      const name = str(so?.name);
      const length = num(so?.length);
      if (name && length !== undefined) sequences.push({ name, length, segments: num(so?.segments) ?? 0 });
    }
  }
  const ch = obj(o.chunking);
  return {
    ...entry,
    notes: str(o.notes),
    segments_root: str(o.segments_root),
    chunking: ch ? { algorithm: str(ch.algorithm) ?? '', min_size: num(ch.min_size) ?? 0, max_size: num(ch.max_size) ?? 0 } : undefined,
    sequences,
  };
}

export function decodeNodes(v: unknown): NodeView[] {
  // An older tracker encodes an empty node list as `null`.
  if (!Array.isArray(v)) return [];
  const out: NodeView[] = [];
  for (const raw of v) {
    const o = obj(raw);
    const id = str(o?.node_id);
    if (!o || !id) continue;
    out.push({
      node_id: id,
      address: str(o.address) ?? '',
      kind: str(o.kind),
      held: num(o.held) ?? 0,
      age_seconds: num(o.age_seconds) ?? 0,
      online: o.online === true,
    });
  }
  return out;
}

export function decodeStatus(v: unknown): NodeStatus | undefined {
  const o = obj(v);
  if (!o) return undefined;
  const seeding = Array.isArray(o.seeding)
    ? o.seeding.flatMap(s => {
        const so = obj(s);
        const assembly = str(so?.assembly);
        return so && assembly ? [{ assembly, organism: str(so.organism), have: num(so.have) ?? 0, total: num(so.total) ?? 0 }] : [];
      })
    : null;
  return {
    uptime_seconds: num(o.uptime_seconds) ?? 0,
    segments_held: num(o.segments_held) ?? 0,
    manifests: Array.isArray(o.manifests) ? o.manifests.filter((m): m is string => typeof m === 'string') : null,
    requests: num(o.requests) ?? 0,
    bytes_served: num(o.bytes_served) ?? 0,
    req_per_sec: num(o.req_per_sec) ?? 0,
    bytes_per_sec: num(o.bytes_per_sec) ?? 0,
    seeding,
  };
}

/** client.json → the minimum CLI version, or undefined when absent or malformed. */
export function decodeClientCompat(v: unknown): ClientCompat | undefined {
  const o = obj(v);
  const min = str(o?.min_version)?.trim().replace(/^v/, '');
  if (!min || !/^\d+\.\d+\.\d+$/.test(min)) return undefined;
  const message = str(o?.message)?.trim();
  return message ? { minVersion: min, message } : { minVersion: min };
}

// ── Endpoints ───────────────────────────────────────────────────────────

export const registryUrl = () => `${DATA_BASE}/registry.json`;
export const summaryUrl = (assembly: string) => `${DATA_BASE}/genomes/${encodeURIComponent(assembly)}/summary.json`;

export const loadRegistry = async (signal?: AbortSignal) => decodeRegistry(await fetchJSON(registryUrl(), { signal }));
/** The mirror's client requirement; any failure means "none published". */
export async function loadClientCompat(signal?: AbortSignal): Promise<ClientCompat | undefined> {
  try {
    return decodeClientCompat(await fetchJSON(`${DATA_BASE}/client.json`, { signal }));
  } catch {
    return undefined;
  }
}

export const loadNodes = async (signal?: AbortSignal) => decodeNodes(await fetchJSON(`${TRACKER}/nodes`, { signal }));

/** Fetch a genome's summary; resolves undefined when the mirror has not published one yet. */
export async function loadSummary(assembly: string, signal?: AbortSignal): Promise<GenomeSummary | undefined> {
  try {
    return decodeSummary(await fetchJSON(summaryUrl(assembly), { signal }));
  } catch (e) {
    if (e instanceof HttpError && e.status === 404) return undefined;
    throw e;
  }
}

/**
 * Whether a browser on this page can query a node directly. A page served over
 * HTTPS cannot fetch plain-HTTP nodes (mixed content), so only HTTPS nodes are
 * reachable from production; localhost development may use HTTP.
 */
export function nodeStatusUrl(address: string, pageProtocol = globalThis.location?.protocol ?? 'https:'): string | undefined {
  let u: URL;
  try {
    u = new URL(address);
  } catch {
    return undefined;
  }
  if (u.protocol !== 'https:' && !(u.protocol === 'http:' && pageProtocol === 'http:')) return undefined;
  if (u.username || u.password) return undefined;
  return `${u.origin}${u.pathname.replace(/\/+$/, '')}/status`;
}

export async function loadNodeStatus(address: string, signal?: AbortSignal): Promise<NodeStatus | undefined> {
  const url = nodeStatusUrl(address);
  if (!url) return undefined;
  return decodeStatus(await fetchJSON(url, { signal, timeoutMs: 8000 }));
}
