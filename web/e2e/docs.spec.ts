import { expect, mockNetwork, test } from './support';

test.describe('docs', () => {
  test.beforeEach(async ({ page }) => mockNetwork(page));

  test('the docs home lists every guide in order', async ({ page }) => {
    await page.goto('/docs');
    await expect(page).toHaveTitle('Docs · GenomeHub');
    await expect(page.getByRole('link', { name: 'Docs', exact: true })).toHaveAttribute('aria-current', 'page');
    const cards = page.locator('.guide-cards a');
    await expect(cards).toHaveCount(6);
    await expect(cards.first()).toContainText('Getting started');
    await expect(cards.nth(4)).toContainText('Lab vaults');
  });

  test('reading a guide: outline, copy, cross-links and paging stay client-side', async ({ page, context, browserName, isMobile }) => {
    await page.goto('/docs');
    await page.evaluate(() => ((window as unknown as { __spa: boolean }).__spa = true));
    await page.locator('.guide-cards a').first().click();
    await expect(page).toHaveURL('/docs/getting-started');
    await expect(page.locator('h1')).toHaveText('Getting started');
    if (isMobile) {
      // Phones get "All guides" plus the pager instead of the full list.
      await expect(page.getByRole('link', { name: 'All guides' })).toBeVisible();
    } else {
      await expect(page.getByRole('navigation', { name: 'Guides' }).getByRole('link', { name: 'Getting started' })).toHaveAttribute('aria-current', 'page');
    }

    // Outline links jump to their sections.
    const outline = page.getByRole('navigation', { name: 'On this page' });
    await outline.getByRole('link', { name: 'Download it' }).click();
    await expect(page).toHaveURL(/#download-it$/);
    await expect(page.locator('#download-it')).toBeInViewport();

    // Every command block has a working copy button.
    if (browserName === 'chromium') await context.grantPermissions(['clipboard-read', 'clipboard-write']);
    const install = page.locator('.prose .code-block').first();
    await install.getByRole('button', { name: 'Copy to clipboard' }).click();
    await expect(install.getByRole('button')).toHaveText('copied');
    expect(await page.evaluate(() => navigator.clipboard.readText())).toContain('install.sh | sh');

    // A link to another guide, written as a .md path in the source.
    await page.locator('.prose').getByRole('link', { name: 'Download recipes' }).first().click();
    await expect(page).toHaveURL('/docs/download-recipes');
    await expect(page.locator('h1')).toHaveText('Download recipes');

    // Pager.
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
  if (!isMobile) await expect(page.locator('.nav').getByRole('link', { name: 'Docs' })).toHaveAttribute('href', '/docs');
  await page.getByRole('link', { name: 'Lab vaults guide →' }).click();
  await expect(page).toHaveURL('/docs/lab-vaults');
  await expect(page.locator('h1')).toHaveText('Lab vaults');
});
