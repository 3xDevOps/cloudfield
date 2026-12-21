// Every page of the dashboard at the two common phone widths: the page never
// scrolls sideways, no control a finger hits is under 24px either way, and
// every button and link has a name. The pages are the routes the app
// registers in web/src/routes, the Settings pages its phone nav lists and
// the views a session's tabs offer, so a new page is scanned without an edit
// here. A page's view switch and actions sit on its content's side edges up
// to the 768px phone limit.

import { readdirSync, readFileSync } from 'node:fs'
import path from 'node:path'

import type { Page } from '@playwright/test'

import { repoRoot } from './harness/paths'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'
import { expect, test } from './mobile'

function registeredRoutes(): string[] {
  const dir = path.join(repoRoot, 'web', 'src', 'routes')
  const names = new Set<string>()
  for (const file of readdirSync(dir, { recursive: true, encoding: 'utf8' })) {
    if (!/\.tsx?$/.test(file) || /\.test\.tsx?$/.test(file)) continue
    for (const found of readFileSync(path.join(dir, file), 'utf8').matchAll(/registerRoute\('([^']+)'/g)) names.add(found[1])
  }
  return [...names].sort()
}

async function layoutProblems(page: Page): Promise<string[]> {
  const found = await page.evaluate(() => {
    const problems: string[] = []
    const root = document.documentElement
    if (root.scrollWidth > root.clientWidth) problems.push(`scrolls sideways by ${root.scrollWidth - root.clientWidth}px`)
    const controls = document.querySelectorAll<HTMLElement>(
      'button, a[href], input:not([type=hidden]):not([type=file]), select, textarea, [role=button], [role=tab], [role=link], [role=checkbox], [role=switch], [role=radio], [role=menuitem], [role=combobox], [role=option], [role=slider]',
    )
    for (const control of controls) {
      if (control.closest('[aria-hidden=true], [inert]') || !control.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true })) continue
      const box = control.getBoundingClientRect()
      const style = getComputedStyle(control)
      // A visually hidden control (Skip to content until it has focus) and a link inside a sentence are exempt, as WCAG 2.5.8 allows.
      if (box.width <= 1 || box.height <= 1 || style.clipPath === 'inset(50%)' || style.display === 'inline') continue
      // A control may reach past its drawn box with an absolutely placed ::after.
      const reach = getComputedStyle(control, '::after')
      const placed = reach.position === 'absolute'
      const width = Math.max(box.width, placed ? parseFloat(reach.width) || 0 : 0)
      const height = Math.max(box.height, placed ? parseFloat(reach.height) || 0 : 0)
      if (width < 24 || height < 24) {
        const name = (control.getAttribute('aria-label') ?? control.textContent ?? '').trim().slice(0, 40)
        problems.push(`${control.getAttribute('role') ?? control.tagName.toLowerCase()} "${name}" is ${Math.round(width)}x${Math.round(height)}px`)
      }
    }
    return problems
  })
  for (const role of ['button', 'link'] as const) {
    const unnamed = await page.getByRole(role, { name: /^$/ }).evaluateAll((elements) =>
      elements.filter((element) => element.checkVisibility()).map((element) => element.outerHTML.slice(0, 160)))
    found.push(...unnamed.map((html) => `${role} with no name: ${html}`))
  }
  return found
}

for (const width of [360, 412]) {
  test(`every page fits a ${width}px phone`, async ({ page, aether }) => {
    test.setTimeout(10 * 60 * 1000)
    await page.setViewportSize({ width, height: 800 })
    const alice = await aether.member('alice')
    const repo = await aether.seedRepo('project')
    await seedWorkspace(alice, aether.server, repo)
    const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
    const workspace = workspaces[0].id
    let runID: string | undefined
    if (dockerReachable()) {
      await aether.installACPMock(alice, await memberID(alice))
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
      expect.soft(await layoutProblems(page), `${where} at ${width}px`).toEqual([])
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

test('a page\'s view switch and actions line up with its content', async ({ page, aether }) => {
  test.setTimeout(5 * 60 * 1000)
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server, await aether.seedRepo('project'))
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
