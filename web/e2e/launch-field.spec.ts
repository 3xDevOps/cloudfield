// New session draws its stream field and hands over to the session it launched.
// In Enhanced the session's own message box ends docked at the bottom of its
// chat, and in Standard its terminal shows; either way New session, its field
// and the carried task are gone after, and focus is on the session's heading.
// Under reduced motion the page only fades. While a task is typed the field
// holds still, line after line and once the page scrolls.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

for (const { mode, reduced } of [{ mode: 'Enhanced', reduced: false }, { mode: 'Standard', reduced: false }, { mode: 'Enhanced', reduced: true }]) {
  test(`New session hands over to its ${mode} session${reduced ? ' under reduced motion' : ''}`, async ({ page, cloudfield }) => {
    await page.setViewportSize({ width: 1440, height: 900 })
    if (reduced) await page.emulateMedia({ reducedMotion: 'reduce' })
    const alice = await cloudfield.member('alice')
    await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
    cloudfield.installClaudeACPMock(await memberID(alice))
    const task = `hand over to ${mode.toLowerCase()}${reduced ? ' still' : ''}`

    await page.goto(`${alice.url}&page=agents`)
    await page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'New session', exact: true }).click()
    const launchPage = page.getByRole('region', { name: 'New session' })
    const box = launchPage.getByLabel('Task')
    await expect(box).toBeFocused()
    await expect(launchPage.locator('[data-slot="stream-field"][data-ready]')).toBeAttached({ timeout: 30_000 })
    const chosen = launchPage.getByRole('radiogroup', { name: 'Mode', exact: true }).getByRole('radio', { name: mode, exact: true })
    if (mode === 'Standard') await chosen.click()
    await expect(chosen).toBeChecked()
    await box.fill(task)
    await expect(launchPage.getByRole('button', { name: 'Launch', exact: true })).toBeEnabled({ timeout: 30_000 })
    await page.keyboard.press('Enter')

    await expect(launchPage).toBeHidden({ timeout: 60_000 })
    await expect(page.locator('[data-leaving], .launch-words')).toHaveCount(0)
    await expect(page.locator('[data-slot="stream-field"][data-strength="full"]')).toHaveCount(0)
    const card = page.locator('[data-slot="chat-card"]')
    if (mode === 'Enhanced') {
      const composer = card.locator('[data-slot="composer"]')
      await expect(card.getByText(task, { exact: true }).first()).toBeVisible()
      // Its travel to the dock has ended.
      await expect.poll(() => composer.evaluate((el) => el.getAnimations().length)).toBe(0)
      const docked = await composer.boundingBox()
      const shown = await card.boundingBox()
      expect(docked && shown && shown.y + shown.height - (docked.y + docked.height)).toBeLessThan(40)
      expect(await card.evaluate((el) => getComputedStyle(el).backgroundColor)).not.toBe('rgba(0, 0, 0, 0)')
    } else {
      await expect(card.locator('.xterm-rows')).toBeVisible()
    }
    await expect.poll(() => page.evaluate(() => {
      const focused = document.activeElement
      return focused?.tagName === 'H1' && !focused.closest('[inert]')
    })).toBe(true)
  })
}

test('the field behind New session holds still while the task grows and the page scrolls', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 1280, height: 720 })
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  cloudfield.installClaudeACPMock(await memberID(alice))
  await page.addInitScript(() => {
    const post = Worker.prototype.postMessage
    const counted = window as unknown as { fieldLayouts: number }
    counted.fieldLayouts = 0
    Worker.prototype.postMessage = function (this: Worker, ...args: unknown[]) {
      if ((args[0] as { type?: string } | undefined)?.type === 'layout') counted.fieldLayouts++
      return (post as (...args: unknown[]) => void).apply(this, args)
    }
  })
  const layouts = () => page.evaluate(() => (window as unknown as { fieldLayouts: number }).fieldLayouts)

  await page.goto(`${alice.url}&page=agents`)
  await page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'New session', exact: true }).click()
  const launchPage = page.getByRole('region', { name: 'New session' })
  const field = launchPage.locator('[data-slot="stream-field"]')
  await expect(launchPage.locator('[data-slot="stream-field"][data-ready]')).toBeAttached({ timeout: 30_000 })
  await expect(launchPage.getByRole('button', { name: 'Launch', exact: true })).toBeEnabled({ timeout: 30_000 })
  const task = launchPage.getByLabel('Task')
  await expect(task).toBeFocused()
  const drawn = await layouts()
  const place = await field.boundingBox()
  const scroller = launchPage.locator('#launch-form').locator('..')
  const empty = await task.evaluate((el) => el.clientHeight)

  for (let line = 1; line <= 14; line++) {
    await page.keyboard.type(`line ${line}`)
    await page.keyboard.press('Shift+Enter')
  }
  expect(await task.evaluate((el) => el.clientHeight)).toBeGreaterThan(empty + 100)
  await scroller.evaluate((el) => { el.scrollTop = el.scrollHeight })
  expect(await scroller.evaluate((el) => el.scrollTop)).toBeGreaterThan(0)
  await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))))

  expect(await layouts()).toBe(drawn)
  expect(await field.boundingBox()).toEqual(place)

  // Drawn again while scrolled, it still parts around the box's place at the top.
  await page.setViewportSize({ width: 1180, height: 720 })
  await expect.poll(layouts).toBeGreaterThan(drawn)
  await scroller.evaluate((el) => { el.scrollTop = 0 })
  const off = () => field.evaluate((el) => {
    const rest = el.parentElement!.querySelector('[data-slot="launch-rest"]')!.getBoundingClientRect()
    return Math.round(rest.top + rest.height / 2 - el.getBoundingClientRect().top - Number.parseFloat((el as HTMLElement).style.getPropertyValue('--field-y')))
  })
  await expect.poll(off).toBe(0)
})
