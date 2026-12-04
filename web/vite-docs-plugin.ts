// Serves the Markdown guides in ../docs/guides as the virtual module
// "virtual:genomehub-docs" (rendered to HTML at build time by src/docs/render.ts),
// and reloads the docs pages when a guide changes during `npm run dev`.
import { readdirSync, readFileSync } from 'node:fs';
import { join, resolve } from 'node:path';
import type { Plugin } from 'vite';
import { GUIDES_DIR, renderGuide, type Guide } from './src/docs/render.ts';

const VIRTUAL_ID = 'virtual:genomehub-docs';
const RESOLVED_ID = '\0' + VIRTUAL_ID;
const REPO_URL = 'https://github.com/luizeduardocarvalho/genomehub';

export function loadGuides(repoRoot: string): Guide[] {
  const dir = join(repoRoot, GUIDES_DIR);
  const files = readdirSync(dir).filter(f => f.endsWith('.md') && f !== 'README.md');
  const slugs = new Set(files.map(f => f.replace(/\.md$/, '')));
  return files
    .map(f => renderGuide(f.replace(/\.md$/, ''), readFileSync(join(dir, f), 'utf8'), slugs, REPO_URL))
    .sort((a, b) => a.order - b.order || a.title.localeCompare(b.title));
}

export function docsPlugin(): Plugin {
  const repoRoot = resolve(import.meta.dirname, '..');
  const guidesDir = join(repoRoot, GUIDES_DIR);
  return {
    name: 'genomehub-docs',
    resolveId: id => (id === VIRTUAL_ID ? RESOLVED_ID : undefined),
    load(id) {
      if (id !== RESOLVED_ID) return undefined;
      for (const f of readdirSync(guidesDir)) if (f.endsWith('.md')) this.addWatchFile(join(guidesDir, f));
      return `export const guides = ${JSON.stringify(loadGuides(repoRoot))};`;
    },
    configureServer(server) {
      server.watcher.add(guidesDir);
      server.watcher.on('all', (_event, file) => {
        if (!file.startsWith(guidesDir)) return;
        const mod = server.moduleGraph.getModuleById(RESOLVED_ID);
        if (mod) server.moduleGraph.invalidateModule(mod);
        server.ws.send({ type: 'full-reload' });
      });
    },
  };
}
