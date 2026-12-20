import type { Page } from '@playwright/test'
import { expect, test } from './fixtures'
import { join, seedWorkspace } from './harness/setup'

async function openFromPalette(page: Page, label: string) {
  await page.getByRole('button', { name: 'Search', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'Command Palette' })
  await dialog.getByRole('combobox').fill(label)
  await dialog.getByRole('option', { name: label, exact: true }).click()
}

test('keyboard focus survives a member row, the invite dialog and the workspace row buttons', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server, await aether.seedRepo('project'))
  await join(alice, await aether.member('bob'), aether.server)
  await page.goto(alice.url)

  await openFromPalette(page, 'Members')
  const devices = page.getByRole('button', { name: /^\d+ devices? of admin$/ })
  await devices.focus()
  await page.keyboard.press('Space')
  await expect(page.getByRole('list', { name: 'Your signed-in devices' })).toBeVisible()
  await expect(devices).toBeFocused()

  const invite = page.getByRole('button', { name: 'Invite member' })
  await invite.focus()
  await page.keyboard.press('Enter')
  await expect(page.getByRole('dialog', { name: 'Invite a member' })).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(invite).toBeFocused()

  await openFromPalette(page, 'Manage workspaces')
  await page.getByRole('button', { name: 'Open project' }).focus()
  await page.keyboard.press('Tab')
  const access = page.getByRole('button', { name: 'Access to project' })
  await expect(access).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(page.getByRole('dialog', { name: 'Access to project' })).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(access).toBeFocused()
  await page.keyboard.press('Tab')
  const settings = page.getByRole('button', { name: 'Settings for project' })
  await expect(settings).toBeFocused()

  await settings.click()
  const remove = page.getByRole('region', { name: 'Danger zone' }).getByRole('button', { name: 'Delete…' })
  await remove.click()
  await expect(page.getByRole('alertdialog', { name: 'Delete project?' })).toBeVisible()
  // Opened by a click, so `:focus-visible` does not match the Cancel the dialog focuses.
  const cancel = page.getByRole('alertdialog', { name: 'Delete project?' }).getByRole('button', { name: 'Cancel' })
  await expect(cancel).toBeFocused()
  expect(await cancel.evaluate((node) => getComputedStyle(node).outlineStyle)).toBe('solid')
  await page.keyboard.press('Escape')
  await expect(remove).toBeFocused()
})
