// Turns the Markdown guides in docs/guides/ into the HTML the portal's /docs
// pages show. Runs at build time (vite-docs-plugin.ts), so the browser never
// loads a Markdown parser. The same files render on GitHub, so links are
// written repo-relative and rewritten here:
//   other-guide.md#x       -> /docs/other-guide#x
//   ../../scripts/demo.sh  -> https://github.com/<repo>/blob/main/scripts/demo.sh
//   /genomes, https://...  -> unchanged

import { Marked, type Tokens } from 'marked';

export interface GuideMeta {
  slug: string;
  title: string;
  summary: string;
  order: number;
}

export interface Guide extends GuideMeta {
  html: string;
  toc: { id: string; text: string }[];
}

/** Where guides live in the repo, relative to its root. */
export const GUIDES_DIR = 'docs/guides';

/** "Download recipes: one chromosome" -> "download-recipes-one-chromosome". */
export function slugify(text: string): string {
  return text
    .toLowerCase()
    .replace(/<[^>]+>/g, '')
    .replace(/&[a-z]+;|&#\d+;/g, '')
    .replace(/[^a-z0-9\s-]/g, '')
    .trim()
    .replace(/[\s-]+/g, '-');
}

/** Minimal front matter: `---\nkey: value\n---`. */
export function parseFrontMatter(src: string): { data: Record<string, string>; body: string } {
  const m = src.match(/^---\n([\s\S]*?)\n---\n?/);
  if (!m?.[1]) return { data: {}, body: src };
  const data: Record<string, string> = {};
  for (const line of m[1].split('\n')) {
    const i = line.indexOf(':');
    if (i > 0) data[line.slice(0, i).trim()] = line.slice(i + 1).trim().replace(/^["']|["']$/g, '');
  }
  return { data, body: src.slice(m[0].length) };
}

/** Normalize a POSIX path, resolving "." and ".." (no leading slash). */
function normalize(path: string): string {
  const out: string[] = [];
  for (const part of path.split('/')) {
    if (part === '' || part === '.') continue;
    if (part === '..') out.pop();
    else out.push(part);
  }
  return out.join('/');
}

/** Rewrite a link written for GitHub into the one the site should use. */
export function rewriteHref(href: string, guideSlugs: ReadonlySet<string>, repoUrl: string): string {
  if (/^[a-z][a-z0-9+.-]*:/i.test(href) || href.startsWith('#') || href.startsWith('/')) return href;
  const hashAt = href.indexOf('#');
  const path = hashAt >= 0 ? href.slice(0, hashAt) : href;
  const hash = hashAt >= 0 ? href.slice(hashAt) : '';
  const target = normalize(`${GUIDES_DIR}/${path}`);
  const guide = target.match(new RegExp(`^${GUIDES_DIR}/([a-z0-9-]+)\\.md$`));
  if (guide?.[1] && guideSlugs.has(guide[1])) return `/docs/${guide[1]}${hash}`;
  if (target === `${GUIDES_DIR}/README.md` || target === GUIDES_DIR) return `/docs${hash}`;
  const kind = path.endsWith('/') ? 'tree' : 'blob';
  return `${repoUrl}/${kind}/main/${target}${hash}`;
}

const escapeAttr = (s: string) => s.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;');

/** Render one guide. `guideSlugs` lists every guide so cross-links resolve. */
export function renderGuide(slug: string, src: string, guideSlugs: ReadonlySet<string>, repoUrl: string): Guide {
  const { data, body } = parseFrontMatter(src);
  const toc: Guide['toc'] = [];
  const used = new Set<string>();
  let title = data.title ?? '';

  const marked = new Marked({ gfm: true });
  marked.use({
    renderer: {
      heading(this: { parser: { parseInline: (t: Tokens.Generic[]) => string } }, { tokens, depth, text }: Tokens.Heading) {
        const inner = this.parser.parseInline(tokens);
        if (depth === 1) {
          if (!title) title = text;
          return ''; // the page renders the title itself
        }
        let id = slugify(text) || 'section';
        for (let n = 2; used.has(id); n++) id = `${slugify(text)}-${n}`;
        used.add(id);
        if (depth === 2) toc.push({ id, text: inner.replace(/<[^>]+>/g, '') });
        return `<h${depth} id="${id}"><a class="anchor" href="#${id}" aria-hidden="true" tabindex="-1">#</a>${inner}</h${depth}>\n`;
      },
      link(this: { parser: { parseInline: (t: Tokens.Generic[]) => string } }, { href, title: linkTitle, tokens }: Tokens.Link) {
        const url = rewriteHref(href, guideSlugs, repoUrl);
        const external = /^https?:/i.test(url);
        const t = linkTitle ? ` title="${escapeAttr(linkTitle)}"` : '';
        const rel = external ? ' rel="noopener noreferrer"' : '';
        return `<a href="${escapeAttr(url)}"${t}${rel}>${this.parser.parseInline(tokens)}${external ? '<span class="ext" aria-hidden="true"> ↗</span>' : ''}</a>`;
      },
    },
  });
  // Wide tables scroll inside their own box instead of widening the page.
  const html = (marked.parse(body, { async: false }) as string).replace(/<table>/g, '<div class="table-wrap"><table>').replace(/<\/table>/g, '</table></div>');
  return {
    slug,
    title: title || slug,
    summary: data.summary ?? '',
    order: Number(data.order ?? 100),
    html,
    toc,
  };
}
