import type { ComponentChildren } from 'preact';
import { useLocation } from 'preact-iso';
import { APP_VERSION, REPO_URL } from '../../shared/config';

const NAV = [
  { href: '/genomes', label: 'Genomes' },
  { href: '/network', label: 'Network' },
  { href: '/docs', label: 'Docs' },
];

export function Layout({ children }: { children: ComponentChildren }) {
  const { path } = useLocation();
  return (
    <>
      <a class="skip-link" href="#main">
        Skip to content
      </a>
      <nav class="nav" aria-label="Primary">
        <a class="brand" href="/">
          GENOMEHUB
        </a>
        <span class="sep" aria-hidden="true">
          │
        </span>
        <span class="ver">{APP_VERSION}</span>
        <div class="grow" />
        <div class="nav-links">
          {NAV.map(n => {
            const active = path === n.href || path.startsWith(`${n.href}/`);
            return (
              <a key={n.href} href={n.href} class={active ? 'active' : undefined} aria-current={active ? 'page' : undefined}>
                {n.label}
              </a>
            );
          })}
          <a href="/#install" class="nav-secondary">
            Install
          </a>
          <a href={REPO_URL} class="nav-secondary" rel="noopener noreferrer">
            GitHub ↗
          </a>
        </div>
      </nav>
      <main id="main" class="portal-main">
        {children}
      </main>
      <footer class="footer">
        <span class="brand">GENOMEHUB</span>
        <span class="sep" aria-hidden="true">
          │
        </span>
        <span class="desc">Open protocol for genomic reference data</span>
        <div class="grow" />
        <span class="lic">Apache-2.0 · {APP_VERSION}</span>
      </footer>
    </>
  );
}
