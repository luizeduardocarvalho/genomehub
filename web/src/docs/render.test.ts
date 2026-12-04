import { describe, expect, it } from 'vitest';
import { parseFrontMatter, renderGuide, rewriteHref, rewriteImageSrc, slugify } from './render';

const REPO = 'https://github.com/example/genomehub';
const SLUGS = new Set(['getting-started', 'seeding']);

describe('rewriteHref', () => {
  it('maps guide links to /docs and keeps the fragment', () => {
    expect(rewriteHref('seeding.md', SLUGS, REPO)).toBe('/docs/seeding');
    expect(rewriteHref('./seeding.md#watch-it', SLUGS, REPO)).toBe('/docs/seeding#watch-it');
    expect(rewriteHref('README.md', SLUGS, REPO)).toBe('/docs');
  });
  it('maps other repo files to GitHub', () => {
    expect(rewriteHref('../deploy-mirror.md', SLUGS, REPO)).toBe(`${REPO}/blob/main/docs/deploy-mirror.md`);
    expect(rewriteHref('../../integrations/', SLUGS, REPO)).toBe(`${REPO}/tree/main/integrations`);
    expect(rewriteHref('../custom-domain.md#4-key-rotation', SLUGS, REPO)).toBe(`${REPO}/blob/main/docs/custom-domain.md#4-key-rotation`);
    expect(rewriteHref('unknown-guide.md', SLUGS, REPO)).toBe(`${REPO}/blob/main/docs/guides/unknown-guide.md`);
  });
  it('leaves absolute, site and in-page links alone', () => {
    for (const h of ['https://x.org/a', 'mailto:a@b.c', '/genomes', '#top']) expect(rewriteHref(h, SLUGS, REPO)).toBe(h);
  });
});

describe('renderGuide', () => {
  const src = `---
title: My guide
summary: What it is for.
order: 3
---

# Ignored H1

Intro with a [link](seeding.md) and [GitHub](https://github.com).

## First step

| a | b |
| - | - |
| 1 | 2 |

## First step

### Detail <code>x</code>
`;
  const g = renderGuide('mine', src, SLUGS, REPO);

  it('takes title, summary and order from front matter and drops the H1', () => {
    expect(g).toMatchObject({ slug: 'mine', title: 'My guide', summary: 'What it is for.', order: 3 });
    expect(g.html).not.toContain('Ignored H1');
  });
  it('gives headings unique ids and lists H2s in the outline', () => {
    expect(g.toc).toEqual([
      { id: 'first-step', text: 'First step' },
      { id: 'first-step-2', text: 'First step' },
    ]);
    expect(g.html).toContain('<h2 id="first-step">');
    expect(g.html).toContain('<h3 id="detail-x">');
  });
  it('rewrites links and marks external ones', () => {
    expect(g.html).toContain('<a href="/docs/seeding">link</a>');
    expect(g.html).toMatch(/<a href="https:\/\/github.com" rel="noopener noreferrer">GitHub<span class="ext"/);
  });
  it('wraps tables so they scroll on phones', () => {
    expect(g.html).toMatch(/<div class="table-wrap"><table>[\s\S]*<\/table><\/div>/);
  });
  it('falls back to the H1 when there is no front matter title', () => {
    expect(renderGuide('x', '# From heading\n\nText', SLUGS, REPO).title).toBe('From heading');
  });
});

describe('images', () => {
  it('serves guide images from /docs/images and other repo images from GitHub', () => {
    expect(rewriteImageSrc('images/tui-overview.png', REPO)).toBe('/docs/images/tui-overview.png');
    expect(rewriteImageSrc('./images/a.svg', REPO)).toBe('/docs/images/a.svg');
    expect(rewriteImageSrc('../images/banner.svg', REPO)).toBe(`${REPO}/raw/main/docs/images/banner.svg`);
    expect(rewriteImageSrc('https://x.org/a.png', REPO)).toBe('https://x.org/a.png');
  });
  it('renders a captioned, lazy-loaded figure', () => {
    const g = renderGuide('x', '![Alt text](images/a.png "The caption")\n\n![Bare](images/b.png)', SLUGS, REPO);
    expect(g.html).toContain('<figure><img src="/docs/images/a.png" alt="Alt text" loading="lazy" decoding="async"><figcaption>The caption</figcaption></figure>');
    expect(g.html).toContain('<img src="/docs/images/b.png" alt="Bare" loading="lazy" decoding="async">');
  });
});

describe('helpers', () => {
  it('slugify', () => {
    expect(slugify('Share genomes (seeding)')).toBe('share-genomes-seeding');
    expect(slugify('5. Point clients at it')).toBe('5-point-clients-at-it');
  });
  it('parseFrontMatter without front matter', () => {
    expect(parseFrontMatter('# Hi')).toEqual({ data: {}, body: '# Hi' });
  });
});

describe('the published guides', () => {
  const sources = import.meta.glob<string>('../../../docs/guides/*.md', { query: '?raw', import: 'default', eager: true });
  const entries = Object.entries(sources)
    .map(([path, src]) => ({ slug: path.split('/').pop()!.replace(/\.md$/, ''), src }))
    .filter(e => e.slug !== 'README');
  const slugs = new Set(entries.map(e => e.slug));
  const guides = entries.map(e => renderGuide(e.slug, e.src, slugs, REPO));

  it('each has a title, a summary and a unique order', () => {
    expect(guides.length).toBeGreaterThanOrEqual(7);
    for (const g of guides) {
      expect(g.title, g.slug).not.toBe(g.slug);
      expect(g.summary, g.slug).not.toBe('');
    }
    expect(new Set(guides.map(g => g.order)).size).toBe(guides.length);
  });
  it('every link to another guide resolves', () => {
    for (const g of guides) {
      for (const [, slug] of g.html.matchAll(/href="\/docs\/([a-z0-9-]+)/g)) expect(slugs.has(slug!), `${g.slug} -> ${slug}`).toBe(true);
      expect(g.html, g.slug).not.toContain('/blob/main/docs/guides/');
    }
  });
  it('examples use genomes that exist in the public catalog', () => {
    for (const g of guides) expect(g.html, g.slug).not.toMatch(/\b(TAIR10|Ler0|Cvi0|hg38|GRCh38)\b/);
  });
  it('use plain dashes', () => {
    for (const e of entries) expect(e.src, e.slug).not.toContain('\u2014');
  });
});
