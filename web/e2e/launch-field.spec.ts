// New session draws its stream field and hands over to the session it launched.
// In Enhanced the session's own message box ends docked at the bottom of its
// chat, and in Standard its terminal shows; either way New session, its field
// and the carried task are gone after, and focus is on the session's heading.
// Under reduced motion the page only fades.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

for (const { mode, reduced } of [{ mode: 'Enhanced', reduced: false }, { mode: 'Standard', reduced: false }, { mode: 'Enhanced', reduced: true }]) {
  test(`New session hands over to its ${mode} session${reduced ? ' under reduced motion' : ''}`, async ({ page, aether }) => {
    await page.setViewportSize({ width: 1440, height: 900 })
    if (reduced) await page.emulateMedia({ reducedMotion: 'reduce' })
    const alice = await aether.member('alice')
    await seedWorkspace(alice, aether.server, await aether.seedRepo('project'))
    aether.installClaudeACPMock(await memberID(alice))
    const task = `hand over to ${mode.toLowerCase()}${reduced ? ' still' : ''}`

    await page.goto(`${alice.url}&page=agents`)
    await page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'New session', exact: true }).click()
    const launchPage = page.getByRole('region', { name: 'New session' })
    const box = launchPage.getByLabel('Task')
    await expect(box).toBeFocused()
    await expect(launchPage.locator('[data-slot="stream-field"][data-ready]')).toBeAttached({ timeout: 30_000 })
    const modes = launchPage.getByRole('combobox', { name: 'Mode', exact: true })
    if (mode === 'Standard') {
      await modes.click()
      await page.getByRole('option', { name: 'Standard' }).click()
    }
    await expect(modes).toContainText(mode)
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
