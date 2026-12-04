import { useMemo, useState } from 'preact/hooks';
import { useRoute } from 'preact-iso';
import { HttpError, loadSummary } from '../../shared/api';
import { buildDownloadCommand, checkRegion, OUTPUT_LABELS } from '../../shared/command';
import type { OutputFormat } from '../../shared/command';
import { INSTALL_CMD, ORIGIN_KEY, PUBLIC_MIRROR } from '../../shared/config';
import { formatBp, formatCount, formatDate, plural } from '../../shared/format';
import { LINEAGE_RANKS } from '../../shared/types';
import type { GenomeSummary, RegistryEntry, SequenceSummary } from '../../shared/types';
import { getRegistry, useAsync, useClientCompat, useTitle } from '../data';
import { Badge, CommandLine, EmptyState, ErrorState } from '../components/ui';

interface GenomeData {
  entry: RegistryEntry | undefined;
  summary: GenomeSummary | undefined;
  /** The summary exists but could not be fetched (5xx, timeout); 404 is not an error. */
  summaryError?: Error;
}

async function loadGenome(assembly: string, signal: AbortSignal): Promise<GenomeData> {
  // The summary is optional (older mirrors do not publish one); the registry
  // entry is the source of truth for whether the genome exists at all.
  const [registry, summary] = await Promise.all([
    getRegistry(),
    loadSummary(assembly, signal).then(
      s => ({ s, err: undefined }),
      (err: unknown) => ({ s: undefined, err: err instanceof Error ? err : new Error(String(err)) }),
    ),
  ]);
  return { entry: registry.find(e => e.assembly === assembly && e.kind === 'manifest'), summary: summary.s, summaryError: summary.err };
}

export function Genome() {
  const { params } = useRoute();
  const assembly = params.assembly ?? '';
  const [state, retry] = useAsync(signal => loadGenome(assembly, signal), [assembly]);
  const entry = state.data?.summary ?? state.data?.entry;
  useTitle(entry ? `${entry.organism ?? entry.assembly} (${entry.assembly})` : assembly);

  return (
    <div class="page">
      <nav class="crumbs" aria-label="Breadcrumb">
        <a href="/genomes">Genomes</a>
        <span aria-hidden="true">/</span>
        <span aria-current="page">{assembly}</span>
      </nav>
      {state.status === 'loading' && <div class="state" aria-busy="true">Loading {assembly}…</div>}
      {state.status === 'error' && (
        <ErrorState
          title="This genome could not be loaded."
          error={state.error instanceof HttpError ? state.error : new Error('The catalog is unreachable right now.')}
          onRetry={retry}
        />
      )}
      {state.status === 'ready' && !entry && (
        <EmptyState title={`No genome named “${assembly}” is in the catalog.`}>
          <p>
            It may have been renamed or withdrawn. <a href={`/genomes?q=${encodeURIComponent(assembly)}`}>Search the catalog</a>.
          </p>
        </EmptyState>
      )}
      {state.status === 'ready' && entry && <GenomeView entry={entry} summary={state.data.summary} summaryError={state.data.summaryError} onRetry={retry} />}
    </div>
  );
}

