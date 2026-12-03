import { expect, mockNetwork, test } from './support';

test.beforeEach(async ({ page }) => mockNetwork(page));

test('landing shows live stats and links into the portal', async ({ page }) => {
  await page.goto('/');
  await expect(page).toHaveTitle('GenomeHub · Genomic reference data for everyone');
  await expect(page.locator('.nav .ver')).toHaveText(/^v\d+\.\d+\.\d+|^dev$/);
  await expect(page.locator('.stats-strip [data-bind="assemblyCount"]')).toHaveText('53');
  await expect(page.locator('.stats-strip [data-bind="dataAvail"]')).toHaveText('5.29 Gb');

  const featured = page.locator('#featured a.fg');
  await expect(featured).toHaveCount(6);
  await expect(featured.first()).toContainText('Drosophila melanogaster');
  await featured.first().click();
  await expect(page).toHaveURL('/genomes/BDGP6');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Drosophila melanogaster');

  // Portal brand link goes back to the landing page (a full page load).
  await page.getByRole('link', { name: 'GENOMEHUB' }).first().click();
  await expect(page).toHaveURL('/');
  await expect(page.locator('#featured a.fg')).toHaveCount(6);
});

test('install section uses the short, verified default command', async ({ page }) => {
  await page.goto('/#install');
  await expect(page.locator('#install')).toContainText('genomehub download Phypa_V3 --output ppatens.fa');
  await expect(page.locator('#install')).not.toContainText('--verify-key');
});
