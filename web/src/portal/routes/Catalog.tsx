import { useEffect, useMemo, useRef, useState } from 'preact/hooks';
import { useLocation } from 'preact-iso';
import { formatBp, formatCount, plural } from '../../shared/format';
import { SORT_LABELS, filterCatalog, taxonFacets, levelFacets, queryFromSearch, searchFromQuery } from '../../shared/search';
import type { CatalogQuery, Facet, SortKey } from '../../shared/search';
import type { RegistryEntry } from '../../shared/types';
import { useRegistry, useTitle } from '../data';
import { EmptyState, ErrorState, PageHeader } from '../components/ui';

const PAGE = 50;

export function Catalog() {
  useTitle('Genomes');
  const [registry, retry] = useRegistry();
  const loc = useLocation();
  const query = queryFromSearch(loc.query);

  const [text, setText] = useState(query.q);
  const routedQ = useRef(query.q);
  useEffect(() => {
    if (query.q !== routedQ.current) setText(query.q);
    routedQ.current = query.q;
  }, [query.q]);
  const latest = useRef({ query, text });
  latest.current = { query, text };
  const setQuery = (next: Partial<CatalogQuery>, push = false) => {
    const { query: q, text: t } = latest.current;
    const target = { ...q, q: t, ...next };
    routedQ.current = target.q;
    loc.route(`/genomes${searchFromQuery(target)}`, !push);
  };
  const clearFilters = () => {
    setText('');
    routedQ.current = '';
    loc.route('/genomes', false);
  };
  useEffect(() => {
    if (text === query.q) return;
    const t = setTimeout(() => setQuery({ q: text }), 150);
    return () => clearTimeout(t);
  }, [text]);

  const inputRef = useRef<HTMLInputElement>(null);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const target = e.target as HTMLElement | null;
      if (e.key === '/' && !e.metaKey && !e.ctrlKey && !target?.closest('input, textarea, select, [contenteditable]')) {
        e.preventDefault();
        inputRef.current?.focus();
      }
    };
    window.addEventListener('keydown', onKey);
    if (window.location.hash === '#search') {
      inputRef.current?.focus();
      history.replaceState(history.state, '', window.location.pathname + window.location.search);
    }
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  const all = registry.data ?? [];
  const manifests = useMemo(() => all.filter(e => e.kind === 'manifest'), [all]);
  const effective = { ...query, q: text };
  const results = useMemo(() => filterCatalog(all, effective), [all, effective.q, effective.group, effective.level, effective.sort]);
  const taxa = useMemo(() => taxonFacets(all, query.group), [all, query.group]);
  const levels = useMemo(() => levelFacets(all), [all]);
  const totalBases = useMemo(() => manifests.reduce((s, e) => s + e.bases, 0), [manifests]);
  const signedCount = useMemo(() => manifests.filter(e => e.signed).length, [manifests]);

  const [limit, setLimit] = useState(PAGE);
  useEffect(() => setLimit(PAGE), [effective.q, query.group, query.level, query.sort]);

  const filtered = text.trim() !== '' || query.group !== '' || query.level !== '';

  return (
    <div class="page">
      <PageHeader kicker="Catalog" title="Reference genomes">
        {registry.status === 'ready' ? (
          <>
            {plural(manifests.length, 'assembly', 'assemblies')} · {formatBp(totalBases)} of sequence ·{' '}
            {signedCount === manifests.length ? 'all signed and verified end to end' : `${formatCount(signedCount)} with a published signature`} · no account needed
          </>
        ) : (
          'Every assembly published to the network.'
        )}
      </PageHeader>

      <div class="toolbar">
        <label class="search">
          <span class="visually-hidden">Search genomes</span>
          <span class="search-icon" aria-hidden="true">
            ⌕
          </span>
          <input
            ref={inputRef}
            id="search"
            type="search"
            aria-keyshortcuts="/"
            value={text}
            onInput={e => setText(e.currentTarget.value)}
            placeholder="Organism, accession, taxon…"
            autocomplete="off"
            spellcheck={false}
          />
          <kbd aria-hidden="true">/</kbd>
        </label>
        <label class="select">
          <span class="select-label">Sort</span>
          <select value={query.sort} onChange={e => setQuery({ sort: e.currentTarget.value as SortKey })}>
            {(Object.keys(SORT_LABELS) as SortKey[]).map(k => (
              <option key={k} value={k}>
                {SORT_LABELS[k]}
              </option>
            ))}
          </select>
        </label>
      </div>

      {taxa.domains.length > 0 && (
        <FacetRow label="Taxon" facets={taxa.domains} value={taxa.domain} onChange={group => setQuery({ group }, true)} />
      )}
      {taxa.subgroups.length > 0 && (
        <FacetRow
          label=""
          facets={taxa.subgroups}
          value={taxa.subgroups.some(f => f.value.toLowerCase() === query.group.toLowerCase()) ? query.group : ''}
          allLabel={`All ${taxa.domain}`}
          onChange={group => setQuery({ group: group || taxa.domain }, true)}
          nested
        />
      )}
      {levels.length > 0 && <FacetRow label="Level" facets={levels} value={query.level} onChange={level => setQuery({ level }, true)} />}

      {registry.status === 'error' ? (
        <ErrorState title="The catalog could not be loaded." error={registry.error} onRetry={retry} />
      ) : registry.status === 'loading' ? (
        <SkeletonList />
      ) : (
        <>
          <div class="result-meta" aria-live="polite">
            <span>{filtered ? `${formatCount(results.length)} of ${formatCount(manifests.length)}` : plural(manifests.length, 'genome')}</span>
            {filtered && (
              <button type="button" class="link-btn" onClick={clearFilters}>
                clear filters
              </button>
            )}
          </div>
          {results.length === 0 ? (
            <EmptyState title={manifests.length ? 'No genomes match these filters.' : 'No genomes have been published yet.'}>
              {manifests.length > 0 && <p>Try a broader term, or search by NCBI accession (GCF_…) or taxon (e.g. “Fungi”).</p>}
            </EmptyState>
          ) : (
            <GenomeList entries={results.slice(0, limit)} />
          )}
          {results.length > limit && (
            <div class="more">
              <button type="button" class="btn btn-ghost" onClick={() => setLimit(l => l + PAGE)}>
                [ Show {Math.min(PAGE, results.length - limit)} more ]
              </button>
            </div>
          )}
        </>
      )}
    </div>
  );
}

