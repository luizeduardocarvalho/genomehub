import { execFileSync } from 'node:child_process';
import { resolve } from 'node:path';
import type { Connect, Plugin } from 'vite';
import { defineConfig } from 'vitest/config';
import preact from '@preact/preset-vite';
import { docsPlugin } from './vite-docs-plugin.ts';

// The released version shown in the nav: the newest git tag, so the site never
// drifts from the CLI it documents. Falls back to "dev" outside a git checkout.
function appVersion(): string {
  if (process.env.GENOMEHUB_VERSION) return process.env.GENOMEHUB_VERSION;
  try {
    return execFileSync('git', ['describe', '--tags', '--abbrev=0'], { encoding: 'utf8' }).trim();
  } catch {
    return 'dev';
  }
}

// Portal routes are client-side: serve portal.html for them, exactly like the
// Netlify rewrites in netlify.toml do in production.
export const PORTAL_ROUTE = /^\/(genomes|network|docs)(\/|\?|#|$)/;
const portalFallback = (): Plugin => {
  const rewrite: Connect.NextHandleFunction = (req, _res, next) => {
    if (req.url && PORTAL_ROUTE.test(req.url)) req.url = '/portal.html';
    next();
  };
  return {
    name: 'genomehub-portal-fallback',
    configureServer: server => { server.middlewares.use(rewrite); },
    configurePreviewServer: server => { server.middlewares.use(rewrite); },
  };
};

// Mirror the Netlify /r2 proxy so `npm run dev` reads the live public catalog.
// Point GENOMEHUB_DATA_ORIGIN at a local `genomehub serve` (or a mirror
// directory server) to develop against your own catalog instead.
const R2_ORIGIN = process.env.GENOMEHUB_DATA_ORIGIN ?? 'https://pub-0d606518eb99438ea971b92f0721f593.r2.dev';

export default defineConfig({
  plugins: [preact(), portalFallback(), docsPlugin()],
  define: {
    __APP_VERSION__: JSON.stringify(appVersion()),
  },
  server: {
    proxy: {
      '/r2': { target: R2_ORIGIN, changeOrigin: true, rewrite: p => p.replace(/^\/r2/, '') },
    },
  },
  build: {
    target: 'es2022',
    rollupOptions: {
      input: {
        index: resolve(import.meta.dirname, 'index.html'),
        portal: resolve(import.meta.dirname, 'portal.html'),
      },
    },
  },
  test: {
    environment: 'jsdom',
    include: ['src/**/*.test.{ts,tsx}'],
    restoreMocks: true,
  },
});
