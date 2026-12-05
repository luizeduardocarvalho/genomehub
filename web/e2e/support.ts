import { readFileSync, existsSync } from 'node:fs';
import { join } from 'node:path';
import { expect, test as base } from '@playwright/test';
import type { Page } from '@playwright/test';

const FIXTURES = join(import.meta.dirname, 'fixtures');

export interface Mocks {
  registryStatus?: number;
  nodes?: unknown;
  clientCompat?: unknown;
}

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
}

export const PEERS = [
  { node_id: 'n1', address: 'https://seeder.lab.org:8080', held: 18420, age_seconds: 4, online: true },
  { node_id: 'n2', address: 'https://bright-otter.trycloudflare.com', held: 6200, age_seconds: 11, online: true },
  { node_id: 'n3', address: 'https://genomes.uni-example.edu', held: 2310, age_seconds: 7, online: true },
  { node_id: 'n4', address: 'https://203.0.113.24:7700', held: 120, age_seconds: 22, online: true },
  { node_id: 'n5', address: 'https://old.example', held: 900, age_seconds: 1800, online: false },
];

export const LANDING_STATES: Record<'zero' | 'peers' | 'regfail', Mocks> = {
  zero: { nodes: [] },
  peers: { nodes: PEERS },
  regfail: { registryStatus: 503, nodes: 500 },
};

export async function landingSettled(page: Page) {
  await expect(page.locator('[data-bind="netSummary"]')).not.toHaveText('connecting');
  await expect(page.locator('.fg-skel, .latest-skel, [aria-busy="true"]')).toHaveCount(0);
  await expect(page.locator('#peers-status')).not.toHaveText('checking…');
  await page.evaluate(() => document.fonts.ready);
}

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
