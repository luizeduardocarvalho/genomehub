import { readFileSync, existsSync } from 'node:fs';
import { join } from 'node:path';
import { expect, test as base } from '@playwright/test';
import type { Page } from '@playwright/test';

const FIXTURES = join(import.meta.dirname, 'fixtures');

export interface Mocks {
  /** Make registry.json fail with this status. */
  registryStatus?: number;
  /** Tracker /nodes payload; a number makes it fail with that status. */
  nodes?: unknown;
  /** The mirror's client.json; absent means 404 (no requirement published). */
  clientCompat?: unknown;
}

/** Serve the catalog and tracker from fixtures instead of the network. */
export async function mockNetwork(page: Page, mocks: Mocks = {}) {
  await page.route('**/r2/registry.json', route =>
    mocks.registryStatus
      ? route.fulfill({ status: mocks.registryStatus, body: 'unavailable' })
      : route.fulfill({ contentType: 'application/json', body: readFileSync(join(FIXTURES, 'registry.json')) }),
  );
  await page.route('**/r2/genomes/*/summary.json', route => {
    const assembly = decodeURIComponent(new URL(route.request().url()).pathname.split('/').at(-2)!);
    const file = join(FIXTURES, 'genomes', `${assembly}.summary.json`);
    return existsSync(file)
      ? route.fulfill({ contentType: 'application/json', body: readFileSync(file) })
      : route.fulfill({ status: 404, body: 'not found' });
  });
  await page.route('**/r2/client.json', route =>
    mocks.clientCompat === undefined
      ? route.fulfill({ status: 404, body: 'not found' })
      : route.fulfill({ contentType: 'application/json', body: JSON.stringify(mocks.clientCompat) }),
  );
  await page.route('**/nodes', route =>
    typeof mocks.nodes === 'number'
      ? route.fulfill({ status: mocks.nodes, body: 'down' })
      : route.fulfill({ contentType: 'application/json', body: JSON.stringify(mocks.nodes ?? null) }),
  );
  await page.route('https://fonts.googleapis.com/**', route => route.fulfill({ contentType: 'text/css', body: '' }));
}

/** Every test fails on uncaught page errors or a horizontal scrollbar. */
export const test = base.extend<{ errors: string[] }>({
  errors: [
    async ({ page }, use) => {
      const errors: string[] = [];
      page.on('pageerror', e => errors.push(e.message));
      await use(errors);
      expect(errors, 'uncaught page errors').toEqual([]);
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
      expect(overflow, 'horizontal overflow (px)').toBeLessThanOrEqual(0);
    },
    { auto: true },
  ],
});

export { expect };
