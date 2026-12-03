import { expect, mockNetwork, test } from './support';

test.describe('catalog', () => {
  test.beforeEach(async ({ page }) => mockNetwork(page));

  test('lists every genome with honest signing stats', async ({ page }) => {
    await page.goto('/genomes');
    await expect(page).toHaveTitle('Genomes · GenomeHub');
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Reference genomes');
    await expect(page.locator('.page-sub')).toContainText('53 assemblies');
    await expect(page.locator('.page-sub')).toContainText('51 with a published signature');
    await expect(page.locator('.glist li')).toHaveCount(50);
    await page.getByRole('button', { name: /Show 3 more/ }).click();
    await expect(page.locator('.glist li')).toHaveCount(53);
  });

  test('search matches organism, accession and lineage, and lives in the URL', async ({ page }) => {
    await page.goto('/genomes');
    const search = page.getByRole('searchbox', { name: 'Search genomes' });
    await search.fill('GCF_000011425');
    await expect(page.locator('.glist li')).toHaveCount(1);
    await expect(page.locator('.glist li')).toContainText('Aspergillus nidulans');
    await expect(page).toHaveURL(/\?q=GCF_000011425$/);

    await search.fill('coronaviridae');
    await expect(page.locator('.glist li')).toHaveCount(1);
    await expect(page.locator('.glist li')).toContainText('SARS-CoV-2');

    await search.fill('no such organism');
    await expect(page.getByText('No genomes match these filters.')).toBeVisible();
    await page.getByRole('button', { name: 'clear filters' }).click();
    await expect(search).toHaveValue('');
    await expect(page.locator('.glist li')).toHaveCount(50);
  });

  test('"/" focuses search', async ({ page, isMobile }) => {
    test.skip(isMobile, 'keyboard shortcut');
    await page.goto('/genomes');
    await page.locator('.glist li').first().waitFor();
    await page.keyboard.press('/');
    await expect(page.getByRole('searchbox', { name: 'Search genomes' })).toBeFocused();
  });

  test('taxon chips drill from domain to kingdom and survive reload', async ({ page }) => {
    await page.goto('/genomes');
    const taxon = page.getByRole('group', { name: 'Filter by taxon' });
    await taxon.getByRole('button', { name: /^Viruses/ }).click();
    await expect(page).toHaveURL(/group=Viruses/);
    await expect(page.locator('.result-meta')).toContainText('10 of 53');

    await taxon.getByRole('button', { name: /^Eukaryota/ }).click();
    await page.getByRole('group', { name: 'Filter within Eukaryota' }).getByRole('button', { name: /^Fungi/ }).click();
    await expect(page.locator('.result-meta')).toContainText('9 of 53');
    await expect(taxon.getByRole('button', { name: /^Eukaryota/ })).toHaveAttribute('aria-pressed', 'true');

    await page.reload();
    await expect(page.locator('.result-meta')).toContainText('9 of 53');
    await page.goBack();
    await expect(page.locator('.result-meta')).toContainText('31 of 53');
  });

  test('a chip clicked right after typing keeps both the text and the chip', async ({ page }) => {
    await page.goto('/genomes');
    await page.locator('.glist li').first().waitFor();
    await page.getByRole('searchbox', { name: 'Search genomes' }).fill('aspergillus');
    await page.getByRole('group', { name: 'Filter by level' }).getByRole('button', { name: /^Chromosome/ }).click();
    await page.waitForTimeout(400); // past the search debounce
    await expect(page).toHaveURL(/q=aspergillus/);
    await expect(page).toHaveURL(/level=Chromosome/);
    await expect(page.locator('.glist li')).toHaveCount(2);
  });

  test('level filter and size sort', async ({ page }) => {
    await page.goto('/genomes?level=Scaffold&sort=size');
    await expect(page.locator('.glist li')).toHaveCount(5);
    const sizes = await page.locator('.g-size').allTextContents();
    expect(sizes[0]).toBe('922 Mb');
  });

  test('registry failure offers a retry', async ({ page }) => {
    await page.unrouteAll();
    await mockNetwork(page, { registryStatus: 503 });
    await page.goto('/genomes');
    await expect(page.getByRole('alert')).toContainText('The catalog could not be loaded.');
    await page.unrouteAll();
    await mockNetwork(page);
    await page.getByRole('button', { name: /Retry/ }).click();
    await expect(page.locator('.glist li')).toHaveCount(50);
  });
});

