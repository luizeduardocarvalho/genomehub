import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { SEARCH_URL, catalogStats, describeNode, detectOs, drawNetwork, initCopyButtons, initInstallTabs, initNav, initNetworkInspector, initSearchShortcut, nodeRadius, pickFeatured, pickLatest, refreshNodes, refreshRegistry, renderNetwork } from './main';
import type { LandingState } from './main';
import { INSTALL_CMD, INSTALL_CMD_WINDOWS } from '../shared/config';
import type { NodeView, RegistryEntry } from '../shared/types';
import INDEX from '../../index.html?raw';

const entry = (over: Partial<RegistryEntry>): RegistryEntry => ({ assembly: 'X', version: 1, segments: 1, bases: 1000, kind: 'manifest', ...over });
const node = (id: string, online: boolean, held = 10): NodeView => ({ node_id: id, address: `https://${id}`, held, age_seconds: 1, online });


function page() {
  const body = INDEX.slice(INDEX.indexOf('<body id="landing">') + '<body id="landing">'.length, INDEX.indexOf('<script type="module"'));
  document.body.innerHTML = body;
}

const text = (sel: string) => document.querySelector(sel)?.textContent?.trim();

describe('landing', () => {
  let lifetime: AbortController;
  beforeEach(() => {
    page();
    lifetime = new AbortController();
  });
  afterEach(() => {
    lifetime.abort();
    vi.useRealTimers();
  });

  it('renders live terminal stats, featured cards and ticker, escaping hostile registry data', async () => {
    const hostile = '<img src=x onerror="alert(1)">';
    const reg = [
      entry({ assembly: 'BDGP6', organism: 'Drosophila melanogaster', bases: 143_726_002, chromosomes: 1870, assembly_level: 'Chromosome', signed: true, created_at: '2026-01-01T00:00:00Z' }),
      entry({ assembly: hostile, organism: hostile, bases: 5_000_000, chromosomes: 2, created_at: '2026-02-01T00:00:00Z' }),
      entry({ assembly: 'd', kind: 'delta' }),
    ];
    await refreshRegistry(document, {}, async () => reg, () => new Date(2026, 0, 1, 9, 5, 7));

    expect(text('.term [data-bind="assemblyCount"]')).toBe('2');
    expect(text('#genomes [data-bind="assemblyCount"]')).toBe('2');
    expect(text('[data-bind="dataAvail"]')).toBe('149 Mb');
    expect(text('[data-bind="organismCount"]')).toBe('2');
    expect(text('[data-bind="sequenceCount"]')).toBe('1,872');
    expect(text('[data-bind="signedRatio"]')).toBe('1/2');
    expect(document.querySelector<HTMLElement>('#signed-meter > span')!.style.width).toBe('50%');
    expect(text('[data-bind="netStatus"]')).toBe('live');
    expect(text('[data-bind="synced"]')).toBe('09:05:07');
    expect(document.querySelector('.term')!.getAttribute('data-net')).toBe('live');
    expect(document.getElementById('src-mirror')!.dataset.state).toBe('ok');

    const latest = [...document.querySelectorAll<HTMLAnchorElement>('#latest a')];
    expect(latest.map(a => a.querySelector('.latest-org')!.textContent)).toEqual([hostile, 'Drosophila melanogaster']);
    expect(latest[1]!.getAttribute('href')).toBe('/genomes/BDGP6');

    const cards = [...document.querySelectorAll<HTMLAnchorElement>('#featured a.fg')];
    expect(cards.map(c => c.querySelector('.fg-org')!.textContent)).toEqual(['Drosophila melanogaster', hostile]);
    expect(cards[1]!.getAttribute('href')).toBe(`/genomes/${encodeURIComponent(hostile)}`);
    expect(document.querySelector('img')).toBeNull();
    expect(cards[0]!.textContent).toContain('1,870 seq');
    expect(cards[0]!.querySelector('.fg-org')!.getAttribute('title')).toBe('Drosophila melanogaster');

    const halves = document.querySelectorAll('#ticker > span');
    expect(halves).toHaveLength(2);
    expect(halves[0]!.textContent).toBe(halves[1]!.textContent);
    expect(document.querySelectorAll('#ticker a')[0]!.getAttribute('tabindex')).toBe('-1');
    expect(document.getElementById('ticker')!.style.getPropertyValue('--ticker-duration')).toMatch(/^\d+s$/);
  });

  it('has no mock figures left in the hero terminal before data arrives', () => {
    const term = document.querySelector('.term')!.textContent!;
    for (const fake of ['example.org', '48,291', 'req/s', 'MB/s', 'Uptime', '[Tab]']) expect(term).not.toContain(fake);
    expect(document.querySelector('[data-bind="uptimeHero"], [data-bind="rps"], [data-bind="bw"]')).toBeNull();
  });

  it('keeps the existing DOM when the registry is unchanged between polls', async () => {
    const state = {};
    const reg = [entry({ assembly: 'A', organism: 'Alpha' })];
    await refreshRegistry(document, state, async () => reg);
    const card = document.querySelector('#featured a.fg');
    await refreshRegistry(document, state, async () => [...reg]);
    expect(document.querySelector('#featured a.fg')).toBe(card);
  });

  it('shows an offline state without wiping cards that already rendered', async () => {
    const state = {};
    await refreshRegistry(document, state, async () => {
      throw new Error('down');
    });
    expect(text('[data-bind="netStatus"]')).toBe('offline');
    expect(text('[data-bind="mirrorStatus"]')).toBe('registry unreachable');
    expect(document.querySelector('.term')!.getAttribute('data-net')).toBe('offline');
    expect(document.getElementById('src-mirror')!.dataset.state).toBe('down');
    expect(text('#featured')).toMatch(/unreachable/);
    expect(text('#latest')).toMatch(/unreachable/);
    expect(text('#ticker')).toMatch(/unreachable/);
    expect(document.querySelectorAll('#ticker > span')).toHaveLength(1);
    expect(document.getElementById('ticker')!.classList.contains('is-static')).toBe(true);
    expect(document.querySelectorAll('#featured .fg-skel, #latest .latest-skel')).toHaveLength(0);
    expect(document.querySelector('[aria-busy="true"]')).toBeNull();

    await refreshRegistry(document, state, async () => [entry({ assembly: 'A' })]);
    expect(document.getElementById('ticker')!.classList.contains('is-static')).toBe(false);
    expect(document.querySelectorAll('#ticker > span')).toHaveLength(2);
    await refreshRegistry(document, state, async () => {
      throw new Error('down again');
    });
    expect(document.querySelectorAll('#featured a.fg')).toHaveLength(1);
    expect(document.querySelectorAll('#latest a')).toHaveLength(1);
  });

  it('counts peers in the terminal and network section', async () => {
    await refreshNodes(document, async () => [node('a', true, 5), node('b', true, 7), node('c', false, 100)]);
    expect(text('#peers-status')).toBe('2 seeding · 12 segments');
    expect(document.getElementById('src-peers')!.dataset.state).toBe('ok');
    expect(text('[data-bind="swOnline"]')).toBe('2');
    expect(text('[data-bind="swOffline"]')).toBe('1');
    expect(text('[data-bind="swHeld"]')).toBe('12');
    expect(document.getElementById('net-counts')!.hidden).toBe(false);
    expect(document.getElementById('net-invite')!.hidden).toBe(true);
  });

  it('turns zero peers into an invitation instead of a row of zeros', async () => {
    await refreshNodes(document, async () => []);
    expect(document.getElementById('src-peers')!.dataset.state).toBe('empty');
    expect(text('#peers-status')).toMatch(/^none online yet · be the first to seed$/);
    expect(document.querySelector('#peers-status a')!.getAttribute('href')).toBe('#install');
    expect(document.getElementById('net-counts')!.hidden).toBe(true);
    expect(document.getElementById('net-invite')!.hidden).toBe(false);
    expect(text('#net-invite .cmd-text')).toBe('genomehub seed --tunnel');
    expect(document.querySelector('#network-graph svg')!.getAttribute('aria-label')).toMatch(/mirror is serving/);
  });

  it('reports an unreachable tracker instead of claiming zero peers', async () => {
    await refreshNodes(document, async () => {
      throw new Error('tracker down');
    });
    expect(text('#peers-status')).toBe('tracker unreachable');
    expect(document.getElementById('src-peers')!.dataset.state).toBe('down');
    expect(text('[data-bind="swOnline"]')).toBe('-');
    expect(document.getElementById('net-invite')!.hidden).toBe(true);
    expect(document.querySelector('#network-graph svg')!.getAttribute('aria-label')).toMatch(/^Tracker unreachable/);
  });

  it.each([
    [0, 0, 6, 0],
    [1, 1, 0, 1],
    [3, 3, 0, 6],
  ])('network sketch with %i peers has %i peer dots, %i empty slots and %i edges', (n, peers, slots, edges) => {
    const host = document.getElementById('network-graph')!;
    renderNetwork(host, Array.from({ length: n }, (_, i) => node(`n${i}`, true)).concat(node('off', false)));
    expect(host.querySelectorAll('circle.mirror')).toHaveLength(1);
    expect(host.querySelectorAll('circle.peer')).toHaveLength(peers);
    expect(host.querySelectorAll('circle.slot')).toHaveLength(slots);
    expect(host.querySelectorAll('line')).toHaveLength(edges);
  });

  it('sizes peers by segments held and rings them with their share of the catalog', () => {
    const host = document.getElementById('network-graph')!;
    const catalog = { genomes: 10, segments: 1000 };
    renderNetwork(host, { nodes: [node('small', true, 3), node('big', true, 900), node('gone', false, 50)], catalog });
    const peers = [...host.querySelectorAll<SVGGElement>('.net-node.is-peer')];
    expect(peers.map(p => p.getAttribute('aria-label'))).toEqual([
      'Peer big · online · 900 segments · 90% of the catalog · seen 1s ago',
      'Peer small · online · 3 segments · <1% of the catalog · seen 1s ago',
    ]);
    const radius = (g: Element) => Number(g.querySelector('circle.peer')!.getAttribute('r'));
    expect(radius(peers[0]!)).toBeGreaterThan(radius(peers[1]!));
    expect(peers.map(p => p.querySelector('.net-val')!.textContent)).toEqual(['90%', '<1%']);
    expect(peers[0]!.querySelector('circle.share')!.getAttribute('stroke-dasharray')).toBe('90.0 100');
    expect(host.querySelectorAll('.net-node.is-offline circle.off')).toHaveLength(1);
    expect(host.querySelector('.net-node.is-mirror')!.getAttribute('aria-label')).toBe('Mirror: public mirror · always on · holds all 10 genomes (1,000 segments)');
    for (const g of host.querySelectorAll('.net-node')) {
      expect(g.getAttribute('tabindex')).toBe('0');
      expect(g.getAttribute('role')).toBe('listitem');
    }
    expect(host.querySelector('[role="list"]')!.children).toHaveLength(4);
    expect(nodeRadius(1000, 1000)).toBe(nodeRadius(5000, 1000));
    expect(nodeRadius(0, 1000)).toBeLessThan(nodeRadius(10, 1000));
  });

  it('describes peers by host and how long ago they were seen', () => {
    expect(describeNode({ node_id: 'x', address: 'https://seeder.lab.org:8080/path', held: 1, age_seconds: 125, online: false })).toBe('seeder.lab.org:8080 · offline · 1 segment · last seen 2m ago');
  });

  it('shows node details on hover or focus and keeps focus across refreshes', async () => {
    const state: LandingState = { nodes: [node('a', true, 5), node('b', true, 9)] };
    drawNetwork(document, state);
    initNetworkInspector(document);
    const out = document.getElementById('net-inspect')!;
    expect(out.textContent).toBe('hover, tap or tab to a node for details');
    expect(text('[data-bind="netSummary"]')).toBe('2 online · 0 offline');
    const first = document.querySelector<SVGGElement>('.net-node.is-peer')!;
    first.focus();
    expect(out.textContent).toBe('Peer b · online · 9 segments · seen 1s ago');
    expect(out.classList.contains('active')).toBe(true);
    state.nodes = [node('a', true, 5), node('b', true, 12)];
    drawNetwork(document, state);
    expect((document.activeElement as Element).getAttribute('aria-label')).toBe('Peer b · online · 12 segments · seen 1s ago');
    (document.activeElement as SVGGElement).blur();
    expect(out.textContent).toBe('hover, tap or tab to a node for details');
    state.nodes = null;
    state.mirrorDown = true;
    drawNetwork(document, state);
    expect(out.textContent).toBe('tracker and registry unreachable · retrying shortly');
    expect(document.querySelector('.net-node.is-mirror.is-down')).not.toBeNull();
  });

  it('draws a connecting state before the tracker answers', () => {
    drawNetwork(document, {});
    expect(text('[data-bind="netSummary"]')).toBe('connecting');
    expect(document.querySelector('#network-graph svg')!.getAttribute('aria-label')).toBe('Network map: connecting to the tracker');
  });

  it('surfaces the newest publication date from the registry', async () => {
    await refreshRegistry(document, {}, async () => [entry({ assembly: 'A', created_at: '2026-06-15T11:00:00Z' }), entry({ assembly: 'B', created_at: '2026-03-01T00:00:00Z' })]);
    expect(text('[data-bind="newestDate"]')).toBe('2026-06-15');
    expect(document.querySelector<HTMLElement>('.freshness')!.hidden).toBe(false);
  });

  describe('search shortcut', () => {
    const press = (target: EventTarget, init: KeyboardEventInit = {}) => {
      const event = new KeyboardEvent('keydown', { key: '/', bubbles: true, cancelable: true, ...init });
      target.dispatchEvent(event);
      return event;
    };

    it('goes to the genome search on / and is advertised to assistive technology', () => {
      const navigate = vi.fn();
      initSearchShortcut(document, navigate, lifetime.signal);
      const event = press(document.body);
      expect(navigate).toHaveBeenCalledWith(SEARCH_URL);
      expect(event.defaultPrevented).toBe(true);
      expect(SEARCH_URL).toBe('/genomes#search');
      const link = document.querySelector('[aria-keyshortcuts="/"]')!;
      expect(link.getAttribute('href')).toBe(SEARCH_URL);
      expect(link.getAttribute('aria-label')).toBe('Search genomes');
    });

    it('stays out of the way while typing or with modifier keys', () => {
      const navigate = vi.fn();
      initSearchShortcut(document, navigate, lifetime.signal);
      const input = document.createElement('input');
      const editable = document.createElement('div');
      editable.setAttribute('contenteditable', 'true');
      document.body.append(input, editable);
      press(input);
      press(editable);
      press(document.body, { ctrlKey: true });
      press(document.body, { metaKey: true });
      press(document.body, { key: '?' });
      expect(navigate).not.toHaveBeenCalled();
    });
  });

  it('uses a taller layout for the network sketch on phones', () => {
    const host = document.getElementById('network-graph')!;
    renderNetwork(host, [], true);
    expect(host.querySelector('svg')!.getAttribute('viewBox')).toBe('0 0 400 320');
  });

  it('features curated organisms first, then the largest genomes', () => {
    const all = [entry({ assembly: 'small', bases: 1 }), entry({ assembly: 'big', bases: 9 }), entry({ assembly: 'SARS-CoV-2', bases: 2 })];
    expect(pickFeatured(all, 2).map(e => e.assembly)).toEqual(['SARS-CoV-2', 'big']);
  });

  it('lists the newest manifests first and keeps registry order for undated ones', () => {
    const all = [entry({ assembly: 'a' }), entry({ assembly: 'b', created_at: '2026-01-02T00:00:00Z' }), entry({ assembly: 'c' }), entry({ assembly: 'd', kind: 'delta', created_at: '2027-01-01T00:00:00Z' })];
    expect(pickLatest(all).map(e => e.assembly)).toEqual(['b', 'a', 'c']);
  });

  it('summarises the catalog without counting deltas', () => {
    expect(catalogStats([entry({ organism: 'O', chromosomes: 3, signed: true }), entry({ assembly: 'Y', organism: 'O', bases: 5 }), entry({ assembly: 'Z', kind: 'delta', bases: 99 })])).toEqual({
      genomes: 2,
      organisms: 1,
      sequences: 3,
      bases: 1005,
      signed: 1,
      segments: 2,
      newest: undefined,
    });
  });

  describe('copy buttons', () => {
    it('copies the command, labels the button and announces the result', async () => {
      vi.useFakeTimers();
      const writeText = vi.fn(async () => {});
      initCopyButtons(document, () => ({ writeText }));
      const btn = document.querySelector<HTMLButtonElement>('#how .copy-btn')!;
      expect(btn.getAttribute('aria-label')).toBe('Copy genomehub download R64-1-1');
      btn.click();
      await vi.advanceTimersByTimeAsync(60);
      expect(writeText).toHaveBeenCalledWith('genomehub download R64-1-1');
      expect(btn.textContent).toBe('copied ✓');
      expect(text('#copy-status')).toBe('Copied to clipboard');
      expect(btn.classList.contains('copied')).toBe(true);
      await vi.advanceTimersByTimeAsync(1300);
      expect(btn.textContent).toBe('copied ✓');
      await vi.advanceTimersByTimeAsync(300);
      expect(btn.textContent).toBe('copy');
      expect(btn.classList.contains('copied')).toBe(false);
    });

    it('selects the command for manual copying when the clipboard is unavailable', async () => {
      vi.useFakeTimers();
      initCopyButtons(document, () => undefined);
      const btn = document.querySelector<HTMLButtonElement>('#net-invite .copy-btn')!;
      btn.click();
      await vi.advanceTimersByTimeAsync(60);
      expect(btn.textContent).toBe('copy failed');
      expect(btn.classList.contains('failed')).toBe(true);
      expect(document.getSelection()!.toString()).toBe('genomehub seed --tunnel');
      expect(text('#copy-status')).toMatch(/Copy failed/);
    });

    it('covers every shell command on the page', () => {
      const lines = [...document.querySelectorAll('.cmdline')];
      expect(lines.length).toBeGreaterThanOrEqual(6);
      for (const line of lines) expect(line.querySelector('.copy-btn')).not.toBeNull();
    });
  });

  describe('install tabs', () => {
    it('shows the install command for the visitor platform and switches with arrow keys', () => {
      initInstallTabs(document, detectOs('Mozilla/5.0 (Windows NT 10.0; Win64; x64)'));
      const win = document.getElementById('os-tab-windows')!;
      const unix = document.getElementById('os-tab-unix')!;
      expect(win.getAttribute('aria-selected')).toBe('true');
      expect(document.getElementById('os-panel-windows')!.hidden).toBe(false);
      expect(document.getElementById('os-panel-unix')!.hidden).toBe(true);
      expect(text('#os-shell')).toBe('PowerShell');

      win.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }));
      expect(unix.getAttribute('aria-selected')).toBe('true');
      expect(unix.tabIndex).toBe(0);
      expect(win.tabIndex).toBe(-1);
      expect(document.activeElement).toBe(unix);
      expect(text('#os-shell')).toBe('sh');
    });

    it('defaults to macOS / Linux elsewhere and matches the configured one-liners', () => {
      expect(detectOs('Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0)')).toBe('unix');
      expect(detectOs('Mozilla/5.0 (Linux; Android 14; Pixel 7)')).toBe('unix');
      expect(text('[data-bind="installCmd"]')).toBe(INSTALL_CMD);
      expect(text('[data-bind="installCmdWindows"]')).toBe(INSTALL_CMD_WINDOWS);
      expect(INSTALL_CMD_WINDOWS).toMatch(/^irm https:\/\/raw\.githubusercontent\.com\/.+\/install\.ps1 \| iex$/);
    });
  });

  describe('mobile menu', () => {
    it('toggles, closes on Escape with focus back on the button, and closes after picking a link', () => {
      initNav(document, lifetime.signal);
      const toggle = document.querySelector<HTMLButtonElement>('.nav-toggle')!;
      const nav = document.querySelector('nav')!;
      expect(toggle.getAttribute('aria-controls')).toBe('nav-menu');
      toggle.click();
      expect(toggle.getAttribute('aria-expanded')).toBe('true');
      expect(nav.classList.contains('open')).toBe(true);
      expect(document.activeElement).toBe(document.querySelector('#nav-menu a'));
      expect(document.documentElement.classList.contains('nav-locked')).toBe(true);

      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }));
      expect(toggle.getAttribute('aria-expanded')).toBe('false');
      expect(document.activeElement).toBe(toggle);
      expect(document.documentElement.classList.contains('nav-locked')).toBe(false);

      toggle.click();
      document.querySelector<HTMLAnchorElement>('#nav-menu a')!.dispatchEvent(new FocusEvent('focusout', { bubbles: true, relatedTarget: document.querySelector('.hero a') }));
      expect(nav.classList.contains('open')).toBe(false);

      toggle.click();
      document.querySelector<HTMLAnchorElement>('#nav-menu a[href="#install"]')!.click();
      expect(nav.classList.contains('open')).toBe(false);

      toggle.click();
      document.getElementById('features')!.click();
      expect(nav.classList.contains('open')).toBe(false);
    });
  });

  it('hides decorative text from assistive technology', () => {
    expect(document.querySelector('#hero-seq')!.closest('[aria-hidden="true"]')).not.toBeNull();
    expect(document.querySelector('.caret')!.getAttribute('aria-hidden')).toBe('true');
    expect(document.querySelector('.ticker-wrap')!.getAttribute('aria-hidden')).toBe('true');
    expect(document.querySelectorAll('.term-tabs, .term-status')).toHaveLength(0);
    for (const kbd of document.querySelectorAll('kbd')) expect(kbd.closest('[aria-keyshortcuts], .kbd-hint')).not.toBeNull();
  });

  it('labels nav links after the sections they open', () => {
    for (const a of document.querySelectorAll<HTMLAnchorElement>('#nav-menu a[href^="#"]')) {
      const section = document.querySelector(a.getAttribute('href')!)!;
      expect(section, a.href).not.toBeNull();
      const kicker = section.querySelector('.kicker')?.textContent?.toLowerCase() ?? '';
      expect(kicker.includes(a.textContent!.toLowerCase()) || a.textContent === 'Install', a.textContent!).toBe(true);
    }
  });
});
