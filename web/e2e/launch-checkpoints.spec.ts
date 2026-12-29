// A launch shows where it is as four checkpoints in the heading's place on New
// session, without moving the message box, until its agent has taken the task;
// the session it then opens has the message in it. The workspace's setup script
// and the agent are both slow, so each is seen. A session opened from elsewhere
// while it starts shows the same checkpoints in its empty chat.

import type { Locator, Page } from '@playwright/test'
import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

const slowStart = { setup_script: 'sleep 4', set: [{ name: 'ACP_MOCK_SESSION_NEW_MS', value: '4000', secret: false }] }

/** The session's facts belong to one that has started; `shown` answers whether they ever showed. */
async function watchFacts(page: Page) {
  await page.addInitScript(() => {
    const seen = window as unknown as { factsShown: boolean }
    seen.factsShown = false
    new MutationObserver(() => {
      if (document.querySelector('[aria-label="Session overview"] dl')) seen.factsShown = true
    }).observe(document, { childList: true, subtree: true })
  })
  return () => page.evaluate(() => (window as unknown as { factsShown: boolean }).factsShown)
}

const current = (track: Locator) => track.locator('[aria-current="step"]')

test('a launch shows its checkpoints on New session until its session has the message', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  cloudfield.installClaudeACPMock(await memberID(alice))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  await alice.api.rpc('workspace.environment.set', { workspace_id: workspaces[0].id, ...slowStart })
  const task = 'show the way there'
  const factsShown = await watchFacts(page)

  await page.goto(`${alice.url}&page=agents`)
  await page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'New session', exact: true }).click()
  const launchPage = page.getByRole('region', { name: 'New session' })
  await launchPage.getByLabel('Task').fill(task)
  await expect(launchPage.getByRole('button', { name: 'Launch', exact: true })).toBeEnabled({ timeout: 30_000 })
  const box = launchPage.locator('[data-slot="launch-box"]')
  const place = await box.boundingBox()
  await page.keyboard.press('Enter')

  const onPage = launchPage.getByRole('list', { name: 'Starting the session' })
  await expect(current(onPage)).toContainText('Setup', { timeout: 60_000 })
  expect(await box.boundingBox()).toEqual(place)
  await expect(launchPage.getByRole('heading', { name: 'What should the agent do?' })).toHaveCSS('opacity', '0')

  await expect(current(onPage)).toContainText('Claude Code', { timeout: 60_000 })
  expect(await box.boundingBox()).toEqual(place)
  await expect(page.locator('[data-slot="chat-card"]')).toHaveCount(0)

  const card = page.locator('[data-slot="chat-card"]')
  await expect(card.getByRole('log', { name: 'Chat' }).getByText(task, { exact: true })).toBeVisible({ timeout: 60_000 })
  await expect(launchPage).toBeHidden()
  await expect(card.getByRole('list', { name: 'Starting the session' })).toHaveCount(0)
  expect(await factsShown()).toBe(false)
})

test('a session opened while it starts shows its checkpoints until its agent is up', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  cloudfield.installClaudeACPMock(await memberID(alice))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  await alice.api.rpc('workspace.environment.set', { workspace_id: workspaces[0].id, ...slowStart })
  const task = 'started from elsewhere'
  const factsShown = await watchFacts(page)
  await page.goto(`${alice.url}&page=agents`)
  const launched = alice.api.rpc('run.launch', { workspace_id: workspaces[0].id, harness: 'claude', mode: 'acp', task })
  await page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: new RegExp(task) }).click({ timeout: 30_000 })

  const card = page.locator('[data-slot="chat-card"]')
  const track = card.getByRole('list', { name: 'Starting the session' })
  await expect(current(track)).toContainText('Setup', { timeout: 60_000 })
  await expect(current(track)).toContainText('Claude Code', { timeout: 60_000 })
  await launched
  await expect(card.getByRole('log', { name: 'Chat' }).getByText(task, { exact: true })).toBeVisible({ timeout: 60_000 })
  await expect(track).toHaveCount(0)
  expect(await factsShown()).toBe(false)
})