test.describe('genome page', () => {
  test.beforeEach(async ({ page }) => mockNetwork(page));

  test('navigates from the catalog and shows metadata and lineage', async ({ page }) => {
    await page.goto('/genomes?q=aspergillus%20nidulans');
    await page.getByRole('link', { name: /Aspergillus nidulans/ }).click();
    await expect(page).toHaveURL('/genomes/ASM1142v1');
    await expect(page).toHaveTitle('Aspergillus nidulans FGSC A4 (ASM1142v1) · GenomeHub');
    await expect(page.locator('.badges')).toContainText('✓ signed');
    await expect(page.getByRole('link', { name: 'GCF_000011425.1 ↗' })).toHaveAttribute('href', 'https://www.ncbi.nlm.nih.gov/datasets/genome/GCF_000011425.1/');
    const lineage = page.getByRole('list', { name: 'Taxonomic lineage' });
    await expect(lineage.getByRole('listitem')).toHaveCount(8);
    // Links with a query string must stay client-side (no reload, registry reused).
    await page.evaluate(() => ((window as unknown as { __spa: boolean }).__spa = true));
    await lineage.getByRole('link', { name: 'Aspergillaceae' }).click();
    expect(await page.evaluate(() => (window as unknown as { __spa?: boolean }).__spa)).toBe(true);
    await expect(page).toHaveURL('/genomes?group=Aspergillaceae');
    await expect(page.locator('.glist li')).toHaveCount(2);
  });

  test('command builder: whole genome, sequences, regions, formats', async ({ page, context, browserName }) => {
    if (browserName === 'chromium') await context.grantPermissions(['clipboard-read', 'clipboard-write']);
    await page.goto('/genomes/ASM1142v1');
    const cmd = page.locator('.cmd-out .cmdline code');
    await expect(cmd).toHaveText('$ genomehub download ASM1142v1');
    await expect(page.locator('.cmd-note')).toContainText('Writes ASM1142v1.fa');

    await page.getByRole('button', { name: 'copy' }).first().click();
    await expect(page.getByRole('button', { name: 'copied ✓' })).toBeVisible();
    expect(await page.evaluate(() => navigator.clipboard.readText())).toBe('genomehub download ASM1142v1');

    // Pick two sequences from the table.
    await page.locator('.segmented label', { hasText: 'Sequences' }).click();
    await expect(page.locator('.problems')).toContainText('Select at least one sequence');
    await expect(page.getByRole('button', { name: 'copy' }).first()).toBeDisabled();
    await page.getByRole('checkbox', { name: 'Select NC_066257.1' }).check();
    await page.getByRole('checkbox', { name: 'Select NC_066259.1' }).check();
    await expect(cmd).toHaveText('$ genomehub download ASM1142v1 --chrom NC_066257.1,NC_066259.1 --output ASM1142v1.subset.fa');

    // BGZF + index.
    await page.locator('.segmented label', { hasText: 'BGZF' }).click();
    await page.getByRole('checkbox', { name: /\.fai index/ }).check();
    await expect(cmd).toHaveText('$ genomehub download ASM1142v1 --chrom NC_066257.1,NC_066259.1 --output ASM1142v1.subset.fa.bgz --fai');

    // gzip cannot be indexed: the builder says why and refuses to copy.
    await page.locator('.segmented label', { hasText: 'gzip' }).click();
    await expect(page.locator('.problems')).toContainText('cannot index plain gzip');
    await expect(page.getByRole('button', { name: 'copy' }).first()).toBeDisabled();
    await page.getByRole('checkbox', { name: /\.fai index/ }).uncheck();

    // Regions are validated against real sequence names and lengths.
    await page.locator('.segmented label', { hasText: 'Regions' }).click();
    const regions = page.getByRole('textbox', { name: /One region per line/ });
    await regions.fill('NC_066257.1:1-1,000\nchrX:5-10');
    await expect(page.locator('.problems')).toContainText('"chrX" is not a sequence in this assembly');
    await regions.fill('NC_066257.1:1-1,000');
    await expect(page.locator('.ok-hint')).toHaveText('✓ 1 region valid');
    await expect(cmd).toHaveText('$ genomehub download ASM1142v1 --region NC_066257.1:1-1,000 --output ASM1142v1.subset.fa.gz');
  });

  test('names the minimum CLI version when the mirror publishes one', async ({ page }) => {
    await page.goto('/genomes/ASM1142v1');
    await expect(page.getByRole('button', { name: /copy/i }).first()).toBeVisible();
    await expect(page.getByTestId('cli-requirement')).toHaveCount(0);

    await mockNetwork(page, { clientCompat: { min_version: '0.6.1', message: 'The signing key was rotated; older releases cannot verify downloads.' } });
    await page.reload();
    const req = page.getByTestId('cli-requirement');
    await expect(req).toContainText('Needs genomehub v0.6.1 or newer. The signing key was rotated; older releases cannot verify downloads.');
    await expect(req).toContainText('genomehub update');
  });

  test('sequence table filters', async ({ page }) => {
    await page.goto('/genomes/ASM1142v1');
    await expect(page.locator('.seqs tbody tr')).toHaveCount(8);
  });

  test('unsigned genomes explain the failure and gate --no-verify behind consent', async ({ page }) => {
    await page.goto('/genomes/ASM294v2');
    await expect(page.locator('.badges')).toContainText('unsigned');
    await expect(page.getByRole('note')).toContainText('This manifest is not signed yet.');
    await expect(page.locator('.cmd-note.warn')).toHaveText('This command will fail until the manifest is signed.');
    const cmd = page.locator('.cmd-out .cmdline code');
    await expect(cmd).not.toContainText('--no-verify');
    await page.getByRole('checkbox', { name: /without signature verification/ }).check();
    await expect(cmd).toHaveText('$ genomehub download ASM294v2 --no-verify');
    // No taxonomy for this one: those facts are omitted, not dashed.
    await expect(page.locator('.facts')).not.toContainText('Accession');
    await expect(page.getByRole('list', { name: 'Taxonomic lineage' })).toHaveCount(0);
  });

  test('a failing summary fetch is shown as an error with retry, not as missing', async ({ page }) => {
    let fail = true;
    await page.route('**/r2/genomes/ASM1142v1/summary.json', route => (fail ? route.fulfill({ status: 503, body: 'busy' }) : route.fallback()));
    await page.goto('/genomes/ASM1142v1');
    await expect(page.getByRole('alert')).toContainText('The sequence list could not be loaded.');
    await expect(page.getByText('has not published a sequence list')).toHaveCount(0);
    fail = false;
    await page.getByRole('button', { name: /Retry/ }).click();
    await expect(page.locator('.seqs tbody tr')).toHaveCount(8);
  });

  test('a genome without a published summary still works', async ({ page }) => {
    await page.goto('/genomes/TGA4'); // in the registry, no summary fixture
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Toxoplasma gondii ME49');
    await expect(page.getByText('has not published a sequence list')).toBeVisible();
    await page.locator('.segmented label', { hasText: 'Sequences' }).click();
    await page.getByRole('textbox', { name: /Sequence names/ }).fill('chrIa, chrIb');
    await expect(page.locator('.cmd-out .cmdline code')).toHaveText('$ genomehub download TGA4 --chrom chrIa,chrIb --output TGA4.subset.fa');
  });

  test('unknown genome and unknown route', async ({ page }) => {
    await page.goto('/genomes/NoSuchGenome');
    await expect(page.getByText('No genome named “NoSuchGenome” is in the catalog.')).toBeVisible();
    await page.goto('/network/extra');
    await expect(page.getByText('This page does not exist.')).toBeVisible();
  });
});

