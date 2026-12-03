/* ══ GenomeHub landing: live stats, featured genomes, network sketch ══ */
import { loadNodes, loadRegistry } from '../shared/api';
import { APP_VERSION } from '../shared/config';
import { formatBp, formatCount } from '../shared/format';
import type { NodeView, RegistryEntry } from '../shared/types';

/** Model organisms worth showcasing first when they are in the catalog. */
const FEATURED = ['GRCh38.p14', 'T2T-CHM13v2.0', 'GRCm39', 'BDGP6', 'WBcel235', 'R64-1-1', 'TAIR10.1', 'ASM584v2', 'SARS-CoV-2', 'Amel_HAv3.1', 'AgamP3', 'Pfalciparum3D7'];
const FEATURED_COUNT = 6;

export const genomeHref = (assembly: string) => `/genomes/${encodeURIComponent(assembly)}`;

export function pickFeatured(all: RegistryEntry[], n = FEATURED_COUNT): RegistryEntry[] {
  const manifests = all.filter(e => e.kind === 'manifest');
  const byName = new Map(manifests.map(e => [e.assembly, e]));
  const picked = FEATURED.flatMap(a => byName.get(a) ?? []);
  const rest = manifests.filter(e => !picked.includes(e)).sort((a, b) => b.bases - a.bases);
  return [...picked, ...rest].slice(0, n);
}

function el<K extends keyof HTMLElementTagNameMap>(tag: K, cls?: string, text?: string): HTMLElementTagNameMap[K] {
  const node = document.createElement(tag);
  if (cls) node.className = cls;
  if (text !== undefined) node.textContent = text; // never innerHTML: registry data is untrusted
  return node;
}

export function bind(root: ParentNode, key: string, value: string) {
  root.querySelectorAll(`[data-bind="${key}"]`).forEach(node => {
    node.textContent = value;
  });
}

export function renderFeatured(host: HTMLElement, all: RegistryEntry[]) {
  const featured = pickFeatured(all);
  host.replaceChildren(
    ...(featured.length
      ? featured.map(g => {
          const a = el('a', 'fg');
          a.href = genomeHref(g.assembly);
          a.append(el('span', 'fg-org', g.organism ?? g.assembly), el('span', 'fg-asm', g.accession ? `${g.assembly} · ${g.accession}` : g.assembly));
          const meta = el('span', 'fg-meta');
          meta.append(el('span', undefined, formatBp(g.bases)));
          if (g.chromosomes !== undefined) meta.append(el('span', undefined, `${formatCount(g.chromosomes)} seq`));
          if (g.assembly_level) meta.append(el('span', undefined, g.assembly_level));
          a.append(meta);
          return a;
        })
      : [el('div', 'featured-state', 'No genomes published yet.')]),
  );
}

export function renderTicker(host: HTMLElement, all: RegistryEntry[]) {
  const names = all.filter(e => e.kind === 'manifest').map(e => e.assembly);
  // Two identical halves make the CSS scroll loop seamless.
  const half = () => {
    const span = el('span');
    if (!names.length) span.textContent = 'No genomes published yet · ';
    for (const n of names) {
      const a = el('a', undefined, n);
      a.href = genomeHref(n);
      a.tabIndex = -1; // decorative marquee: keep it out of the tab order
      span.append(a, ' · ');
    }
    return span;
  };
  host.replaceChildren(half(), half());
}

const SVG = 'http://www.w3.org/2000/svg';

