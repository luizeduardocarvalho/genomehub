import { LANDING_STATES, expect, landingSettled, mockNetwork, test } from './support';

for (const [state, mocks] of Object.entries(LANDING_STATES)) {
  test(`landing looks right (${state})`, async ({ page }) => {
    test.slow();
    await page.clock.setFixedTime(new Date('2026-12-01T10:00:00Z'));
    await mockNetwork(page, mocks);
    await page.goto('/');
    await landingSettled(page);
    await expect(page).toHaveScreenshot(`landing-${state}.png`, {
      fullPage: true,
      timeout: 20_000,
      animations: 'disabled',
      caret: 'hide',
      mask: [page.locator('[data-bind="synced"], [data-bind="version"]')],
    });
  });
}
