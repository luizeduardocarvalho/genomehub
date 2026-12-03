import { describe, expect, it } from 'vitest';
import golden from './golden.json';
import { BloomFilter } from '../src/protocol';
import { Registry } from '../src/registry';

const T = 90_000;
const node = (nodeId: string, address: string, hashes: string[]) => ({ nodeId, address, kind: 'node', hashes });

describe('Registry (mirrors internal/tracker tests)', () => {
  it('announce and peers', () => {
    const r = new Registry(T);
    r.announce(node('n1', 'http://a:8080', ['h1', 'h2']), 0);
    r.announce(node('n2', 'http://b:8080', ['h2']), 0);
    expect(r.peers('h1', 1)).toEqual(['http://a:8080']);
    expect(r.peers('h2', 1)).toEqual(['http://a:8080', 'http://b:8080']);
    expect(r.peers('missing', 1)).toEqual([]);
  });

  it('re-announce replaces content', () => {
    const r = new Registry(T);
    r.announce(node('n1', 'http://a', ['h1', 'h2']), 0);
    r.announce(node('n1', 'http://a', ['h2', 'h3']), 1);
    expect(r.peers('h1', 2)).toEqual([]);
    expect(r.peers('h3', 2)).toEqual(['http://a']);
  });

  it('leave removes content and node', () => {
    const r = new Registry(T);
    r.announce(node('n1', 'http://a', ['h1']), 0);
    r.leave('n1');
    expect(r.peers('h1', 1)).toEqual([]);
    expect(r.nodeViews(1)).toEqual([]);
  });

  it('heartbeat: unknown nodes must re-announce', () => {
    const r = new Registry(T);
    expect(r.heartbeat('ghost', 0)).toBe(false);
    r.announce(node('n1', 'http://a', ['h1']), 0);
    expect(r.heartbeat('n1', T + 5)).toBe(true);
    expect(r.peers('h1', T + 10)).toEqual(['http://a']); // refreshed
  });

  it('expiry: timed-out nodes stop serving and are swept', () => {
    const r = new Registry(T);
    r.announce(node('n1', 'http://a', ['h1']), 0);
    expect(r.peers('h1', T)).toEqual(['http://a']);
    expect(r.peers('h1', T + 1)).toEqual([]);
    expect(r.nodeViews(T + 1)).toEqual([{ node_id: 'n1', address: 'http://a', kind: 'node', held: 1, age_seconds: 90, online: false }]);
    r.sweep(T + 1);
    expect(r.nodeViews(T + 1)).toEqual([]);
    expect(r.metrics(T + 1)).toContain('genomehub_tracker_hashes_indexed 0');
  });

  it('Bloom filter nodes are matched and counted', () => {
    const g = golden.blooms[1];
    const bf = BloomFilter.decode(g.payload);
    const r = new Registry(T);
    r.announce({ nodeId: 'nb', address: 'http://bloom', kind: 'node', hashes: [], bloom: { m: bf.m, k: bf.k, bits: bf.bits, count: bf.count } }, 0);
    r.announce(node('ne', 'http://exact', [g.members[0]]), 0);
    expect(r.peers(g.members[0], 1)).toEqual(['http://bloom', 'http://exact']);
    expect(r.peers(g.members[5], 1)).toEqual(['http://bloom']);
    expect(r.peers(g.absent[0], 1)).toEqual([]);
    expect(r.nodeViews(1).find(n => n.node_id === 'nb')?.held).toBe(g.payload.count);
  });

  it('peersMany omits hashes without holders and reports online nodes', () => {
    const r = new Registry(T);
    expect(r.peersMany(['aa'], 0)).toEqual({ peers: {}, online: 0 });
    r.announce(node('n1', 'http://a', ['aa', 'bb']), 0);
    r.announce(node('n2', 'http://b', ['bb']), 0);
    r.announce(node('old', 'http://old', ['aa']), -T - 1);
    expect(r.peersMany(['aa', 'bb', 'cc', 'aa'], 0)).toEqual({ peers: { aa: ['http://a'], bb: ['http://a', 'http://b'] }, online: 2 });
  });

  it('metrics use the Go metric names', () => {
    const r = new Registry(T);
    r.announce(node('n1', 'http://a', ['h1', 'h2']), 0);
    const m = r.metrics(1);
    expect(m).toContain('genomehub_tracker_nodes{state="online"} 1');
    expect(m).toContain('genomehub_tracker_nodes{state="offline"} 0');
    expect(m).toContain('genomehub_tracker_hashes_indexed 2');
  });
});
