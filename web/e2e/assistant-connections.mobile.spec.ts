import { openConnections } from './assistant-connections'
import { signInAdmin } from './harness/setup'
import { expect, test } from './mobile'

for (const width of [360, 430]) {
  test(`tool schemas wrap beside the review controls at ${width}px`, async ({ page, cloudfield }) => {
    await page.setViewportSize({ width, height: 780 })
    const admin = await cloudfield.member('lee')
    await signInAdmin(admin, cloudfield.server)
    const row = await openConnections(page, admin, true)
    await row.getByText('Save review').click()
    await expect(row.getByRole('heading', { name: 'find_book Write' })).toBeVisible()
    expect(await row.locator('pre').evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true)
  })
}
