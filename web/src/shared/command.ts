import type { SequenceSummary } from './types';

/** Quote a value for POSIX shells only when it needs it. */
export function shellQuote(s: string): string {
  if (s === '') return "''";
  return /^[A-Za-z0-9._\-/:,=@+]+$/.test(s) ? s : `'${s.replace(/'/g, `'\\''`)}'`;
}

export type OutputFormat = 'fa' | 'fa.gz' | 'bgz' | 'stdout';
export const OUTPUT_LABELS: Record<OutputFormat, string> = {
  fa: 'FASTA (.fa)',
  'fa.gz': 'gzip (.fa.gz)',
  bgz: 'BGZF (.bgz)',
  stdout: 'stdout (pipe)',
};

export interface DownloadOptions {
  assembly: string;
  format: OutputFormat;
  /** Whole sequences to keep (--chrom). Empty means all. */
  chroms: string[];
  /** 1-based inclusive intervals, as typed (--region). */
  regions: string[];
  fai: boolean;
  annotation: boolean;
  /** Only meaningful for unsigned manifests: the user explicitly accepted unverified data. */
  noVerify: boolean;
}

export interface ParsedRegion {
  chrom: string;
  start: number;
  end?: number;
}

/**
 * Parse a region exactly like internal/fasta.ParseRegion: "chr", "chr:start",
 * "chr:start-", or "chr:start-end", 1-based inclusive, commas allowed in numbers.
 */
export function parseRegion(spec: string): ParsedRegion | { error: string } {
  const s = spec.trim();
  if (!s) return { error: 'empty region' };
  const colon = s.lastIndexOf(':');
  if (colon < 0) return { chrom: s, start: 1 };
  const chrom = s.slice(0, colon).trim();
  const coords = s.slice(colon + 1).trim();
  if (!chrom) return { error: `"${spec}" is missing a sequence name` };
  if (!coords) return { chrom, start: 1 };
  const toInt = (raw: string) => (/^\d[\d,]*$/.test(raw.trim()) ? Number(raw.trim().replace(/,/g, '')) : NaN);
  const dash = coords.indexOf('-');
  const startRaw = dash >= 0 ? coords.slice(0, dash) : coords;
  const endRaw = dash >= 0 ? coords.slice(dash + 1) : '';
  if (endRaw.includes('-')) return { error: `"${spec}" has more than one "-"` };
  const start = toInt(startRaw);
  if (!Number.isSafeInteger(start) || start < 1) return { error: `"${spec}": start must be a whole number ≥ 1` };
  if (dash < 0) return { chrom, start, end: start };
  if (!endRaw.trim()) return { chrom, start };
  const end = toInt(endRaw);
  if (!Number.isSafeInteger(end) || end < start) return { error: `"${spec}": end must be ≥ start` };
  return { chrom, start, end };
}

/** Validate a region against the genome's sequences (when known). */
export function checkRegion(spec: string, sequences: SequenceSummary[] | undefined): string | undefined {
  const r = parseRegion(spec);
  if ('error' in r) return r.error;
  if (!sequences?.length) return undefined;
  const seq = sequences.find(s => s.name === r.chrom);
  if (!seq) return `"${r.chrom}" is not a sequence in this assembly`;
  if (r.start > seq.length) return `"${spec}" starts past the end of ${seq.name} (${seq.length.toLocaleString('en-US')} bp)`;
  return undefined;
}

export interface BuiltCommand {
  text: string;
  outputPath?: string;
  /** Problems that would make the CLI reject the command. */
  errors: string[];
}

export function outputPath(assembly: string, format: OutputFormat, subset: boolean): string | undefined {
  if (format === 'stdout') return undefined;
  const base = subset ? `${assembly}.subset` : assembly;
  return format === 'bgz' ? `${base}.fa.bgz` : `${base}.${format}`;
}

/**
 * Build a `genomehub download` command. It relies on the CLI's built-in
 * defaults for --server, --tracker and --verify-key (the public mirror and its
 * key), so the command stays short and verification stays on by default.
 */
/**
 * --chrom is a cobra StringSlice, which parses its value as one CSV record:
 * names containing a comma, quote or leading space must be CSV-quoted.
 */
export function csvField(s: string): string {
  return /[",\r\n]|^\s|\s$/.test(s) ? `"${s.replace(/"/g, '""')}"` : s;
}

export function buildDownloadCommand(o: DownloadOptions, sequences?: SequenceSummary[]): BuiltCommand {
  const errors: string[] = [];
  const regions = o.regions.map(r => r.trim()).filter(Boolean);
  const chroms = o.chroms.filter(Boolean);
  const subset = regions.length > 0 || chroms.length > 0;
  // A name starting with "-" would be parsed as a flag however it is quoted,
  // so pass it as the value of --assembly instead of positionally.
  const argv = o.assembly.startsWith('-')
    ? ['genomehub', 'download', shellQuote(`--assembly=${o.assembly}`)]
    : ['genomehub', 'download', shellQuote(o.assembly)];

  if (chroms.length && regions.length) errors.push('--chrom and --region cannot be combined: pick whole sequences or intervals.');
  if (chroms.length) argv.push('--chrom', shellQuote(chroms.map(csvField).join(',')));
  for (const r of regions) {
    const err = checkRegion(r, sequences);
    if (err) errors.push(err);
    argv.push('--region', shellQuote(r));
  }

  const out = outputPath(o.assembly, o.format, subset);
  // The CLI defaults to <assembly>.fa, so only spell out non-default paths.
  // "--output=<path>" keeps a path starting with "-" from reading as a flag.
  if (o.format === 'stdout') argv.push('--output', '-');
  else if (out!.startsWith('-')) argv.push(shellQuote(`--output=${out}`));
  else if (out !== `${o.assembly}.fa`) argv.push('--output', shellQuote(out!));

  if (o.fai) {
    if (o.format === 'stdout') errors.push('--fai needs a file: an index cannot be written while streaming to stdout.');
    else if (o.format === 'fa.gz') errors.push('--fai cannot index plain gzip; choose .fa or BGZF (.bgz) instead.');
    argv.push('--fai');
  }
  if (o.annotation) argv.push('--with-annotation');
  if (o.noVerify) argv.push('--no-verify');

  return { text: argv.join(' '), outputPath: out, errors };
}
