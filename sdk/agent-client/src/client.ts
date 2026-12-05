import {
  AgentError,
  DEFAULT_AGENT_PORT,
  type AgentErrorCode,
  type AgentStatus,
  type BlastJobParams,
  type BlastJobResult,
  type HealthResponse,
  type JobAction,
  type JobCallbacks,
  type JobDoneEvent,
  type JobHandle,
  type JobOutcome,
  type JobSnapshot,
  type PairChallenge,
  type PairResult,
  type ProbeResult,
  type RegionJobResult,
  type RunRecord,
  type StatusJobResult,
  type TokenStorage,
  type VerifyJobResult,
} from './types.ts';

const DEFAULT_TOKEN_KEY = 'genomehub_agent_token';
const CODE_ALPHABET = 'ABCDEFGHJKLMNPQRSTUVWXYZ23456789';

export interface GenomeHubAgentClientOptions {
  /** Loopback port the local genomehub agent listens on (default: 17444). */
  port?: number;
  /**
   * Candidate loopback hosts tried by `probe()` in order.
   * Defaults to `['127.0.0.1', 'localhost']` so browsers with host-specific
   * mixed-content rules (e.g. Safari) fall back cleanly.
   */
  hosts?: string[];
  /** Explicit base URL override (e.g. `http://127.0.0.1:17444`). */
  baseUrl?: string;
  /** Current web origin (defaults to `window.location.origin` in browsers). */
  origin?: string;
  /** Storage key used for persisting the paired bearer token. */
  tokenStorageKey?: string;
  /** Custom token storage (defaults to browser `sessionStorage`, or in-memory). */
  storage?: TokenStorage;
  /** Custom `fetch` implementation (useful for tests or non-browser runtimes). */
  fetch?: typeof globalThis.fetch;
}

class MemoryStorage implements TokenStorage {
  private map = new Map<string, string>();
  get(key: string): string | null {
    return this.map.get(key) ?? null;
  }
  set(key: string, value: string): void {
    this.map.set(key, value);
  }
  remove(key: string): void {
    this.map.delete(key);
  }
}

function defaultStorage(): TokenStorage {
  if (typeof globalThis !== 'undefined' && 'sessionStorage' in globalThis && globalThis.sessionStorage) {
    const ss = globalThis.sessionStorage;
    return {
      get: (k) => ss.getItem(k),
      set: (k, v) => ss.setItem(k, v),
      remove: (k) => ss.removeItem(k),
    };
  }
  return new MemoryStorage();
}

export function startAgentURL(): string {
  return 'genomehub://start';
}

export function pairAgentURL(origin: string, code: string): string {
  return `genomehub://pair?origin=${encodeURIComponent(origin)}&code=${encodeURIComponent(code)}`;
}

export function openRunURL(runId: string): string {
  return `genomehub://open?run=${encodeURIComponent(runId)}`;
}

/** Generates a human-verifiable confirmation code (e.g. `K7MP-4W9X`). */
export function generatePairingCode(): string {
  const bytes = new Uint8Array(8);
  globalThis.crypto.getRandomValues(bytes);
  let out = '';
  for (let i = 0; i < 8; i++) {
    if (i === 4) out += '-';
    out += CODE_ALPHABET[(bytes[i] ?? 0) % CODE_ALPHABET.length];
  }
  return out;
}

/**
 * Zero-dependency browser client for the local GenomeHub loopback agent (ADR 0008).
 *
 * Talks directly from the user's browser tab to `127.0.0.1:<port>` using CORS,
 * Chrome Private Network Access preflight, `Authorization: Bearer` headers
 * (never query strings), and `fetch()`-based `ReadableStream` SSE.
 */
export class GenomeHubAgentClient {
  private baseUrl: string;
  private readonly port: number;
  private readonly hosts: string[];
  private readonly explicitOrigin?: string;
  private readonly tokenKey: string;
  private readonly storage: TokenStorage;
  private readonly fetchImpl: typeof globalThis.fetch;

  constructor(options: GenomeHubAgentClientOptions = {}) {
    this.port = options.port ?? DEFAULT_AGENT_PORT;
    this.hosts = options.hosts && options.hosts.length > 0 ? [...options.hosts] : ['127.0.0.1', 'localhost'];
    this.baseUrl = options.baseUrl
      ? options.baseUrl.replace(/\/+$/, '')
      : `http://${this.hosts[0]}:${this.port}`;
    this.explicitOrigin = options.origin;
    this.tokenKey = options.tokenStorageKey ?? DEFAULT_TOKEN_KEY;
    this.storage = options.storage ?? defaultStorage();
    this.fetchImpl = options.fetch ?? globalThis.fetch.bind(globalThis);
  }

