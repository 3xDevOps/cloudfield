// Profile > Sign-ins > Merge across two real members who each sign in with
// GitHub: one gets a merge code, the other enters it and previews the
// merge. Choosing settings, proposing and accepting are covered by
// src/routes/members/sign-ins.test.tsx.

import type { Page } from '@playwright/test'

import { expect, test } from './fixtures'
import { join, memberID, signInAdmin } from './harness/setup'

async function openMerge(page: Page, phone = false) {
  if (phone) await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'More pages' }).click()
  await (phone ? page.getByRole('dialog', { name: 'More' }) : page.getByRole('navigation', { name: 'Cloudfield' }))
    .getByRole('button', { name: /, (Live|Reconnecting|Offline)$/ }).click()
  await page.getByRole('menuitem', { name: 'Profile' }).click()
  const signIns = page.getByRole('dialog', { name: 'Profile' }).getByRole('region', { name: 'Sign-ins' })
  await expect(signIns.getByRole('list', { name: 'Your sign-ins' })).toContainText('GitHub account')
  await signIns.getByRole('button', { name: 'Merge with another member' }).click()
  return page.getByRole('dialog', { name: 'Merge with another member' })
}

test('a merge code from one member is previewed by another', async ({ page, browser, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await signInAdmin(alice, cloudfield.server)
  const bob = await cloudfield.member('bob')
  await join(alice, bob, cloudfield.server, 'bob')
  const [aliceID, bobID] = await Promise.all([memberID(alice), memberID(bob)])

  await page.goto(alice.url)
  const minting = await openMerge(page)
  await minting.getByRole('button', { name: 'Get a merge code' }).click()
  const code = (await minting.getByRole('group', { name: 'Merge code' }).locator('code').textContent())?.trim() ?? ''
  expect(code).toMatch(/^[A-Z0-9]{4}(-[A-Z0-9]{4}){3}$/)
  await expect(minting.getByRole('timer')).toContainText(/This code expires in (10:00|9:\d\d)/)
  await expect(minting).toContainText(`cloudfield member merge ${code}`)

  const bobContext = await browser.newContext({ viewport: { width: 390, height: 844 } })
  const bobPage = await bobContext.newPage()
  try {
    await bobPage.goto(bob.url)
    const entering = await openMerge(bobPage, true)
    await entering.getByRole('tab', { name: 'I have a merge code' }).click()
    await entering.getByRole('textbox', { name: 'Merge code' }).fill(code)
    await entering.getByRole('button', { name: 'Preview' }).click()
    await expect(entering.getByRole('button', { name: 'Propose merge' })).toBeVisible()
    await expect(entering).toContainText(aliceID)
    await expect(entering).toContainText(bobID)
    await bobPage.screenshot({ path: test.info().outputPath('merge-preview-phone.png'), fullPage: true })
  } finally {
    await bobContext.close()
  }
})
