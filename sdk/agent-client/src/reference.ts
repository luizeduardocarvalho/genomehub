import type { SequenceReference } from './types.ts';

const PREFIX = 'genomehub:';
const DIGEST_SEP = '@blake3:';
const HEX_64_RE = /^[0-9a-f]{64}$/;
const SAFE_VAULT_ID_RE = /^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$/;

function isSafeAssemblyName(s: string): boolean {
  if (!s || s.length > 256 || s === '.' || s === '..' || s.includes('..')) {
    return false;
  }
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if (c <= 0x20 || c === 0x2f || c === 0x5c || c === 0x40 || c === 0x7f) {
      return false;
    }
  }
  return true;
}

/**
 * Parses a GenomeHub Sequence Reference (ADR 0008):
 * - `genomehub:vault/<vault-id>/<assembly>@blake3:<64-hex>`
 * - `genomehub:vault/<vault-id>@blake3:<64-hex>` (digest-only)
 * - `genomehub:public/<assembly>@blake3:<64-hex>`
 */
export function parseReference(raw: string): SequenceReference {
  const s = raw.trim();
  if (!s.startsWith(PREFIX)) {
    throw new Error(`invalid reference ${JSON.stringify(raw)}: must start with ${JSON.stringify(PREFIX)}`);
  }
  const body = s.slice(PREFIX.length);
  const at = body.lastIndexOf(DIGEST_SEP);
  if (at <= 0) {
    throw new Error(`invalid reference ${JSON.stringify(raw)}: missing @blake3:<digest>`);
  }
  const pathPart = body.slice(0, at);
  const digest = body.slice(at + DIGEST_SEP.length).trim().toLowerCase();
  if (!HEX_64_RE.test(digest)) {
    throw new Error(`invalid reference ${JSON.stringify(raw)}: digest must be 64 hex characters`);
  }

  const parts = pathPart.split('/');
  const kind = parts[0];

  if (kind === 'vault') {
    if (parts.length !== 2 && parts.length !== 3) {
      throw new Error(`invalid vault reference ${JSON.stringify(raw)}`);
    }
    const vaultId = parts[1] ?? '';
    if (!SAFE_VAULT_ID_RE.test(vaultId)) {
      throw new Error(`invalid vault id ${JSON.stringify(vaultId)} in reference`);
    }
    const ref: SequenceReference = {
      kind: 'vault',
      vault_id: vaultId,
      digest,
    };
    if (parts.length === 3) {
      const assembly = parts[2] ?? '';
      if (!isSafeAssemblyName(assembly)) {
        throw new Error(`invalid assembly name ${JSON.stringify(assembly)} in reference`);
      }
      ref.assembly = assembly;
    }
    return ref;
  }

  if (kind === 'public') {
    if (parts.length !== 2) {
      throw new Error(`invalid public reference ${JSON.stringify(raw)}`);
    }
    const assembly = parts[1] ?? '';
    if (!isSafeAssemblyName(assembly)) {
      throw new Error(`invalid assembly name ${JSON.stringify(assembly)} in reference`);
    }
    return {
      kind: 'public',
      assembly,
      digest,
    };
  }

  throw new Error(`invalid reference ${JSON.stringify(raw)}: unknown kind ${JSON.stringify(kind)}`);
}

export function formatReference(ref: SequenceReference): string {
  const digest = ref.digest.trim().toLowerCase();
  if (ref.kind === 'vault') {
    if (!ref.vault_id) {
      throw new Error('vault reference requires vault_id');
    }
    if (!ref.assembly) {
      return `${PREFIX}vault/${ref.vault_id}${DIGEST_SEP}${digest}`;
    }
    return `${PREFIX}vault/${ref.vault_id}/${ref.assembly}${DIGEST_SEP}${digest}`;
  }
  if (!ref.assembly) {
    throw new Error('public reference requires assembly');
  }
  return `${PREFIX}public/${ref.assembly}${DIGEST_SEP}${digest}`;
}

/** Returns a copy of a vault reference with the assembly name stripped. */
export function toDigestOnly(ref: SequenceReference): SequenceReference {
  if (ref.kind !== 'vault') {
    return { ...ref };
  }
  return {
    kind: 'vault',
    vault_id: ref.vault_id,
    digest: ref.digest,
  };
}

export function isValidReference(raw: string): boolean {
  try {
    parseReference(raw);
    return true;
  } catch {
    return false;
  }
}
