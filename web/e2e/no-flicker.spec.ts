// A press changes what it changes and nothing else, from its first frame:
// between the frame before it and the settled frame after it, no pixel that
// ends where it began moves, and nothing passes through blank. A first round
// opens everything once, as a person who has used the app has; the second
// round is recorded, so a page opened again must draw what it read the first
// time. motion.md's Kept content section is the rule this holds.

import type { Locator } from '@playwright/test'

import { expect, test } from './fixtures'
import { watchFrames, type WatchOptions } from './harness/frames'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

test('a press never blanks the page or moves what it did not change', async ({ page, cloudfield }) => {
  test.setTimeout(10 * 60 * 1000)
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const task = 'Round invoice totals to cents'
  const session = dockerReachable()
  if (session) {
    await cloudfield.installACPMock(alice, await memberID(alice))
    await alice.api.rpc('run.launch', { workspace_id: workspaces[0].id, harness: 'mock', mode: 'acp', task })
  }
  await page.setViewportSize({ width: 1440, height: 900 })
  if (session) {
    // The session answers before the rounds start, so neither round sees new activity.
    await page.goto(`${alice.url}&page=board`)
    await page.getByRole('main').getByRole('heading', { name: task }).click()
    await expect(page.getByRole('log', { name: 'Chat' }).getByText('pong').first()).toBeVisible({ timeout: 180_000 })
  }
  await page.goto(`${alice.url}&page=board`)
  const tabs = page.getByRole('navigation', { name: 'Main navigation' })
  await expect(tabs.getByRole('button').first()).toBeVisible()
  const pages = (await tabs.getByRole('button').allInnerTexts()).map((text) => text.split('\n')[0].trim())

  let recording = false
  const press = async (name: string, target: Locator, options: WatchOptions = {}) => {
    await expect(target).toBeVisible()
    if (!recording) {
      await target.click()
      await page.waitForTimeout(1500)
      return
    }
    // What the last press started (a glide, a read) settles first.
    await page.waitForTimeout(800)
    const { problems } = await watchFrames(page, () => target.click(), { pressed: target, ...options })
    expect.soft(problems.map((p) => `frame ${p.frame}: ${p.rule}, ${p.pixels}px at ${p.box.x},${p.box.y} ${p.box.width}x${p.box.height}`), name).toEqual([])
  }

  for (const round of ['first', 'second']) {
    recording = round === 'second'
    for (const name of [...pages.slice(1), pages[0]]) await press(`top tab ${name}`, tabs.getByRole('button', { name: new RegExp(`^${name}`) }))
    for (const view of ['List', 'Map', 'Lanes', 'Overlaps', 'Board']) await press(`Home's ${view}`, page.getByRole('main').getByRole('tab', { name: view, exact: true }))

    // New session's page settles its own pieces, and its sandbox track glides to the stop pressed.
    const launchMotion = { moving: ['section[aria-label="New session"]'] }
    await press('New session', page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'New session', exact: true }), launchMotion)
    const launch = page.getByRole('region', { name: 'New session' })
    // The first round's pick is saved as the default, so the recorded round presses another stop.
    const stop = round === 'first' ? 'Isolated' : 'Default'
    await press('Sandbox', launch.getByRole('radiogroup', { name: 'Sandbox access' }).getByRole('radio', { name: stop, exact: true }), launchMotion)
    await press('Cancel', launch.getByRole('button', { name: 'Cancel' }), launchMotion)
    await expect(launch).toBeHidden()
  }

  // Opening a session adds to Activity, so the session's rounds come after the pages'.
  for (const round of session ? ['first', 'second'] : []) {
    recording = round === 'second'
    // Opened again, the session draws its chat, Details and controls as it left them while its stream reopens.
    await press('Open the session', page.getByRole('main').getByRole('heading', { name: task }), { settle: 2000 })
    await expect(page.getByRole('log', { name: 'Chat' }).getByText('pong').first()).toBeVisible()
    const views = page.getByRole('tablist', { name: 'Main view' })
    await press('Trace', views.getByRole('tab', { name: /^Trace/ }))
    await press('Chat', views.getByRole('tab', { name: /^Chat/ }))
    // The cards glide to their new places and a chip's hover fades as the pointer leaves it, by design; the rest of the
    // page holds still. An opened panel's content still settles over a few frames inside its card.
    const panels = page.getByRole('group', { name: 'Panels' })
    for (const panel of ['Changes', 'Files', 'Details']) {
      for (const turn of ['toggled', 'toggled back']) await press(`${panel} ${turn}`, panels.getByRole('button', { name: panel, exact: true }), { moving: ['[data-bench-area]', '[role=group][aria-label=Panels]'], settle: 1800 })
    }
    await press('Home again', tabs.getByRole('button', { name: new RegExp(`^${pages[0]}`) }))
  }

  // A launch hands New session over to its session: the page, the session's card, the box travelling to its dock and the
  // Session launched toast move by design; nothing else may flicker or pass through blank on the way. The settled frame
  // comes before the toast's 5 s run out, so the toast's box is measured where it lands.
  // Hold the relative times still: Details' Created and Changed rows trade places with the new status detail.
  if (session) await page.clock.setFixedTime(new Date())
  for (const round of session ? ['first', 'second'] : []) {
    recording = round === 'second'
    await page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'New session', exact: true }).click()
    const launch = page.getByRole('region', { name: 'New session' })
    // Hold the turn through the hand-off. An immediate reply adds Working and removes it again in the same
    // recording, so the two real changes would look like the Finished rows jumping away and back.
    await launch.getByLabel('Task').fill('wait')
    const launchButton = launch.getByRole('button', { name: 'Launch', exact: true })
    await expect(launchButton).toBeEnabled({ timeout: 30_000 })
    await page.waitForTimeout(1500)
    const moving = ['[data-slot=chat-card]', '[data-slot=composer]', '[data-sonner-toast]']
    await press('Launch', launchButton, { moving: ['section[aria-label="New session"]', ...moving], settle: 3500 })
    await expect(launch).toBeHidden({ timeout: 60_000 })
    const current = '[data-run-row][aria-current="page"]'
    await expect(page.locator(`#sidebar-group-working ${current}`)).toBeVisible()
    await press('Interrupt', page.getByRole('button', { name: 'Interrupt the agent' }), { moving })
    await expect(page.locator(`#sidebar-group-finished ${current}`)).toHaveAccessibleName(/^Turn ended · /)
    await page.waitForTimeout(1000)
  }
})
