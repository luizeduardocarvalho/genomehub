import { loadNodes, loadRegistry } from '../shared/api';
import { APP_VERSION, INSTALL_CMD, INSTALL_CMD_WINDOWS } from '../shared/config';
import { formatBp, formatCount, formatDate, formatDuration, plural } from '../shared/format';
import type { NodeView, RegistryEntry } from '../shared/types';

const FEATURED = ['GRCh38.p14', 'T2T-CHM13v2.0', 'GRCm39', 'BDGP6', 'WBcel235', 'R64-1-1', 'TAIR10.1', 'ASM584v2', 'SARS-CoV-2', 'Amel_HAv3.1', 'AgamP3', 'Pfalciparum3D7'];
const FEATURED_COUNT = 6;
const LATEST_COUNT = 3;
const COMPACT_QUERY = '(max-width:560px)';
const DESKTOP_QUERY = '(min-width:901px)';
const TICKER_PX_PER_SECOND = 40;
const TICKER_CHAR_PX = 7.26;
const TICKER_GAP_PX = 52;
const COPY_FEEDBACK_MS = 1500;
export const SEARCH_URL = '/genomes#search';

export const genomeHref = (assembly: string) => `/genomes/${encodeURIComponent(assembly)}`;

const manifestsOf = (all: RegistryEntry[]) => all.filter(e => e.kind === 'manifest');

export function pickFeatured(all: RegistryEntry[], n = FEATURED_COUNT): RegistryEntry[] {
  const manifests = manifestsOf(all);
  const byName = new Map(manifests.map(e => [e.assembly, e]));
  const picked = FEATURED.flatMap(a => byName.get(a) ?? []);
  const rest = manifests.filter(e => !picked.includes(e)).sort((a, b) => b.bases - a.bases);
  return [...picked, ...rest].slice(0, n);
}

export function pickLatest(all: RegistryEntry[], n = LATEST_COUNT): RegistryEntry[] {
  const time = (e: RegistryEntry) => (e.created_at ? Date.parse(e.created_at) : -Infinity);
  return manifestsOf(all)
    .map((e, i) => ({ e, i }))
    .sort((a, b) => time(b.e) - time(a.e) || a.i - b.i)
    .slice(0, n)
    .map(({ e }) => e);
}

export interface CatalogStats {
  genomes: number;
  organisms: number;
  sequences: number;
  bases: number;
  signed: number;
  segments: number;
  newest?: string;
}

export function catalogStats(all: RegistryEntry[]): CatalogStats {
  const manifests = manifestsOf(all);
  return {
    genomes: manifests.length,
    organisms: new Set(manifests.map(e => e.organism ?? e.assembly)).size,
    sequences: manifests.reduce((s, e) => s + (e.chromosomes ?? 0), 0),
    bases: manifests.reduce((s, e) => s + e.bases, 0),
    signed: manifests.filter(e => e.signed).length,
    segments: manifests.reduce((s, e) => s + e.segments, 0),
    newest: formatDate(pickLatest(manifests, 1)[0]?.created_at),
  };
}

function el<K extends keyof HTMLElementTagNameMap>(tag: K, cls?: string, text?: string): HTMLElementTagNameMap[K] {
  const node = document.createElement(tag);
  if (cls) node.className = cls;
  if (text !== undefined) node.textContent = text;
  return node;
}

export function bind(root: ParentNode, key: string, value: string) {
  root.querySelectorAll(`[data-bind="${key}"]`).forEach(node => {
    node.textContent = value;
  });
}

const p2 = (n: number) => String(n).padStart(2, '0');
export const clockTime = (d: Date) => `${p2(d.getHours())}:${p2(d.getMinutes())}:${p2(d.getSeconds())}`;

