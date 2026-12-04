import { execFileSync } from 'node:child_process';
import { resolve } from 'node:path';
import type { Connect, Plugin } from 'vite';
import { defineConfig } from 'vitest/config';
import preact from '@preact/preset-vite';
import { docsPlugin } from './vite-docs-plugin.ts';

function appVersion(): string {
  if (process.env.GENOMEHUB_VERSION) return process.env.GENOMEHUB_VERSION;
  try {
    return execFileSync('git', ['describe', '--tags', '--abbrev=0'], { encoding: 'utf8' }).trim();
  } catch {
    return 'dev';
  }
}

export const PORTAL_ROUTE = /^\/(genomes|network|docs)(\/|\?|#|$)/;
const portalFallback = (): Plugin => {
  const rewrite: Connect.NextHandleFunction = (req, _res, next) => {
    if (req.url && PORTAL_ROUTE.test(req.url) && !req.url.startsWith('/docs/images/')) req.url = '/portal.html';
    next();
  };
  return {
    name: 'genomehub-portal-fallback',
    configureServer: server => { server.middlewares.use(rewrite); },
    configurePreviewServer: server => { server.middlewares.use(rewrite); },
  };
};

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
