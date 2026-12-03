import { LINEAGE_RANKS } from './types';
import type { RegistryEntry } from './types';

export type SortKey = 'organism' | 'assembly' | 'size' | 'newest';
export const SORT_LABELS: Record<SortKey, string> = {
  organism: 'Organism A-Z',
  assembly: 'Assembly A-Z',
  size: 'Largest first',
  newest: 'Newest first',
};

export interface CatalogQuery {
  q: string;
  /** Taxonomic group: a lineage name at any rank, e.g. "Fungi" or "Brassicaceae". */
  group: string;
  level: string;
  sort: SortKey;
}

export const EMPTY_QUERY: CatalogQuery = { q: '', group: '', level: '', sort: 'organism' };

const fold = (s: string) => s.normalize('NFKD').replace(/[̀-ͯ]/g, '').toLowerCase();

/** All the text a free-text search should hit for one genome. */
export function searchText(e: RegistryEntry): string {
  const parts: (string | number | undefined)[] = [e.assembly, e.organism, e.accession, e.source, e.assembly_level, e.taxonomy_id];
  if (e.lineage) for (const r of LINEAGE_RANKS) parts.push(e.lineage[r]);
  return fold(parts.filter(p => p !== undefined && p !== '').join(' '));
}

/** Every whitespace-separated term must appear (AND), so "aspergillus fung" narrows. */
export function matchesText(e: RegistryEntry, q: string): boolean {
  const terms = fold(q).split(/\s+/).filter(Boolean);
  if (!terms.length) return true;
  const hay = searchText(e);
  return terms.every(t => hay.includes(t));
}

export function inGroup(e: RegistryEntry, group: string): boolean {
  if (!group) return true;
  const g = fold(group);
  return LINEAGE_RANKS.some(r => e.lineage?.[r] !== undefined && fold(e.lineage[r]!) === g);
}

const byText = (a?: string, b?: string) => (a ?? '').localeCompare(b ?? '', 'en', { sensitivity: 'base' });

export function sortEntries(list: RegistryEntry[], sort: SortKey): RegistryEntry[] {
  const out = [...list];
  switch (sort) {
    case 'assembly':
      return out.sort((a, b) => byText(a.assembly, b.assembly));
    case 'size':
      return out.sort((a, b) => b.bases - a.bases || byText(a.assembly, b.assembly));
    case 'newest':
      return out.sort((a, b) => (b.created_at ?? '').localeCompare(a.created_at ?? '') || byText(a.assembly, b.assembly));
    case 'organism':
      return out.sort((a, b) => byText(a.organism ?? a.assembly, b.organism ?? b.assembly) || byText(a.assembly, b.assembly));
  }
}

export function filterCatalog(all: RegistryEntry[], query: CatalogQuery): RegistryEntry[] {
  const list = all.filter(e => e.kind === 'manifest' && matchesText(e, query.q) && inGroup(e, query.group) && (!query.level || e.assembly_level === query.level));
  return sortEntries(list, query.sort);
}

export interface Facet {
  value: string;
  count: number;
}

const tally = (values: (string | undefined)[]): Facet[] => {
  const counts = new Map<string, number>();
  for (const v of values) if (v) counts.set(v, (counts.get(v) ?? 0) + 1);
  return [...counts].map(([value, count]) => ({ value, count })).sort((a, b) => b.count - a.count || byText(a.value, b.value));
};

/** The second facet level under a domain: kingdom, or phylum where NCBI has no kingdom (most protists). */
const subgroupOf = (e: RegistryEntry) => e.lineage?.kingdom ?? e.lineage?.phylum;

export interface TaxonFacets {
  domains: Facet[];
  /** The domain the current group belongs to ('' when no group is selected). */
  domain: string;
  /** Kingdoms/phyla inside `domain`; empty until a domain is chosen. */
  subgroups: Facet[];
}

/**
 * Taxonomic filter chips as a two-level tree: the domains (Eukaryota,
 * Bacteria, Archaea, Viruses), then, once one is picked, its kingdoms or phyla.
 * `group` may name either level; picking "Fungi" keeps Eukaryota expanded.
 */
export function taxonFacets(all: RegistryEntry[], group: string): TaxonFacets {
  const manifests = all.filter(e => e.kind === 'manifest');
  const domains = tally(manifests.map(e => e.lineage?.domain));
  const g = fold(group);
  let domain = '';
  if (g) {
    const hit = manifests.find(e => e.lineage && LINEAGE_RANKS.some(r => e.lineage![r] !== undefined && fold(e.lineage![r]!) === g));
    domain = hit?.lineage?.domain ?? '';
  }
  const subgroups = domain ? tally(manifests.filter(e => e.lineage?.domain === domain).map(subgroupOf)) : [];
  // A lone subgroup adds nothing beyond the domain chip itself.
  return { domains, domain, subgroups: subgroups.length > 1 ? subgroups : [] };
}

export const levelFacets = (all: RegistryEntry[]): Facet[] => tally(all.filter(e => e.kind === 'manifest').map(e => e.assembly_level));

/** Catalog state <-> URL query string, so filtered views are linkable. */
export function queryFromSearch(params: Record<string, string | undefined>): CatalogQuery {
  const sort = params.sort as SortKey | undefined;
  return {
    q: params.q ?? '',
    group: params.group ?? '',
    level: params.level ?? '',
    sort: sort && sort in SORT_LABELS ? sort : 'organism',
  };
}

export function searchFromQuery(q: CatalogQuery): string {
  const p = new URLSearchParams();
  if (q.q.trim()) p.set('q', q.q.trim());
  if (q.group) p.set('group', q.group);
  if (q.level) p.set('level', q.level);
  if (q.sort !== 'organism') p.set('sort', q.sort);
  const s = p.toString();
  return s ? `?${s}` : '';
}