export function renderFeatured(host: HTMLElement, all: RegistryEntry[]) {
  const featured = pickFeatured(all);
  host.removeAttribute('aria-busy');
  host.replaceChildren(
    ...(featured.length
      ? featured.map(g => {
          const a = el('a', 'fg');
          a.href = genomeHref(g.assembly);
          const name = g.organism ?? g.assembly;
          const org = el('span', 'fg-org', name);
          org.title = name;
          const foot = el('span', 'fg-foot');
          foot.append(el('span', 'fg-asm', g.accession ? `${g.assembly} · ${g.accession}` : g.assembly));
          const meta = el('span', 'fg-meta');
          meta.append(el('span', undefined, formatBp(g.bases)));
          if (g.chromosomes !== undefined) meta.append(el('span', undefined, `${formatCount(g.chromosomes)} seq`));
          if (g.assembly_level) meta.append(el('span', undefined, g.assembly_level));
          foot.append(meta);
          a.append(org, foot);
          return a;
        })
      : [el('div', 'featured-state', 'No genomes published yet.')]),
  );
}

export function renderLatest(host: HTMLElement, all: RegistryEntry[]) {
  const latest = pickLatest(all);
  host.removeAttribute('aria-busy');
  host.replaceChildren(
    ...(latest.length
      ? latest.map(g => {
          const li = el('li');
          const a = el('a', 'latest-row');
          a.href = genomeHref(g.assembly);
          const org = el('span', 'latest-org', g.organism ?? g.assembly);
          org.title = g.organism ?? g.assembly;
          a.append(org, el('span', 'latest-asm', g.assembly), el('span', 'latest-size', formatBp(g.bases)));
          li.append(a);
          return li;
        })
      : [el('li', 'latest-state', 'No genomes published yet.')]),
  );
}

export function renderTicker(host: HTMLElement, all: RegistryEntry[]) {
  const names = manifestsOf(all).map(e => e.assembly);
  const half = () => {
    const span = el('span');
    if (!names.length) span.textContent = 'No genomes published yet · ';
    for (const n of names) {
      const a = el('a', undefined, n);
      a.href = genomeHref(n);
      a.tabIndex = -1;
      span.append(a, ' · ');
    }
    return span;
  };
  host.classList.remove('is-static');
  host.replaceChildren(half(), half());
  const chars = host.firstElementChild?.textContent?.length ?? 0;
  host.style.setProperty('--ticker-duration', `${Math.max(20, Math.round((chars * TICKER_CHAR_PX + TICKER_GAP_PX) / TICKER_PX_PER_SECOND))}s`);
}

const SVG = 'http://www.w3.org/2000/svg';

interface GraphGeometry {
  w: number;
  h: number;
  rx: number;
  ry: number;
  labels: number;
}

const WIDE: GraphGeometry = { w: 720, h: 400, rx: 270, ry: 132, labels: 10 };
const COMPACT: GraphGeometry = { w: 400, h: 320, rx: 140, ry: 112, labels: 6 };
const GHOST_SLOTS = 6;
const MAX_ONLINE = 18;
const MAX_OFFLINE = 8;
const R_MIN = 5;
const R_MAX = 13;

export interface CatalogInfo {
  genomes: number;
  segments: number;
}

export interface NetworkView {
  nodes: NodeView[] | undefined | 'loading';
  catalog?: CatalogInfo;
  mirrorDown?: boolean;
  compact?: boolean;
}

export const hostOf = (address: string) => {
  try {
    return new URL(address).host || address;
  } catch {
    return address || 'unknown address';
  }
};

const compactCount = (n: number) => (n < 1000 ? String(n) : n < 10_000 ? `${(n / 1000).toFixed(1)}k` : n < 1_000_000 ? `${Math.round(n / 1000)}k` : `${(n / 1_000_000).toFixed(1)}M`);

export const shareOf = (held: number, catalog?: CatalogInfo) => (catalog && catalog.segments > 0 ? Math.min(1, held / catalog.segments) : undefined);

