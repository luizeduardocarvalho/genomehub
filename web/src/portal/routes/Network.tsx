import { useEffect, useState } from 'preact/hooks';
import { loadNodes, loadNodeStatus, nodeStatusUrl } from '../../shared/api';
import { TRACKER } from '../../shared/config';
import { formatBytes, formatCount, formatDuration, plural } from '../../shared/format';
import type { NodeView } from '../../shared/types';
import { useAsync, useInterval, useTitle } from '../data';
import { Badge, CommandLine, EmptyState, ErrorState, PageHeader, Stat } from '../components/ui';

const REFRESH_MS = 15000;

export function Network() {
  useTitle('Network');
  const [nodes, reload] = useAsync(signal => loadNodes(signal), [], { keepPrevious: true });
  const [checkedAt, setCheckedAt] = useState<Date>();
  useInterval(reload, REFRESH_MS);
  useEffect(() => {
    if (nodes.status !== 'loading') setCheckedAt(new Date());
  }, [nodes]);

  const list = nodes.data ?? [];
  const online = list.filter(n => n.online);
  const sorted = [...online.sort((a, b) => b.held - a.held), ...list.filter(n => !n.online).sort((a, b) => a.age_seconds - b.age_seconds)];
  const trackerHost = TRACKER.replace(/^https?:\/\//, '');
  const trackerUp = nodes.status === 'ready';

  return (
    <div class="page">
      <PageHeader kicker="Network" title="Live swarm">
        Peers announcing to the tracker at <code>{trackerHost}</code>. Refreshes every {REFRESH_MS / 1000}s
        {checkedAt && <> · last checked {checkedAt.toLocaleTimeString('en-GB')}</>}.
      </PageHeader>

      <div class="stat-grid">
        <Stat label="Online" value={trackerUp ? formatCount(online.length) : '-'} tone="green" />
        <Stat label="Offline" value={trackerUp ? formatCount(list.length - online.length) : '-'} />
        <Stat label="Segments announced" value={trackerUp ? formatCount(online.reduce((s, n) => s + n.held, 0)) : '-'} tone="cyan" />
        <Stat
          label="Tracker"
          value={nodes.status === 'loading' ? '…' : trackerUp ? 'online' : 'unreachable'}
          tone={nodes.status === 'error' ? 'red' : trackerUp ? 'green' : undefined}
        />
      </div>

      {nodes.status === 'error' && <ErrorState title="The tracker is unreachable." error={nodes.error} onRetry={reload} />}
      {nodes.status === 'loading' && <div class="state" aria-busy="true">Contacting the tracker…</div>}
      {nodes.status === 'ready' &&
        (sorted.length === 0 ? (
          <EmptyState title="No peers are announcing right now.">
            <p>
              Downloads still work: every genome is served from the public mirror, and peers join the swarm as they seed. Turn any machine into a seeder
              with one command (a public tunnel is opened automatically):
            </p>
            <CommandLine command="genomehub seed --tunnel" />
          </EmptyState>
        ) : (
          <ul class="nodes">
            {sorted.map(n => (
              <NodeRow key={n.node_id} node={n} />
            ))}
          </ul>
        ))}

      <section class="panel panel-quiet">
        <h2>How peers are found</h2>
        <p class="muted">
          Nodes announce the segments they hold to the tracker and heartbeat while running. A download asks the tracker who holds each segment, fetches
          from those peers in parallel, verifies every BLAKE3 hash, and falls back to the mirror for anything the swarm cannot serve.
        </p>
      </section>
    </div>
  );
}

function NodeRow({ node }: { node: NodeView }) {
  const [open, setOpen] = useState(false);
  const reachable = nodeStatusUrl(node.address) !== undefined;
  const short = node.node_id.length > 14 ? `${node.node_id.slice(0, 12)}…` : node.node_id;
  return (
    <li class={`node${node.online ? '' : ' is-offline'}`}>
      <button type="button" class="node-row" aria-expanded={open} onClick={() => setOpen(o => !o)}>
        <span class={`dot ${node.online ? 'on' : 'off'}`} aria-label={node.online ? 'online' : 'offline'} />
        <span class="node-id" title={node.node_id}>
          {short}
        </span>
        <span class="node-addr">{node.address || '(no address)'}</span>
        {node.kind && <Badge tone="violet">{node.kind}</Badge>}
        <span class="num node-held">{plural(node.held, 'segment')}</span>
        <span class="num node-seen">{node.online ? `seen ${formatDuration(node.age_seconds)} ago` : `offline ${formatDuration(node.age_seconds)}`}</span>
        <span class="chev" aria-hidden="true">
          {open ? '▾' : '▸'}
        </span>
      </button>
      {open && (
        <div class="node-detail">
          {reachable ? <NodeStatusPanel address={node.address} /> : <p class="muted small">This node serves plain HTTP, which a secure page cannot query directly. Its tracker announcements are shown above.</p>}
        </div>
      )}
    </li>
  );
}

function NodeStatusPanel({ address }: { address: string }) {
  const [st, retry] = useAsync(signal => loadNodeStatus(address, signal), [address]);
  if (st.status === 'loading') return <p class="muted small">Asking the node…</p>;
  if (st.status === 'error' || !st.data) return <ErrorState title="The node did not answer." error={st.error} onRetry={retry} />;
  const s = st.data;
  return (
    <>
      <div class="stat-grid stat-grid-sm">
        <Stat label="Uptime" value={formatDuration(s.uptime_seconds)} />
        <Stat label="Segments" value={formatCount(s.segments_held)} />
        <Stat label="Serving" value={`${formatBytes(s.bytes_per_sec)}/s`} tone="cyan" />
        <Stat label="Served total" value={formatBytes(s.bytes_served)} />
      </div>
      {s.seeding && s.seeding.length > 0 && (
        <ul class="seeding">
          {s.seeding.map(g => {
            const pct = g.total ? Math.min(100, (g.have / g.total) * 100) : 0;
            return (
              <li key={g.assembly}>
                <a href={`/genomes/${encodeURIComponent(g.assembly)}`}>{g.assembly}</a>
                <span class="cov" aria-label={`${pct.toFixed(0)}% held`}>
                  <span style={{ width: `${pct}%` }} />
                </span>
                <span class="num">{pct.toFixed(0)}%</span>
              </li>
            );
          })}
        </ul>
      )}
    </>
  );
}
