export const AGENT_API_VERSION = 1;
export const RUN_RECORD_VERSION = 1;
export const DEFAULT_AGENT_PORT = 17444;

export type RefKind = 'vault' | 'public';

export interface SequenceReference {
  kind: RefKind;
  vault_id?: string;
  assembly?: string;
  /** Lowercase 64-character BLAKE3 hex digest (without "blake3:" prefix). */
  digest: string;
}

export interface RunInput {
  role: string;
  ref?: string;
  name?: string;
  digest?: string;
}

export interface RunOutput {
  name: string;
  digest: string;
  bytes: number;
}

export interface RunRecord {
  version: number;
  id: string;
  action: JobAction | string;
  inputs: RunInput[];
  outputs: RunOutput[];
  params?: Record<string, string>;
  command: string;
  genomehub_version: string;
  started_at: string;
  finished_at: string;
  exit_code: number;
  error?: string;
}

export type JobAction = 'status' | 'verify' | 'region' | 'blast';

export type KeyState = 'unlocked' | 'locked' | 'missing';

export interface HealthResponse {
  status: string;
  agent_api: number;
  version: string;
}

export interface ProbeResult {
  reachable: boolean;
  baseUrl?: string;
  health?: HealthResponse;
  /** Protocol link to launch the local agent when unreachable. */
  startUrl: string;
  error?: string;
}

export interface AgentStatus {
  agent_api: number;
  version: string;
  origin: string;
  key_state: KeyState;
  configured_vaults: string[];
  active_jobs: number;
  identity_name?: string;
  sign_pub_short?: string;
  unlock_expires_at?: string;
}

export interface VaultHealth {
  vault_id: string;
  configured: boolean;
  reachable: boolean;
  member: boolean;
  role?: string;
  mode?: string;
  key_epoch?: number;
  error?: string;
}

export interface StatusJobResult {
  key_state: KeyState;
  identity_name?: string;
  sign_pub_short?: string;
  vaults: VaultHealth[];
  blastn_available: boolean;
}

export interface VerifyJobResult {
  verified: boolean;
  ref: string;
  digest: string;
  streams?: number;
  chromosomes?: number;
  segments: number;
  total_bytes?: number;
  total_bases?: number;
  wire_bytes?: number;
  format?: string;
  vault_key_epoch?: number;
}

export interface RegionJobResult {
  ref: string;
  fasta: string;
  digest: string;
  bytes: number;
}

export interface BlastJobResult {
  hits_count: number;
  tsv: string;
  digest: string;
  bytes: number;
}

export interface BlastJobParams {
  refs: string[];
  query_fasta: string;
  query_name?: string;
  evalue?: string;
  task?: 'megablast' | 'dc-megablast' | 'blastn' | 'blastn-short';
  chroms?: string[];
  cache_max?: string;
}

export interface PairChallenge {
  pairId: string;
  origin: string;
  code: string;
  expiresAt: string;
  /** Local non-framed loopback page where the user enters the code. */
  approvalUrl: string;
  /** OS protocol link (genomehub://pair?...) if the URL handler is installed. */
  protocolUrl: string;
}

export interface PairResult {
  pairId: string;
  origin: string;
  token: string;
}

export interface JobSnapshot {
  id: string;
  action: JobAction | string;
  state: 'queued' | 'running' | 'done' | 'failed' | 'cancelled';
  started_at: string;
  finished_at?: string;
  exit_code: number;
  error?: string;
}

export interface JobDoneEvent {
  state: 'done' | 'failed' | 'cancelled';
  exit_code: number;
  error_code?: AgentErrorCode;
  error?: string;
}

export interface JobCallbacks<TResult = unknown> {
  onLog?: (line: string) => void;
  onResult?: (result: TResult) => void;
  onRunRecord?: (record: RunRecord) => void;
  onError?: (err: AgentError) => void;
}

export interface JobOutcome<TResult = unknown> {
  id: string;
  state: 'done' | 'failed' | 'cancelled';
  exitCode: number;
  result?: TResult;
  runRecord?: RunRecord;
  errorCode?: AgentErrorCode;
  error?: string;
}

export interface JobHandle<TResult = unknown> {
  id: string;
  cancel: () => Promise<JobSnapshot>;
  done: Promise<JobOutcome<TResult>>;
}

export type AgentErrorCode =
  | 'locked'
  | 'vault_not_configured'
  | 'origin_not_paired'
  | 'origin_required'
  | 'unauthorized'
  | 'invalid_host'
  | 'pair_not_found'
  | 'pair_pending'
  | 'pair_denied'
  | 'pair_mismatch'
  | 'job_not_found'
  | 'cancelled'
  | 'unreachable'
  | 'error'
  | (string & {});

export class AgentError extends Error {
  readonly code: AgentErrorCode;
  readonly status?: number;

  constructor(code: AgentErrorCode, message: string, status?: number) {
    super(message);
    this.name = 'AgentError';
    this.code = code;
    this.status = status;
  }
}

export interface TokenStorage {
  get(key: string): string | null;
  set(key: string, value: string): void;
  remove(key: string): void;
}