export function nodeRadius(held: number, scale: number) {
  return scale > 0 ? R_MIN + (R_MAX - R_MIN) * Math.sqrt(Math.min(1, held / scale)) : R_MIN;
}

export const percent = (share: number) => (share > 0 && share < 0.01 ? '<1%' : `${Math.round(share * 100)}%`);

export function describeNode(n: NodeView, catalog?: CatalogInfo): string {
  const share = shareOf(n.held, catalog);
  const parts = [hostOf(n.address), n.online ? 'online' : 'offline', plural(n.held, 'segment')];
  if (share !== undefined) parts.push(`${percent(share)} of the catalog`);
  parts.push(n.online ? `seen ${formatDuration(n.age_seconds)} ago` : `last seen ${formatDuration(n.age_seconds)} ago`);
  return parts.join(' · ');
}

export function describeMirror(view: NetworkView): string {
  if (view.mirrorDown) return 'public mirror · registry unreachable right now';
  return view.catalog ? `public mirror · always on · holds all ${formatCount(view.catalog.genomes)} genomes (${formatCount(view.catalog.segments)} segments)` : 'public mirror · always on · holds every genome';
}

export function networkSummary(nodes: NetworkView['nodes']): string {
  if (nodes === 'loading') return 'connecting';
  if (nodes === undefined) return 'tracker unreachable';
  const online = nodes.filter(n => n.online).length;
  return `${formatCount(online)} online · ${formatCount(nodes.length - online)} offline`;
}

function graphLabel(view: NetworkView): string {
  const { nodes } = view;
  if (nodes === 'loading') return 'Network map: connecting to the tracker';
  if (nodes === undefined) return 'Tracker unreachable; the mirror is serving every genome';
  const online = nodes.filter(n => n.online).length;
  if (!online) return 'No peers online; the mirror is serving every genome';
  return `Network map: the mirror and ${plural(online, 'peer')} online${nodes.length > online ? `, ${formatCount(nodes.length - online)} offline` : ''}. Node size shows segments held.`;
}