  getBaseUrl(): string {
    return this.baseUrl;
  }

  setBaseUrl(url: string): void {
    this.baseUrl = url.replace(/\/+$/, '');
  }

  getToken(): string | null {
    return this.storage.get(this.tokenKey);
  }

  setToken(token: string | null): void {
    if (token) {
      this.storage.set(this.tokenKey, token);
    } else {
      this.storage.remove(this.tokenKey);
    }
  }

  isPaired(): boolean {
    return Boolean(this.getToken());
  }

  clearToken(): void {
    this.setToken(null);
  }

  private resolveOrigin(): string {
    if (this.explicitOrigin) return this.explicitOrigin;
    if (typeof globalThis !== 'undefined' && 'location' in globalThis && globalThis.location?.origin) {
      return globalThis.location.origin;
    }
    return '';
  }

  private authHeaders(extra?: Record<string, string>): Record<string, string> {
    const token = this.getToken();
    if (!token) {
      throw new AgentError('unauthorized', 'origin is not paired with local GenomeHub agent');
    }
    return {
      Authorization: `Bearer ${token}`,
      ...extra,
    };
  }

  private async readError(resp: Response): Promise<AgentError> {
    try {
      const data = (await resp.json()) as { code?: string; error?: string };
      return new AgentError(
        (data.code as AgentErrorCode) || 'error',
        data.error || `HTTP ${resp.status}`,
        resp.status,
      );
    } catch {
      return new AgentError('error', `HTTP ${resp.status}`, resp.status);
    }
  }

  /**
   * Checks whether a local `genomehub agent` is reachable. Tries each candidate
   * loopback host (`127.0.0.1`, then `localhost`) and locks onto the first one
   * that answers `/healthz`.
   */
  async probe(timeoutMs = 1500): Promise<ProbeResult> {
    const candidates = Array.from(
      new Set([this.baseUrl, ...this.hosts.map((h) => `http://${h}:${this.port}`)]),
    );
    let lastError = 'agent unreachable';
    for (const candidate of candidates) {
      const ctrl = new AbortController();
      const timer = setTimeout(() => ctrl.abort(), timeoutMs);
      try {
        const resp = await this.fetchImpl(`${candidate}/healthz`, {
          method: 'GET',
          mode: 'cors',
          signal: ctrl.signal,
        });
        if (!resp.ok) {
          lastError = `HTTP ${resp.status}`;
          continue;
        }
        const health = (await resp.json()) as HealthResponse;
        this.baseUrl = candidate;
        return {
          reachable: true,
          baseUrl: candidate,
          health,
          startUrl: startAgentURL(),
        };
      } catch (err) {
        lastError = err instanceof Error ? err.message : String(err);
      } finally {
        clearTimeout(timer);
      }
    }
    return {
      reachable: false,
      startUrl: startAgentURL(),
      error: lastError,
    };
  }

