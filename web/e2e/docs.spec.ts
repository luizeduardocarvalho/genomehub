import { expect, mockNetwork, test } from './support';

test.describe('docs', () => {
  test.beforeEach(async ({ page }) => mockNetwork(page));

  test('the docs home lists every guide in order', async ({ page }) => {
    await page.goto('/docs');
    await expect(page).toHaveTitle('Docs · GenomeHub');
    await expect(page.getByRole('link', { name: 'Docs', exact: true })).toHaveAttribute('aria-current', 'page');
    const cards = page.locator('.guide-cards a');
    await expect(cards).toHaveCount(8);
    await expect(cards.first()).toContainText('Getting started');
    await expect(cards.nth(4)).toContainText('The terminal dashboard');
    await expect(cards.nth(5)).toContainText('Lab vaults');
    await expect(cards.nth(7)).toContainText('Integrate with web apps (Beta)');
  });

  test('reading a guide: outline, copy, cross-links and paging stay client-side', async ({ page, context, browserName, isMobile }) => {
    await page.goto('/docs');
    await page.evaluate(() => ((window as unknown as { __spa: boolean }).__spa = true));
    await page.locator('.guide-cards a').first().click();
    await expect(page).toHaveURL('/docs/getting-started');
    await expect(page.locator('h1')).toHaveText('Getting started');
    if (isMobile) {
      await expect(page.getByRole('link', { name: 'All guides' })).toBeVisible();
    } else {
      await expect(page.getByRole('navigation', { name: 'Guides' }).getByRole('link', { name: 'Getting started' })).toHaveAttribute('aria-current', 'page');
    }

    const outline = page.getByRole('navigation', { name: 'On this page' });
    await outline.getByRole('link', { name: 'Download it' }).click();
    await expect(page).toHaveURL(/#download-it$/);
    await expect(page.locator('#download-it')).toBeInViewport();

    if (browserName === 'chromium') await context.grantPermissions(['clipboard-read', 'clipboard-write']);
    const install = page.locator('.prose .code-block').first();
    await install.getByRole('button', { name: 'Copy to clipboard' }).click();
    await expect(install.getByRole('button')).toHaveText('copied');
    expect(await page.evaluate(() => navigator.clipboard.readText())).toContain('install.sh | sh');

    await page.locator('.prose').getByRole('link', { name: 'Download recipes' }).first().click();
    await expect(page).toHaveURL('/docs/download-recipes');
    await expect(page.locator('h1')).toHaveText('Download recipes');

    await page.getByRole('navigation', { name: 'More guides' }).getByRole('link', { name: /Next/ }).click();
    await expect(page).toHaveURL('/docs/pipelines');
    expect(await page.evaluate(() => (window as unknown as { __spa?: boolean }).__spa)).toBe(true);
  });

  test('repo files link to GitHub and wide tables scroll inside their box', async ({ page }) => {
    await page.goto('/docs/own-mirror');
    await expect(page.locator('.prose a[href="https://github.com/luizeduardocarvalho/genomehub/blob/main/docs/deploy-mirror.md"]')).toHaveCount(1);
    await page.goto('/docs/download-recipes');
    await expect(page.locator('.prose .table-wrap table').first()).toBeVisible();
  });

  test('guide screenshots load from the built site', async ({ page }) => {
    await page.goto('/docs/terminal-dashboard');
    const figures = page.locator('.prose figure img');
    await expect(figures).toHaveCount(6);
    for (const img of await figures.all()) {
      await img.scrollIntoViewIfNeeded();
      await expect.poll(() => img.evaluate((el: HTMLImageElement) => el.complete && el.naturalWidth)).toBeGreaterThan(1000);
    }
    await expect(page.locator('.prose figcaption').first()).toContainText('Overview');
  });

  test('a deep link to a section opens at that section', async ({ page }) => {
    await page.goto('/docs/seeding#watch-it');
    await expect(page.locator('#watch-it')).toBeInViewport();
  });

  test('an unknown guide says so', async ({ page }) => {
    await page.goto('/docs/nope');
    await expect(page.getByText('There is no guide here.')).toBeVisible();
    await page.getByRole('link', { name: 'all guides' }).click();
    await expect(page).toHaveURL('/docs');
  });
});

test('the landing page links to the docs and the vaults guide', async ({ page, isMobile }) => {
  await mockNetwork(page);
  await page.goto('/');
  if (isMobile) await page.getByRole('button', { name: 'Menu' }).click();
  await expect(page.locator('.nav').getByRole('link', { name: 'Docs' })).toHaveAttribute('href', '/docs');
  await expect(page.locator('.nav').getByRole('link', { name: 'Docs' })).toBeVisible();
  if (isMobile) await page.keyboard.press('Escape');
  await page.getByRole('link', { name: 'Lab vaults guide', exact: true }).click();
  await expect(page).toHaveURL('/docs/lab-vaults');
  await expect(page.locator('h1')).toHaveText('Lab vaults');
});
