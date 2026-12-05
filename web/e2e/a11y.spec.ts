import AxeBuilder from '@axe-core/playwright';
import { LANDING_STATES, expect, landingSettled, mockNetwork, test } from './support';

for (const [state, mocks] of Object.entries(LANDING_STATES)) {
  test(`landing has no axe violations (${state})`, async ({ page, isMobile }) => {
    test.slow();
    await mockNetwork(page, mocks);
    await page.goto('/');
    await landingSettled(page);
    const scan = async () => (await new AxeBuilder({ page }).analyze()).violations.map(v => `${v.id}: ${v.nodes.map(n => n.target.join(' ')).join(', ')}`);
    expect(await scan()).toEqual([]);
    if (isMobile) {
      await page.getByRole('button', { name: 'Menu' }).click();
      await expect(page.locator('#nav-menu')).toBeVisible();
      expect(await scan()).toEqual([]);
    }
  });
}