function GenomeView({ entry, summary, summaryError, onRetry }: { entry: RegistryEntry; summary?: GenomeSummary; summaryError?: Error; onRetry: () => void }) {
  const sequences = summary?.sequences;
  const [selected, setSelected] = useState<Set<string>>(() => new Set());
  const seqCount = entry.chromosomes ?? sequences?.length;
  const published = formatDate(entry.created_at);
  const lineage = LINEAGE_RANKS.flatMap(r => (entry.lineage?.[r] ? [{ rank: r, name: entry.lineage[r]! }] : []));

  return (
    <>
      <header class="genome-head">
        <div class="kicker">
          {entry.assembly}
          {entry.accession && <> · {entry.accession}</>} · v{entry.version}
        </div>
        <h1>
          <em>{entry.organism ?? entry.assembly}</em>
        </h1>
        <div class="badges">
          {entry.assembly_level && <Badge tone="cyan">{entry.assembly_level}</Badge>}
          {entry.signed ? (
            <Badge tone="green" title="The manifest carries the origin's ed25519 signature; downloads verify it automatically.">
              ✓ signed
            </Badge>
          ) : (
            <Badge tone="amber" title="No detached signature is published for this manifest yet.">
              unsigned
            </Badge>
          )}
          {entry.source && <Badge>{entry.source}</Badge>}
          {entry.license && <Badge>{entry.license}</Badge>}
        </div>
        {lineage.length > 0 && (
          <ol class="lineage" aria-label="Taxonomic lineage">
            {lineage.map(l => (
              <li key={l.rank}>
                <a href={`/genomes?group=${encodeURIComponent(l.name)}`} title={`${l.rank}: show all ${l.name}`}>
                  {l.name}
                </a>
              </li>
            ))}
          </ol>
        )}
      </header>

      <dl class="facts">
        <Fact label="Size" value={formatBp(entry.bases)} sub={`${formatCount(entry.bases)} bp`} />
        {seqCount !== undefined && <Fact label="Sequences" value={formatCount(seqCount)} sub={entry.assembly_level ? `${entry.assembly_level} level` : undefined} />}
        <Fact label="Segments" value={formatCount(entry.segments)} sub="deduplicated" />
        {published && <Fact label="Published" value={published} />}
        {entry.taxonomy_id !== undefined && (
          <Fact
            label="NCBI taxon"
            value={
              <a href={`https://www.ncbi.nlm.nih.gov/datasets/taxonomy/${entry.taxonomy_id}/`} rel="noopener noreferrer">
                {entry.taxonomy_id} ↗
              </a>
            }
          />
        )}
        {entry.accession && (
          <Fact
            label="Accession"
            value={
              <a href={`https://www.ncbi.nlm.nih.gov/datasets/genome/${encodeURIComponent(entry.accession)}/`} rel="noopener noreferrer">
                {entry.accession} ↗
              </a>
            }
          />
        )}
      </dl>

      <section class="panel" aria-labelledby="dl-title">
        <h2 id="dl-title">Download</h2>
        <DownloadBuilder entry={entry} sequences={sequences} selected={selected} onSelect={setSelected} />
      </section>

      <section class="panel" aria-labelledby="seq-title">
        <h2 id="seq-title">
          Sequences {sequences && <span class="h-count">{formatCount(sequences.length)}</span>}
        </h2>
        {sequences ? (
          <SequenceTable sequences={sequences} selected={selected} onSelect={setSelected} />
        ) : summaryError ? (
          <ErrorState title="The sequence list could not be loaded." error={summaryError} onRetry={onRetry} />
        ) : (
          <p class="muted">
            The mirror has not published a sequence list for this genome yet. You can still type sequence names and regions into the download builder.
          </p>
        )}
      </section>

      <section class="panel panel-quiet" aria-labelledby="raw-title">
        <h2 id="raw-title">Raw files</h2>
        <ul class="rawlinks">
          <li>
            <a href={`${PUBLIC_MIRROR}/genomes/${encodeURIComponent(entry.assembly)}/manifest`} rel="noopener noreferrer">
              manifest
            </a>
            <span>segment list the CLI verifies and fetches</span>
          </li>
          {entry.signed && (
            <li>
              <a href={`${PUBLIC_MIRROR}/genomes/${encodeURIComponent(entry.assembly)}/manifest.sig`} rel="noopener noreferrer">
                manifest.sig
              </a>
              <span>
                ed25519 signature · origin key <code class="key">{ORIGIN_KEY.slice(0, 16)}…</code>
              </span>
            </li>
          )}
          {entry.annotation_url && (
            <li>
              <a href={entry.annotation_url} rel="noopener noreferrer">
                annotation
              </a>
              <span>paired GFF3/GTF</span>
            </li>
          )}
        </ul>
        {summary?.segments_root && (
          <p class="muted small">
            segments root <code class="key">{summary.segments_root}</code>
          </p>
        )}
      </section>
    </>
  );
}

function Fact({ label, value, sub }: { label: string; value: preact.ComponentChildren; sub?: string }) {
  return (
    <div class="fact">
      <dt>{label}</dt>
      <dd>
        {value}
        {sub && <span class="fact-sub">{sub}</span>}
      </dd>
    </div>
  );
}

type Scope = 'all' | 'sequences' | 'regions';

