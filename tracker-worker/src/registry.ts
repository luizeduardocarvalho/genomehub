import { BloomFilter, bloomProbes } from './protocol';

export interface NodeView {
  node_id: string;
  address: string;
  kind: string;
  held: number;
  age_seconds: number;
  online: boolean;
}

export interface BatchPeers {
  peers: Record<string, string[]>;
  online: number;
}

export interface Announce {
  nodeId: string;
  address: string;
  kind: string;
  hashes: string[];
  bloom?: { m: number; k: number; bits: Uint8Array; count: number };
}

interface NodeState {
  address: string;
  kind: string;
  lastSeen: number;
  held: Set<string>;
  bloom?: BloomFilter;
  bloomCount: number;
}

export class Registry {
  private nodes = new Map<string, NodeState>();
  private content = new Map<string, Set<string>>();
  private lastSweep = 0;

  constructor(readonly timeoutMs: number) {}

  private live(n: NodeState, now: number): boolean {
    return now - n.lastSeen <= this.timeoutMs;
  }

  announce(a: Announce, now: number): void {
    this.sweep(now);
    this.remove(a.nodeId);
    const held = new Set(a.hashes);
    for (const h of held) {
      let set = this.content.get(h);
      if (!set) this.content.set(h, (set = new Set()));
      set.add(a.nodeId);
    }
    const bloom = a.bloom ? new BloomFilter(a.bloom.m, a.bloom.k, a.bloom.bits, a.bloom.count) : undefined;
    this.nodes.set(a.nodeId, { address: a.address, kind: a.kind, lastSeen: now, held, bloom, bloomCount: a.bloom?.count ?? 0 });
  }

  heartbeat(nodeId: string, now: number): boolean {
    const n = this.nodes.get(nodeId);
    if (!n) return false;
    n.lastSeen = now;
    return true;
  }

  leave(nodeId: string): void {
    this.remove(nodeId);
  }

  private remove(nodeId: string): void {
    const n = this.nodes.get(nodeId);
    if (!n) return;
    for (const h of n.held) {
      const set = this.content.get(h);
      if (!set) continue;
      set.delete(nodeId);
      if (set.size === 0) this.content.delete(h);
    }
    this.nodes.delete(nodeId);
  }

  sweep(now: number): void {
    if (now - this.lastSweep < this.timeoutMs / 2) return;
    this.lastSweep = now;
    for (const [id, n] of this.nodes) if (!this.live(n, now)) this.remove(id);
  }

  peers(hash: string, now: number): string[] {
    return this.peersMany([hash], now).peers[hash] ?? [];
  }

  peersMany(hashes: readonly string[], now: number): BatchPeers {
    const liveNodes = new Map<string, NodeState>();
    const bloomNodes: NodeState[] = [];
    for (const [id, n] of this.nodes) {
      if (!this.live(n, now)) continue;
      liveNodes.set(id, n);
      if (n.bloom) bloomNodes.push(n);
    }
    const out: BatchPeers = { peers: {}, online: liveNodes.size };
    if (liveNodes.size === 0) return out;
    for (const hash of hashes) {
      if (Object.hasOwn(out.peers, hash)) continue;
      const addrs = new Set<string>();
      for (const id of this.content.get(hash) ?? []) {
        const n = liveNodes.get(id);
        if (n) addrs.add(n.address);
      }
      if (bloomNodes.length) {
        const probes = bloomProbes(hash);
        for (const n of bloomNodes) if (!addrs.has(n.address) && n.bloom!.mayContainProbes(probes)) addrs.add(n.address);
      }
      if (addrs.size) out.peers[hash] = [...addrs].sort();
    }
    return out;
  }

  nodeViews(now: number): NodeView[] {
    return [...this.nodes.entries()]
      .map(([id, n]) => {
        const age = now - n.lastSeen;
        return {
          node_id: id,
          address: n.address,
          kind: n.kind,
          held: n.bloom && n.bloomCount > n.held.size ? n.bloomCount : n.held.size,
          age_seconds: Math.floor(age / 1000),
          online: age <= this.timeoutMs,
        };
      })
      .sort((a, b) => (a.node_id < b.node_id ? -1 : a.node_id > b.node_id ? 1 : 0));
  }

  metrics(now: number): string {
    let online = 0;
    let offline = 0;
    for (const n of this.nodes.values()) this.live(n, now) ? online++ : offline++;
    return [
      '# HELP genomehub_tracker_nodes Number of registered peer nodes by online state.',
      '# TYPE genomehub_tracker_nodes gauge',
      `genomehub_tracker_nodes{state="online"} ${online}`,
      `genomehub_tracker_nodes{state="offline"} ${offline}`,
      '# HELP genomehub_tracker_hashes_indexed Distinct content hashes indexed across all peers.',
      '# TYPE genomehub_tracker_hashes_indexed gauge',
      `genomehub_tracker_hashes_indexed ${this.content.size}`,
      '',
    ].join('\n');
  }
}
