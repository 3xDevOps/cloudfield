// The sign-in dialog at phone width: a full-height sheet whose terminal text
// a person can select and copy, as a device code must be. The sign-in runs
// the stand-in `claude` in a container of its own; see sign-in.ts.

import { expect } from '@playwright/test'

import { dockerReachable } from './harness/server'
import { test } from './mobile'
import { memberWithStandIn, openAgents, pasteCode, signInDialog, startAdd } from './sign-in'

test.skip(!dockerReachable(), 'a sign-in runs in a container of its own')

test.use({ colorScheme: 'dark' })

test('adds a login from a full-height sheet whose terminal text can be selected and copied', async ({ page, context, aether }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  const alice = await memberWithStandIn(aether, 'alice')
  await openAgents(page, alice)
  await startAdd(page, 'phone')
  const dialog = signInDialog(page)
  const viewport = page.viewportSize()!
  const box = (await dialog.boundingBox())!
  expect(box.y).toBeLessThanOrEqual(1)
  expect(Math.round(box.y + box.height)).toBeGreaterThanOrEqual(viewport.height - 1)

  const rows = dialog.locator('.xterm-rows')
  await expect(rows).toContainText('Paste code here if prompted')
  // The xterm screen above the text rows takes the pointer, so select by position.
  const word = (await rows.getByText(/Opening/).first().boundingBox())!
  await page.mouse.move(word.x + 1, word.y + word.height / 2)
  await page.mouse.down()
  await page.mouse.move(word.x + word.width - 1, word.y + word.height / 2, { steps: 5 })
  await page.mouse.up()
  await dialog.getByRole('button', { name: 'Terminal tools', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Copy selection' }).click()
  await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toMatch(/Opening/)

  await pasteCode(dialog, 'sub-phone')
  await expect(dialog.getByRole('heading', { name: 'Added phone' })).toBeVisible({ timeout: 60_000 })
})
