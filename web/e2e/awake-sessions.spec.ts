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

test('a super admin sets how many sessions are awake at once, and the server keeps it', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))

  await page.goto(`${alice.url}&page=settings&id=server`)
  const row = page.locator('#awake-sessions')
  await row.scrollIntoViewIfNeeded()
  const now = row.locator('dt:has-text("Awake now") + dd')
  await expect(now).toHaveText('0, no limit')
  await expect(row.locator('dt:has-text("Server") + dd')).toHaveText(/^\d+ (cores|CPU threads \(its cores could not be counted\))$/)
  await expect(row.getByText(/With the settings in force: 6 a minute, 30 an hour and 120 a day\./)).toBeVisible()
  await expect(row.getByLabel('Sessions awake at once')).toHaveAttribute('placeholder', 'Default: no limit')
  await expect(row.getByLabel('Hours a start waits')).toHaveAttribute('placeholder', 'Default: 24')
  await expect(row.getByRole('button', { name: 'Save' })).toBeDisabled()

  await row.getByLabel('Sessions awake at once').fill('2.5')
  await expect(row.getByRole('alert')).toHaveText('Sessions awake at once must be a whole number, 0 or more.')
  await row.getByLabel('Sessions awake at once').fill('2')
  await row.getByLabel('Hours a start waits').fill('1.5')
  await expect(row.getByRole('status')).toHaveText('Unsaved changes. Save keeps every field and the switch.')
  await row.getByRole('switch', { name: 'Limit how fast sessions start' }).click()
  await row.getByRole('button', { name: 'Save' }).click()
  await expect(now).toHaveText('0 of 2')
  await expect(row.getByRole('status')).toHaveText('Save keeps every field and the switch.')

  expect(await alice.api.rpc('server.awake_settings', {})).toMatchObject({
    settings: { max_awake_sessions: 2, start_wait_seconds: 5400, start_brakes: true, cpu_floor: 0 },
    effective: { max_waiting_starts: 8, max_spares: 16 },
  })
  await row.scrollIntoViewIfNeeded()
})

test('where the operator owns the settings, the row shows what is in force and takes no change', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  const stored: AwakeSettings = {
    max_awake_sessions: 8, max_waiting_starts: 0, start_wait_seconds: 0, cpu_floor: 0, host_cpu_reserve: 0,
    session_slice_weight: 0, max_spares: 0, start_brakes: false,
  }
  const settings: ServerAwakeSettings = {
    settings: stored, awake: 1, cores: 16, managed: true, start_limits: { minute: 6, hour: 30, day: 120 },
    effective: { ...stored, max_awake_sessions: 2, cpu_floor: 0.5, host_cpu_reserve: 2, max_waiting_starts: 8, start_wait_seconds: 86400, max_spares: 4 },
    defaults: { ...stored, max_awake_sessions: 2, cpu_floor: 0.5, host_cpu_reserve: 2, max_waiting_starts: 8, start_wait_seconds: 86400, max_spares: 4 },
  }
  await page.route('**/api/v1/server.awake_settings', (route) => json(route, settings))

  await page.goto(`${alice.url}&page=settings&id=server`)
  const row = page.locator('#awake-sessions')
  await row.scrollIntoViewIfNeeded()
  await expect(row.getByText(/These are set by your operator\./)).toBeVisible()
  await expect(row.locator('dt:has-text("Awake now") + dd')).toHaveText('1 of 2')
  await expect(row.getByLabel('Sessions awake at once')).toHaveValue('2')
  await expect(row.getByLabel('Sessions awake at once')).toBeDisabled()
  await expect(row.getByLabel('Minimum cores per awake session')).toHaveValue('0.5')
  await expect(row.getByLabel('Spare sessions')).toHaveValue('4')
  await expect(row.getByRole('switch', { name: 'Limit how fast sessions start' })).toBeDisabled()
  await expect(row.getByRole('button', { name: 'Save' })).toHaveCount(0)
})

test('a launch that waits at the limit lists the awake sessions with who owns each and whether it works', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  const waiting: LaunchWaiting = {
    id: 'run-waits-1', workspace_id: 'ws-1', harness: 'claude', task: 'add a health check', state: 'waiting',
    refusal: 'Waiting for a free session. 2 of 2 awake.', attempts: 2, passed: 0,
    created_at: new Date(Date.now() - 90_000).toISOString(), expires_at: new Date(Date.now() - 90_000 + 5_400_000).toISOString(),
  }
  const awake: ServerAwake = {
    awake: 2, limit: 2,
    holding: [
      { run_id: 'run-a', title: 'fix the login page', owner: 'bob', working: true, may_pause: true },
      { run_id: 'run-b', title: 'update the changelog', owner: 'dana', working: false, may_pause: true },
    ],
    others: [],
  }
  await page.route('**/api/v1/launch.waiting.list', (route) => json(route, { waiting: [waiting] }))
  await page.route('**/api/v1/server.awake', (route) => json(route, awake))

  await page.goto(`${alice.url}&run=${waiting.id}`)
  await expect(page.getByRole('heading', { name: 'Waiting for room on the server' })).toBeVisible()
  await expect(page.getByText('Waiting for a free session. 2 of 2 awake.')).toBeVisible()
  const list = page.getByRole('list', { name: 'Awake sessions' })
  await expect(list.getByRole('listitem')).toHaveText([/fix the login page.*Working.*bob/, /update the changelog.*Idle.*dana/])
  await expect(page.getByText('Awake now on this server: 2 of 2')).toBeVisible()
  await expect(list.getByRole('button', { name: 'Sleep now', exact: true })).toHaveCount(1)

  // A session at work is asked about before it is interrupted.
  await list.getByRole('button', { name: 'Sleep now…' }).click()
  const ask = page.getByRole('alertdialog', { name: 'Put a working session to sleep?' })
  await expect(ask).toContainText('“fix the login page” of bob is working.')
  await ask.getByRole('button', { name: 'Keep it working' }).click()
  await expect(ask).toHaveCount(0)
})

test('Sleep now pauses the session and the list goes once one is free', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  const waiting: LaunchWaiting = {
    id: 'run-waits-1', workspace_id: 'ws-1', harness: 'claude', task: 'add a health check', state: 'waiting',
    refusal: 'Waiting for a free session. 2 of 2 awake.', attempts: 2, passed: 0,
    created_at: new Date(Date.now() - 90_000).toISOString(), expires_at: new Date(Date.now() - 90_000 + 5_400_000).toISOString(),
  }
  let awake: ServerAwake = {
    awake: 2, limit: 2,
    holding: [{ run_id: 'run-b', title: 'update the changelog', owner: 'dana', working: false, may_pause: true }],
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