function DownloadBuilder({
  entry,
  sequences,
  selected,
  onSelect,
}: {
  entry: RegistryEntry;
  sequences?: SequenceSummary[];
  selected: Set<string>;
  onSelect: (s: Set<string>) => void;
}) {
  const [scope, setScope] = useState<Scope>('all');
  const [format, setFormat] = useState<OutputFormat>('fa');
  const [regionsText, setRegionsText] = useState('');
  const [manualChroms, setManualChroms] = useState('');
  const [fai, setFai] = useState(false);
  const [annotation, setAnnotation] = useState(false);
  const [noVerify, setNoVerify] = useState(false);
  const compat = useClientCompat();

  // With a sequence list, --chrom comes from the table's checkboxes; without
  // one, the user types names.
  const chroms =
    scope !== 'sequences'
      ? []
      : sequences
        ? [...selected]
        : manualChroms
            .split(/[\s,]+/)
            .map(s => s.trim())
            .filter(Boolean);
  const regions = scope === 'regions' ? regionsText.split('\n') : [];

  const cmd = useMemo(
    () =>
      buildDownloadCommand(
        { assembly: entry.assembly, format, chroms, regions, fai, annotation, noVerify: !entry.signed && noVerify },
        sequences,
      ),
    [entry, format, chroms.join(','), regions.join('\n'), fai, annotation, noVerify, sequences],
  );

  const incomplete = scope === 'sequences' && chroms.length === 0 ? 'Select at least one sequence below.' : scope === 'regions' && !regions.some(r => r.trim()) ? 'Enter at least one region.' : undefined;
  const blockedByTrust = !entry.signed && !noVerify;
  const problems = [...(incomplete ? [incomplete] : []), ...cmd.errors];

  return (
    <div class="builder">
      <fieldset class="seg-field">
        <legend>What</legend>
        <Segmented
          name="scope"
          value={scope}
          onChange={setScope}
          options={[
            ['all', 'Whole genome'],
            ['sequences', 'Sequences'],
            ['regions', 'Regions'],
          ]}
        />
      </fieldset>

      {scope === 'sequences' && (
        <div class="builder-detail">
          {sequences ? (
            <p class="muted">
              {selected.size ? `${plural(selected.size, 'sequence')} selected` : 'Tick sequences in the table below'}
              {selected.size > 0 && (
                <>
                  {' · '}
                  <button type="button" class="link-btn" onClick={() => onSelect(new Set())}>
                    clear
                  </button>
                </>
              )}
            </p>
          ) : (
            <label class="field">
              <span>Sequence names (comma or space separated)</span>
              <input type="text" value={manualChroms} onInput={e => setManualChroms(e.currentTarget.value)} placeholder="chr1, chr2" spellcheck={false} />
            </label>
          )}
        </div>
      )}

      {scope === 'regions' && (
        <div class="builder-detail">
          <label class="field">
            <span>One region per line · 1-based, inclusive · name:start-end</span>
            <textarea
              rows={3}
              value={regionsText}
              onInput={e => setRegionsText(e.currentTarget.value)}
              placeholder={sequences?.[0] ? `${sequences[0].name}:1-100000` : 'chr1:1-100000'}
              spellcheck={false}
            />
          </label>
          <RegionHints text={regionsText} sequences={sequences} />
        </div>
      )}

      <fieldset class="seg-field">
        <legend>Output</legend>
        <Segmented name="format" value={format} onChange={setFormat} options={(Object.keys(OUTPUT_LABELS) as OutputFormat[]).map(k => [k, OUTPUT_LABELS[k]])} />
      </fieldset>

      <div class="checks">
        <label class="check">
          <input type="checkbox" checked={fai} onChange={e => setFai(e.currentTarget.checked)} />
          <span>
            Write a <code>.fai</code> index{format === 'bgz' && <> (plus <code>.gzi</code>)</>} for samtools
          </span>
        </label>
        {entry.annotation_url && (
          <label class="check">
            <input type="checkbox" checked={annotation} onChange={e => setAnnotation(e.currentTarget.checked)} />
            <span>Include the paired GFF3/GTF annotation</span>
          </label>
        )}
      </div>

      {!entry.signed && (
        <div class="notice notice-amber" role="note">
          <strong>This manifest is not signed yet.</strong> The CLI verifies every manifest against the origin key by default, so a plain download of
          this genome stops with “manifest is not signed”. Segments are still checked against their BLAKE3 hashes.
          <label class="check">
            <input type="checkbox" checked={noVerify} onChange={e => setNoVerify(e.currentTarget.checked)} />
            <span>
              Download without signature verification (<code>--no-verify</code>)
            </span>
          </label>
        </div>
      )}

      <div class="cmd-out">
        <CommandLine command={cmd.text} disabled={problems.length > 0} />
        {problems.length > 0 ? (
          <ul class="problems" role="status">
            {problems.map(p => (
              <li key={p}>{p}</li>
            ))}
          </ul>
        ) : blockedByTrust ? (
          <p class="cmd-note warn">This command will fail until the manifest is signed.</p>
        ) : (
          <p class="cmd-note">
            {cmd.outputPath ? (
              <>
                Writes <code>{cmd.outputPath}</code>
                {fai && <> and its index</>}.
              </>
            ) : (
              <>Streams FASTA to stdout, e.g. pipe into <code>samtools</code> or <code>blastn</code>.</>
            )}{' '}
            {entry.signed && 'Signature and every segment hash are verified before anything is written.'}
          </p>
        )}
        {compat && (
          <p class="cmd-note requires" data-testid="cli-requirement">
            Needs genomehub <strong>v{compat.minVersion}</strong> or newer.{compat.message && <> {compat.message}</>} Check with{' '}
            <code>genomehub version</code>, upgrade with <code>genomehub update</code> (or <code>brew upgrade genomehub</code>).
          </p>
        )}
      </div>

      <details class="install-hint">
        <summary>No genomehub yet? Install the CLI</summary>
        <CommandLine command={INSTALL_CMD} />
        <p class="muted small">
          Or <code>brew install --cask luizeduardocarvalho/tap/genomehub</code> · Bioconda coming soon · <a href="/docs/getting-started">Getting started</a>
        </p>
      </details>
    </div>
  );
}

