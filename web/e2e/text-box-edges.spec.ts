// Every text box on every page, settings section, session view, New session
// themes at a wide and a narrow desktop window: its whole edge and its
// rounded corners show. At 1440px every bordered or filled box there also has
// even inner space. phone-layout.mobile.spec.ts runs the same scans on a
// phone.

import type { Page } from '@playwright/test'

import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'
import { expect, test } from './fixtures'
import { boxSpacingProblems, fieldEdgeProblems, registeredRoutes } from './layout-scan'

async function expectWhole(page: Page, where: string, boxes: boolean) {
  await expect(page.locator('#main h1').first()).toBeAttached()
  // Pages fill in from live reads after their first paint.
  await page.waitForTimeout(1500)
  await expectEdges(page, where, boxes)
}

async function expectEdges(page: Page, where: string, boxes: boolean) {
  expect.soft(await fieldEdgeProblems(page), where).toEqual([])
  if (boxes) expect.soft(await boxSpacingProblems(page), `boxes on ${where}`).toEqual([])
}

test('no text box loses an edge or a corner', async ({ page, aether }) => {
  test.setTimeout(20 * 60 * 1000)
  // The theme follows the scheme each pass emulates.
  await page.addInitScript(() => localStorage.setItem('aether.ui', JSON.stringify({ state: { theme: 'system' }, version: 15 })))
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server, await aether.seedRepo('project'))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  let runID: string | undefined
  if (dockerReachable()) {
    await aether.installACPMock(alice, await memberID(alice))
    const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', {
      workspace_id: workspaces[0].id, harness: 'mock', mode: 'acp', task: 'Round invoice totals to cents',
    })
    runID = run.id
  }

  for (const width of [1440, 1180]) {
    for (const colorScheme of ['dark', 'light'] as const) {
      await page.setViewportSize({ width, height: 900 })
      await page.emulateMedia({ colorScheme })
      const at = `at ${width}px, ${colorScheme}`
      // Spacing does not change with the theme; 1440px here and the phone spec's widths cover the wide and narrow layouts.
      const boxes = width === 1440 && colorScheme === 'dark'
      for (const route of registeredRoutes().filter((name) => name !== 'run')) {
        await page.goto(`${alice.url}&page=${route}${route === 'workspace' ? `&id=${workspaces[0].id}` : ''}`)
        await expectWhole(page, `page ${route} ${at}`, boxes)
        if (route !== 'settings') continue
        for (const category of await page.locator('[data-settings-category]').evaluateAll((rows) => rows.map((row) => row.getAttribute('data-settings-category')!))) {
          await page.goto(`${alice.url}&page=settings&id=${category}`)
          await expectWhole(page, `settings ${category} ${at}`, boxes)
        }
      }
      if (runID) {
        for (const view of ['chat', 'trace', 'changes', 'files', 'terminal', 'browser']) {
          await page.goto(`${alice.url}&run=${runID}&view=${view}`)
          await expectWhole(page, `session ${view} ${at}`, boxes)
        }
      }

      await page.goto(`${alice.url}&page=board`)
      await page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'New session', exact: true }).click()
      const launch = page.getByRole('region', { name: 'New session' })
      await expect(launch).toBeVisible()
      await page.waitForTimeout(500)
      await expectEdges(page, `New session ${at}`, boxes)
      await launch.getByRole('button', { name: /^Branch: / }).click()
      await page.getByLabel('New branch name').focus()
      await page.waitForTimeout(500)
      await expectEdges(page, `New session's branch name ${at}`, boxes)
      await page.keyboard.press('Escape')
      await page.keyboard.press('Escape')
      await expect(launch).toBeHidden()

      await page.keyboard.press('ControlOrMeta+k')
      await expect(page.getByRole('dialog').first()).toBeVisible()
      await page.waitForTimeout(500)
      await expectEdges(page, `palette ${at}`, boxes)
      await page.keyboard.press('Escape')
    }
  }
})
