// New session is a page in the main area, at desktop and phone width: New
// session opens it with focus in its message box and shows as the current
// place, Esc goes back to the page it came from and keeps the draft, Enter
// launches into the new session, and Back from the session returns to the page
// New session was opened from.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

test.skip(!dockerReachable(), 'the session needs a reachable Docker daemon')

for (const { width, height } of [{ width: 1440, height: 900 }, { width: 390, height: 844 }]) {
  test(`New session opens as a page and launches from its box at ${width}px`, async ({ page, cloudfield }) => {
    await page.setViewportSize({ width, height })
    const alice = await cloudfield.member('alice')
    await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
    cloudfield.installClaudeACPMock(await memberID(alice))
    const phone = width < 768
    const task = 'say hello from the page'

    await page.goto(`${alice.url}&page=agents`)
    const nav = page.getByRole('navigation', { name: phone ? 'Main navigation' : 'Cloudfield' })
    const open = nav.getByRole('button', { name: 'New session', exact: true })
    const launchPage = page.getByRole('region', { name: 'New session' })
    const box = launchPage.getByLabel('Task')
    await open.click()
    await expect(box).toBeFocused()
    await expect(open).toHaveAttribute('aria-current', 'page')
    await expect(launchPage.getByRole('radiogroup', { name: 'Agent', exact: true }).getByRole('radio', { name: 'Claude Code' })).toBeChecked()
    await expect(page).toHaveURL(/[?&]page=launch/)

    await box.fill('first words')
    await page.keyboard.press('Escape')
    await expect(launchPage).toBeHidden()
    await expect(page).toHaveURL(/[?&]page=agents/)
    if (!phone) await expect(open).toBeFocused()

    await open.click()
    await expect(box).toHaveValue('first words')
    await box.fill(task)
    await page.keyboard.press('Shift+Enter')
    await expect(box).toHaveValue(`${task}\n`)
    await page.keyboard.press('Backspace')
    await page.keyboard.press('Enter')
    await expect(launchPage).toBeHidden()
    await expect(page.getByRole('heading', { name: task, exact: true }).first()).toBeVisible()
    const { runs } = await alice.api.rpc<{ runs: { task: string }[] }>('run.list', {})
    expect(runs.map((run) => run.task)).toEqual([task])

    await page.goBack()
    await expect(page).toHaveURL(/[?&]page=agents/)
    await expect(launchPage).toBeHidden()
  })
}
