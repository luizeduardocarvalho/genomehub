// Wire protocol shared with the Go tracker (internal/tracker): request shapes,
// validation, the signed-announce digest and canonical message, and the Bloom
// filter. test/golden.json, written by the Go test TestWorkerGolden, pins every
// byte of this to the Go implementation.

import { blake3 } from '@noble/hashes/blake3.js';

/** How far a signed request's timestamp may be from now (Go: announceSkew). */
export const ANNOUNCE_SKEW_SECONDS = 5 * 60;
/** Bloom filter bounds (Go: MaxBloomBits, MaxBloomK). */
export const MAX_BLOOM_BITS = 32 * 1024 * 1024;
export const MAX_BLOOM_K = 16;
/** Hashes per POST /peers (Go: MaxBatchHashes). */
export const MAX_BATCH_HASHES = 10_000;

export interface BloomPayload {
  bits: string; // standard base64
  m: number;
  k: number;
  count?: number;
}

/** POST /announce, /heartbeat and /leave bodies (Go: announceReq). */
export interface AnnounceRequest {
  node_id: string;
  address: string;
  kind?: string;
  hashes?: string[];
  bloom?: BloomPayload;
  ts?: number;
  sig?: string;
}

export class HttpError extends Error {
  constructor(
    readonly status: number,
    message: string,
  ) {
    super(message);
  }
}

const enc = new TextEncoder();

export function toHex(b: Uint8Array): string {
  let s = '';
  for (const x of b) s += x.toString(16).padStart(2, '0');
  return s;
}

export function fromHex(s: string): Uint8Array | undefined {
  if (s.length % 2 !== 0 || !/^[0-9a-fA-F]*$/.test(s)) return undefined;
  const out = new Uint8Array(s.length / 2);
  for (let i = 0; i < out.length; i++) out[i] = parseInt(s.slice(2 * i, 2 * i + 2), 16);
  return out;
}

/** A segment hash: hex (optionally "blake3:"-prefixed), at most 128 digits (Go: isValidHash). */
export function isValidHash(h: unknown): h is string {
  if (typeof h !== 'string') return false;
  const bare = h.startsWith('blake3:') ? h.slice(7) : h;
  return bare.length > 0 && bare.length <= 128 && /^[0-9a-fA-F]+$/.test(bare);
}

/**
 * An announced peer address must be a clean http(s) origin: no userinfo,
 * query, fragment or "..", and not a link-local, multicast or unspecified IP
 * (Go: ValidateAddress).
 */
export function validateAddress(raw: string): string | undefined {
  let u: URL;
  try {
    u = new URL(raw);
  } catch {
    return 'invalid address';
  }
  if (u.protocol !== 'http:' && u.protocol !== 'https:') return 'address scheme must be http or https';
  if (!u.hostname) return 'address missing host';
  if (u.username || u.password || /^[a-z]+:\/\/[^/]*@/i.test(raw)) return 'address must not include userinfo';
  if (u.search || u.hash || raw.includes('?') || raw.includes('#')) return 'address must not include query or fragment';
  if (raw.includes('..')) return "address path must not contain '..'";
  const host = u.hostname.replace(/^\[|\]$/g, '');
  if (isBlockedIP(host)) return `address IP ${host} is not allowed`;
  return undefined;
}

function isBlockedIP(host: string): boolean {
  const v4 = host.match(/^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/);
  if (v4) {
    const [a, b] = [Number(v4[1]), Number(v4[2])];
    return (a === 169 && b === 254) || (a >= 224 && a <= 239) || host === '0.0.0.0';
  }
  if (!host.includes(':')) return false; // a DNS name
  const h = host.toLowerCase();
  if (h === '::') return true;
  // IPv4-mapped: URL parsing normalizes ::ffff:169.254.1.1 to ::ffff:a9fe:101.
  const mapped = h.match(/^::ffff:(?:([0-9a-f]{1,4}):([0-9a-f]{1,4})|(\d+\.\d+\.\d+\.\d+))$/);
  if (mapped) {
    if (mapped[3]) return isBlockedIP(mapped[3]);
    const hi = parseInt(mapped[1], 16);
    const lo = parseInt(mapped[2], 16);
    return isBlockedIP(`${hi >> 8}.${hi & 255}.${lo >> 8}.${lo & 255}`);
  }
  return /^fe[89ab]/.test(h) || h.startsWith('ff');
}

/** blake3 over the sorted, length-prefixed hash set (Go: HashesDigest). */
export function hashesDigest(hashes: readonly string[]): string {
  const sorted = [...hashes].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
  const h = blake3.create();
  for (const x of sorted) h.update(enc.encode(`${enc.encode(x).length}:${x}\0`));
  return toHex(h.digest());
}

