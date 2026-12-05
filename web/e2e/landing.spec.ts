import { PEERS, expect, landingSettled, mockNetwork, test } from './support';

const peers = [
  { node_id: 'a', address: 'https://a.trycloudflare.com', held: 120, age_seconds: 5, online: true },
  { node_id: 'b', address: 'https://seeder.lab.org:8080', held: 3400, age_seconds: 9, online: true },
  { node_id: 'c', address: 'https://c.example', held: 10, age_seconds: 900, online: false },
];

test('landing shows live stats and links into the portal', async ({ page }) => {
  await mockNetwork(page, { nodes: peers });
  await page.goto('/');
  await expect(page).toHaveTitle('GenomeHub · Genomic reference data for everyone');
  await expect(page.locator('.nav .ver')).toHaveText(/^v\d+\.\d+\.\d+|^dev$/);
  const term = page.getByRole('region', { name: 'Live network' });
  await expect(term.locator('[data-bind="assemblyCount"]')).toHaveText('53');
  await expect(term.locator('[data-bind="dataAvail"]')).toHaveText('5.29 Gb');
  await expect(term.locator('[data-bind="signedRatio"]')).toHaveText('51/53');
  await expect(term.locator('[data-bind="netStatus"]')).toHaveText('live');
  await expect(term.locator('#peers-status')).toHaveText('2 seeding · 3,520 segments');
  await expect(term.locator('#latest a')).toHaveCount(3);
  await expect(page.locator('#net-counts [data-bind="swOnline"]')).toHaveText('2');
  await expect(page.locator('#net-invite')).toBeHidden();

  const featured = page.locator('#featured a.fg');
  await expect(featured).toHaveCount(6);
  await expect(page.getByRole('link', { name: 'Drosophila melanogaster BDGP6 · GCF_000001215.4 144 Mb 1,870 seq Chromosome' })).toBeVisible();
  await expect(featured.first()).toContainText('Drosophila melanogaster');
  await featured.first().click();
  await expect(page).toHaveURL('/genomes/BDGP6');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Drosophila melanogaster');

  await page.getByRole('link', { name: 'GENOMEHUB' }).first().click();
  await expect(page).toHaveURL('/');
  await expect(page.locator('#featured a.fg')).toHaveCount(6);
});

test('with no peers online the page invites seeding instead of advertising zero', async ({ page }) => {
  await mockNetwork(page, { nodes: [] });
  await page.goto('/');
  await expect(page.locator('#peers-status')).toHaveText('none online yet · be the first to seed');
  await expect(page.locator('#net-invite')).toBeVisible();
  await expect(page.locator('#net-counts')).toBeHidden();
  await expect(page.locator('#network-graph svg')).toHaveAttribute('aria-label', /mirror is serving every genome/);
  await expect(page.locator('#network-graph circle.slot')).toHaveCount(6);
});

test('an unreachable registry and tracker are reported honestly', async ({ page }) => {
  await mockNetwork(page, { registryStatus: 503, nodes: 500 });
  await page.goto('/');
  const term = page.getByRole('region', { name: 'Live network' });
  await expect(term.locator('[data-bind="netStatus"]')).toHaveText('offline');
  await expect(term.locator('[data-bind="mirrorStatus"]')).toHaveText('registry unreachable');
  await expect(term.locator('#peers-status')).toHaveText('tracker unreachable');
  await expect(page.locator('#featured')).toContainText('unreachable');
  await expect(page.locator('#net-invite')).toBeHidden();
  const ticker = page.locator('#ticker');
  await expect(ticker).toHaveText('Catalog unreachable · retrying shortly');
  await expect(ticker).toHaveCSS('animation-name', 'none');
  await expect(page.locator('#net-inspect')).toHaveText('tracker and registry unreachable · retrying shortly');
});

test('the ticker pauses while hovered', async ({ page, isMobile }) => {
  test.skip(isMobile, 'hover needs a pointer');
  await mockNetwork(page);
  await page.goto('/');
  const ticker = page.locator('#ticker');
  await expect(ticker.locator('a').first()).toBeAttached();
  await expect(ticker).toHaveCSS('animation-play-state', 'running');
  await page.locator('.ticker-wrap').hover();
  await expect(ticker).toHaveCSS('animation-play-state', 'paused');
});

