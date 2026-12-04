import { existsSync, readdirSync, readFileSync } from 'node:fs';
import { basename, extname, join, resolve } from 'node:path';
import type { Plugin } from 'vite';
import { DOCS_IMAGES_PATH, GUIDES_DIR, renderGuide, type Guide } from './src/docs/render.ts';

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

const IMAGE_TYPES: Record<string, string> = { '.png': 'image/png', '.jpg': 'image/jpeg', '.jpeg': 'image/jpeg', '.svg': 'image/svg+xml', '.webp': 'image/webp', '.gif': 'image/gif' };

export function docsPlugin(): Plugin {
  const repoRoot = resolve(import.meta.dirname, '..');
  const guidesDir = join(repoRoot, GUIDES_DIR);
  const imagesDir = join(guidesDir, 'images');
  const images = () => (existsSync(imagesDir) ? readdirSync(imagesDir).filter(f => extname(f).toLowerCase() in IMAGE_TYPES) : []);
  return {
    name: 'genomehub-docs',
    resolveId: id => (id === VIRTUAL_ID ? RESOLVED_ID : undefined),
    load(id) {
      if (id !== RESOLVED_ID) return undefined;
      for (const f of readdirSync(guidesDir)) if (f.endsWith('.md')) this.addWatchFile(join(guidesDir, f));
      return `export const guides = ${JSON.stringify(loadGuides(repoRoot))};`;
    },
    generateBundle() {
      for (const f of images()) this.emitFile({ type: 'asset', fileName: DOCS_IMAGES_PATH.slice(1) + f, source: readFileSync(join(imagesDir, f)) });
    },
    configureServer(server) {
      server.middlewares.use((req, res, next) => {
        const path = req.url?.split('?')[0] ?? '';
        if (!path.startsWith(DOCS_IMAGES_PATH)) return next();
        const f = basename(path);
        if (!images().includes(f)) return next();
        res.setHeader('Content-Type', IMAGE_TYPES[extname(f).toLowerCase()]!);
        res.end(readFileSync(join(imagesDir, f)));
      });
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
