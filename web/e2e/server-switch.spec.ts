// A person with two saved servers moves between them from the profile
// menu, and from the full-window page when the one they are on stops.

import { rmSync } from 'node:fs'

import type { Page } from '@playwright/test'

import { expect, test } from './fixtures'
import { scratchDir } from './harness/paths'
import { startServer } from './harness/server'

test('a stopped server does not lock a person out of their other saved server', async ({ page, browser, aether }) => {
  const alice = await aether.member('alice')
  const labDir = scratchDir()
  const lab = await startServer(labDir)
  try {
    await alice.api.local('link.apply', { addr: aether.server.addr, name: 'home' })
    await alice.api.local('link.apply', { addr: lab.addr, name: 'lab' })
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

    await aether.server.stop()
    // This browser keeps the page it last painted, with the menu still in reach.
    await page.reload()
    await expect(page.getByText(/^server unreachable: /).first()).toBeVisible()
    await profileOn(page, 'home').click()
    await expect(page.getByRole('menuitemradio', { name: /^lab/ })).toBeVisible()

    // A browser with nothing saved has only the full-window page.
    const context = await browser.newContext()
    const fresh = await context.newPage()
    await fresh.goto(alice.url)
    await expect(fresh.getByRole('heading', { name: 'Cannot reach your Cloudfield server' })).toBeVisible()
    await Promise.all([
      fresh.waitForEvent('load'),
      fresh.getByRole('list', { name: 'Other saved servers' }).getByRole('button', { name: 'Switch to lab' }).click(),
    ])
    expect(await active()).toBe('lab')
    await profileOn(fresh, 'lab').click()
    await expect(fresh.getByRole('menuitemradio', { name: /^lab/ })).toBeChecked()
    await context.close()
  } finally {
    await lab.stop()
    rmSync(labDir, { recursive: true, force: true })
  }
})

test('a person whose only server stopped opens the sign-in screen from the error page, and a second link keeps the first', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  const labDir = scratchDir()
  const lab = await startServer(labDir)
  try {
    await alice.api.local('link.apply', { addr: aether.server.addr })
    await aether.server.stop()

    await page.goto(alice.url)
    await expect(page.getByRole('heading', { name: 'Cannot reach your Cloudfield server' })).toBeVisible()
    await page.getByRole('button', { name: 'Link another server' }).click()
    await expect(page.getByRole('heading', { level: 1, name: 'Sign in to Cloudfield' })).toBeVisible()
    await page.getByRole('button', { name: 'Back' }).click()
    await expect(page.getByRole('heading', { name: 'Cannot reach your Cloudfield server' })).toBeVisible()

    // Finishing the sign-in needs a relay the suite does not run; the
    // gateway links the second server as a sign-in would leave it.
    await alice.api.local('link.apply', { addr: lab.addr })
    await page.goto(alice.url)

    // The stopped server is still saved, so it is one click away once it is back.
    await page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: /^admin, server .*, Live$/ }).click()
    await expect(page.getByRole('menuitemradio', { name: lab.addr })).toBeChecked()
    await expect(page.getByRole('menuitemradio', { name: aether.server.addr })).not.toBeChecked()
  } finally {
    await lab.stop()
    rmSync(labDir, { recursive: true, force: true })
  }
})
