// The status pill against a real server: the acpmock agent asks to run a
// command, the pill on another page counts it, and the member answers from
// the pill's panel without opening the session.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'
import { history, serveHistory } from './session-history'

test('a session asks for permission, the pill counts it on Settings, and the panel answers it', async ({ page, cloudfield }) => {
  test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')
  await page.setViewportSize({ width: 1440, height: 900 })
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  await cloudfield.installACPMock(alice, await memberID(alice))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', {
    workspace_id: workspaces[0].id,
    harness: 'mock',
    mode: 'acp',
    task: 'demo',
  })

  await page.goto(`${alice.url}&run=${run.id}&view=session`)
  const log = page.getByRole('log', { name: 'Chat' })
  await expect(log.getByText('pong').first()).toBeVisible({ timeout: 60_000 })
  const box = page.getByRole('combobox', { name: 'Message the agent' })
  await box.fill('ask permission')
  await box.press('Enter')
  await expect(page.locator('[id^="session-request-docked"]').getByText('rm -rf build')).toBeVisible()

  await page.goto(`${alice.url}&page=settings`)
  const pill = page.getByRole('main').getByRole('button', { name: /^Status: / })
  await expect(pill).toHaveAccessibleName(/^Status: 1 needs you/)
  // The Needs you tab counts the same session.
  await expect(page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'Needs you, 1 waiting' })).toBeVisible()

  await pill.click()
  const panel = page.getByRole('dialog', { name: 'Status' })
  const card = panel.getByRole('listitem').filter({ hasText: 'rm -rf build' })
  await expect(card).toBeVisible()
  await card.getByRole('button', { name: 'Allow', exact: true }).click()
  await expect(card).toHaveCount(0)
  await expect(pill).not.toHaveAccessibleName(/need/)

  await page.keyboard.press('Escape')
  await expect(panel).toHaveCount(0)
  await expect(pill).toBeFocused()

  await page.goto(`${alice.url}&run=${run.id}&view=session`)
  await expect(log.getByText('permission: allow')).toHaveCount(1)
})

test('the pill leaves a narrow toolbar room for the page title', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  await page.setViewportSize({ width: 1180, height: 820 })
  await page.goto(`${alice.url}&page=memory`)
  await page.evaluate(() => document.fonts.ready)
  await page.getByRole('button', { name: 'Hide side panel' }).click()

  const title = page.getByRole('main').getByRole('heading', { level: 1, name: 'Memory', exact: true })
  await expect(title).toBeVisible()
  await expect.poll(() => title.evaluate((heading) => heading.scrollWidth - heading.clientWidth)).toBe(0)
  await expect(page.getByRole('main').getByRole('button', { name: /^Status: / })).toBeInViewport({ ratio: 1 })
})

test('the pill leaves Home room for its title beside Overlaps and a shared file', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('billing'), 'billing')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  await serveHistory(page, history(workspaces[0].id, await memberID(alice)))
  await page.setViewportSize({ width: 1280, height: 820 })
  await page.goto(alice.url)
  await page.evaluate(() => document.fonts.ready)
  // The view is kept per workspace, so it is picked once the load has named one; Home's columns show before that.
  await expect(page.getByRole('main').getByRole('button', { name: 'billing', exact: true })).toBeVisible()
  await page.getByRole('tab', { name: 'Overlaps' }).click()
  await page.getByRole('region', { name: 'Shared files by session' }).getByRole('button', { name: /^internal\/billing\/ledger\/export_00001\.go/ }).click()
  await expect(page.getByRole('complementary', { name: 'Shared file' })).toBeVisible()

  const title = page.getByRole('main').getByRole('heading', { level: 1, name: 'Home', exact: true })
  await expect(title).toBeVisible()
  await expect.poll(() => title.evaluate((heading) => heading.scrollWidth - heading.clientWidth)).toBe(0)
  await expect(page.getByRole('main').getByRole('button', { name: /^Status: / })).toBeInViewport({ ratio: 1 })
})