test.describe('network', () => {
  test('empty swarm (tracker answers null) invites seeding', async ({ page }) => {
    await mockNetwork(page, { nodes: null });
    await page.goto('/network');
    await expect(page.locator('.stat-tile').filter({ hasText: 'Tracker' })).toContainText('online');
    await expect(page.getByText('No peers are announcing right now.')).toBeVisible();
    await expect(page.locator('.state .cmdline code')).toHaveText('$ genomehub seed --tunnel');
    await expect(page.locator('.page-sub')).toContainText('last checked');
  });

  test('lists peers online first and expands a peer into its live status', async ({ page }) => {
    await mockNetwork(page, {
      nodes: [
        { node_id: 'offline-node-0001', address: 'https://old.example.org', kind: 'seed', held: 9000, age_seconds: 7200, online: false },
        { node_id: 'lab-node-a1b2c3d4e5', address: 'https://lab.example.org:7741', kind: 'seed', held: 1200, age_seconds: 4, online: true },
      ],
    });
    await page.route('https://lab.example.org:7741/status', route =>
      route.fulfill({
        contentType: 'application/json',
        body: JSON.stringify({
          uptime_seconds: 93784, segments_held: 1200, requests: 50, bytes_served: 5368709120, req_per_sec: 2, bytes_per_sec: 1572864,
          seeding: [{ assembly: 'ASM1142v1', organism: 'Aspergillus nidulans', have: 17, total: 34, kind: 'manifest' }],
        }),
      }),
    );
    await page.goto('/network');
    const rows = page.locator('.node');
    await expect(rows).toHaveCount(2);
    await expect(rows.first()).toContainText('lab-node-a1b');
    await expect(rows.last()).toHaveClass(/is-offline/);
    await expect(page.locator('.stat-tile').filter({ hasText: 'Segments announced' })).toContainText('1,200');

    await rows.first().getByRole('button').click();
    await expect(rows.first().getByRole('button')).toHaveAttribute('aria-expanded', 'true');
    const detail = rows.first().locator('.node-detail');
    await expect(detail).toContainText('1d 2h');
    await expect(detail).toContainText('1.5 MiB/s');
    await expect(detail).toContainText('5.0 GiB');
    await expect(detail.getByRole('link', { name: 'ASM1142v1' })).toHaveAttribute('href', '/genomes/ASM1142v1');
    await expect(detail).toContainText('50%');
  });

  test('tracker outage', async ({ page }) => {
    await mockNetwork(page, { nodes: 502 });
    await page.goto('/network');
    await expect(page.getByRole('alert')).toContainText('The tracker is unreachable.');
  });
});