test('the swarm map sizes peers by what they hold and explains each node on focus', async ({ page }) => {
  await mockNetwork(page, { nodes: PEERS });
  await page.goto('/');
  await landingSettled(page);
  const peers = page.locator('#network-graph .net-node.is-peer');
  await expect(peers).toHaveCount(4);
  await expect(page.locator('#network-graph .net-node.is-offline')).toHaveCount(1);
  await expect(page.locator('[data-bind="netSummary"]')).toHaveText('4 online · 1 offline');
  await expect(peers.locator('.net-val')).toHaveText(['69%', '23%', '9%', '<1%']);
  await peers.first().focus();
  await expect(page.locator('#net-inspect')).toHaveText('Peer seeder.lab.org:8080 · online · 18,420 segments · 69% of the catalog · seen 4s ago');
  await page.keyboard.press('Tab');
  await expect(page.locator('#net-inspect')).toContainText('bright-otter.trycloudflare.com');
});

test('/ opens the genome search, but not while typing', async ({ page, isMobile }) => {
  test.skip(isMobile, 'phones have no hardware keyboard shortcut');
  await mockNetwork(page);
  await page.goto('/');
  await expect(page.getByRole('link', { name: 'Search genomes' })).toHaveAttribute('aria-keyshortcuts', '/');
  await expect(page.locator('.featured-foot .kbd-hint')).toContainText('press / to search');
  await page.keyboard.press('/');
  await expect(page).toHaveURL('/genomes');
  const search = page.getByRole('searchbox', { name: 'Search genomes' });
  await expect(search).toBeFocused();
  await page.keyboard.type('yeast/');
  await expect(search).toHaveValue('yeast/');
});

test('copy buttons confirm the copy for a moment, then reset', async ({ page, context }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write']);
  await mockNetwork(page);
  await page.clock.install();
  await page.goto('/');
  const btn = page.locator('#how').getByRole('button', { name: 'Copy genomehub download R64-1-1' });
  await btn.click();
  await expect(btn).toHaveText('copied ✓');
  await expect(btn).toHaveClass(/copied/);
  await page.clock.runFor(1600);
  await expect(btn).toHaveText('copy');
});

test('install section offers verified commands for every platform, each one copyable', async ({ page, context }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write']);
  await mockNetwork(page);
  await page.goto('/#install');
  const install = page.locator('#install');
  await expect(install).toContainText('genomehub download R64-1-1 --output yeast.fa');
  await expect(install).not.toContainText('--verify-key');

  await install.getByRole('tab', { name: 'Windows' }).click();
  await expect(install.getByRole('tab', { name: 'Windows' })).toHaveAttribute('aria-selected', 'true');
  const winCopy = install.getByRole('button', { name: /^Copy irm https:.*install\.ps1 \| iex$/ });
  await winCopy.click();
  await expect(winCopy).toHaveText('copied ✓');
  await expect(page.locator('#copy-status')).toHaveText('Copied to clipboard');
  expect(await page.evaluate(() => navigator.clipboard.readText())).toMatch(/^irm https:\/\/raw\.githubusercontent\.com\/.+\/install\.ps1 \| iex$/);

  await install.getByRole('tab', { name: 'macOS / Linux' }).click();
  await expect(install.getByText('sh', { exact: true })).toBeVisible();
  await install.getByRole('button', { name: /^Copy curl / }).click();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toMatch(/install\.sh \| sh$/);
  await expect(winCopy).toBeHidden();

  await page.locator('#how').getByRole('button', { name: 'Copy genomehub seed --tunnel' }).click();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe('genomehub seed --tunnel');
});

test('steps follow what a user actually runs', async ({ page }) => {
  await mockNetwork(page);
  await page.goto('/');
  const steps = page.locator('#how .step-title');
  await expect(steps).toHaveText(['Install', 'Download', 'Seed', 'Watch']);
  await expect(page.locator('#how .cmd-text')).toHaveText(['genomehub download R64-1-1', 'genomehub seed --tunnel']);
});

