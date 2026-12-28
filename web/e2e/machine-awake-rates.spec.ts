// Settings -> Machines against a real server and gateway, with
// server.capacity answered in the browser: no test can make the server
// freeze or save session VMs for memory, so the counters are planted.

import type { Page } from '@playwright/test'
import { expect, test } from './fixtures'
import { seedWorkspace } from './harness/setup'

const gib = 2 ** 30
const at = '2026-11-30T10:00:00Z'

const refusal = { kind: 'refusal', op: 'launch', cause: 'memory', count: 2, used_bytes: 10 * gib, idle_hour_bytes: 2 * gib, last_at: at }

async function plant(page: Page, awake: { day?: number; fortnight?: number }, containers = false, quietDay = false) {
  await page.unroute('**/api/v1/server.capacity')
  const vm = containers ? [refusal] : [
    { kind: 'freeze', op: 'thawed', count: 3, waited_seconds: 90, last_at: at },
    { kind: 'save', op: 'working', count: 4, last_at: at },
    { kind: 'save', op: 'background', cause: 'idle-sleep', count: 6, last_at: at },
    { kind: 'save', op: 'background', cause: 'memory', count: 2, last_at: at },
  ]
  await page.route('**/api/v1/server.capacity', (route) => route.fulfill({ json: {
    memory_total_bytes: 32 * gib, memory_available_bytes: 20 * gib, memory_floor_bytes: 3 * gib, start_memory_bytes: gib / 2,
    server_stall: 0, server_stall_limit: 10, host_stall: 0, host_stall_limit: 60,
    disks: [{ name: 'Cloudfield data filesystem', total_bytes: 500 * gib, free_bytes: 300 * gib, reserve_bytes: 20 * gib }], start_disk_bytes: gib,
    vms: { awake: 3, frozen: 0, paused: 0, saved: 2, stopped: 0, closed: 0 },
    day: quietDay ? [] : vm.slice(0, 2), fortnight: vm,
    awake_vm_seconds_day: awake.day, awake_vm_seconds_fortnight: awake.fortnight,
  } }))
}

// The page reads the machine every 5 seconds, so a row can be replaced between finding it and scrolling to it.
const reveal = (page: Page, label: string) =>
  expect(() => page.getByRole('rowheader', { name: new RegExp(`^${label}`) }).evaluate((row) => row.scrollIntoView({ block: 'start' }), undefined, { timeout: 2_000 })).toPass()

const cells = (page: Page, label: string) =>
  page.getByRole('table').first().getByRole('row').filter({ has: page.getByRole('rowheader', { name: new RegExp(`^${label}`) }) }).getByRole('cell')

test('an admin sees freezes and saves per awake VM hour, totals before the awake time is known, and no VM rows on a container server', async ({ page, cloudfield }, testInfo) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  await plant(page, { day: 1_440, fortnight: 360_000 })
  await page.goto(`${alice.url}&page=settings&id=machines`)
  await reveal(page, 'Launches refused')

  await expect(cells(page, 'Awake VM hours')).toHaveText(['0.4 h', '100 h'])
  await expect(cells(page, 'Seconds frozen per awake VM hour')).toHaveText(['230rate from 0.4 h', '0.9'])
  await expect(cells(page, 'Saves with a background shell running, per awake VM hour')).toHaveText(['0rate from 0.4 h', '0.08'])
  await reveal(page, 'Awake VM hours')
  await testInfo.attach('machines-rates', { body: await page.screenshot(), contentType: 'image/png' })

  await plant(page, { fortnight: 360_000 }, false, true)
  await page.reload()
  await expect(cells(page, 'Awake VM hours')).toHaveText(['0 h', '100 h'])
  await expect(cells(page, 'Seconds frozen per awake VM hour')).toHaveText(['0', '0.9'])
  await reveal(page, 'Awake VM hours')
  await testInfo.attach('machines-mixed', { body: await page.screenshot(), contentType: 'image/png' })

  await plant(page, {})
  await page.reload()
  await expect(cells(page, 'Awake VM hours')).toHaveText(['–', '–'])
  await expect(cells(page, 'Seconds frozen')).toHaveText(['90total', '90total'])
  await reveal(page, 'Awake VM hours')
  await testInfo.attach('machines-totals', { body: await page.screenshot(), contentType: 'image/png' })

  await plant(page, {}, true)
  await page.reload()
  await expect(cells(page, 'Launches refused')).toHaveText(['2', '2'])
  await expect(page.getByRole('rowheader', { name: /^Awake VM hours/ })).toHaveCount(0)
  await reveal(page, 'Launches refused')
  await testInfo.attach('machines-containers', { body: await page.screenshot(), contentType: 'image/png' })
})
