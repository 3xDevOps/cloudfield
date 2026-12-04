// The sign-in dialog opened from outside the Agents page: the launch dialog's
// Add a login…, which returns with the new login picked, and the signed-out
// band's Sign in again, which opens the dialog in place and never resizes its
// terminal. The sign-ins run the stand-in `claude`; see sign-in.ts.

import { mkdirSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import type { Locator, Page } from '@playwright/test'

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'
import { expectLink, memberWithStandIn, pasteCode, signInDialog } from './sign-in'

test.skip(!dockerReachable(), 'a sign-in runs in a container of its own')

test.use({ viewport: { width: 1440, height: 900 }, colorScheme: 'dark' })

test('Add a login… in the launch dialog adds one and comes back with it picked', async ({ page, aether }) => {
  const alice = await memberWithStandIn(aether, 'alice')
  await seedWorkspace(alice, aether.server.addr, await aether.seedRepo('project'))
  await page.goto(alice.url)
  await page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'New session' }).click()
  const launch = page.getByRole('dialog', { name: 'New session' })
  const picker = launch.getByRole('combobox', { name: 'Login' })
  await expect(picker).toHaveText('Automatic', { timeout: 60_000 })
  await picker.click()
  await page.getByRole('option', { name: 'Add a login…' }).click()

  // While it is open, the sign-in dialog is the only dialog the page exposes.
  const dialog = signInDialog(page)
  await expect(dialog).toHaveAccessibleName('Add a Claude Code login')
  await dialog.getByRole('textbox', { name: 'Name' }).fill('team')
  await dialog.getByRole('button', { name: 'Start sign-in' }).click()
  await expectLink(dialog)
  await pasteCode(dialog, 'sub-team')
  await expect(dialog.getByRole('heading', { name: 'Added team' })).toBeVisible({ timeout: 60_000 })
  await dialog.getByRole('button', { name: 'Done' }).click()
  await expect(page.getByRole('heading', { name: 'Added team' })).toBeHidden()

  await expect(launch.getByRole('combobox', { name: 'Login' })).toHaveText('team')
  await expect(launch.getByRole('radio', { name: /^Claude Code/ })).toContainText('Ready')
  await expect(launch.getByText('The session starts on this login, and moves to the first other automatic login in your order with usage left when it runs out.')).toBeVisible()
})

function credential(accessToken: string): string {
  const expiresAt = Date.now() + 365 * 24 * 60 * 60 * 1000
  return JSON.stringify({ claudeAiOauth: { accessToken, refreshToken: 'fixture-refresh', expiresAt, scopes: ['user:inference'] } }) + '\n'
}

/** The terminal's grid: its row count and the drawn screen's size, which changes with its columns. */
async function grid(terminal: Locator) {
  return terminal.evaluate((element) => {
    const screen = element.querySelector('.xterm-screen')!.getBoundingClientRect()
    return { rows: element.querySelector('.xterm-rows')!.children.length, width: screen.width, height: screen.height }
  })
}

/** The grid once it has held still for a second; a sign-in terminal grows with what it prints. */
async function settled(page: Page, terminal: Locator) {
  let last = await grid(terminal)
  await expect.poll(async () => {
    await page.waitForTimeout(1000)
    const now = await grid(terminal)
    const same = JSON.stringify(now) === JSON.stringify(last)
    last = now
    return same
  }).toBe(true)
  return last
}

test("the signed-out band's Sign in again opens the dialog in place, and the band coming and going never resizes its terminal", async ({ page, aether }) => {
  const alice = await memberWithStandIn(aether, 'alice')
  const login = path.join(aether.server.memberHome(await memberID(alice)), '.claude', '.credentials.json')
  mkdirSync(path.dirname(login), { recursive: true })
  writeFileSync(login, credential(''), { mode: 0o600 })
  const recheck = () => page.evaluate(() => window.dispatchEvent(new Event('focus')))

  await page.goto(alice.url)
  // By selector, not role: an open dialog hides the rest of the page from the accessibility tree.
  const band = page.locator('[role="alert"]:has(button[aria-label="Dismiss notification"])')
  await expect(band).toContainText('Claude Code is signed out', { timeout: 60_000 })
  await band.getByRole('button', { name: 'Sign in to Claude Code again' }).click()
  const dialog = page.getByRole('dialog', { name: 'Sign in to Claude Code again' })
  await expect(dialog.getByRole('radio', { name: 'Claude subscription' })).toBeChecked()
  await dialog.getByRole('button', { name: 'Start sign-in' }).click()
  await expectLink(dialog)
  expect(new URL(page.url()).searchParams.get('page')).not.toBe('agents')
  const terminal = dialog.locator('.xterm')
  const before = await settled(page, terminal)

  writeFileSync(login, credential('fixture-access'), { mode: 0o600 })
  await recheck()
  await expect(band).toHaveCount(0)
  expect(await settled(page, terminal)).toEqual(before)

  writeFileSync(login, credential(''), { mode: 0o600 })
  await recheck()
  await expect(band).toContainText('Claude Code is signed out')
  expect(await settled(page, terminal)).toEqual(before)

  await dialog.getByRole('button', { name: 'Cancel sign-in' }).click()
  await expect(dialog).toBeHidden({ timeout: 60_000 })
})
