import { beforeEach, describe, expect, it } from 'vitest';
import { pickFeatured, refreshNodes, refreshRegistry, renderNetwork } from './main';
import type { NodeView, RegistryEntry } from '../shared/types';

const entry = (over: Partial<RegistryEntry>): RegistryEntry => ({ assembly: 'X', version: 1, segments: 1, bases: 1000, kind: 'manifest', ...over });
const node = (id: string, online: boolean, held = 10): NodeView => ({ node_id: id, address: `https://${id}`, held, age_seconds: 1, online });

function page() {
  document.body.innerHTML = `
    <span data-bind="assemblyCount">-</span><span data-bind="assemblyCount">-</span>
    <span data-bind="dataAvail">-</span><span data-bind="netStatus">-</span>
    <span data-bind="nodeCount">-</span><span data-bind="swOnline"></span><span data-bind="swOffline"></span><span data-bind="swHeld"></span>
    <div id="featured"></div><div id="ticker"></div><div id="network-graph"></div>`;
}

const text = (sel: string) => document.querySelector(sel)?.textContent;

describe('landing', () => {
  beforeEach(page);

  it('renders stats, featured cards and ticker, escaping hostile registry data', async () => {
    const hostile = '<img src=x onerror="alert(1)">';
    const reg = [
      entry({ assembly: 'BDGP6', organism: 'Drosophila melanogaster', bases: 143_726_002, chromosomes: 1870, assembly_level: 'Chromosome' }),
      entry({ assembly: hostile, organism: hostile, bases: 5_000_000 }),
      entry({ assembly: 'd', kind: 'delta' }),
    ];
    await refreshRegistry(document, {}, async () => reg);

    expect(text('[data-bind="assemblyCount"]')).toBe('2');
    expect(document.querySelectorAll('[data-bind="assemblyCount"]')[1]!.textContent).toBe('2');
    expect(text('[data-bind="dataAvail"]')).toBe('149 Mb');
    expect(text('[data-bind="netStatus"]')).toBe('online');

    const cards = [...document.querySelectorAll<HTMLAnchorElement>('#featured a.fg')];
    // Curated model organisms come first; deltas never appear.
    expect(cards.map(c => c.querySelector('.fg-org')!.textContent)).toEqual(['Drosophila melanogaster', hostile]);
    expect(cards[0]!.getAttribute('href')).toBe('/genomes/BDGP6');
    expect(cards[1]!.getAttribute('href')).toBe(`/genomes/${encodeURIComponent(hostile)}`);
    expect(document.querySelector('img')).toBeNull();
    expect(cards[0]!.textContent).toContain('1,870 seq');

    const halves = document.querySelectorAll('#ticker > span');
    expect(halves).toHaveLength(2);
    expect(halves[0]!.textContent).toBe(halves[1]!.textContent);
    expect(document.querySelectorAll('#ticker a')[0]!.getAttribute('tabindex')).toBe('-1');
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
    expect(text('#featured')).toMatch(/unreachable/);

    await refreshRegistry(document, state, async () => [entry({ assembly: 'A' })]);
    await refreshRegistry(document, state, async () => {
      throw new Error('down again');
    });
    expect(document.querySelectorAll('#featured a.fg')).toHaveLength(1);
  });

  it('counts peers and survives an unreachable tracker', async () => {
    await refreshNodes(document, async () => [node('a', true, 5), node('b', true, 7), node('c', false, 100)]);
    expect(text('[data-bind="nodeCount"]')).toBe('2');
    expect(text('[data-bind="swOffline"]')).toBe('1');
    expect(text('[data-bind="swHeld"]')).toBe('12');

    await refreshNodes(document, async () => {
      throw new Error('tracker down');
    });
    expect(text('[data-bind="nodeCount"]')).toBe('0');
    expect(document.querySelectorAll('#network-graph circle')).toHaveLength(1); // the mirror only
  });

  it.each([
    [0, 1, 0],
    [1, 2, 1],
    [3, 4, 6], // spokes + ring
  ])('network sketch with %i peers has %i dots and %i edges', (n, dots, edges) => {
    const host = document.getElementById('network-graph')!;
    renderNetwork(host, Array.from({ length: n }, (_, i) => node(`n${i}`, true)).concat(node('off', false)));
    expect(host.querySelectorAll('circle')).toHaveLength(dots);
    expect(host.querySelectorAll('line')).toHaveLength(edges);
    expect(host.querySelector('svg')!.getAttribute('aria-label')).toBe(`${n} peers online around the mirror`);
  });

  it('features curated organisms first, then the largest genomes', () => {
    const all = [entry({ assembly: 'small', bases: 1 }), entry({ assembly: 'big', bases: 9 }), entry({ assembly: 'SARS-CoV-2', bases: 2 })];
    expect(pickFeatured(all, 2).map(e => e.assembly)).toEqual(['SARS-CoV-2', 'big']);
  });
});
