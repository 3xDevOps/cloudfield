// The launch sheet's Add a login… at phone width: the sign-in dialog opens as
// a full-height sheet over it and returns to it with the new login picked.
// The sign-in runs the stand-in `claude`; see sign-in.ts.

import { expect } from '@playwright/test'

import { dockerReachable } from './harness/server'
import { seedWorkspace } from './harness/setup'
import { test } from './mobile'
import { expectLink, memberWithStandIn, pasteCode, signInDialog } from './sign-in'

test.skip(!dockerReachable(), 'a sign-in runs in a container of its own')

test.use({ colorScheme: 'dark' })

test('Add a login… in the launch sheet adds one and comes back with it picked', async ({ page, aether }) => {
  const alice = await memberWithStandIn(aether, 'alice')
  await seedWorkspace(alice, aether.server.addr, await aether.seedRepo('project'))
  await page.goto(alice.url)
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'New session' }).tap()
  const sheet = page.getByRole('dialog', { name: 'New session' })
  const picker = sheet.getByRole('combobox', { name: 'Login' })
  await expect(picker).toHaveText('Automatic', { timeout: 60_000 })
  await picker.tap()
  await page.getByRole('option', { name: 'Add a login…' }).tap()

  // While it is open, the sign-in dialog is the only dialog the page exposes.
  const dialog = signInDialog(page)
  await expect(dialog).toHaveAccessibleName('Add a Claude Code login')
  const viewport = page.viewportSize()!
  await expect.poll(async () => (await dialog.boundingBox())?.y ?? Infinity).toBeLessThanOrEqual(1)
  expect(Math.round((await dialog.boundingBox())!.height)).toBeGreaterThanOrEqual(viewport.height - 1)
  await dialog.getByRole('textbox', { name: 'Name' }).fill('phone')
  await dialog.getByRole('button', { name: 'Start sign-in' }).tap()
  await expectLink(dialog)
  await pasteCode(dialog, 'sub-phone')
  await expect(dialog.getByRole('heading', { name: 'Added phone' })).toBeVisible({ timeout: 60_000 })
  await dialog.getByRole('button', { name: 'Done' }).tap()
  await expect(page.getByRole('heading', { name: 'Added phone' })).toBeHidden()

  await expect(sheet).toBeVisible()
  await expect(sheet.getByRole('combobox', { name: 'Login' })).toHaveText('phone')
})