export function renderNetwork(host: HTMLElement, viewOrNodes: NetworkView | NodeView[] | undefined, compactArg = false) {
  const view: NetworkView = Array.isArray(viewOrNodes) || viewOrNodes === undefined ? { nodes: viewOrNodes, compact: compactArg } : viewOrNodes;
  const g = view.compact ? COMPACT : WIDE;
  const svg = document.createElementNS(SVG, 'svg');
  svg.setAttribute('viewBox', `0 0 ${g.w} ${g.h}`);
  svg.setAttribute('width', '100%');
  svg.setAttribute('role', 'group');
  svg.setAttribute('aria-label', graphLabel(view));
  const cx = g.w / 2;
  const cy = g.h / 2 - 6;
  const ellipse = (count: number, rx: number, ry: number, offset: number) =>
    Array.from({ length: count }, (_, i): [number, number] => {
      const ang = (i / count) * Math.PI * 2 - Math.PI / 2 + offset;
      return [cx + Math.cos(ang) * rx, cy + Math.sin(ang) * ry];
    });
  const make = <K extends keyof SVGElementTagNameMap>(parent: Element, tag: K, attrs: Record<string, string | number>): SVGElementTagNameMap[K] => {
    const node = document.createElementNS(SVG, tag);
    for (const [k, v] of Object.entries(attrs)) node.setAttribute(k, String(v));
    parent.append(node);
    return node;
  };
  const edges = make(svg, 'g', { 'aria-hidden': 'true' });
  const marks = make(svg, 'g', { 'aria-hidden': 'true' });
  const list = make(svg, 'g', { role: 'list' });
  const line = (p: [number, number], q: [number, number], cls: string) => make(edges, 'line', { class: cls, x1: p[0], y1: p[1], x2: q[0], y2: q[1] });
  const text = (parent: Element, value: string, x: number, y: number, cls: string, anchor = 'middle') => {
    make(parent, 'text', { class: cls, x, y, 'text-anchor': anchor, 'font-size': 11 }).textContent = value;
  };
  const item = (label: string, kind: string, x: number, y: number) => {
    const node = make(list, 'g', { class: `net-node ${kind}`, role: 'listitem', tabindex: 0, 'aria-label': label, 'data-detail': label, transform: `translate(${x.toFixed(1)} ${y.toFixed(1)})` });
    return node;
  };
  const arc = (parent: Element, r: number, share: number | undefined, cls: string) => {
    if (share === undefined) return;
    make(parent, 'circle', { class: `${cls}-track`, r, fill: 'none' });
    make(parent, 'circle', { class: cls, r, fill: 'none', pathLength: 100, 'stroke-dasharray': `${(share * 100).toFixed(1)} 100`, transform: 'rotate(-90)' });
  };

  const nodes = Array.isArray(view.nodes) ? view.nodes : undefined;
  const online = (nodes?.filter(n => n.online) ?? []).sort((a, b) => b.held - a.held);
  const offline = (nodes?.filter(n => !n.online) ?? []).sort((a, b) => a.age_seconds - b.age_seconds);
  const shown = online.slice(0, MAX_ONLINE);
  const shownOff = offline.slice(0, MAX_OFFLINE);
  const scale = view.catalog?.segments || Math.max(1, ...online.map(n => n.held));
  const mirror = item(`Mirror: ${describeMirror(view)}`, view.mirrorDown ? 'is-mirror is-down' : 'is-mirror', cx, cy);
  make(mirror, 'circle', { class: 'sel', r: R_MAX + 11 });
  arc(mirror, R_MAX + 5, view.mirrorDown ? undefined : 1, 'share mirror-share');
  make(mirror, 'circle', { class: 'mirror', r: R_MAX });
  text(mirror, 'mirror', 0, R_MAX + 25, 'net-label');

  if (shown.length) {
    const offset = shown.length > 1 ? Math.PI / shown.length / 2 : 0;
    const pts = ellipse(shown.length, g.rx, g.ry, offset);
    pts.forEach((p, i) => {
      line(p, [cx, cy], 'edge');
      if (pts.length > 2) line(p, pts[(i + 1) % pts.length]!, 'mesh');
    });
    const labels = shown.length <= g.labels;
    pts.forEach(([x, y], i) => {
      const n = shown[i]!;
      const r = nodeRadius(n.held, scale);
      const share = shareOf(n.held, view.catalog);
      const node = item(`Peer ${describeNode(n, view.catalog)}`, 'is-peer', x, y);
      make(node, 'circle', { class: 'sel', r: r + 9 });
      arc(node, r + 4, share, 'share');
      make(node, 'circle', { class: 'peer', r: r.toFixed(1) });
      if (labels) text(node, share !== undefined ? percent(share) : compactCount(n.held), 0, r + 21, 'net-val');
    });
    if (shownOff.length) {
      const step = (Math.PI * 2) / shown.length;
      shownOff.forEach((n, i) => {
        const ang = shownOff.length <= shown.length ? -Math.PI / 2 + offset + step / 2 + step * Math.floor((i * shown.length) / shownOff.length) : -Math.PI / 2 + offset + ((i + 0.5) / shownOff.length) * Math.PI * 2;
        const x = cx + Math.cos(ang) * g.rx * 1.12;
        const y = cy + Math.sin(ang) * g.ry * 1.22;
        const node = item(`Peer ${describeNode(n, view.catalog)}`, 'is-offline', x, y);
        make(node, 'circle', { class: 'sel', r: 9 });
        make(node, 'circle', { class: 'off', r: 4 });
      });
    }
    if (online.length > shown.length) text(marks, `+${formatCount(online.length - shown.length)} more online`, g.w - 16, g.h - 14, 'net-cap', 'end');
  } else if (view.nodes !== 'loading') {
    make(marks, 'ellipse', { class: 'orbit', cx, cy, rx: g.rx, ry: g.ry, fill: 'none' });
    if (nodes) {
      ellipse(GHOST_SLOTS, g.rx, g.ry, Math.PI / GHOST_SLOTS).forEach(([x, y], i) => {
        make(marks, 'circle', { class: i === 0 ? 'slot you' : 'slot', cx: x, cy: y, r: 6 });
        if (i === 0) text(marks, 'your node?', x, y + 26, 'net-you');
      });
    } else {
      text(marks, 'peer list unavailable', cx, cy + g.ry + 28, 'net-cap');
    }
  } else {
    make(marks, 'ellipse', { class: 'orbit', cx, cy, rx: g.rx, ry: g.ry, fill: 'none' });
    text(marks, 'connecting to the tracker…', cx, cy + g.ry + 28, 'net-cap');
  }

  host.replaceChildren(svg);
}

