// assistant-hold.spec.ts on a phone: Settings → Assistant shows the hold with
// a full-width Resume these, and resuming lifts it.

import { holdAutoApproval, holdServer, openAssistantSettings, resumed, settingsLine } from './assistant-hold'
import { signInAdmin } from './harness/setup'
import { expect, test } from './mobile'

test.use({ colorScheme: 'dark', serverOptions: holdServer })

test('a hold shows in Settings on a phone, and Resume these lifts it', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await signInAdmin(alice, cloudfield.server)
  await holdAutoApproval(alice)

  await openAssistantSettings(page, alice.url)
  const resume = page.getByRole('button', { name: 'Resume these' })
  const box = (await resume.boundingBox())!
  expect(box.height).toBeGreaterThanOrEqual(44)
  expect(await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth)).toBe(false)

  await resume.click()
  await expect(page.getByText(resumed)).toBeVisible()
  await expect(page.getByText(settingsLine)).toHaveCount(0)
  expect((await alice.api.rpc<{ resume?: unknown }>('assistant.status')).resume).toBeUndefined()
})
