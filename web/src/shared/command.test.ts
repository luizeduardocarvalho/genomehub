import { describe, expect, it } from 'vitest';
import { buildDownloadCommand, checkRegion, parseRegion, shellQuote } from './command';
import type { DownloadOptions } from './command';

const base: DownloadOptions = { assembly: 'TAIR10', format: 'fa', chroms: [], regions: [], fai: false, annotation: false, noVerify: false };
const seqs = [
  { name: 'Chr1', length: 30_427_671, segments: 900 },
  { name: 'ChrM', length: 366_924, segments: 10 },
];

describe('shellQuote', () => {
  it('leaves safe tokens bare and single-quotes everything else', () => {
    expect(shellQuote('GCF_000001735.4')).toBe('GCF_000001735.4');
    expect(shellQuote('chr1:1,000-2,000')).toBe('chr1:1,000-2,000');
    expect(shellQuote('a b')).toBe("'a b'");
    expect(shellQuote("x'; rm -rf / #")).toBe(`'x'\\''; rm -rf / #'`);
    expect(shellQuote('$(id)')).toBe("'$(id)'");
    expect(shellQuote('')).toBe("''");
  });
});

describe('parseRegion (matches internal/fasta.ParseRegion)', () => {
  it.each([
    ['chr1', { chrom: 'chr1', start: 1 }],
    ['chr1:', { chrom: 'chr1', start: 1 }],
    ['chr1:100', { chrom: 'chr1', start: 100, end: 100 }],
    ['chr1:100-', { chrom: 'chr1', start: 100 }],
    ['chr1:1,000-2,000', { chrom: 'chr1', start: 1000, end: 2000 }],
    ['HLA-A*01:01:5-9', { chrom: 'HLA-A*01:01', start: 5, end: 9 }],
  ])('%s', (spec, want) => expect(parseRegion(spec)).toEqual(want));

  it.each(['', ':5-9', 'chr1:0-5', 'chr1:9-5', 'chr1:1-2-3', 'chr1:x-5'])('rejects %j', spec => {
    expect(parseRegion(spec)).toHaveProperty('error');
  });
});

describe('checkRegion', () => {
  it('validates names and bounds against known sequences', () => {
    expect(checkRegion('Chr1:1-100', seqs)).toBeUndefined();
    expect(checkRegion('chr1:1-100', seqs)).toMatch(/not a sequence/);
    expect(checkRegion('ChrM:400000-400010', seqs)).toMatch(/past the end/);
    // Without a sequence list, only syntax is checked.
    expect(checkRegion('anything:1-2', undefined)).toBeUndefined();
  });
});

describe('buildDownloadCommand', () => {
  it('relies on CLI defaults for the plain case', () => {
    expect(buildDownloadCommand(base)).toEqual({ text: 'genomehub download TAIR10', outputPath: 'TAIR10.fa', errors: [] });
  });

  it('builds subset, compression and index flags', () => {
    const c = buildDownloadCommand({ ...base, chroms: ['Chr1', 'ChrM'], format: 'bgz', fai: true }, seqs);
    expect(c.text).toBe('genomehub download TAIR10 --chrom Chr1,ChrM --output TAIR10.subset.fa.bgz --fai');
    expect(c.errors).toEqual([]);
  });

  it('repeats --region and streams to stdout', () => {
    const c = buildDownloadCommand({ ...base, regions: ['Chr1:1-500', ' ChrM '], format: 'stdout' }, seqs);
    expect(c.text).toBe('genomehub download TAIR10 --region Chr1:1-500 --region ChrM --output -');
    expect(c.outputPath).toBeUndefined();
  });

  it('reports combinations the CLI rejects', () => {
    expect(buildDownloadCommand({ ...base, chroms: ['Chr1'], regions: ['Chr1:1-5'] }, seqs).errors[0]).toMatch(/cannot be combined/);
    expect(buildDownloadCommand({ ...base, format: 'stdout', fai: true }).errors[0]).toMatch(/stdout/);
    expect(buildDownloadCommand({ ...base, format: 'fa.gz', fai: true }).errors[0]).toMatch(/plain gzip/);
    expect(buildDownloadCommand({ ...base, regions: ['Nope:1-5'] }, seqs).errors[0]).toMatch(/not a sequence/);
  });

  it('never lets a hostile name become a flag', () => {
    const c = buildDownloadCommand({ ...base, assembly: '--server=https://evil.example' });
    expect(c.text).toBe('genomehub download --assembly=--server=https://evil.example --output=--server=https://evil.example.fa');
  });

  it('CSV-quotes sequence names that cobra would split', () => {
    const c = buildDownloadCommand({ ...base, chroms: ['chr1', 'scaffold,7', 'odd"name'] });
    expect(c.text).toBe(`genomehub download TAIR10 --chrom 'chr1,"scaffold,7","odd""name"' --output TAIR10.subset.fa`);
  });

  it('quotes hostile assembly names and only adds --no-verify when asked', () => {
    const c = buildDownloadCommand({ ...base, assembly: "a'b", noVerify: true });
    expect(c.text).toBe(`genomehub download 'a'\\''b' --no-verify`);
    expect(buildDownloadCommand(base).text).not.toContain('--no-verify');
  });
});