/** An abstract ring of online peers around the mirror, sized by the real count. */
export function renderNetwork(host: HTMLElement, nodes: NodeView[]) {
  const svg = document.createElementNS(SVG, 'svg');
  svg.setAttribute('viewBox', '0 0 900 300');
  svg.setAttribute('width', '100%');
  svg.setAttribute('role', 'img');
  const online = nodes.filter(n => n.online).length;
  svg.setAttribute('aria-label', `${online} peers online around the mirror`);
  const center: [number, number] = [450, 150];
  const pts = Array.from({ length: online }, (_, i): [number, number] => {
    const ang = (i / online) * Math.PI * 2 - Math.PI / 2;
    return [450 + Math.cos(ang) * 230, 150 + Math.sin(ang) * 110];
  });
  const line = (p: [number, number], q: [number, number]) => {
    const l = document.createElementNS(SVG, 'line');
    l.setAttribute('x1', String(p[0]));
    l.setAttribute('y1', String(p[1]));
    l.setAttribute('x2', String(q[0]));
    l.setAttribute('y2', String(q[1]));
    l.setAttribute('stroke', '#1e3448');
    l.setAttribute('stroke-width', '0.8');
    svg.append(l);
  };
  pts.forEach((p, i) => {
    line(p, center);
    if (pts.length > 2) line(p, pts[(i + 1) % pts.length]!);
  });
  const dot = (x: number, y: number, r: number, fill: string) => {
    const c = document.createElementNS(SVG, 'circle');
    c.setAttribute('cx', String(x));
    c.setAttribute('cy', String(y));
    c.setAttribute('r', String(r));
    c.setAttribute('fill', fill);
    svg.append(c);
  };
  dot(center[0], center[1], 7, '#2bb8d0');
  pts.forEach(([x, y]) => dot(x, y, 4.5, '#1ed183'));
  const label = (text: string, x: number, y: number, anchor: string, fill: string) => {
    const t = document.createElementNS(SVG, 'text');
    t.setAttribute('x', String(x));
    t.setAttribute('y', String(y));
    t.setAttribute('fill', fill);
    t.setAttribute('font-size', '11');
    t.setAttribute('font-family', 'JetBrains Mono, monospace');
    t.setAttribute('text-anchor', anchor);
    t.textContent = text;
    svg.append(t);
  };
  label('mirror', center[0], center[1] + 24, 'middle', '#5c86a0');
  label(online ? `${online} online` : 'no peers online · mirror serving', 880, 288, 'end', '#5c86a0');
  host.replaceChildren(svg);
}

export interface LandingState {
  lastRegistry?: string;
}

export async function refreshRegistry(doc: Document, state: LandingState, load = loadRegistry): Promise<void> {
  const featured = doc.getElementById('featured');
  try {
    const all = await load();
    const key = JSON.stringify(all);
    bind(doc, 'netStatus', 'online');
    if (key === state.lastRegistry) return; // unchanged: keep DOM (and focus) as is
    state.lastRegistry = key;
    const manifests = all.filter(e => e.kind === 'manifest');
    bind(doc, 'assemblyCount', formatCount(manifests.length));
    bind(doc, 'dataAvail', formatBp(manifests.reduce((s, e) => s + e.bases, 0)));
    if (featured) renderFeatured(featured, all);
    const ticker = doc.getElementById('ticker');
    if (ticker) renderTicker(ticker, all);
  } catch {
    state.lastRegistry = undefined;
    bind(doc, 'netStatus', 'offline');
    if (featured && !featured.querySelector('.fg')) {
      featured.replaceChildren(el('div', 'featured-state err', 'The catalog is unreachable right now. Try again shortly.'));
    }
  }
}

export async function refreshNodes(doc: Document, load = loadNodes): Promise<void> {
  let nodes: NodeView[] = [];
  try {
    nodes = await load();
  } catch {
    /* tracker down: show an empty swarm, the mirror still serves */
  }
  const online = nodes.filter(n => n.online).length;
  bind(doc, 'nodeCount', formatCount(online));
  bind(doc, 'swOnline', formatCount(online));
  bind(doc, 'swOffline', formatCount(nodes.length - online));
  bind(doc, 'swHeld', formatCount(nodes.filter(n => n.online).reduce((s, n) => s + n.held, 0)));
  const graph = doc.getElementById('network-graph');
  if (graph) renderNetwork(graph, nodes);
}

function startClock(doc: Document) {
  const p2 = (n: number) => String(n).padStart(2, '0');
  const fmt = (d: Date) => `${p2(d.getHours())}:${p2(d.getMinutes())}:${p2(d.getSeconds())}`;
  const tick = () => {
    const now = Date.now();
    bind(doc, 'clock', fmt(new Date(now)));
    bind(doc, 'prevSec', fmt(new Date(now - 1000)));
    bind(doc, 'prev2Sec', fmt(new Date(now - 2000)));
  };
  tick();
  setInterval(tick, 1000);
}

export function boot(doc: Document = document) {
  bind(doc, 'version', APP_VERSION);
  const seq = doc.getElementById('hero-seq');
  if (seq) seq.textContent = 'ATGCGATCGTACGATCGATCGATCGCTAGCTAGCATGCATGCATGCGATCGATCGCGATCGTACGAT'.repeat(12);
  startClock(doc);
  const state: LandingState = {};
  const refresh = () => {
    if (doc.visibilityState !== 'visible') return;
    void refreshRegistry(doc, state);
    void refreshNodes(doc);
  };
  refresh();
  setInterval(refresh, 30000);
  doc.addEventListener('visibilitychange', refresh);
}

if (typeof document !== 'undefined' && document.getElementById('landing')) boot();
