// Insights › System with more sessions than a test server can run: the
// answers of system.stats and disk are planted, so the blocks, dots and lists
// are laid out by a real browser at real widths.

import type { Page } from '@playwright/test'
import { expect, test, type Cloudfield } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

const GiB = 1024 ** 3
const tasks = ['port the cart tests', 'fix the flaky upload spec', 'draft the release notes', 'profile the importer', 'speed up the search index', 'check the tax tables', 'split the settings page', 'retry failed webhooks']
const overflowX = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)

test.use({ colorScheme: 'dark' })

async function plant(page: Page, cloudfield: Cloudfield, count: number) {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  const owner = await memberID(alice)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const title = (i: number) => `${tasks[i % tasks.length]} ${i + 1}`
  const containers = Array.from({ length: count }, (_, i) => {
    const memory = (0.2 + 5.6 * ((i * 37) % count / count) ** 3) * GiB
    return { owner_kind: 'run', owner_id: `run-use-${i}`, member_id: owner, title: title(i), status: 'running', cpu_cores: 0.02, cpu_limit_cores: 4, memory_bytes: memory, host_memory_bytes: memory + GiB, memory_limit_bytes: 6 * GiB, pids: 40, pids_limit: 4096 }
  })
  const sessions = containers.map((c, i) => ({
    run_id: c.owner_id, bytes: (30 / (1 + i * 0.35)) * GiB, ...(i % 7 === 3 ? { kept: true } : { limit_bytes: 32 * GiB }),
  }))
  // Finished sessions the first list leaves out: the page asks for them by id to name their blocks.
  const at = new Date(Date.now() - 3_600_000).toISOString()
  const runs = containers.map((c, i) => ({
    id: c.owner_id, workspace_id: workspaces[0].id, member_id: owner, account_member_id: owner, task: title(i), title: title(i), harness: 'claude', mode: 'tui',
    status: 'completed', status_seq: 5, branch: `cloudfield/${c.owner_id}`, created_at: at, started_at: at, finished_at: at, status_changed_at: at, sandbox: { state: 'none' },
  }))
  await page.route('**/api/v1/run.list', (route) => {
    const { ids } = (route.request().postDataJSON() ?? {}) as { ids?: string[] }
    return ids ? route.fulfill({ json: { runs: runs.filter((r) => ids.includes(r.id)) } }) : route.fallback()
  })
  await page.route('**/api/v1/run.get', (route) => route.fulfill({ json: { run: runs.find((r) => r.id === route.request().postDataJSON().run_id) } }))
  await page.route('**/api/v1/system.stats', async (route) => {
    const response = await route.fetch()
    await route.fulfill({ response, json: { ...(await response.json()), containers_at_ms: Date.now(), containers, others: undefined, containers_error: undefined } })
  })
  await page.route('**/api/v1/disk', async (route) => {
    const response = await route.fetch()
    await route.fulfill({ response, json: { ...(await response.json()), sessions } })
  })

  await page.goto(`${alice.url}&page=insights&id=system`)
  const memory = page.getByRole('region', { name: 'Resources by session' })
  await memory.getByRole('tab', { name: 'Memory' }).click({ timeout: 30_000 })
  const disk = page.getByRole('region', { name: 'Sessions by size' })
  return { memory, disk, piles: memory.getByRole('group', { name: 'Sandboxes by memory used' }), map: disk.getByRole('group', { name: 'Map of sessions by size' }) }
}