export function initNetworkInspector(doc: Document) {
  const graph = doc.getElementById('network-graph');
  const out = doc.getElementById('net-inspect');
  if (!graph || !out) return;
  const show = (node: Element | null) => {
    const detail = node?.getAttribute('data-detail');
    out.textContent = detail ?? out.dataset.idle ?? '';
    out.classList.toggle('active', !!detail);
  };
  const nodeOf = (e: Event) => (e.target as Element | null)?.closest?.('.net-node') ?? null;
  graph.addEventListener('focusin', e => show(nodeOf(e)));
  graph.addEventListener('focusout', () => show(null));
  graph.addEventListener('pointerover', e => show(nodeOf(e) ?? (graph.contains(doc.activeElement) ? doc.activeElement : null)));
  graph.addEventListener('pointerleave', () => show(graph.contains(doc.activeElement) ? doc.activeElement : null));
}

export interface LandingState {
  lastRegistry?: string;
  nodes?: NodeView[] | null;
  catalog?: CatalogInfo;
  mirrorDown?: boolean;
  compact?: boolean;
}

function idleInspect(view: NetworkView): string {
  if (view.nodes === 'loading') return 'connecting to the tracker…';
  if (view.nodes === undefined) return view.mirrorDown ? 'tracker and registry unreachable · retrying shortly' : 'tracker unreachable · downloads fall back to the mirror';
  if (!view.nodes.some(n => n.online)) return 'no peers online · the mirror serves every download';
  return 'hover, tap or tab to a node for details';
}

export function drawNetwork(doc: Document, state: LandingState) {
  const view: NetworkView = { nodes: state.nodes === undefined ? 'loading' : (state.nodes ?? undefined), catalog: state.catalog, mirrorDown: state.mirrorDown, compact: state.compact };
  bind(doc, 'netSummary', networkSummary(view.nodes));
  const out = doc.getElementById('net-inspect');
  if (out) {
    out.dataset.idle = idleInspect(view);
    if (!out.classList.contains('active')) out.textContent = out.dataset.idle;
  }
  const graph = doc.getElementById('network-graph');
  if (!graph) return;
  const focused = graph.contains(doc.activeElement) ? doc.activeElement?.getAttribute('aria-label')?.split(' · ')[0] : undefined;
  renderNetwork(graph, view);
  if (focused) {
    const again = [...graph.querySelectorAll<SVGGElement>('.net-node')].find(n => n.getAttribute('aria-label')?.split(' · ')[0] === focused);
    again?.focus({ preventScroll: true });
  }
}

function setState(doc: Document, id: string, state: string) {
  doc.getElementById(id)?.setAttribute('data-state', state);
}

