// The walk both row specs share: every page the dashboard registers, Home's
// five views, every Settings page, New session and, where Docker runs a real
// session, that session in each view with each of its panels open, scanned at
// each width by `rowProblems`. Home and the pages that list sessions show a
// busy team: the run list, the overlaps and the attention list are served
// from `history` (a lead with 300 subsessions in every state, sessions that
// need you, wait for review, work and failed), with long titles and a second
// member's sessions among them.

import { expect, type Page } from '@playwright/test'

import type { Cloudfield } from './fixtures'
import { dockerReachable } from './harness/server'
import { join, memberID, seedWorkspace } from './harness/setup'
import { registeredRoutes, rowProblems } from './layout-scan'
import { history, serveHistory } from './session-history'

/**
 * Rows whose fix belongs to other work, skipped until it lands: the message
 * box with its tools row and the strip under it, and a session's top bar.
 * Each fix deletes its line, and the list ends empty.
 */
export const open = ['[class*="@container/composer"]', '[data-slot=composer-tray]', '[class*="@container/views"]']

export async function walkRows(page: Page, cloudfield: Cloudfield, widths: number[], phone: boolean) {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  const bob = await cloudfield.member('bob')
  await join(alice, bob, cloudfield.server)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const workspace = workspaces[0].id
  const aliceID = await memberID(alice)
  const bobID = await memberID(bob)

  const scan = async (where: string) => {
    for (const width of widths) {
      await page.setViewportSize({ width, height: phone ? 800 : 900 })
      if (!phone) {
        const show = page.getByRole('main').getByRole('button', { name: 'Show sidebar' })
        if (await show.isVisible()) await show.click()
      }
      // Pages fill in from live reads after their first paint, and folds settle after a resize.
      await page.waitForTimeout(800)
      expect.soft(await rowProblems(page, open), `${where} at ${width}px`).toEqual([])
    }
  }
  const visit = async (query: string, where = query) => {
    await page.goto(`${alice.url}&${query}`)
    await expect(page.locator('#main h1').first()).toBeAttached()
    await page.waitForTimeout(1500)
    await scan(where)
  }

  // A real session with a change made and a permission waiting, in each view and with each panel open.
  if (dockerReachable()) {
    await cloudfield.installACPMock(alice, aliceID)
    const task = 'Round invoice totals to cents and keep the tests passing.'
    const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id: workspace, harness: 'mock', mode: 'acp', task })
    await page.goto(`${alice.url}&run=${run.id}&view=session`)
    await expect(page.getByRole('button', { name: /^Allow/ }).first()).toBeVisible({ timeout: 180_000 })
    await scan('session')
    for (const view of ['changes', 'trace', 'files', 'terminal', 'browser']) await visit(`run=${run.id}&view=${view}`)
    if (!phone) {
      for (const panel of ['Details', 'Changes', 'Files', 'Terminal', 'Browser']) {
        await page.goto(`${alice.url}&run=${run.id}&view=session`)
        const toggle = page.getByRole('group', { name: 'Panels' }).getByRole('button', { name: panel, exact: true })
        // The layout is kept on the device, so a panel opened earlier may be open already.
        if ((await toggle.getAttribute('aria-pressed')) !== 'true') await toggle.click()
        await page.waitForTimeout(1500)
        await scan(`session with ${panel}`)
      }
      await page.goto(`${alice.url}&run=${run.id}&view=session`)
      await page.getByRole('button', { name: /^Session tree/ }).first().click()
      await page.waitForTimeout(1500)
      await scan('session with its tree')
    }
  }

  // A busy team from here on: long titles, two owners, a lead with 300 subsessions and many overlaps.
  const data = history(workspace, aliceID)
  data.runs.forEach((run, index) => {
    if (!run.parent_run_id) run.title = `${run.title} - and keep the dashboard, the CLI and the docs in step`
    if (index % 3 === 1) run.member_id = run.account_member_id = bobID
  })
  const live = data.runs.filter((run) => !run.parent_run_id && ['running', 'needs-attention'].includes(run.status))
  data.overlaps.push(...live.slice(1).map((other, index) => [live[0], other, 3 + index] as [typeof other, typeof other, number]))
  await serveHistory(page, data)

  for (const route of registeredRoutes()) {
    if (route === 'run' || route === 'board') continue
    if (route === 'settings') {
      await visit('page=settings')
      const sections = await page.locator('[data-settings-category]').evaluateAll((rows) => rows.map((row) => row.getAttribute('data-settings-category')!))
      for (const section of sections) await visit(`page=settings&id=${section}`)
      continue
    }
    await visit(`page=${route}${route === 'workspace' ? `&id=${workspace}` : ''}`)
  }
  await visit('page=launch', 'New session')
  for (const view of ['Board', 'List', 'Map', 'Lanes', 'Overlaps']) {
    await page.goto(`${alice.url}&page=board`)
    const tab = page.getByRole('tablist', { name: 'Board view' }).getByRole('tab', { name: view })
    // A phone's Home is its list already, with no List tab.
    if (!(await tab.isVisible())) continue
    await tab.click()
    await page.waitForTimeout(1500)
    await scan(`Home ${view}`)
  }
  if (!phone) {
    // Alice never signed the Assistant in, so its panel starts a sign-in; this check holds it at the socket.
    await page.routeWebSocket(/\/ws\/terminal\?assistant_login=/, () => {})
    await page.goto(`${alice.url}&page=board`)
    await page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: /^Assistant/ }).click()
    await expect(page.getByRole('complementary', { name: 'Assistant' })).toBeVisible()
    await scan('Home beside the Assistant')
  }
}