test('Insights › System draws hundreds of sessions by disk and memory, opens one and lists the small ones', async ({ page, cloudfield }, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const { memory, disk, piles, map } = await plant(page, cloudfield, 300)
  const gray = map.getByRole('button', { name: /smaller sessions/ })
  const dots = piles.locator('[data-point]')

  for (const width of [1440, 360]) {
    await page.setViewportSize({ width, height: 900 })
    // A dot for every sandbox, or the pile says how many it had no room for.
    await expect.poll(async () => {
      const more = await piles.getByText(/^\+\d+ more$/).allTextContents()
      return (await dots.count()) + more.reduce((sum, text) => sum + parseInt(text.slice(1)), 0)
    }).toBe(300)
    const spilled = await piles.evaluate((plot) => {
      const box = plot.getBoundingClientRect()
      return [...plot.querySelectorAll('[data-point]')].filter((dot) => {
        const r = dot.getBoundingClientRect()
        return r.top < box.top || r.left < box.left || r.right > box.right
      }).length
    })
    expect(spilled).toBe(0)
    await memory.scrollIntoViewIfNeeded()
    await memory.screenshot({ path: testInfo.outputPath(`memory-${width}.png`), animations: 'disabled' })

    await expect(gray).toBeVisible()
    const least = await map.locator('[data-point]').evaluateAll((blocks) => Math.min(...blocks.map((b) => Math.min(b.getBoundingClientRect().width, b.getBoundingClientRect().height))))
    expect(least).toBeGreaterThanOrEqual(26)
    await disk.screenshot({ path: testInfo.outputPath(`disk-${width}.png`), animations: 'disabled' })
    expect(await overflowX(page)).toBe(0)
  }

  await page.setViewportSize({ width: 1440, height: 900 })
  await dots.last().hover()
  await expect(page.getByRole('tooltip')).toContainText(/GB of 6\.0 GB limit/)
  await page.screenshot({ path: testInfo.outputPath('memory-hover.png'), animations: 'disabled' })

  const largest = map.getByRole('button', { name: /^port the cart tests 1, Completed .*30\.0 GB of 32\.0 GB, Near its limit$/ })
  await largest.hover()
  await expect(page.getByRole('tooltip')).toContainText(/port the cart tests 1.*\/ project.*30\.0 GB of 32\.0 GB.*Near its limit/)
  await page.screenshot({ path: testInfo.outputPath('disk-hover.png'), animations: 'disabled' })

  const count = Number((await gray.getAttribute('aria-label'))!.match(/^\d+/)![0])
  await gray.click()
  const list = disk.getByRole('list', { name: 'Sessions by size' })
  await expect(list.getByRole('listitem')).toHaveCount(count)
  expect(await list.evaluate((l) => l.scrollHeight > l.clientHeight && l.clientHeight <= 320)).toBe(true)
  await disk.screenshot({ path: testInfo.outputPath('disk-small-listed.png'), animations: 'disabled' })

  await largest.click()
  await expect(page.locator('[data-slot="pane-header"]').getByRole('heading', { name: 'port the cart tests 1' })).toBeVisible()
})

test('a few sessions get short charts with room for their names', async ({ page, cloudfield }, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const { memory, disk, map } = await plant(page, cloudfield, 3)
  await expect(map.getByText('draft the release notes 3')).toBeVisible()
  await memory.screenshot({ path: testInfo.outputPath('few-memory.png'), animations: 'disabled' })
  await disk.screenshot({ path: testInfo.outputPath('few-disk.png'), animations: 'disabled' })
})

test.describe('on a phone', () => {
  test.use({ viewport: { width: 412, height: 839 }, hasTouch: true, isMobile: true })

  test('blocks are large enough to tap, and a tap over the small dots lists their range', async ({ page, cloudfield }, testInfo) => {
    const { memory, disk, piles, map } = await plant(page, cloudfield, 300)
    const blocks = map.locator('[data-point]')
    await expect.poll(() => blocks.count()).toBeGreaterThan(15)
    const least = await blocks.evaluateAll((all) => Math.min(...all.map((b) => Math.min(b.getBoundingClientRect().width, b.getBoundingClientRect().height))))
    expect(least).toBeGreaterThanOrEqual(42)
    await memory.evaluate((e) => e.scrollIntoView())
    await page.screenshot({ path: testInfo.outputPath('phone-memory.png'), animations: 'disabled' })
    await disk.evaluate((e) => e.scrollIntoView())
    await page.screenshot({ path: testInfo.outputPath('phone-disk.png'), animations: 'disabled' })

    await map.getByRole('button', { name: /smaller sessions/ }).tap()
    await expect(disk.getByRole('list', { name: 'Sessions by size' }).getByRole('listitem').first()).toBeInViewport()
    await page.screenshot({ path: testInfo.outputPath('phone-disk-listed.png'), animations: 'disabled' })

    await piles.scrollIntoViewIfNeeded()
    const box = (await piles.boundingBox())!
    await page.touchscreen.tap(box.x + 30, box.y + 180)
    await expect(memory.getByText(/^Showing \d+ sandboxes using 0-/)).toBeVisible()
    expect(await overflowX(page)).toBe(0)
  })
})
