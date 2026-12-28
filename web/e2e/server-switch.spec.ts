// A person with two saved servers moves between them from the profile
// menu, and from the full-window page when the one they are on stops.

import { execFileSync } from 'node:child_process'
import { rmSync } from 'node:fs'

import type { Page } from '@playwright/test'

import { expect, test } from './fixtures'
import { scratchDir } from './harness/paths'
import { startServer } from './harness/server'
import { seedWorkspace, signInAdmin } from './harness/setup'

test('a stopped server does not lock a person out of their other saved server', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const labDir = scratchDir()
  const lab = await startServer(labDir)
  try {
    await signInAdmin(alice, cloudfield.server, 'home')
    await signInAdmin(alice, lab, 'lab')
    const active = async () => (await alice.api.local<{ active?: string }>('link.status')).active ?? ''
    // The button names the server once the page knows its saved servers, which the menu needs.
    const profileOn = (on: Page, server: string) =>
      on.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: new RegExp(`^admin, server ${server}, `) })

    await page.goto(alice.url)
    await profileOn(page, 'lab').click()
    await expect(page.getByRole('menuitemradio', { name: /^lab/ })).toBeChecked()
    // The page reloads onto the server it switched to.
    await Promise.all([page.waitForEvent('load'), page.getByRole('menuitemradio', { name: /^home/ }).click()])
    expect(await active()).toBe('home')
    await profileOn(page, 'home').click()
    await expect(page.getByRole('menuitemradio', { name: /^home/ })).toBeChecked()
    await page.keyboard.press('Escape')

    await cloudfield.server.stop()
    // The suite runs no relay, so the fallback past the stopped server is
    // refused as signed out, an access refusal that drops the painted page:
    // the full-window page keeps the other saved server one click away.
    await page.reload()
    await expect(page.getByText(/^server unreachable: /).first()).toBeVisible()
    await Promise.all([
      page.waitForEvent('load'),
      page.getByRole('list', { name: 'Other saved servers' }).getByRole('button', { name: 'Switch to lab' }).click(),
    ])
    expect(await active()).toBe('lab')
    await profileOn(page, 'lab').click()
    await expect(page.getByRole('menuitemradio', { name: /^lab/ })).toBeChecked()
  } finally {
    await lab.stop()
    rmSync(labDir, { recursive: true, force: true })
  }
})

test('a person whose only server stopped opens the sign-in screen from the error page, and a second link keeps the first', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const labDir = scratchDir()
  const lab = await startServer(labDir)
  try {
    await signInAdmin(alice, cloudfield.server, 'home')
    await cloudfield.server.stop()

    await page.goto(alice.url)
    await page.getByRole('button', { name: 'Link another server' }).click()
    await expect(page.getByRole('heading', { level: 1, name: 'Sign in to Cloudfield' })).toBeVisible()
    await page.getByRole('button', { name: 'Back' }).click()
    await expect(page.getByRole('button', { name: 'Link another server' })).toBeVisible()

    // Finishing the sign-in needs a relay the suite does not run; the
    // gateway links the second server as a sign-in would leave it.
    await signInAdmin(alice, lab, 'lab')
    await page.goto(alice.url)

    // The stopped server is still saved, so it is one click away once it is back.
    await page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: /^admin, server lab, Live$/ }).click()
    await expect(page.getByRole('menuitemradio', { name: /^lab/ })).toBeChecked()
    await expect(page.getByRole('menuitemradio', { name: /^home/ })).not.toBeChecked()
  } finally {
    await lab.stop()
    rmSync(labDir, { recursive: true, force: true })
  }
})

test('each clone keeps the remote of its saved server', async ({ cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  const remote = () => execFileSync('git', ['-C', repo, 'remote', 'get-url', 'cloudfield'], { encoding: 'utf8' }).trim()
  const original = remote()
  const labDir = scratchDir()
  const lab = await startServer(labDir)
  try {
    await signInAdmin(alice, lab, 'lab')
    expect(remote()).toBe(original)
  } finally {
    await lab.stop()
    rmSync(labDir, { recursive: true, force: true })
  }
})