export async function refreshRegistry(doc: Document, state: LandingState, load = loadRegistry, now = () => new Date()): Promise<void> {
  const featured = doc.getElementById('featured');
  const latest = doc.getElementById('latest');
  const term = doc.querySelector('.term');
  try {
    const all = await load();
    bind(doc, 'netStatus', 'live');
    bind(doc, 'mirrorStatus', 'online · always on');
    bind(doc, 'synced', clockTime(now()));
    term?.setAttribute('data-net', 'live');
    setState(doc, 'src-mirror', 'ok');
    const key = JSON.stringify(all);
    const wasDown = state.mirrorDown;
    state.mirrorDown = false;
    if (key === state.lastRegistry) {
      if (wasDown) drawNetwork(doc, state);
      return;
    }
    state.lastRegistry = key;
    const stats = catalogStats(all);
    state.catalog = { genomes: stats.genomes, segments: stats.segments };
    drawNetwork(doc, state);
    bind(doc, 'newestDate', stats.newest ?? '-');
    doc.querySelectorAll<HTMLElement>('.freshness').forEach(n => (n.hidden = !stats.newest));
    bind(doc, 'assemblyCount', formatCount(stats.genomes));
    bind(doc, 'organismCount', formatCount(stats.organisms));
    bind(doc, 'sequenceCount', formatCount(stats.sequences));
    bind(doc, 'dataAvail', formatBp(stats.bases));
    bind(doc, 'signedRatio', `${formatCount(stats.signed)}/${formatCount(stats.genomes)}`);
    const meter = doc.querySelector<HTMLElement>('#signed-meter > span');
    if (meter) meter.style.width = `${stats.genomes ? Math.round((stats.signed / stats.genomes) * 100) : 0}%`;
    if (featured) renderFeatured(featured, all);
    if (latest) renderLatest(latest, all);
    const ticker = doc.getElementById('ticker');
    if (ticker) renderTicker(ticker, all);
  } catch {
    state.lastRegistry = undefined;
    if (!state.mirrorDown) {
      state.mirrorDown = true;
      drawNetwork(doc, state);
    }
    bind(doc, 'netStatus', 'offline');
    bind(doc, 'mirrorStatus', 'registry unreachable');
    term?.setAttribute('data-net', 'offline');
    setState(doc, 'src-mirror', 'down');
    if (featured && !featured.querySelector('a.fg')) {
      featured.removeAttribute('aria-busy');
      featured.replaceChildren(el('div', 'featured-state err', 'The catalog is unreachable right now. Try again shortly.'));
    }
    if (latest && !latest.querySelector('a')) {
      latest.removeAttribute('aria-busy');
      latest.replaceChildren(el('li', 'latest-state err', 'Catalog unreachable. Retrying shortly.'));
    }
    const ticker = doc.getElementById('ticker');
    if (ticker && !ticker.querySelector('a')) {
      ticker.classList.add('is-static');
      ticker.replaceChildren(el('span', undefined, 'Catalog unreachable · retrying shortly'));
    }
  }
}

function renderPeersStatus(host: HTMLElement, nodes: NodeView[] | undefined) {
  const online = nodes?.filter(n => n.online) ?? [];
  if (nodes === undefined) {
    host.textContent = 'tracker unreachable';
    return;
  }
  if (!online.length) {
    const invite = el('a', undefined, 'be the first to seed');
    invite.href = '#install';
    const long = el('span', 'long', ' online');
    host.replaceChildren('none', long, ' yet · ', invite);
    return;
  }
  const held = online.reduce((s, n) => s + n.held, 0);
  host.textContent = `${formatCount(online.length)} seeding · ${formatCount(held)} segments`;
}

export async function refreshNodes(doc: Document, load = loadNodes, state: LandingState = {}): Promise<void> {
  let nodes: NodeView[] | undefined;
  try {
    nodes = await load();
  } catch {
    nodes = undefined;
  }
  state.nodes = nodes ?? null;
  const online = nodes?.filter(n => n.online) ?? [];
  const known = nodes !== undefined;
  bind(doc, 'swOnline', known ? formatCount(online.length) : '-');
  bind(doc, 'swOffline', known ? formatCount(nodes!.length - online.length) : '-');
  bind(doc, 'swHeld', known ? formatCount(online.reduce((s, n) => s + n.held, 0)) : '-');
  setState(doc, 'src-peers', !known ? 'down' : online.length ? 'ok' : 'empty');
  const peers = doc.getElementById('peers-status');
  if (peers) renderPeersStatus(peers, nodes);
  const zero = known && online.length === 0;
  const counts = doc.getElementById('net-counts');
  const invite = doc.getElementById('net-invite');
  if (counts) counts.hidden = zero;
  if (invite) invite.hidden = !zero;
  drawNetwork(doc, state);
}

