// The hold turning the Assistant off writes, against a real gateway and a
// server with `assistant-sandbox` and `assistant-wake` on: with auto-approval
// on, turning the Assistant off and on keeps it held; Settings → Assistant and
// the panel show it, and Resume these lifts it.

import { holdAutoApproval, holdServer, openAssistantSettings, resumed, settingsLine } from './assistant-hold'
import { expect, test } from './fixtures'
import { signInAdmin } from './harness/setup'

test.use({ colorScheme: 'dark', serverOptions: holdServer })

const panelLine = 'Held since you turned the Assistant off: your approval rules, grants and auto-approval ask on a card until you resume them.'

test('a hold shows in Settings and the panel, and Resume these lifts it', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await signInAdmin(alice, cloudfield.server)
  await holdAutoApproval(alice)

  await openAssistantSettings(page, alice.url)
  await page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'Assistant', exact: true }).click()
  const panel = page.getByRole('complementary', { name: 'Assistant' })
  await expect(panel.getByText(panelLine)).toBeVisible()
  const more = panel.getByRole('button', { name: /^What resumes \(\d+\)$/ })
  await expect(more).toHaveAttribute('aria-expanded', 'false')
  await more.click()
  await expect(more).toHaveAttribute('aria-expanded', 'true')

  await panel.getByRole('button', { name: 'Resume these' }).click()
  await expect(page.getByText(resumed)).toBeVisible()
  await expect(page.getByRole('button', { name: 'Resume these' })).toHaveCount(0)
  await expect(page.getByText(settingsLine)).toHaveCount(0)
  expect((await alice.api.rpc<{ resume?: unknown }>('assistant.status')).resume).toBeUndefined()
})
