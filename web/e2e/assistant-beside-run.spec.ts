// The assistant opened beside a run, at a window wide enough to dock it and
// at one too narrow. Either way the run keeps a readable width and stays
// usable: where Details no longer fits beside a readable chat it closes and
// opens on demand as a panel lying over the chat rather than squeezing it, and
// a floating assistant has no backdrop over the run.

import type { Page } from '@playwright/test'
import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { seedWorkspace } from './harness/setup'
import { SessionViews } from './pages/session-views'

const task = 'keep the session readable beside the assistant'

/** minReadableWidth in src/lib/breakpoints.ts. */
const readable = 560

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

function mainWidth(page: Page): Promise<number> {
  return page.locator('#main').evaluate((element) => element.getBoundingClientRect().width)
}

test('the assistant beside a run leaves the run readable and usable', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', {
    workspace_id: workspaces[0].id,
    harness: 'fake',
    task,
    mode: 'headless',
  })

  // Alice never signed the assistant in, so the panel starts a sign-in;
  // this layout check holds it at the socket.
  await page.routeWebSocket(/\/ws\/terminal\?assistant_login=/, () => {})
  await page.setViewportSize({ width: 1280, height: 800 })
  await page.goto(`${alice.url}&run=${run.id}`)
  await expect(page.getByRole('heading', { level: 1, name: task, exact: true })).toBeVisible()

  const toggle = page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: /^Assistant/ })
  const assistant = page.getByRole('complementary', { name: 'Assistant' })
  const inlineDetails = page.getByRole('complementary', { name: 'Session details' })
  const views = new SessionViews(page)

  await expect(inlineDetails).toBeVisible()

  await toggle.click()
  await expect(assistant).toBeVisible()
  await expect(assistant.getByRole('heading', { level: 2, name: 'Assistant' })).toBeVisible()
  await expect(inlineDetails).toHaveCount(0)
  expect(await mainWidth(page)).toBeGreaterThanOrEqual(readable)
  const docked = await assistant.boundingBox()
  const main = await page.locator('#main').boundingBox()
  expect(docked!.x).toBeGreaterThanOrEqual(main!.x + main!.width - 1)

  await views.show('Details')
  await expect(inlineDetails).toBeVisible()
  await views.hide('Details')
  await expect(inlineDetails).toHaveCount(0)

  await assistant.getByRole('button', { name: 'Close assistant' }).click()
  await expect(assistant).toHaveCount(0)
  await expect(inlineDetails).toBeVisible()

  await page.setViewportSize({ width: 1000, height: 800 })
  await expect(inlineDetails).toBeVisible()
  const alone = await mainWidth(page)

  await toggle.click()
  await expect(assistant).toBeVisible()
  await expect(page.getByRole('dialog', { name: 'Assistant' })).toHaveCount(0)
  expect(await mainWidth(page)).toBe(alone)
  expect(alone).toBeGreaterThanOrEqual(readable)

  await views.show('Changes')
  await expect(views.panel('Changes')).toBeVisible()
  await expect(assistant).toBeVisible()
  // The workbench ends where the floating assistant begins, so a click reaches its panels.
  await expect.poll(async () => {
    const [panel, aside] = await Promise.all([views.panel('Changes').boundingBox(), assistant.boundingBox()])
    return Math.round(panel!.x + panel!.width - aside!.x)
  }).toBe(0)
  await views.panel('Changes').getByRole('button', { name: 'Close Changes', exact: true }).click()
  await expect(views.panel('Changes')).toHaveCount(0)

  await assistant.getByRole('button', { name: 'Close assistant' }).focus()
  await page.keyboard.press('Escape')
  await expect(assistant).toHaveCount(0)
  await expect(toggle).toBeFocused()
  await expect(page.getByRole('heading', { level: 1, name: task, exact: true })).toBeVisible()
})
