// A person with two saved servers moves between them from the profile
// menu, and from the full-window page when the one they are on stops.

import type { Page } from '@playwright/test'

import { expect, test } from './fixtures'
import { scratchDir } from './harness/paths'
import { startServer } from './harness/server'

test('a stopped server does not lock a person out of their other saved server', async ({ page, browser, aether }) => {
  const alice = await aether.member('alice')
  const lab = await startServer(scratchDir())
  try {
    await alice.api.local('link.apply', { addr: aether.server.addr, name: 'home' })
    await alice.api.local('link.apply', { addr: lab.addr, name: 'lab' })
    const active = async () => (await alice.api.local<{ active?: string }>('link.status')).active ?? ''
    const profileOf = (on: Page) => on.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: /^admin, / })

    await page.goto(alice.url)
    await profileOf(page).click()
    await expect(page.getByRole('menuitemradio', { name: /^lab/ })).toBeChecked()
    // The page reloads onto the server it switched to.
    await Promise.all([page.waitForEvent('load'), page.getByRole('menuitemradio', { name: /^home/ }).click()])
    expect(await active()).toBe('home')
    await profileOf(page).click()
    await expect(page.getByRole('menuitemradio', { name: /^home/ })).toBeChecked()
    await page.keyboard.press('Escape')

    await aether.server.stop()
    // This browser keeps the page it last painted, with the menu still in reach.
    await page.reload()
    await expect(page.getByText(/^server unreachable: /)).toBeVisible()
    await profileOf(page).click()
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
    await profileOf(fresh).click()
    await expect(fresh.getByRole('menuitemradio', { name: /^lab/ })).toBeChecked()
    await context.close()
  } finally {
    await lab.stop()
  }
})
