import { describe, expect, it } from 'vitest';
import { decodeClientCompat, decodeNodes, decodeRegistry, decodeSummary, nodeStatusUrl } from './api';
import { formatBp, formatBytes, formatDuration } from './format';
import { filterCatalog, taxonFacets, levelFacets, queryFromSearch, searchFromQuery, EMPTY_QUERY } from './search';
import type { RegistryEntry } from './types';

const entry = (over: Partial<RegistryEntry>): RegistryEntry => ({ assembly: 'X', version: 1, segments: 1, bases: 1, kind: 'manifest', ...over });

const catalog: RegistryEntry[] = [
  entry({ assembly: 'ASM1142v1', organism: 'Aspergillus nidulans FGSC A4', accession: 'GCF_000011425.1', bases: 29_828_291, assembly_level: 'Chromosome', lineage: { domain: 'Eukaryota', kingdom: 'Fungi', family: 'Aspergillaceae' }, created_at: '2026-06-01T00:00:00Z' }),
  entry({ assembly: 'ASM19595v2', organism: 'Mycobacterium tuberculosis H37Rv', bases: 4_411_532, assembly_level: 'Complete Genome', lineage: { domain: 'Bacteria', phylum: 'Actinomycetota' }, created_at: '2026-07-01T00:00:00Z' }),
  entry({ assembly: 'TAIR10', organism: 'Arabidopsis thaliana', bases: 119_146_348, assembly_level: 'Chromosome', lineage: { domain: 'Eukaryota', kingdom: 'Viridiplantae', family: 'Brassicaceae' } }),
  entry({ assembly: 'TAIR10.delta', kind: 'delta' }),
];

describe('decodeRegistry', () => {
  it('keeps well-formed entries, coerces fields, drops junk and duplicates', () => {
    const out = decodeRegistry([
      { assembly: 'A', organism: 'Org', version: 2, segments: 5, bases: 10, kind: 'manifest', signed: true, lineage: { domain: 'Bacteria', genus: 7 } },
      { assembly: 'A', organism: 'dup' },
      { organism: 'no assembly' },
      null,
      'string',
      { assembly: '<img src=x onerror=alert(1)>', bases: -5, segments: 'many', created_at: 'not a date' },
    ]);
    expect(out).toHaveLength(2);
    expect(out[0]).toMatchObject({ assembly: 'A', version: 2, signed: true, lineage: { domain: 'Bacteria' } });
    expect(out[0]!.lineage).not.toHaveProperty('genus');
    expect(out[1]).toMatchObject({ bases: 0, segments: 0, version: 1, signed: false, created_at: undefined });
    expect(decodeRegistry({ not: 'an array' })).toEqual([]);
    const links = decodeRegistry([
      { assembly: 'a', annotation_url: 'javascript:alert(1)' },
      { assembly: 'b', annotation_url: 'https://ftp.ncbi.nlm.nih.gov/x.gff.gz' },
      { assembly: 'c', annotation_url: 'data:text/html,<script>' },
    ]);
    expect(links.map(e => e.annotation_url)).toEqual([undefined, 'https://ftp.ncbi.nlm.nih.gov/x.gff.gz', undefined]);
  });

  it('decodes a summary and skips malformed sequences', () => {
    const s = decodeSummary({ assembly: 'A', sequences: [{ name: 'chr1', length: 10, segments: 1 }, { name: 'bad' }, 5] });
    expect(s?.sequences).toEqual([{ name: 'chr1', length: 10, segments: 1 }]);
    expect(decodeSummary({ sequences: [] })).toBeUndefined();
  });

  it('treats a null tracker response as no nodes', () => {
    expect(decodeNodes(null)).toEqual([]);
    expect(decodeNodes([{ node_id: 'n1', address: 'https://a', held: 3, age_seconds: 4, online: true }, { address: 'x' }])).toHaveLength(1);
  });
});

describe('decodeClientCompat', () => {
  it('reads the minimum version and optional message', () => {
    expect(decodeClientCompat({ min_version: '0.6.1' })).toEqual({ minVersion: '0.6.1' });
    expect(decodeClientCompat({ min_version: 'v0.7.0', message: ' Key rotated. ' })).toEqual({ minVersion: '0.7.0', message: 'Key rotated.' });
  });
  it('treats anything malformed as no requirement', () => {
    for (const bad of [null, 'x', [], {}, { min_version: 'soon' }, { min_version: '0.6' }, { min_version: 61 }, { min_version: '0.6.1-rc1' }]) {
      expect(decodeClientCompat(bad)).toBeUndefined();
    }
  });
});