/** The signed content digest of an announce/leave body (Go: AnnounceDigest). */
export function announceDigest(hashes: readonly string[], bloom: BloomPayload | undefined): string {
  const hd = hashesDigest(hashes);
  if (!bloom) return hd;
  return toHex(blake3(enc.encode(`hashes:${hd}\0bloom:${bloom.m}:${bloom.k}:${bloom.count ?? 0}:${bloom.bits}`)));
}

/** The exact bytes a node signs (Go: CanonicalMessage). */
export function canonicalMessage(op: string, nodeID: string, address: string, ts: number, digest: string): Uint8Array {
  return enc.encode(`${op}\n${nodeID}\n${address}\n${ts}\n${digest}`);
}

/**
 * Authenticate a request whose node_id is the signer's ed25519 public key
 * (Go: Registry.verify). Unsigned requests pass unless identity is required.
 */
export async function verifyRequest(op: string, a: AnnounceRequest, requireIdentity: boolean, nowSeconds: number): Promise<void> {
  if (!a.sig) {
    if (requireIdentity) throw new HttpError(401, 'unsigned request rejected (tracker requires identity)');
    return;
  }
  const ts = a.ts ?? 0;
  if (Math.abs(nowSeconds - ts) > ANNOUNCE_SKEW_SECONDS) throw new HttpError(401, 'timestamp outside acceptable window');
  const sig = fromHex(a.sig);
  if (!sig) throw new HttpError(401, 'bad signature encoding');
  const pub = fromHex(a.node_id);
  if (!pub || pub.length !== 32) throw new HttpError(401, 'verify identity: invalid node public key');
  const msg = canonicalMessage(op, a.node_id, a.address ?? '', ts, announceDigest(a.hashes ?? [], a.bloom));
  let ok = false;
  try {
    const key = await crypto.subtle.importKey('raw', pub, { name: 'Ed25519' }, false, ['verify']);
    ok = sig.length === 64 && (await crypto.subtle.verify({ name: 'Ed25519' }, key, sig, msg));
  } catch {
    ok = false;
  }
  if (!ok) throw new HttpError(401, 'signature does not match node identity');
}

// ── Bloom filter (Go: bloom.go) ─────────────────────────────────────────

const U64 = (1n << 64n) - 1n;

/** Probe seeds for a hash: two little-endian uint64s of blake3(hash), second forced odd. */
export function bloomProbes(hash: string): [bigint, bigint] {
  const sum = blake3(enc.encode(hash.startsWith('blake3:') ? hash.slice(7) : hash));
  const dv = new DataView(sum.buffer, sum.byteOffset, sum.byteLength);
  return [dv.getBigUint64(0, true), dv.getBigUint64(8, true) | 1n];
}

export class BloomFilter {
  constructor(
    readonly m: number,
    readonly k: number,
    readonly bits: Uint8Array,
    readonly count: number,
  ) {}

  /** Validate and decode a wire payload (Go: DecodeBloom). */
  static decode(p: BloomPayload): BloomFilter {
    const { m, k } = p;
    const count = p.count ?? 0;
    if (!Number.isInteger(m) || m < 8 || m > MAX_BLOOM_BITS) throw new HttpError(400, `invalid bloom filter: bloom m=${m} out of range [8, ${MAX_BLOOM_BITS}]`);
    if (!Number.isInteger(k) || k < 1 || k > MAX_BLOOM_K) throw new HttpError(400, `invalid bloom filter: bloom k=${k} out of range [1, ${MAX_BLOOM_K}]`);
    if (!Number.isInteger(count) || count < 0) throw new HttpError(400, `invalid bloom filter: bloom count=${count} must be non-negative`);
    let bits: Uint8Array;
    try {
      if (typeof p.bits !== 'string' || !/^[A-Za-z0-9+/]*={0,2}$/.test(p.bits) || p.bits.length % 4 !== 0) throw new Error();
      bits = Uint8Array.from(atob(p.bits), c => c.charCodeAt(0));
    } catch {
      throw new HttpError(400, 'invalid bloom filter: decode bloom bits');
    }
    const want = Math.ceil(m / 8);
    if (bits.length !== want) throw new HttpError(400, `invalid bloom filter: bloom bits length ${bits.length} does not match m=${m} (want ${want} bytes)`);
    return new BloomFilter(m, k, bits, count);
  }

  mayContainProbes([h1, h2]: [bigint, bigint]): boolean {
    const m = BigInt(this.m);
    for (let i = 0n; i < BigInt(this.k); i++) {
      const idx = Number(((h1 + i * h2) & U64) % m);
      if ((this.bits[idx >> 3] & (1 << (idx & 7))) === 0) return false;
    }
    return true;
  }

  mayContain(hash: string): boolean {
    return this.mayContainProbes(bloomProbes(hash));
  }
}
