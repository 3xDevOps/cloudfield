// A sandbox choice saved in New session follows the member across browsers.

import type { Browser, Locator, Page } from '@playwright/test'

import { expect, test } from './fixtures'
import { join, memberID, seedWorkspace } from './harness/setup'

const shots = process.env.CLOUDFIELD_E2E_SHOTS
const desktop = { viewport: { width: 1440, height: 900 } }
const phone = { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true }

async function openLaunch(page: Page, onPhone: boolean): Promise<Locator> {
  const button = onPhone
    ? page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'New session' })
    : page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'New session' })
  await button.click()
  const dialog = page.getByRole('region', { name: 'New session' })
  await expect(dialog).toBeVisible()
  await expect(dialog.getByRole('radiogroup', { name: 'Sandbox access' })).toBeVisible()
  return dialog
}

async function contextPage(browser: Browser, options: typeof desktop | typeof phone, url: string): Promise<Page> {
  const page = await (await browser.newContext(options)).newPage()
  await page.goto(url)
  return page
}

test('saved launch choices follow a member to every device, and each member keeps their own', async ({ page, browser, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('shop')
  await seedWorkspace(alice, cloudfield.server, repo)
  const bob = await cloudfield.member('bob')
  await join(alice, bob, cloudfield.server, 'bob')
  const aliceID = await memberID(alice)
  const bobID = await memberID(bob)
  cloudfield.installAgent(aliceID, 'claude')
  cloudfield.installAgent(bobID, 'claude')

  const bobDesktop = await contextPage(browser, desktop, bob.url)
  let dialog = await openLaunch(bobDesktop, false)
  const saved = bobDesktop.waitForResponse((response) => response.url().endsWith('/api/v1/launch.defaults.set') && response.ok())
  await dialog.getByRole('radio', { name: 'Isolated', exact: true }).click()
  await saved
  if (shots) await bobDesktop.screenshot({ path: `${shots}/dialog-saved-desktop.png` })

  const bobPhone = await contextPage(browser, phone, `${bob.url}&page=settings&id=saved-launch-defaults`)
  await expect(bobPhone.getByText(/New session starts from these on every device/)).toBeVisible()
  if (shots) await bobPhone.screenshot({ path: `${shots}/settings-phone.png`, fullPage: true })
  await bobPhone.goto(bob.url)
  dialog = await openLaunch(bobPhone, true)
  await expect(dialog.getByRole('radio', { name: 'Isolated', exact: true })).toBeChecked()
  if (shots) await bobPhone.screenshot({ path: `${shots}/dialog-phone.png` })

  await page.goto(`${alice.url}&page=settings&id=saved-launch-defaults`)
  await expect(page.getByText(/Nothing saved yet/)).toBeVisible()
  await bobDesktop.goto(`${bob.url}&page=settings&id=saved-launch-defaults`)
  await bobDesktop.getByRole('button', { name: 'Clear', exact: true }).click()
  await bobDesktop.getByRole('button', { name: 'Clear defaults' }).click()
  await expect(bobDesktop.getByText(/Nothing saved yet/)).toBeVisible()
  await bobPhone.goto(`${bob.url}&page=settings&id=saved-launch-defaults`)
  await expect(bobPhone.getByText(/Nothing saved yet/)).toBeVisible()
})
