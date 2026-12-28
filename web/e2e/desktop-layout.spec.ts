// Every page of the dashboard from a narrow laptop to an ultrawide window:
// the page never scrolls sideways, no visible text is cut by its box without
// an ellipsis, and every page with a title starts it at the same place. A
// session with a long, unbroken name is open, so its rows, cards and tabs are
// scanned too. The pages are the routes the app registers, the Settings
// pages its nav lists and the views a session offers.

import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'
import { expect, test } from './fixtures'
import { clippedText, registeredRoutes } from './layout-scan'

const widths = [1024, 1180, 1440, 1920, 2560]

test('every page fits every desktop width, and page titles line up', async ({ page, cloudfield }) => {
  test.setTimeout(20 * 60 * 1000)
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const workspace = workspaces[0].id
  let runID: string | undefined
  if (dockerReachable()) {
    await cloudfield.installACPMock(alice, await memberID(alice))
    const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', {
      workspace_id: workspace,
      harness: 'mock',
      mode: 'acp',
      task: 'Fix https://example.invalid/an/extremely/long/unbroken/path/segment/that/never/wraps/anywhere/because/it/has/no/spaces.ts',
    })
    runID = run.id
  }

  for (const width of widths) {
    await page.setViewportSize({ width, height: 900 })
    // A side panel narrows the main panel and so moves its centred column: compare pages whose main panels match.
    const titles = new Map<number, Record<string, number>>()
    const scan = async (where: string) => {
      await expect(page.locator('#main h1').first()).toBeAttached()
      // Pages fill in from live reads after their first paint.
      await page.waitForTimeout(1500)
      const sideways = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
      expect.soft(sideways, `${where} at ${width}px scrolls sideways`).toBeLessThanOrEqual(0)
      expect.soft(await clippedText(page), `${where} at ${width}px`).toEqual([])
    }

    for (const route of registeredRoutes()) {
      if (route === 'run') {
        if (!runID) continue
        await page.goto(`${alice.url}&run=${runID}&view=session`)
        await expect(page.getByRole('log', { name: 'Chat' }).getByText('pong').first()).toBeVisible({ timeout: 180_000 })
        await scan('session chat')
        for (const view of ['trace', 'changes', 'files', 'terminal', 'browser']) {
          await page.goto(`${alice.url}&run=${runID}&view=${view}`)
          await scan(`session view ${view}`)
        }
        continue
      }
      await page.goto(`${alice.url}&page=${route}${route === 'workspace' ? `&id=${workspace}` : ''}`)
      await scan(`page ${route}`)
      const title = page.locator('#main p.text-page-title').first()
      if (route !== 'settings' && await title.isVisible()) {
        const main = Math.round((await page.locator('#main').boundingBox())!.width)
        titles.set(main, { ...titles.get(main), [route]: Math.round((await title.boundingBox())!.x) })
      }
      if (route !== 'settings') continue
      const categories = await page.locator('[data-settings-category]').evaluateAll((rows) => rows.map((row) => row.getAttribute('data-settings-category')!))
      expect(categories.length).toBeGreaterThan(0)
      for (const category of categories) {
        await page.goto(`${alice.url}&page=settings&id=${category}`)
        await scan(`settings ${category}`)
      }
    }

    const compared = [...titles.values()].filter((pages) => Object.keys(pages).length > 1)
    expect(compared.length).toBeGreaterThan(0)
    for (const pages of compared) {
      const first = Object.values(pages)[0]
      expect.soft(pages, `page titles at ${width}px`).toEqual(Object.fromEntries(Object.keys(pages).map((route) => [route, first])))
    }
  }
})
