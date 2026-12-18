// The resource map draws what a server with session VMs reads from its
// host. The suite's server runs sessions in Docker, which has no such
// reading, so these specs plant the answer of system.resource_map and the
// feature in server.info: test data, on a real page and a real layout.

import type { Locator, Page } from '@playwright/test'
import { expect, type Aether } from './fixtures'
import { join, memberID, seedWorkspace } from './harness/setup'

const gib = 1024 ** 3
const amount = (value: number) => ({ value })

function session(run: string, title: string, owner: string, over: object = {}) {
  const part = (kind: string, cpu: number, memory: number, disk: number, named: object = {}) => ({
    kind, cpu: amount(cpu), memory: amount(memory * gib), disk: amount(disk * gib), ...named,
  })
  return {
    kind: 'session', run_id: run, title, owner_id: owner, state: 'awake',
    cpu: amount(2.5), memory: amount(6 * gib), disk: amount(20 * gib),
    parts: [
      part('helper', 1, 2, 3, { run_id: `${run}-a`, title: 'port the cart tests' }),
      part('helper', 0.5, 1, 1, { run_id: `${run}-b`, title: 'check the tax tables' }),
      part('parent', 0.75, 1.5, 0),
      part('shared', 0.25, 1.5, 16),
    ],
    ...over,
  }
}

/** Opens Insights › System for alice with a planted map: limits of 10 vCPUs, 33 GiB and 250 GiB. */
export async function plantResourceMap(page: Page, aether: Aether) {
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server, await aether.seedRepo('project'))
  const bob = await aether.member('bob')
  await join(alice, bob, aether.server)
  const [aliceID, bobID] = [await memberID(alice), await memberID(bob)]
  const map = {
    at_ms: Date.now(),
    interval_ms: 10_000,
    cpu: { limit: 10, used: 8.25, free: 1.75, unavailable: 1 },
    memory: { limit: 33 * gib, used: 28 * gib, free: 5 * gib },
    disk: { limit: 250 * gib, used: 82 * gib, free: 168 * gib, unavailable: 1 },
    sessions: [
      session('run-map-1', 'rewrite the checkout flow', aliceID),
      session('run-map-2', 'fix the flaky upload spec', aliceID, { held: true }),
      session('run-map-3', 'draft the release notes', aliceID),
      { kind: 'session', run_id: 'run-map-4', title: 'profile the importer', owner_id: aliceID, state: 'paused', cpu: amount(0), memory: amount(4 * gib), disk: amount(12 * gib) },
      { kind: 'hidden', owner_id: bobID, cpu: amount(0.5), memory: amount(3 * gib), disk: amount(8 * gib) },
      { kind: 'hidden', cpu: { unavailable: 'not_measured' }, memory: amount(2 * gib), disk: { unavailable: 'not_measured' } },
      { kind: 'other', cpu: amount(0.25), memory: amount(1 * gib), disk: amount(2 * gib) },
    ],
  }
  await page.route('**/api/v1/server.info', async (route) => {
    const info = await (await route.fetch()).json()
    await route.fulfill({ json: { ...info, features: [...(info.features ?? []), 'resource-map'] } })
  })
  await page.route('**/api/v1/system.resource_map', (route) => route.fulfill({ json: map }))
  await page.goto(`${alice.url}&page=insights&id=system`)
  const section = page.getByRole('region', { name: 'Resource map' })
  await expect(section.getByText('28 GB of 33 GB held · 5.0 GB free')).toBeVisible({ timeout: 30_000 })
  return section
}

/**
 * Saves a dark-mode picture once every finite animation has ended. With top, the section's heading sits under the
 * page's sticky bar first.
 */
export async function shoot(page: Page, name: string, top?: Locator) {
  const dir = process.env.CLOUDFIELD_SCREENSHOT_DIR || process.env.AETHER_SCREENSHOT_DIR
  if (!dir) return
  await expect(page.getByText(/^Saved state from/)).toBeHidden()
  await top?.evaluate((node: HTMLElement) => {
    node.style.scrollMarginTop = '96px'
    node.scrollIntoView({ block: 'start', behavior: 'instant' })
  })
  await page.evaluate(() => Promise.all(
    document.getAnimations()
      .filter((a) => a.effect?.getComputedTiming().endTime !== Infinity)
      .map((a) => a.finished.catch(() => {})),
  ))
  await page.screenshot({ path: `${dir}/resource-map-${name}-${page.viewportSize()?.width}.png`, animations: 'disabled' })
}
