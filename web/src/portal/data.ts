import { useCallback, useEffect, useRef, useState } from 'preact/hooks';
import { loadClientCompat, loadRegistry } from '../shared/api';
import type { ClientCompat, RegistryEntry } from '../shared/types';

export type AsyncState<T> =
  | { status: 'loading'; data?: undefined; error?: undefined }
  | { status: 'ready'; data: T; error?: undefined }
  | { status: 'error'; data?: undefined; error: Error };

/**
 * Run an abortable loader whenever `deps` change. `reload()` re-runs it; when
 * `keepPrevious` is set a reload keeps showing the last data instead of
 * flashing a loading state (used for live polling).
 */
export function useAsync<T>(load: (signal: AbortSignal) => Promise<T>, deps: unknown[], { keepPrevious = false } = {}) {
  const [state, setState] = useState<AsyncState<T>>({ status: 'loading' });
  const [nonce, setNonce] = useState(0);
  const loadRef = useRef(load);
  loadRef.current = load;

  useEffect(() => {
    const ctrl = new AbortController();
    setState(prev => (keepPrevious && prev.status === 'ready' ? prev : { status: 'loading' }));
    loadRef.current(ctrl.signal).then(
      data => !ctrl.signal.aborted && setState({ status: 'ready', data }),
      (err: unknown) => {
        if (ctrl.signal.aborted) return;
        setState({ status: 'error', error: err instanceof Error ? err : new Error(String(err)) });
      },
    );
    return () => ctrl.abort();
  }, [...deps, nonce]);

  const reload = useCallback(() => setNonce(n => n + 1), []);
  return [state, reload] as const;
}

// The registry is shared by every route: fetch it once per page load and reuse
// it while the user moves between the catalog and genome pages.
let registryPromise: Promise<RegistryEntry[]> | undefined;

export function getRegistry(): Promise<RegistryEntry[]> {
  registryPromise ??= loadRegistry().catch(err => {
    registryPromise = undefined; // let a retry hit the network again
    throw err;
  });
  return registryPromise;
}

/** Test hook: forget the cached registry. */
export function resetRegistryCache() {
  registryPromise = undefined;
}

// The mirror's client requirement changes only on key rotations: one fetch per page load.
let compatPromise: Promise<ClientCompat | undefined> | undefined;

export function useClientCompat(): ClientCompat | undefined {
  const [compat, setCompat] = useState<ClientCompat | undefined>(undefined);
  useEffect(() => {
    let live = true;
    (compatPromise ??= loadClientCompat()).then(c => live && setCompat(c));
    return () => {
      live = false;
    };
  }, []);
  return compat;
}

export function useRegistry() {
  return useAsync(() => getRegistry(), []);
}

/** Set the document title for the current route. */
export function useTitle(title: string) {
  useEffect(() => {
    document.title = title ? `${title} · GenomeHub` : 'GenomeHub';
  }, [title]);
}

/** Re-run `fn` every `ms` while the tab is visible, and once when it becomes visible again. */
export function useInterval(fn: () => void, ms: number) {
  const ref = useRef(fn);
  ref.current = fn;
  useEffect(() => {
    const tick = () => document.visibilityState === 'visible' && ref.current();
    const id = setInterval(tick, ms);
    document.addEventListener('visibilitychange', tick);
    return () => {
      clearInterval(id);
      document.removeEventListener('visibilitychange', tick);
    };
  }, [ms]);
}