describe('nodeStatusUrl', () => {
  it('only allows fetches the browser will actually permit', () => {
    expect(nodeStatusUrl('https://node.example.org:7741/', 'https:')).toBe('https://node.example.org:7741/status');
    expect(nodeStatusUrl('http://1.2.3.4:7741', 'https:')).toBeUndefined();
    expect(nodeStatusUrl('http://localhost:7741', 'http:')).toBe('http://localhost:7741/status');
    expect(nodeStatusUrl('javascript:alert(1)', 'https:')).toBeUndefined();
    expect(nodeStatusUrl('https://user:pw@host', 'https:')).toBeUndefined();
    expect(nodeStatusUrl('not a url', 'https:')).toBeUndefined();
  });
});

describe('catalog search', () => {
  it('matches every term across organism, accession and lineage', () => {
    const names = (q: string) => filterCatalog(catalog, { ...EMPTY_QUERY, q }).map(e => e.assembly);
    expect(names('aspergillus fungi')).toEqual(['ASM1142v1']);
    expect(names('GCF_000011425')).toEqual(['ASM1142v1']);
    expect(names('brassicaceae')).toEqual(['TAIR10']);
    expect(names('complete genome')).toEqual(['ASM19595v2']);
    expect(names('')).toEqual(['TAIR10', 'ASM1142v1', 'ASM19595v2']); // organism A-Z, deltas excluded
  });

  it('filters by taxonomic group and level, and sorts', () => {
    const q = (over: Partial<typeof EMPTY_QUERY>) => filterCatalog(catalog, { ...EMPTY_QUERY, ...over }).map(e => e.assembly);
    expect(q({ group: 'Eukaryota' })).toEqual(['TAIR10', 'ASM1142v1']);
    expect(q({ group: 'fungi' })).toEqual(['ASM1142v1']);
    expect(q({ level: 'Chromosome', sort: 'size' })).toEqual(['TAIR10', 'ASM1142v1']);
    expect(q({ sort: 'newest' })).toEqual(['ASM19595v2', 'ASM1142v1', 'TAIR10']);
  });

  it('builds taxon facets as a two-level tree', () => {
    const top = taxonFacets(catalog, '');
    expect(top.domains.map(f => `${f.value}:${f.count}`)).toEqual(['Eukaryota:2', 'Bacteria:1']);
    expect(top.subgroups).toEqual([]);
    const euk = taxonFacets(catalog, 'eukaryota');
    expect(euk.domain).toBe('Eukaryota');
    expect(euk.subgroups.map(f => f.value)).toEqual(['Fungi', 'Viridiplantae']);
    // Selecting a subgroup (or any deeper rank) keeps its domain expanded.
    expect(taxonFacets(catalog, 'Fungi').domain).toBe('Eukaryota');
    expect(taxonFacets(catalog, 'Brassicaceae').subgroups.map(f => f.value)).toEqual(['Fungi', 'Viridiplantae']);
    // A domain with a single subgroup does not expand.
    expect(taxonFacets(catalog, 'Bacteria').subgroups).toEqual([]);
    expect(levelFacets(catalog).map(f => f.value)).toEqual(['Chromosome', 'Complete Genome']);
  });

  it('round-trips through the URL', () => {
    const q = { q: 'arabidopsis', group: 'Eukaryota', level: '', sort: 'size' as const };
    const s = searchFromQuery(q);
    expect(s).toBe('?q=arabidopsis&group=Eukaryota&sort=size');
    expect(queryFromSearch(Object.fromEntries(new URLSearchParams(s)))).toEqual(q);
    expect(queryFromSearch({ sort: 'bogus' }).sort).toBe('organism');
    expect(searchFromQuery(EMPTY_QUERY)).toBe('');
  });
});

describe('format', () => {
  it('formats base pairs, bytes and durations', () => {
    expect(formatBp(2_821_361)).toBe('2.82 Mb');
    expect(formatBp(119_146_348)).toBe('119 Mb');
    expect(formatBp(3_100_000_000)).toBe('3.10 Gb');
    expect(formatBp(512)).toBe('512 bp');
    expect(formatBytes(1536)).toBe('1.5 KiB');
    expect(formatDuration(59)).toBe('59s');
    expect(formatDuration(3720)).toBe('1h 2m');
    expect(formatDuration(200_000)).toBe('2d 7h');
  });
});
