// The Awake sessions row against a real gateway and server, which saves and
// answers the settings itself. The settings of a server whose operator owns
// them are answered here: an operator's file is read from a root-owned path.
// The waiting launch's list of awake sessions is answered here too: sessions that are awake need a Docker daemon, and the
// page shows only what launch.waiting.list and server.awake say.

import type { Route } from '@playwright/test'
import type { AwakeSettings, LaunchWaiting, ServerAwake, ServerAwakeSettings } from '../src/lib/types'
import { expect, test } from './fixtures'
import { seedWorkspace } from './harness/setup'

test.use({ serverOptions: { args: ['--awake-settings'] } })

const json = (route: Route, body: unknown) =>
  route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) })

test('a super admin sets how many sessions are awake at once, and the server keeps it', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server, await aether.seedRepo('project'))

  await page.goto(`${alice.url}&page=settings&id=server`)
  const row = page.locator('#awake-sessions')
  await row.scrollIntoViewIfNeeded()
  await expect(row.getByText(/Now: 0 awake, no limit; the server has \d+ (cores|CPU threads \(its cores could not be counted\))\./)).toBeVisible()
  await expect(row.getByLabel('Sessions awake at once')).toHaveAttribute('placeholder', 'No limit')
  await expect(row.getByLabel('Hours a start waits')).toHaveAttribute('placeholder', '24')
  await expect(row.getByRole('button', { name: 'Save' })).toBeDisabled()

  await row.getByLabel('Sessions awake at once').fill('2.5')
  await expect(row.getByRole('alert')).toHaveText('Sessions awake at once must be a whole number, 0 or more.')
  await row.getByLabel('Sessions awake at once').fill('2')
  await row.getByLabel('Hours a start waits').fill('1.5')
  await row.getByRole('switch', { name: 'Limit how fast sessions start' }).click()
  await row.getByRole('button', { name: 'Save' }).click()
  await expect(row.getByText(/Now: 0 awake of 2; the server has \d+ (cores|CPU threads \(its cores could not be counted\))\./)).toBeVisible()

  expect(await alice.api.rpc('server.awake_settings', {})).toMatchObject({
    settings: { max_awake_sessions: 2, start_wait_seconds: 5400, start_brakes: true, cpu_floor: 0 },
    effective: { max_waiting_starts: 8, max_spares: 16 },
  })
  await row.scrollIntoViewIfNeeded()
})

test('where the operator owns the settings, the row shows what is in force and takes no change', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server, await aether.seedRepo('project'))
  const stored: AwakeSettings = {
    max_awake_sessions: 8, max_waiting_starts: 0, start_wait_seconds: 0, cpu_floor: 0, host_cpu_reserve: 0,
    session_slice_weight: 0, max_spares: 0, start_brakes: false,
  }
  const settings: ServerAwakeSettings = {
    settings: stored, awake: 1, cores: 16, managed: true,
    effective: { ...stored, max_awake_sessions: 2, cpu_floor: 0.5, host_cpu_reserve: 2, max_waiting_starts: 8, start_wait_seconds: 86400, max_spares: 4 },
  }
  await page.route('**/api/v1/server.awake_settings', (route) => json(route, settings))

  await page.goto(`${alice.url}&page=settings&id=server`)
  const row = page.locator('#awake-sessions')
  await row.scrollIntoViewIfNeeded()
  await expect(row.getByText(/These are set by your operator\. Now: 1 awake of 2; the server has 16 cores\./)).toBeVisible()
  await expect(row.getByLabel('Sessions awake at once')).toHaveValue('2')
  await expect(row.getByLabel('Sessions awake at once')).toBeDisabled()
  await expect(row.getByLabel('Cores kept per awake session')).toHaveValue('0.5')
  await expect(row.getByLabel('Spare sessions')).toHaveValue('4')
  await expect(row.getByRole('switch', { name: 'Limit how fast sessions start' })).toBeDisabled()
  await expect(row.getByRole('button', { name: 'Save' })).toBeDisabled()
})

test('a launch that waits at the limit lists the awake sessions with who owns each and whether it works', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server, await aether.seedRepo('project'))
  const waiting: LaunchWaiting = {
    id: 'run-waits-1', workspace_id: 'ws-1', harness: 'claude', task: 'add a health check', state: 'waiting',
    refusal: 'Waiting for a free session. 2 of 2 awake.', attempts: 2, passed: 0,
    created_at: new Date(Date.now() - 90_000).toISOString(), expires_at: new Date(Date.now() + 23 * 3_600_000).toISOString(),
  }
  const awake: ServerAwake = {
    awake: 2, limit: 2,
    holding: [
      { run_id: 'run-a', title: 'fix the login page', owner: 'alice', working: true, may_pause: true },
      { run_id: 'run-b', title: 'update the changelog', owner: 'alice', working: false, may_pause: true },
    ],
    others: [],
  }
  await page.route('**/api/v1/launch.waiting.list', (route) => json(route, { waiting: [waiting] }))
  await page.route('**/api/v1/server.awake', (route) => json(route, awake))

  await page.goto(`${alice.url}&run=${waiting.id}`)
  await expect(page.getByRole('heading', { name: 'Waiting for room on the server' })).toBeVisible()
  await expect(page.getByText('Waiting for a free session. 2 of 2 awake.')).toBeVisible()
  const list = page.getByRole('list', { name: 'Awake sessions' })
  await expect(list.getByRole('listitem')).toHaveText([/fix the login page.*alice · working/, /update the changelog.*alice · idle/])
  await expect(list.getByRole('button', { name: 'Sleep now' })).toHaveCount(2)
})

test('Sleep now pauses the session and the list goes once one is free', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server, await aether.seedRepo('project'))
  const waiting: LaunchWaiting = {
    id: 'run-waits-1', workspace_id: 'ws-1', harness: 'claude', task: 'add a health check', state: 'waiting',
    refusal: 'Waiting for a free session. 2 of 2 awake.', attempts: 2, passed: 0,
    created_at: new Date(Date.now() - 90_000).toISOString(), expires_at: new Date(Date.now() + 23 * 3_600_000).toISOString(),
  }
  let awake: ServerAwake = {
    awake: 2, limit: 2,
    holding: [{ run_id: 'run-b', title: 'update the changelog', owner: 'alice', working: false, may_pause: true }],
    others: [{ owner: 'bob', count: 1 }],
  }
  const paused: string[] = []
  await page.route('**/api/v1/launch.waiting.list', (route) => json(route, { waiting: [waiting] }))
  await page.route('**/api/v1/server.awake', (route) => json(route, awake))
  await page.route('**/api/v1/run.pause', (route) => {
    paused.push((route.request().postDataJSON() as { run_id: string }).run_id)
    awake = { awake: 1, limit: 2, holding: [], others: awake.others }
    return json(route, {})
  })

  await page.goto(`${alice.url}&run=${waiting.id}`)
  const list = page.getByRole('list', { name: 'Awake sessions' })
  await expect(list).toContainText('1 session of bob')
  await list.getByRole('button', { name: 'Sleep now' }).click()
  await expect(list).toHaveCount(0)
  expect(paused).toEqual(['run-b'])
})
