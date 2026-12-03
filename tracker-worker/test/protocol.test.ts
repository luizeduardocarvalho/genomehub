import { describe, expect, it } from 'vitest';
import golden from './golden.json';
import { announceDigest, BloomFilter, canonicalMessage, hashesDigest, HttpError, isValidHash, toHex, validateAddress, verifyRequest, type AnnounceRequest } from '../src/protocol';

// golden.json is written by the Go test TestWorkerGolden from internal/tracker.

describe('matches the Go tracker byte for byte', () => {
  it('hashesDigest', () => {
    for (const [list, digest] of Object.entries(golden.hashes_digest)) {
      expect(hashesDigest(JSON.parse(list))).toBe(digest);
    }
  });

  it('Bloom filters built by Go decode and answer identically', () => {
    for (const g of golden.blooms) {
      const bf = BloomFilter.decode(g.payload);
      for (const h of g.members) expect(bf.mayContain(h), h).toBe(true);
      for (const h of g.absent) expect(bf.mayContain(h), h).toBe(false);
    }
  });

  it('canonical message, announce digest and ed25519 signatures', async () => {
    for (const s of golden.signed) {
      const bloom = 'bloom' in s ? (s.bloom as AnnounceRequest['bloom']) : undefined;
      const digest = announceDigest(s.hashes, bloom);
      expect(digest).toBe(s.digest);
      expect(new TextDecoder().decode(canonicalMessage(s.op, s.node_id, s.address, s.ts, digest))).toBe(s.message);
      const req: AnnounceRequest = { node_id: s.node_id, address: s.address, hashes: s.hashes, bloom, ts: s.ts, sig: s.sig };
      await expect(verifyRequest(s.op, req, true, s.ts)).resolves.toBeUndefined();
    }
  });
});

describe('verifyRequest rejects', () => {
  const s = golden.signed[0];
  const base: AnnounceRequest = { node_id: s.node_id, address: s.address, hashes: s.hashes, ts: s.ts, sig: s.sig };
  const reject = async (req: AnnounceRequest, msg: RegExp, op = s.op, now = s.ts) => {
    const err = await verifyRequest(op, req, true, now).catch(e => e);
    expect(err).toBeInstanceOf(HttpError);
    expect(err.status).toBe(401);
    expect(err.message).toMatch(msg);
  };

  it('a tampered hash list, address, op or timestamp', async () => {
    await reject({ ...base, hashes: [...s.hashes, 'cc'] }, /does not match/);
    await reject({ ...base, address: 'https://evil.example' }, /does not match/);
    await reject(base, /does not match/, 'leave');
    await reject({ ...base, ts: s.ts + 1 }, /does not match/, s.op, s.ts + 1);
  });
  it('stale or future timestamps', async () => {
    await reject(base, /timestamp/, s.op, s.ts + 301);
    await reject(base, /timestamp/, s.op, s.ts - 301);
  });
  it('malformed signatures and keys', async () => {
    await reject({ ...base, sig: 'zz' }, /bad signature encoding/);
    await reject({ ...base, sig: s.sig.slice(0, 64) }, /does not match/);
    await reject({ ...base, node_id: 'abcd' }, /invalid node public key/);
  });
  it('unsigned requests only when identity is required', async () => {
    const unsigned = { node_id: 'n1', address: 'https://a' };
    await expect(verifyRequest('announce', unsigned, false, 0)).resolves.toBeUndefined();
    await reject(unsigned, /unsigned request rejected/);
  });
});

describe('validation', () => {
  it('isValidHash', () => {
    for (const ok of ['ab12', 'blake3:ab12', 'F'.repeat(128)]) expect(isValidHash(ok), ok).toBe(true);
    for (const bad of ['', 'blake3:', 'xyz', 'a'.repeat(129), 'ab 12', 42, null]) expect(isValidHash(bad), String(bad)).toBe(false);
  });

  it('validateAddress matches the Go rules', () => {
    for (const ok of ['https://peer.example.org', 'http://203.0.113.7:8080', 'http://10.0.0.5:8080', 'http://localhost:8080', 'https://[2001:db8::1]:443', 'https://x.trycloudflare.com/']) {
      expect(validateAddress(ok), ok).toBeUndefined();
    }
    const bad: [string, RegExp][] = [
      ['ftp://a', /scheme/],
      ['not a url', /invalid/],
      ['http://user:pw@a', /userinfo/],
      ['http://@a', /userinfo/],
      ['http://a/?x=1', /query or fragment/],
      ['http://a/#f', /query or fragment/],
      ['http://a/x/../y', /'\.\.'/],
      ['http://169.254.169.254', /not allowed/],
      ['http://224.0.0.1', /not allowed/],
      ['http://0.0.0.0:80', /not allowed/],
      ['http://[fe80::1]', /not allowed/],
      ['http://[ff02::1]', /not allowed/],
      ['http://[::]', /not allowed/],
      ['http://[::ffff:169.254.1.1]', /not allowed/],
    ];
    for (const [addr, re] of bad) expect(validateAddress(addr), addr).toMatch(re);
  });

  it('BloomFilter.decode bounds (Go: DecodeBloom)', () => {
    const good = golden.blooms[0].payload;
    expect(() => BloomFilter.decode({ ...good, m: 4 })).toThrow(/m=4 out of range/);
    expect(() => BloomFilter.decode({ ...good, m: 2 ** 26 })).toThrow(/out of range/);
    expect(() => BloomFilter.decode({ ...good, k: 0 })).toThrow(/k=0/);
    expect(() => BloomFilter.decode({ ...good, k: 17 })).toThrow(/k=17/);
    expect(() => BloomFilter.decode({ ...good, count: -1 })).toThrow(/count=-1/);
    expect(() => BloomFilter.decode({ ...good, bits: '!!!' })).toThrow(/decode bloom bits/);
    expect(() => BloomFilter.decode({ ...good, bits: 'AAAA' })).toThrow(/does not match m=/);
  });

  it('toHex', () => expect(toHex(new Uint8Array([0, 15, 255]))).toBe('000fff'));
});
