// A request asked late in a long turn is aged from when it was asked: the
// acpmock agent of one session asks permission, a second session asks, and
// the first, once answered, asks again in the same turn. Its row and card
// then show the second request's time and sort after the other session.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

interface Asking {
  pending_inputs?: { id: string }[]
  needs_you_since?: string
}

test('a request asked late in a turn shows its own age and sorts by it', async ({ page, aether }) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server.addr, await aether.seedRepo('project'))
  await aether.installACPMock(alice, await memberID(alice))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const launch = async (task: string, prompt: string) => {
    const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id: workspaces[0].id, harness: 'mock', mode: 'acp', task })
    await alice.api.rpc('run.inject', { run_id: run.id, message: prompt, idempotency_key: `${task} prompt` })
    return run.id
  }
  const get = async (id: string) => (await alice.api.rpc<{ run: Asking }>('run.get', { run_id: id })).run
  const asking = async (id: string) => {
    await expect.poll(async () => (await get(id)).pending_inputs?.length ?? 0, { timeout: 180_000 }).toBe(1)
    return get(id)
  }

  const late = await launch('Late request', 'ask permission twice')
  const first = await asking(late)
  const early = await launch('Early request', 'ask permission')
  const earlySince = (await asking(early)).needs_you_since!

  await page.goto(alice.url)
  const needsYou = page.locator('#sidebar-group-needs-you [data-run-row]')
  const order = () => needsYou.evaluateAll((rows) => rows.map((row) => row.getAttribute('aria-label') ?? ''))
  await expect.poll(async () => (await order()).length).toBe(2)

  await alice.api.rpc('run.input.respond', { run_id: late, request_id: first.pending_inputs![0].id, option_id: 'allow' })
  await expect.poll(async () => (await get(late)).pending_inputs?.[0]?.id ?? first.pending_inputs![0].id).not.toBe(first.pending_inputs![0].id)
  const lateSince = (await get(late)).needs_you_since!
  expect(Date.parse(lateSince)).toBeGreaterThan(Date.parse(earlySince))

  await expect.poll(async () => (await order()).map((label) => (label.includes('Late request') ? 'late' : 'early'))).toEqual(['early', 'late'])
  await expect(needsYou.filter({ hasText: 'Late request' }).locator('time')).toHaveAttribute('datetime', lateSince)
  await expect(page.locator(`main [data-run-id="${late}"] time`).first()).toHaveAttribute('datetime', lateSince)

  // A fresh read of the page ages it the same way.
  await page.reload()
  await expect.poll(async () => (await order()).map((label) => (label.includes('Late request') ? 'late' : 'early'))).toEqual(['early', 'late'])
  await expect(needsYou.filter({ hasText: 'Late request' }).locator('time')).toHaveAttribute('datetime', lateSince)
})