function RegionHints({ text, sequences }: { text: string; sequences?: SequenceSummary[] }) {
  const lines = text.split('\n').filter(l => l.trim());
  if (!lines.length) return null;
  const errs = lines.map(l => checkRegion(l, sequences)).filter((e): e is string => !!e);
  if (errs.length) return null; // surfaced with the command
  return <p class="muted small ok-hint">✓ {plural(lines.length, 'region')} valid</p>;
}

function Segmented<T extends string>({ name, value, onChange, options }: { name: string; value: T; onChange: (v: T) => void; options: [T, string][] }) {
  return (
    // On phones: one row for up to 3 options, otherwise a 2-column grid (never a ragged last row).
    <div class="segmented" role="radiogroup" style={{ '--seg-cols': options.length <= 3 ? options.length : 2 }}>
      {options.map(([v, label]) => (
        <label key={v} class={v === value ? 'on' : undefined}>
          <input type="radio" name={name} value={v} checked={v === value} onChange={() => onChange(v)} />
          <span>{label}</span>
        </label>
      ))}
    </div>
  );
}

const SEQ_PAGE = 500;

function SequenceTable({ sequences, selected, onSelect }: { sequences: SequenceSummary[]; selected: Set<string>; onSelect: (s: Set<string>) => void }) {
  const [filter, setFilter] = useState('');
  const [limit, setLimit] = useState(SEQ_PAGE);
  const max = useMemo(() => Math.max(1, ...sequences.map(s => s.length)), [sequences]);
  const shown = useMemo(() => {
    const f = filter.trim().toLowerCase();
    return f ? sequences.filter(s => s.name.toLowerCase().includes(f)) : sequences;
  }, [sequences, filter]);

  const toggle = (name: string, on: boolean) => {
    const next = new Set(selected);
    if (on) next.add(name);
    else next.delete(name);
    onSelect(next);
  };

  return (
    <div class="seqs">
      {sequences.length > 12 && (
        <label class="search search-sm">
          <span class="visually-hidden">Filter sequences</span>
          <input type="search" value={filter} onInput={e => (setFilter(e.currentTarget.value), setLimit(SEQ_PAGE))} placeholder="Filter sequences…" spellcheck={false} />
        </label>
      )}
      <div class="seq-scroll" tabIndex={0} aria-label="Sequence list">
      <table>
        <thead>
          <tr>
            <th class="col-check">
              <span class="visually-hidden">Select</span>
            </th>
            <th>Name</th>
            <th class="num">Length</th>
            <th class="col-bar" aria-hidden="true" />
            <th class="num">Segments</th>
          </tr>
        </thead>
        <tbody>
          {shown.slice(0, limit).map(s => (
            <tr key={s.name} class={selected.has(s.name) ? 'sel' : undefined}>
              <td class="col-check">
                <input type="checkbox" aria-label={`Select ${s.name}`} checked={selected.has(s.name)} onChange={e => toggle(s.name, e.currentTarget.checked)} />
              </td>
              <td class="s-name">{s.name}</td>
              <td class="num" title={`${formatCount(s.length)} bp`}>
                {formatBp(s.length)}
              </td>
              <td class="col-bar" aria-hidden="true">
                <span class="bar" style={{ width: `${Math.max(0.5, (s.length / max) * 100)}%` }} />
              </td>
              <td class="num">{formatCount(s.segments)}</td>
            </tr>
          ))}
        </tbody>
      </table>
      </div>
      {shown.length === 0 && <p class="muted">No sequence matches “{filter}”.</p>}
      {shown.length > limit && (
        <div class="more">
          <button type="button" class="btn btn-ghost" onClick={() => setLimit(l => l + SEQ_PAGE)}>
            [ Show more · {formatCount(shown.length - limit)} hidden ]
          </button>
        </div>
      )}
    </div>
  );
}