  /**
   * Starts a short-lived pairing challenge for the current web origin.
   * Present `challenge.code` to the user and open `challenge.approvalUrl` (or
   * `challenge.protocolUrl`), then call `waitForPairing(challenge)`.
   */
  async startPairing(code = generatePairingCode()): Promise<PairChallenge> {
    const resp = await this.fetchImpl(`${this.baseUrl}/v1/pair/start`, {
      method: 'POST',
      mode: 'cors',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ code }),
    });
    if (!resp.ok) {
      throw await this.readError(resp);
    }
    const data = (await resp.json()) as {
      pair_id: string;
      origin: string;
      expires_at: string;
      approval_url: string;
    };
    const origin = data.origin || this.resolveOrigin();
    return {
      pairId: data.pair_id,
      origin,
      code,
      expiresAt: data.expires_at,
      approvalUrl: data.approval_url,
      protocolUrl: pairAgentURL(origin, code),
    };
  }

  /**
   * Polls `POST /v1/pair/exchange` until the user approves or denies the pairing
   * challenge (or `signal` / `timeoutMs` expires). Persists the bearer token on
   * approval.
   */
  async waitForPairing(
    challenge: Pick<PairChallenge, 'pairId' | 'code'>,
    options: { pollIntervalMs?: number; timeoutMs?: number; signal?: AbortSignal } = {},
  ): Promise<PairResult> {
    const pollMs = options.pollIntervalMs ?? 1200;
    const deadline = Date.now() + (options.timeoutMs ?? 5 * 60 * 1000);

    while (Date.now() < deadline) {
      if (options.signal?.aborted) {
        throw new AgentError('cancelled', 'pairing wait cancelled');
      }
      const resp = await this.fetchImpl(`${this.baseUrl}/v1/pair/exchange`, {
        method: 'POST',
        mode: 'cors',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ pair_id: challenge.pairId, code: challenge.code }),
        signal: options.signal,
      });
      if (resp.status === 200) {
        const data = (await resp.json()) as { pair_id: string; origin: string; token: string };
        this.setToken(data.token);
        return { pairId: data.pair_id, origin: data.origin, token: data.token };
      }
      if (resp.status !== 202) {
        throw await this.readError(resp);
      }
      await sleep(pollMs, options.signal);
    }
    throw new AgentError('pair_not_found', 'pairing challenge timed out before approval');
  }

  async status(): Promise<AgentStatus> {
    const resp = await this.fetchImpl(`${this.baseUrl}/v1/status`, {
      method: 'GET',
      mode: 'cors',
      headers: this.authHeaders(),
    });
    if (!resp.ok) {
      throw await this.readError(resp);
    }
    return (await resp.json()) as AgentStatus;
  }

  /** Starts any typed v1 action and streams SSE events via `fetch()` (`ReadableStream`). */
  async runJob<TResult = unknown>(
    action: JobAction,
    params: Record<string, unknown>,
    options: { scope?: string; callbacks?: JobCallbacks<TResult>; signal?: AbortSignal } = {},
  ): Promise<JobHandle<TResult>> {
    const resp = await this.fetchImpl(`${this.baseUrl}/v1/jobs`, {
      method: 'POST',
      mode: 'cors',
      headers: this.authHeaders({ 'Content-Type': 'application/json' }),
      body: JSON.stringify({
        action,
        scope: options.scope ?? '',
        params,
      }),
      signal: options.signal,
    });
    if (!resp.ok) {
      throw await this.readError(resp);
    }
    const snap = (await resp.json()) as JobSnapshot;

    const cancel = async (): Promise<JobSnapshot> => {
      const cr = await this.fetchImpl(`${this.baseUrl}/v1/jobs/${encodeURIComponent(snap.id)}`, {
        method: 'DELETE',
        mode: 'cors',
        headers: this.authHeaders(),
      });
      if (!cr.ok) {
        throw await this.readError(cr);
      }
      return (await cr.json()) as JobSnapshot;
    };

    const done = this.streamJobEvents<TResult>(snap.id, options.callbacks, options.signal);
    return { id: snap.id, cancel, done };
  }

  runStatus(
    options: { vaultId?: string; scope?: string; callbacks?: JobCallbacks<StatusJobResult>; signal?: AbortSignal } = {},
  ): Promise<JobHandle<StatusJobResult>> {
    return this.runJob<StatusJobResult>(
      'status',
      options.vaultId ? { vault_id: options.vaultId } : {},
      options,
    );
  }

  verify(
    ref: string,
    options: { scope?: string; callbacks?: JobCallbacks<VerifyJobResult>; signal?: AbortSignal } = {},
  ): Promise<JobHandle<VerifyJobResult>> {
    return this.runJob<VerifyJobResult>('verify', { ref }, options);
  }

  region(
    ref: string,
    regions: string[],
    options: { scope?: string; callbacks?: JobCallbacks<RegionJobResult>; signal?: AbortSignal } = {},
  ): Promise<JobHandle<RegionJobResult>> {
    return this.runJob<RegionJobResult>('region', { ref, regions }, options);
  }

  blast(
    params: BlastJobParams,
    options: { scope?: string; callbacks?: JobCallbacks<BlastJobResult>; signal?: AbortSignal } = {},
  ): Promise<JobHandle<BlastJobResult>> {
    return this.runJob<BlastJobResult>('blast', { ...params }, options);
  }

  async listRuns(options: { scope?: string; unacked?: boolean } = {}): Promise<RunRecord[]> {
    const q = new URLSearchParams();
    if (options.scope) q.set('scope', options.scope);
    if (options.unacked) q.set('unacked', 'true');
    const qs = q.toString();
    const resp = await this.fetchImpl(`${this.baseUrl}/v1/runs${qs ? `?${qs}` : ''}`, {
      method: 'GET',
      mode: 'cors',
      headers: this.authHeaders(),
    });
    if (!resp.ok) {
      throw await this.readError(resp);
    }
    const data = (await resp.json()) as { runs?: RunRecord[] };
    return data.runs ?? [];
  }

  async ackRuns(scope: string, ids: string[]): Promise<number> {
    if (ids.length === 0) return 0;
    const resp = await this.fetchImpl(`${this.baseUrl}/v1/runs/ack`, {
      method: 'POST',
      mode: 'cors',
      headers: this.authHeaders({ 'Content-Type': 'application/json' }),
      body: JSON.stringify({ scope, ids }),
    });
    if (!resp.ok) {
      throw await this.readError(resp);
    }
    const data = (await resp.json()) as { acknowledged?: number };
    return data.acknowledged ?? 0;
  }

  /**
   * Fetches all unacknowledged RunRecords for `(origin, scope)`, passes each to
   * `onRecord` (e.g. to POST to your app's backend), and acknowledges only the
   * records whose callback resolved without throwing.
   */
  async syncUnackedRuns(
    scope: string,
    onRecord: (record: RunRecord) => Promise<void> | void,
  ): Promise<RunRecord[]> {
    const runs = await this.listRuns({ scope, unacked: true });
    const synced: RunRecord[] = [];
    for (const rec of runs) {
      await onRecord(rec);
      synced.push(rec);
    }
    if (synced.length > 0) {
      await this.ackRuns(
        scope,
        synced.map((r) => r.id),
      );
    }
    return synced;
  }

  private async streamJobEvents<TResult>(
    jobId: string,
    callbacks?: JobCallbacks<TResult>,
    signal?: AbortSignal,
  ): Promise<JobOutcome<TResult>> {
    const resp = await this.fetchImpl(`${this.baseUrl}/v1/jobs/${encodeURIComponent(jobId)}/events`, {
      method: 'GET',
      mode: 'cors',
      headers: this.authHeaders(),
      signal,
    });
    if (!resp.ok || !resp.body) {
      throw await this.readError(resp);
    }

    let result: TResult | undefined;
    let runRecord: RunRecord | undefined;
    let doneEvent: JobDoneEvent | undefined;
    let lastError: AgentError | undefined;

    const reader = resp.body.getReader();
    const decoder = new TextDecoder();
    let buf = '';

    const handleFrame = (frame: string) => {
      let evType = 'message';
      const dataLines: string[] = [];
      for (const rawLine of frame.split(/\r?\n/)) {
        if (!rawLine || rawLine.startsWith(':')) continue;
        if (rawLine.startsWith('event:')) {
          evType = rawLine.slice(6).trim();
        } else if (rawLine.startsWith('data:')) {
          dataLines.push(rawLine.slice(5).trimStart());
        }
      }
      if (dataLines.length === 0) return;
      const rawData = dataLines.join('\n');

      let parsed: unknown;
      try {
        parsed = JSON.parse(rawData);
      } catch {
        return;
      }

      switch (evType) {
        case 'log': {
          const line = (parsed as { line?: string }).line;
          if (typeof line === 'string') callbacks?.onLog?.(line);
          break;
        }
        case 'result':
          result = parsed as TResult;
          callbacks?.onResult?.(result);
          break;
        case 'run_record':
          runRecord = parsed as RunRecord;
          callbacks?.onRunRecord?.(runRecord);
          break;
        case 'error': {
          const errPayload = parsed as { code?: string; message?: string };
          lastError = new AgentError(
            (errPayload.code as AgentErrorCode) || 'error',
            errPayload.message || 'job failed',
          );
          callbacks?.onError?.(lastError);
          break;
        }
        case 'done':
          doneEvent = parsed as JobDoneEvent;
          break;
      }
    };

    try {
      while (true) {
        const { value, done } = await reader.read();
        if (done) break;
        buf += decoder.decode(value, { stream: true });
        let sepIdx: number;
        while ((sepIdx = findFrameBoundary(buf)) !== -1) {
          const sepLen = buf.startsWith('\r\n\r\n', sepIdx) ? 4 : 2;
          const frame = buf.slice(0, sepIdx);
          buf = buf.slice(sepIdx + sepLen);
          handleFrame(frame);
        }
      }
      buf += decoder.decode();
      if (buf.trim()) {
        handleFrame(buf);
      }
    } finally {
      reader.releaseLock();
    }

    const state = doneEvent?.state ?? (lastError ? 'failed' : 'done');
    return {
      id: jobId,
      state,
      exitCode: doneEvent?.exit_code ?? (state === 'done' ? 0 : 1),
      result,
      runRecord,
      errorCode: doneEvent?.error_code ?? lastError?.code,
      error: doneEvent?.error || lastError?.message,
    };
  }
}

function findFrameBoundary(buf: string): number {
  const lf = buf.indexOf('\n\n');
  const crlf = buf.indexOf('\r\n\r\n');
  if (lf === -1) return crlf;
  if (crlf === -1) return lf;
  return Math.min(lf, crlf);
}

function sleep(ms: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      signal?.removeEventListener('abort', onAbort);
      resolve();
    }, ms);
    const onAbort = () => {
      clearTimeout(timer);
      reject(new AgentError('cancelled', 'aborted'));
    };
    if (signal) {
      if (signal.aborted) {
        onAbort();
        return;
      }
      signal.addEventListener('abort', onAbort, { once: true });
    }
  });
}
