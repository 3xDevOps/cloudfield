// Every page of the dashboard at the two common phone widths: the page never
// scrolls sideways, no control a finger hits is under 24px either way, every
// button and link has a name, no text box loses an edge or a corner, and every
// bordered or filled box has even inner space. The
// pages are the routes the app registers in web/src/routes, the Settings
// pages its phone nav lists and the views a session's tabs offer, so a new
// page is scanned without an edit here. A page's view switch and actions sit
// on its content's side edges up to the 768px phone limit.

import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'
import { boxSpacingProblems, fieldEdgeProblems, phoneProblems, registeredRoutes } from './layout-scan'
import { expect, test } from './mobile'

for (const width of [360, 412]) {
  test(`every page fits a ${width}px phone`, async ({ page, cloudfield }) => {
    test.setTimeout(10 * 60 * 1000)
    // The theme follows the scheme each text box scan emulates.
    await page.addInitScript(() => localStorage.setItem('cloudfield.ui', JSON.stringify({ state: { theme: 'system' }, version: 15 })))
    await page.setViewportSize({ width, height: 800 })
    const alice = await cloudfield.member('alice')
    const repo = await cloudfield.seedRepo('project')
    await seedWorkspace(alice, cloudfield.server, repo)
    const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
    const workspace = workspaces[0].id
    let runID: string | undefined
    if (dockerReachable()) {
      await cloudfield.installACPMock(alice, await memberID(alice))
      const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', {
        workspace_id: workspace,
        harness: 'mock',
        mode: 'acp',
        task: 'Migrate every billing webhook handler to the new idempotent event pipeline and remove the legacy retry queue',
      })
      runID = run.id
    }

    const scan = async (where: string) => {
      await expect(page.locator('#main h1').first()).toBeAttached()
      // Pages fill in from live reads after their first paint.
      await page.waitForTimeout(1500)
      expect.soft(await phoneProblems(page), `${where} at ${width}px`).toEqual([])
      expect.soft(await boxSpacingProblems(page), `boxes on ${where} at ${width}px`).toEqual([])
      for (const colorScheme of ['dark', 'light'] as const) {
        await page.emulateMedia({ colorScheme })
        expect.soft(await fieldEdgeProblems(page), `text boxes on ${where} at ${width}px, ${colorScheme}`).toEqual([])
      }
    }

    // New session is the main area's own page, not a registered route.
    for (const route of [...registeredRoutes(), 'launch']) {
      if (route === 'run') {
        if (!runID) continue
        await page.goto(`${alice.url}&run=${runID}`)
        await expect(page.getByRole('log', { name: 'Chat' }).getByText('pong').first()).toBeVisible({ timeout: 180_000 })
        const views = page.getByRole('tablist', { name: 'Session views' }).getByRole('tab')
        for (const name of await views.allTextContents()) {
          await views.filter({ hasText: name }).first().tap()
          await scan(`session view ${name}`)
        }
        continue
      }
      await page.goto(`${alice.url}&page=${route}${route === 'workspace' ? `&id=${workspace}` : ''}`)
      await scan(`page ${route}`)
      if (route !== 'settings') continue
      const categories = await page.locator('[data-settings-category]').evaluateAll((rows) => rows.map((row) => row.getAttribute('data-settings-category')!))
      expect(categories.length).toBeGreaterThan(0)
      for (const category of categories) {
        await page.goto(`${alice.url}&page=settings&id=${category}`)
        await scan(`settings ${category}`)
      }
    }
  })
}

test('a page\'s view switch and actions line up with its content', async ({ page, cloudfield }) => {
  test.setTimeout(5 * 60 * 1000)
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  let compared = 0
  for (const width of [412, 700]) {
    await page.setViewportSize({ width, height: 800 })
    for (const route of registeredRoutes().filter((name) => name !== 'run')) {
      await page.goto(`${alice.url}&page=${route}${route === 'workspace' ? `&id=${workspaces[0].id}` : ''}`)
      await expect(page.locator('#main h1').first()).toBeAttached()
      await page.waitForTimeout(1500)
      const edges = await page.evaluate(() => {
        const row = document.querySelector<HTMLElement>('#main header[data-slot=pane-header]')
        const body = document.querySelector<HTMLElement>('#main [data-slot=page-body]')
        if (!row?.checkVisibility() || !body?.checkVisibility()) return null
        const inner = (element: HTMLElement) => {
          const box = element.getBoundingClientRect()
          const style = getComputedStyle(element)
          return [Math.round(box.left + parseFloat(style.paddingLeft)), Math.round(box.right - parseFloat(style.paddingRight))]
        }
        return { row: inner(row), body: inner(body) }
      })
      if (!edges) continue
      compared++
      expect.soft(edges.row, `page ${route} at ${width}px`).toEqual(edges.body)
    }
  }
  expect(compared).toBeGreaterThan(0)
})