type Clipboard = Pick<globalThis.Clipboard, 'writeText'> | undefined;

export function initCopyButtons(doc: Document, clipboard: () => Clipboard = () => doc.defaultView?.navigator.clipboard) {
  const status = doc.getElementById('copy-status');
  const timers = new WeakMap<HTMLButtonElement, ReturnType<typeof setTimeout>>();
  const textOf = (btn: HTMLButtonElement) => btn.closest('.cmdline')?.querySelector('.cmd-text')?.textContent?.trim() ?? '';
  doc.querySelectorAll<HTMLButtonElement>('.cmdline .copy-btn').forEach(btn => btn.setAttribute('aria-label', `Copy ${textOf(btn)}`));
  const announce = (msg: string) => {
    if (!status) return;
    status.textContent = '';
    setTimeout(() => (status.textContent = msg), 50);
  };
  const finish = (btn: HTMLButtonElement, ok: boolean) => {
    btn.textContent = ok ? 'copied ✓' : 'copy failed';
    btn.classList.toggle('copied', ok);
    btn.classList.toggle('failed', !ok);
    announce(ok ? 'Copied to clipboard' : 'Copy failed. The command is selected; press Ctrl+C or Command+C to copy it.');
    if (!ok) {
      const target = btn.closest('.cmdline')?.querySelector('.cmd-text');
      const sel = doc.getSelection();
      if (target && sel) {
        const range = doc.createRange();
        range.selectNodeContents(target);
        sel.removeAllRanges();
        sel.addRange(range);
      }
    }
    clearTimeout(timers.get(btn));
    timers.set(
      btn,
      setTimeout(() => {
        btn.textContent = 'copy';
        btn.classList.remove('copied', 'failed');
      }, COPY_FEEDBACK_MS),
    );
  };
  doc.querySelectorAll<HTMLButtonElement>('.cmdline .copy-btn').forEach(btn =>
    btn.addEventListener('click', () => {
      const text = textOf(btn);
      const clip = clipboard();
      if (!clip?.writeText || !text) return finish(btn, false);
      clip.writeText(text).then(
        () => finish(btn, true),
        () => finish(btn, false),
      );
    }),
  );
}

export function initNav(doc: Document, signal?: AbortSignal) {
  const toggle = doc.querySelector<HTMLButtonElement>('.nav-toggle');
  const nav = toggle?.closest('nav');
  const menu = doc.getElementById('nav-menu');
  if (!toggle || !nav || !menu) return;
  const isOpen = () => toggle.getAttribute('aria-expanded') === 'true';
  const set = (open: boolean) => {
    toggle.setAttribute('aria-expanded', String(open));
    nav.classList.toggle('open', open);
    doc.documentElement.classList.toggle('nav-locked', open);
  };
  nav.addEventListener('focusout', event => {
    const next = event.relatedTarget as Node | null;
    if (isOpen() && next && !nav.contains(next)) set(false);
  });
  toggle.addEventListener('click', () => {
    set(!isOpen());
    if (isOpen()) menu.querySelector<HTMLElement>('a')?.focus();
  });
  menu.addEventListener('click', event => {
    if ((event.target as Element).closest('a')) set(false);
  });
  doc.addEventListener(
    'keydown',
    event => {
      if (event.key === 'Escape' && isOpen()) {
        set(false);
        toggle.focus();
      }
    },
    { signal },
  );
  doc.addEventListener(
    'click',
    event => {
      if (isOpen() && !nav.contains(event.target as Node)) set(false);
    },
    { signal },
  );
  doc.defaultView?.matchMedia?.(DESKTOP_QUERY).addEventListener(
    'change',
    e => {
      if (e.matches) set(false);
    },
    { signal },
  );
}

