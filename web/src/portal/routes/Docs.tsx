import { useEffect, useRef } from 'preact/hooks';
import { useRoute } from 'preact-iso';
import { guides as rendered } from 'virtual:genomehub-docs';
import type { Guide } from '../../docs/render';
import { useTitle } from '../data';
import { EmptyState } from '../components/ui';
import './docs.css';

const guides = rendered as Guide[];

/** /docs: every guide with its one-line summary. */
export function DocsIndex() {
  useTitle('Docs');
  return (
    <div class="page docs-home">
      <header class="page-head">
        <p class="kicker">Docs</p>
        <h1>Guides</h1>
        <p class="page-sub">Hands-on guides, from your first download to running a lab vault. Every command is real and runs against the public network.</p>
      </header>
      <ol class="guide-cards">
        {guides.map((g, i) => (
          <li key={g.slug}>
            <a href={`/docs/${g.slug}`}>
              <span class="num">{String(i + 1).padStart(2, '0')}</span>
              <span class="body">
                <span class="title">{g.title}</span>
                <span class="summary">{g.summary}</span>
              </span>
              <span class="go" aria-hidden="true">
                →
              </span>
            </a>
          </li>
        ))}
      </ol>
    </div>
  );
}

/** Copy buttons on every command block, added after the guide's HTML renders. */
function useCopyButtons(ref: { current: HTMLElement | null }, key: string) {
  useEffect(() => {
    const root = ref.current;
    if (!root) return;
    for (const pre of root.querySelectorAll('pre')) {
      if (pre.parentElement?.classList.contains('code-block')) continue;
      // The button lives in a wrapper, so it stays put while long lines scroll.
      const wrap = document.createElement('div');
      wrap.className = 'code-block';
      pre.replaceWith(wrap);
      wrap.appendChild(pre);
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'copy-btn';
      btn.textContent = 'copy';
      btn.setAttribute('aria-label', 'Copy to clipboard');
      btn.addEventListener('click', () => {
        const text = pre.querySelector('code')?.textContent ?? '';
        navigator.clipboard.writeText(text.replace(/\n$/, '')).then(
          () => {
            btn.textContent = 'copied';
            btn.classList.remove('failed');
          },
          () => {
            btn.textContent = 'press ⌘C';
            btn.classList.add('failed');
          },
        );
        setTimeout(() => (btn.textContent = 'copy'), 1600);
      });
      wrap.appendChild(btn);
    }
  }, [key]);
}

/** /docs/:slug: one guide, with the guide list and an outline. */
export function DocsGuide() {
  const { params } = useRoute();
  const index = guides.findIndex(g => g.slug === params.slug);
  const guide = guides[index];
  useTitle(guide ? guide.title : 'Guide not found');
  const body = useRef<HTMLDivElement>(null);
  useCopyButtons(body, guide?.slug ?? '');

  // In-page anchors after a client-side navigation.
  useEffect(() => {
    if (!guide || !location.hash) return;
    document.getElementById(decodeURIComponent(location.hash.slice(1)))?.scrollIntoView();
  }, [guide?.slug]);

  if (!guide) {
    return (
      <div class="page">
        <EmptyState title="There is no guide here.">
          <p>
            See <a href="/docs">all guides</a>.
          </p>
        </EmptyState>
      </div>
    );
  }
  const prev = guides[index - 1];
  const next = guides[index + 1];

  return (
    <div class="page docs-page">
      <nav class="docs-nav" aria-label="Guides">
        <a class="docs-home-link" href="/docs">
          All guides
        </a>
        <ol>
          {guides.map(g => (
            <li key={g.slug}>
              <a href={`/docs/${g.slug}`} aria-current={g.slug === guide.slug ? 'page' : undefined}>
                {g.title}
              </a>
            </li>
          ))}
        </ol>
      </nav>
      <article class="docs-article">
        <header class="page-head">
          <p class="kicker">
            Guide {String(index + 1).padStart(2, '0')} / {String(guides.length).padStart(2, '0')}
          </p>
          <h1>{guide.title}</h1>
          {guide.summary && <p class="page-sub">{guide.summary}</p>}
        </header>
        {guide.toc.length > 2 && (
          <nav class="toc" aria-label="On this page">
            <span class="toc-label">On this page</span>
            <ul>
              {guide.toc.map(t => (
                <li key={t.id}>
                  <a href={`#${t.id}`}>{t.text}</a>
                </li>
              ))}
            </ul>
          </nav>
        )}
        <div class="prose" ref={body} dangerouslySetInnerHTML={{ __html: guide.html }} />
        <nav class="pager" aria-label="More guides">
          {prev ? (
            <a class="prev" href={`/docs/${prev.slug}`}>
              <span>← Previous</span>
              {prev.title}
            </a>
          ) : (
            <span />
          )}
          {next && (
            <a class="next" href={`/docs/${next.slug}`}>
              <span>Next →</span>
              {next.title}
            </a>
          )}
        </nav>
        <p class="edit">
          <a href={`https://github.com/luizeduardocarvalho/genomehub/blob/main/docs/guides/${guide.slug}.md`} rel="noopener noreferrer">
            Edit this guide on GitHub ↗
          </a>
        </p>
      </article>
    </div>
  );
}
