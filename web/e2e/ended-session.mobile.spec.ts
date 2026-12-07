// A session the server ended on a phone, against a real server and gateway;
// e2e/ended-session.ts plants it. The phone counts and lists what the
// server's attention.list says, so the count clears when opening the
// session makes the list read again.

import { endedReason, plantEnded } from './ended-session'
import { expect, test } from './mobile'

test('a session the server ended is counted and listed on a phone until opened', async ({ page, aether }) => {
  const { url, planted } = await plantEnded(page, aether, false)
  await page.goto(url)
  const tabs = page.getByRole('navigation', { name: 'Main navigation' })
  await expect(tabs.getByRole('button', { name: 'Needs you, 1' })).toBeVisible()

  await tabs.getByRole('button', { name: 'Sessions' }).tap()
  const row = page.getByRole('main').getByRole('button', { name: /^Interrupted · Add retry to the nightly export job · Ended by a server restart with unmerged work/ })
  await expect(row).toBeVisible()

  await tabs.getByRole('button', { name: /^Needs you/ }).tap()
  const card = page.getByRole('list', { name: 'Needs you' }).getByRole('listitem').filter({ hasText: endedReason })
  await card.getByRole('button', { name: 'Open' }).tap()
  await expect(page.getByRole('region', { name: 'Finish' })).toContainText('Interrupted')
  await expect.poll(() => planted.readsAfterSeen).toBeGreaterThan(0)

  await page.goBack()
  await expect(tabs.getByRole('button', { name: 'Needs you', exact: true })).toBeVisible()
  await expect(page.getByText('Nothing needs you')).toBeVisible()
})
