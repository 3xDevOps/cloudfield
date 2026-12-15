import { openConnections } from './assistant-connections'
import { signInAdmin } from './harness/setup'
import { expect, test } from './mobile'

for (const width of [360, 430]) {
  test(`tool schemas wrap beside the review controls at ${width}px`, async ({ page, aether }) => {
    await page.setViewportSize({ width, height: 780 })
    const admin = await aether.member('lee')
    await signInAdmin(admin, aether.server)
    const row = await openConnections(page, admin, true)
    await row.getByText('Save review').click()
    await expect(row.getByRole('heading', { name: 'find_book · Write' })).toBeVisible()
    expect(await row.locator('pre').evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true)
  })
}