test('mobile menu opens, navigates and closes; desktop shows links inline', async ({ page, isMobile }) => {
  await mockNetwork(page);
  await page.goto('/');
  const toggle = page.getByRole('button', { name: 'Menu' });
  const howLink = page.locator('#nav-menu').getByRole('link', { name: 'How it works' });
  if (!isMobile) {
    await expect(toggle).toBeHidden();
    await expect(howLink).toBeVisible();
    return;
  }
  await expect(howLink).toBeHidden();
  await toggle.click();
  await expect(toggle).toHaveAttribute('aria-expanded', 'true');
  await expect(howLink).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(howLink).toBeHidden();
  await expect(toggle).toBeFocused();
  await toggle.click();
  await expect(page.locator('.nav-scrim')).toBeVisible();
  await expect(page.locator('html')).toHaveCSS('overflow-y', 'hidden');
  await howLink.click();
  await expect(page).toHaveURL(/#how$/);
  await expect(howLink).toBeHidden();
  await expect(page.locator('.nav-scrim')).toBeHidden();
  await expect(page.locator('html')).not.toHaveCSS('overflow-y', 'hidden');
  await expect(page.locator('#how-title')).toBeInViewport();
});

test('anchored sections land below the sticky nav', async ({ page }) => {
  await mockNetwork(page, { nodes: PEERS });
  await page.goto('/#install');
  await landingSettled(page);
  const kicker = page.locator('#install .kicker');
  await expect(async () => {
    const nav = (await page.locator('nav.nav').boundingBox())!;
    const box = (await kicker.boundingBox())!;
    expect(box.y).toBeGreaterThanOrEqual(nav.y + nav.height);
    expect(box.y).toBeLessThan(page.viewportSize()!.height / 2);
  }).toPass();
});

test('live data fills reserved space without shifting the layout', async ({ page }) => {
  await mockNetwork(page, { nodes: PEERS });
  await page.route('**/r2/registry.json', async route => {
    await new Promise(r => setTimeout(r, 400));
    await route.fallback();
  });
  await page.goto('/');
  await page.evaluate(() => {
    (window as unknown as { cls: number }).cls = 0;
    new PerformanceObserver(list => {
      for (const e of list.getEntries() as unknown as { value: number; hadRecentInput: boolean }[]) if (!e.hadRecentInput) (window as unknown as { cls: number }).cls += e.value;
    }).observe({ type: 'layout-shift', buffered: true });
  });
  await landingSettled(page);
  await page.waitForTimeout(300);
  expect(await page.evaluate(() => (window as unknown as { cls: number }).cls)).toBeLessThan(0.02);
});

test('hero terminal fits the viewport and no visible text is smaller than 11px', async ({ page }) => {
  await mockNetwork(page, { nodes: peers });
  await page.goto('/');
  await expect(page.locator('#latest a')).toHaveCount(3);
  const term = await page.locator('.term').boundingBox();
  const width = page.viewportSize()!.width;
  expect(term!.x).toBeGreaterThanOrEqual(0);
  expect(term!.x + term!.width).toBeLessThanOrEqual(width);
  const clipped = await page.locator('.term').evaluate(t => [...t.querySelectorAll<HTMLElement>('.card-val, .t-status, .card-label')].filter(e => e.scrollWidth > e.clientWidth + 1).map(e => e.textContent));
  expect(clipped).toEqual([]);
  const tiny = await page.evaluate(() =>
    [...document.querySelectorAll<HTMLElement>('main *, nav *')]
      .filter(e => [...e.childNodes].some(n => n.nodeType === Node.TEXT_NODE && n.textContent!.trim()))
      .filter(e => !e.closest('[aria-hidden="true"]') && e.getClientRects().length)
      .filter(e => parseFloat(getComputedStyle(e).fontSize) < 11)
      .map(e => `${e.className || e.tagName}: ${e.textContent!.trim().slice(0, 30)}`),
  );
  expect(tiny).toEqual([]);
});

test('reduced motion stops the ticker, caret and pulses but keeps the caret visible', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await mockNetwork(page, { nodes: PEERS });
  await page.goto('/');
  await landingSettled(page);
  for (const sel of ['#ticker', '.caret', '.t-dot']) await expect(page.locator(sel).first()).toHaveCSS('animation-name', 'none');
  await expect(page.locator('.caret')).toHaveCSS('opacity', '1');
  await expect(page.locator('html')).toHaveCSS('scroll-behavior', 'auto');
});
