// A session the server ended, listed in Needs you until it is opened,
// against a real server and gateway; e2e/ended-session.ts plants it.

import { expect, test } from './fixtures'
import { endedReason, plantEnded } from './ended-session'

test('a session the server ended asks to be opened, shows its unmerged work, and clears once opened', async ({ page, aether }) => {
  const { url } = await plantEnded(page, aether)
  await page.goto(`${url}&page=needs-you`)

  const card = page.getByRole('list', { name: 'Needs you' }).getByRole('listitem').filter({ hasText: 'Add retry to the nightly export job' })
  await expect(card).toContainText(endedReason)
  const sidebar = page.getByRole('button', { name: /^Interrupted · Add retry to the nightly export job · Ended by a server restart with unmerged work on cloudfield\/run-ended-1/ })
  await expect(sidebar).toBeVisible()

  await card.getByRole('button', { name: 'Open' }).click()
  const box = page.getByRole('region', { name: 'Finish' })
  const row = box.getByRole('button', { name: /^Interrupted / })
  await expect(row).toContainText('PR #412 open')
  await row.click()
  await expect(box.getByRole('link', { name: 'acme/shop#412' })).toBeVisible()
  await expect(box).toContainText('Commits on cloudfield/run-ended-1 are not merged into main')
  await expect(box.getByRole('button', { name: 'Archive' })).toBeEnabled()
  await expect(box.getByRole('button', { name: 'Pull branch' })).toBeEnabled()
  await expect(box).not.toContainText('refuses')

  await expect(sidebar).toHaveCount(0)
  await page.goBack()
  await expect(page.getByText('Nothing needs you')).toBeVisible()
})