export function initSearchShortcut(doc: Document, navigate: (url: string) => void = url => doc.defaultView?.location.assign(url), signal?: AbortSignal) {
  doc.addEventListener(
    'keydown',
    event => {
      if (event.key !== '/' || event.metaKey || event.ctrlKey || event.altKey || event.defaultPrevented || event.isComposing) return;
      const target = event.target as Element | null;
      if (target?.closest?.('input, textarea, select, [contenteditable]:not([contenteditable="false"])')) return;
      event.preventDefault();
      navigate(SEARCH_URL);
    },
    { signal },
  );
}

export type InstallOs = 'unix' | 'windows';
const SHELL: Record<InstallOs, string> = { unix: 'sh', windows: 'PowerShell' };

export const detectOs = (userAgent: string): InstallOs => (/Windows/i.test(userAgent) ? 'windows' : 'unix');

export function initInstallTabs(doc: Document, initial: InstallOs = 'unix') {
  const tabs = [...doc.querySelectorAll<HTMLButtonElement>('.os-tabs [role="tab"]')];
  if (!tabs.length) return;
  const osOf = (tab: HTMLButtonElement): InstallOs => (tab.id.endsWith('windows') ? 'windows' : 'unix');
  const select = (os: InstallOs, focus = false) => {
    for (const tab of tabs) {
      const on = osOf(tab) === os;
      tab.setAttribute('aria-selected', String(on));
      tab.tabIndex = on ? 0 : -1;
      const panel = doc.getElementById(tab.getAttribute('aria-controls') ?? '');
      if (panel) panel.hidden = !on;
      if (on && focus) tab.focus();
    }
    const shell = doc.getElementById('os-shell');
    if (shell) shell.textContent = SHELL[os];
  };
  tabs.forEach((tab, i) => {
    tab.addEventListener('click', () => select(osOf(tab)));
    tab.addEventListener('keydown', event => {
      const next = { ArrowRight: i + 1, ArrowLeft: i - 1, Home: 0, End: tabs.length - 1 }[event.key];
      if (next === undefined) return;
      event.preventDefault();
      select(osOf(tabs[(next + tabs.length) % tabs.length]!), true);
    });
  });
  select(initial);
}

export function boot(doc: Document = document) {
  const win = doc.defaultView;
  bind(doc, 'version', APP_VERSION);
  bind(doc, 'installCmd', INSTALL_CMD);
  bind(doc, 'installCmdWindows', INSTALL_CMD_WINDOWS);
  const seq = doc.getElementById('hero-seq');
  if (seq) seq.textContent = 'ATGCGATCGTACGATCGATCGATCGCTAGCTAGCATGCATGCATGCGATCGATCGCGATCGTACGAT'.repeat(12);
  initNav(doc);
  initCopyButtons(doc);
  initSearchShortcut(doc);
  initInstallTabs(doc, detectOs(win?.navigator.userAgent ?? ''));
  const compactQuery = win?.matchMedia?.(COMPACT_QUERY);
  const state: LandingState = { compact: compactQuery?.matches ?? false };
  initNetworkInspector(doc);
  drawNetwork(doc, state);
  const refresh = () => {
    if (doc.visibilityState !== 'visible') return;
    void refreshRegistry(doc, state);
    void refreshNodes(doc, loadNodes, state);
  };
  compactQuery?.addEventListener('change', e => {
    state.compact = e.matches;
    drawNetwork(doc, state);
  });
  refresh();
  setInterval(refresh, 30000);
  doc.addEventListener('visibilitychange', refresh);
}

if (typeof document !== 'undefined' && document.getElementById('landing')) boot();
