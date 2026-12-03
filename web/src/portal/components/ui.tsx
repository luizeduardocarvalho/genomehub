import type { ComponentChildren } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';

type CopyState = 'idle' | 'copied' | 'failed';

async function writeClipboard(text: string): Promise<void> {
  if (navigator.clipboard?.writeText) return navigator.clipboard.writeText(text);
  throw new Error('clipboard unavailable');
}

export function CopyButton({ text, label = 'copy', disabled = false }: { text: string; label?: string; disabled?: boolean }) {
  const [state, setState] = useState<CopyState>('idle');
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);
  // A changed command must never keep claiming the old one was copied.
  useEffect(() => setState('idle'), [text]);

  const copy = () => {
    writeClipboard(text).then(
      () => setState('copied'),
      () => setState('failed'),
    );
    clearTimeout(timer.current);
    timer.current = setTimeout(() => setState('idle'), 1600);
  };
  return (
    <button type="button" class={`copy-btn ${state}`} onClick={copy} disabled={disabled} aria-live="polite">
      {state === 'copied' ? 'copied ✓' : state === 'failed' ? 'copy failed' : label}
    </button>
  );
}

/** A single shell command with a prompt and a copy button. */
export function CommandLine({ command, disabled = false, label }: { command: string; disabled?: boolean; label?: string }) {
  return (
    <div class={`cmdline${disabled ? ' is-disabled' : ''}`}>
      <code>
        <span class="prompt" aria-hidden="true">
          ${' '}
        </span>
        {command}
      </code>
      <CopyButton text={command} label={label} disabled={disabled} />
    </div>
  );
}

export function PageHeader({ kicker, title, children }: { kicker: string; title: ComponentChildren; children?: ComponentChildren }) {
  return (
    <header class="page-head">
      <div class="kicker">{kicker}</div>
      <h1>{title}</h1>
      {children && <div class="page-sub">{children}</div>}
    </header>
  );
}

export function ErrorState({ title, error, onRetry }: { title: string; error?: Error; onRetry?: () => void }) {
  return (
    <div class="state state-error" role="alert">
      <div class="state-title">{title}</div>
      {error && <div class="state-detail">{error.message}</div>}
      {onRetry && (
        <button type="button" class="btn btn-ghost" onClick={onRetry}>
          [ Retry ]
        </button>
      )}
    </div>
  );
}

export function EmptyState({ title, children }: { title: string; children?: ComponentChildren }) {
  return (
    <div class="state">
      <div class="state-title">{title}</div>
      {children}
    </div>
  );
}

export function Stat({ label, value, tone }: { label: string; value: ComponentChildren; tone?: 'cyan' | 'green' | 'amber' | 'red' }) {
  return (
    <div class="stat-tile">
      <div class="stat-label">{label}</div>
      <div class={`stat-value${tone ? ` tone-${tone}` : ''}`}>{value}</div>
    </div>
  );
}

export function Badge({ tone = 'muted', children, title }: { tone?: 'muted' | 'cyan' | 'green' | 'amber' | 'violet' | 'red'; children: ComponentChildren; title?: string }) {
  return (
    <span class={`badge badge-${tone}`} title={title}>
      {children}
    </span>
  );
}