function FacetRow({
  label,
  facets,
  value,
  onChange,
  allLabel = 'All',
  nested = false,
}: {
  label: string;
  facets: Facet[];
  value: string;
  onChange: (v: string) => void;
  allLabel?: string;
  nested?: boolean;
}) {
  return (
    <div class={`facets${nested ? ' facets-nested' : ''}`} role="group" aria-label={nested ? `Filter within ${allLabel.replace(/^All /, '')}` : `Filter by ${label.toLowerCase()}`}>
      <span class="facets-label" aria-hidden={nested}>
        {nested ? '└' : label}
      </span>
      <button type="button" class={`chip${value === '' ? ' on' : ''}`} aria-pressed={value === ''} onClick={() => onChange('')}>
        {allLabel}
      </button>
      {facets.map(f => {
        const on = value.toLowerCase() === f.value.toLowerCase();
        return (
          <button key={f.value} type="button" class={`chip${on ? ' on' : ''}`} aria-pressed={on} onClick={() => onChange(on ? '' : f.value)}>
            {f.value}
            <span class="chip-count">{f.count}</span>
          </button>
        );
      })}
    </div>
  );
}

export function GenomeList({ entries }: { entries: RegistryEntry[] }) {
  const showLevel = entries.some(e => e.assembly_level);
  const showSeqs = entries.some(e => e.chromosomes !== undefined);
  const cols = ['minmax(0,2.3fr)', 'minmax(0,1.6fr)', showLevel && 'minmax(0,1.1fr)', showSeqs && '92px', '92px'].filter(Boolean).join(' ');
  return (
    <div class="glist" style={{ '--cols': cols }}>
      <div class="glist-head" aria-hidden="true">
        <span>Organism</span>
        <span>Assembly</span>
        {showLevel && <span>Level</span>}
        {showSeqs && <span class="num">Sequences</span>}
        <span class="num">Size</span>
      </div>
      <ul>
        {entries.map(e => (
          <li key={e.assembly}>
            <a class="grow-row" href={`/genomes/${encodeURIComponent(e.assembly)}`}>
              <span class="g-org">
                <em>{e.organism ?? e.assembly}</em>
                {e.lineage?.family && <span class="g-tax">{e.lineage.family}</span>}
              </span>
              <span class="g-asm">
                <span class="g-asm-name">
                  {e.assembly}
                  {e.signed && (
                    <span class="g-signed" title="Signed by the origin key">
                      {' '}
                      ✓
                    </span>
                  )}
                </span>
                {e.accession && <span class="g-acc">{e.accession}</span>}
              </span>
              {showLevel && <span class="g-level">{e.assembly_level ?? ''}</span>}
              {showSeqs && <span class="num g-seqs">{e.chromosomes !== undefined ? formatCount(e.chromosomes) : ''}</span>}
              <span class="num g-size">{formatBp(e.bases)}</span>
            </a>
          </li>
        ))}
      </ul>
    </div>
  );
}

function SkeletonList() {
  return (
    <div class="glist is-loading" aria-busy="true" aria-label="Loading catalog">
      <ul>
        {Array.from({ length: 8 }, (_, i) => (
          <li key={i}>
            <div class="grow-row">
              <span class="sk" style={{ width: `${55 + ((i * 17) % 35)}%` }} />
              <span class="sk" style={{ width: '60%' }} />
              <span class="sk" style={{ width: '50%' }} />
              <span class="sk num" style={{ width: '30%' }} />
              <span class="sk num" style={{ width: '45%' }} />
            </div>
          </li>
        ))}
      </ul>
    </div>
  );
}

