// The environment terminal's own tools, against a real environment container:
// nothing starts until asked for, the font zoom holds across a reload, and
// the find bar searches what the shell actually printed.

import type { Page } from '@playwright/test'
import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { signInAdmin } from './harness/setup'
import { OnboardingWizard } from './pages/wizard'

test.skip(!dockerReachable(), 'the environment terminal needs a reachable Docker daemon')

test.use({ viewport: { width: 1600, height: 1000 }, hasTouch: false })

test('the environment terminal opens on request, zooms and finds', async ({ page, browser, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')

  await signInAdmin(alice, cloudfield.server)
  const wizard = await OnboardingWizard.open(page, alice.url)
  await wizard.repository.createFromClone('project')
  await wizard.repository.addRemote(repo)
  await wizard.repository.continue().click()
  await wizard.agent.skip().click()
  const nav = (target: Page) => target.getByRole('navigation', { name: 'Main navigation' })
  await nav(page).getByRole('button', { name: 'Home', exact: true }).click()
  const dock = page.getByRole('region', { name: 'Environment terminal' })
  await expect(page.getByRole('heading', { name: 'Home', exact: true })).toBeVisible()
  await expect(dock).toHaveCount(0)

  await nav(page).getByRole('button', { name: 'Environment', exact: true }).click()
  await expect(dock.getByText('Your environment starts on first open')).toBeVisible()
  await dock.getByRole('button', { name: 'Open', exact: true }).click()
  await expect(dock.getByRole('status')).toBeHidden({ timeout: 60_000 })

  const tools = dock.getByRole('button', { name: 'Terminal tools', exact: true })
  await tools.click()
  const menu = page.getByRole('menu')
  for (const name of [/^Find/, 'Copy selection', 'Copy screen', 'Paste', 'Upload image…']) {
    await expect(menu.getByRole('menuitem', { name })).toBeVisible()
  }
  await page.keyboard.press('Escape')
  await expect(tools).toBeFocused()

  const screen = dock.locator('.xterm-screen')
  await screen.click()
  // Ctrl+Shift+V must stay on xterm's native paste path. This exercises the
  // Windows-sensitive shortcut without depending on navigator.clipboard.readText
  // in the renderer; clipboard-read permission is deliberately not granted.
  await page.context().grantPermissions(['clipboard-write'], {
    origin: new URL(alice.url).origin,
  })
  await page.evaluate(async () => {
    await navigator.clipboard.writeText('printf "cloudfield-%s\\n" native-paste\n')
  })
  await page.keyboard.press('Control+Shift+V')
  const nativePasteCount = async () => {
    const text = (await dock.locator('.xterm-rows').textContent()) ?? ''
    return text.split('cloudfield-native-paste').length - 1
  }
  await expect.poll(nativePasteCount, { timeout: 30_000 }).toBe(1)
  await page.keyboard.type('echo cloudfield-found-me\n')
  await expect(dock.locator('.xterm-rows')).toContainText('cloudfield-found-me', {
    timeout: 30_000,
  })

  // Zoom moves the live terminal and is remembered, so a reload comes back
  // at the size the member left.
  const fontSize = () =>
    dock.locator('.xterm-rows').evaluate((el) => getComputedStyle(el).fontSize)
  expect(await fontSize()).toBe('12px')
  await page.keyboard.press('Control+Equal')
  await page.keyboard.press('Control+Equal')
  await expect.poll(fontSize).toBe('14px')

  // Reload away from the terminal and open it once the saved-state banner
  // has gone: the banner leaving resizes a mounted terminal, and xterm drops
  // its selection on a row change. The workspace's name paints together
  // with the banner, so once it shows, no banner means the state is fresh.
  await nav(page).getByRole('button', { name: 'Home', exact: true }).click()
  await expect(dock).toHaveCount(0)
  await page.reload()
  await expect(page.getByRole('button', { name: /^Workspace: project/ })).toBeVisible()
  await expect(page.getByText(/^Saved state from /)).toHaveCount(0)
  await nav(page).getByRole('button', { name: 'Environment', exact: true }).click()
  // The reattach's spinner has not necessarily mounted yet, so wait for the
  // rows the size is read off rather than for the spinner to go.
  await expect(dock.locator('.xterm-rows')).toBeVisible({ timeout: 60_000 })
  await expect.poll(fontSize).toBe('14px')

  // Find selects the match the shell printed; a term that is not there says
  // so rather than failing silently.
  await dock.locator('.xterm-screen').click()
  await page.keyboard.press('Control+Shift+F')
  const find = dock.getByLabel('Find in terminal')
  await find.fill('cloudfield-found-me')
  await find.press('Enter')
  await expect(dock.locator('.xterm-selection div').first()).toBeVisible()

  // With the focus on the page, the copy shortcut still copies the
  // terminal's selection. Read off the copy event, since clipboard-read is
  // not granted.
  await page.evaluate(() => {
    window.addEventListener('copy', (event) => {
      document.body.dataset.copied = event.clipboardData?.getData('text/plain')
    }, { once: true })
    ;(document.activeElement as HTMLElement).blur()
  })
  await page.keyboard.press('ControlOrMeta+C')
  await expect(page.locator('body')).toHaveAttribute('data-copied', 'cloudfield-found-me')

  await find.fill('no-such-output')
  await find.press('Enter')
  await expect(dock.getByText('No matches')).toBeVisible()

  await find.press('Escape')
  await expect(dock.getByLabel('Find in terminal')).toBeHidden()

  // A narrow pane reaches the same tools from the keyboard.
  await page.setViewportSize({ width: 640, height: 800 })
  await tools.focus()
  await page.keyboard.press('Enter')
  await expect(page.getByRole('menuitem', { name: 'Copy screen' })).toBeVisible()
  await page.getByRole('menuitem', { name: /^Find/ }).click()
  await find.fill('cloudfield-found-me')
  await find.press('Enter')
  await expect(dock.locator('.xterm-selection div').first()).toBeVisible()
  await find.press('Escape')
  await page.setViewportSize({ width: 1600, height: 1000 })

  // Touch uses the same menu, with touch-sized rows.
  const touchContext = await browser.newContext({
    hasTouch: true,
    viewport: { width: 1600, height: 1000 },
    storageState: await page.context().storageState(),
  })
  try {
    const touchPage = await touchContext.newPage()
    await touchPage.goto(alice.url)
    const touchDock = touchPage.getByRole('region', { name: 'Environment terminal' })
    await nav(touchPage).getByRole('button', { name: 'Environment', exact: true }).click()
    await expect(touchDock.locator('.xterm-rows')).toBeVisible({ timeout: 60_000 })
    await touchDock.getByRole('button', { name: 'Terminal tools', exact: true }).click()
    const copy = touchPage.getByRole('menuitem', { name: 'Copy selection' })
    await expect(copy).toBeVisible()
    // Polled: the menu opens scaled to 0.98, so an early box is about 43px.
    await expect.poll(async () => Math.round((await copy.boundingBox())?.height ?? 0)).toBeGreaterThanOrEqual(44)
    await touchPage.getByRole('menuitem', { name: /^Find/ }).click()
    const touchFind = touchDock.getByLabel('Find in terminal')
    await touchFind.fill('cloudfield-found-me')
    await touchFind.press('Enter')
    await expect(touchDock.locator('.xterm-selection div').first()).toBeVisible()
    await touchFind.press('Escape')
  } finally {
    await touchContext.close()
  }

  await nav(page).getByRole('button', { name: 'Home', exact: true }).click()
  await expect(dock).toHaveCount(0)
  await nav(page).getByRole('button', { name: 'Environment', exact: true }).click()
  await expect(dock.locator('.xterm-rows')).toBeVisible({ timeout: 60_000 })
  await dock.locator('.xterm-screen').click()
  // Require new shell output rather than matching the echoed command.
  await page.keyboard.type('printf "cloudfield-%s\\n" dock-resumed\n')
  await expect(dock.locator('.xterm-rows')).toContainText('cloudfield-dock-resumed', {
    timeout: 30_000,
  })
})
