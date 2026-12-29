// Mark all complete on the board, against a real server and gateway. The
// sessions and what the server answers for them are planted in the browser:
// 40 sessions awaiting review cannot be produced in a test. What is under
// test is that one action asks once, leaves a warned session out until it
// is checked, and sends every session in one close. The server's rules are
// internal/sshd/review_finished_test.go's.

import { expect, test } from './fixtures'
import { join, memberID, seedWorkspace } from './harness/setup'

const iso = (minutesAgo: number) => new Date(Date.now() - minutesAgo * 60_000).toISOString()

test('Mark all complete closes 42 finished sessions and one confirmed warned session in one action', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('shop'), 'shop')
  const bob = await cloudfield.member('bob')
  await join(alice, bob, cloudfield.server, 'bob')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const workspace = workspaces[0].id
  const owners = { alice: await memberID(alice), bob: await memberID(bob) }
  const finished = (id: string, task: string, owner: string, minutesAgo: number) => ({
    id, workspace_id: workspace, member_id: owner, account_member_id: owner, task, title: task, harness: 'claude', mode: 'tui',
    status: 'needs-attention', state: 'finished', reason: 'agent reported success', review: 'ready', review_changed_at: iso(minutesAgo),
    status_seq: 3, branch: `cloudfield/${id}`, created_at: iso(minutesAgo + 30), started_at: iso(minutesAgo + 30), finished_at: null, status_changed_at: iso(minutesAgo),
  })
  const own = Array.from({ length: 42 }, (_, i) => finished(`run-done-${i}`, `Finished task ${i}`, owners.alice, 60 + i))
  const warned = finished('run-warned', 'Rename the billing webhooks', owners.alice, 10)
  const theirs = [finished('run-bob-1', 'Profile the checkout page', owners.bob, 20), finished('run-bob-2', 'Fix the footer links', owners.bob, 25)]
  const runs = [...own, warned, ...theirs]
  await page.route('**/api/v1/run.list', (route) => route.fulfill({ json: { runs } }))
  await page.route('**/api/v1/workspace.timeline', (route) => route.fulfill({ json: { events: [], next_seq: 1, more: false } }))
  type Close = { run_id: string; status_seq: number; acknowledge?: string[] }
  const closes: Close[][] = []
  await page.route('**/api/v1/run.review_finished', (route) => {
    const params = route.request().postDataJSON() as { workspace_id?: string; close?: Close[] }
    if (!params.close) {
      expect(params.workspace_id).toBe(workspace)
      return route.fulfill({ json: { others: theirs.length, runs: [
        ...own.map((run) => ({ run_id: run.id, workspace_id: workspace, title: run.title, status_seq: run.status_seq, warnings: [] })),
        { run_id: warned.id, workspace_id: workspace, title: warned.title, status_seq: warned.status_seq, warnings: [
          { kind: 'messages', count: 1, detail: '1 message from run-bob-1 (Profile the checkout page) is unread or arrived in the last 30 minutes. Closing means the agent never reads any still unread', run_ids: ['run-bob-1'] },
        ], acknowledge: ['messages#1'] },
      ] } })
    }
    closes.push(params.close)
    return route.fulfill({ json: { others: 0, runs: params.close.map(({ run_id }) => ({ run_id, status_seq: 3, warnings: [], closed: true })) } })
  })

  await page.setViewportSize({ width: 1568, height: 1000 })
  await page.goto(alice.url)
  const column = page.getByRole('region', { name: 'Finished' })
  await expect(column.getByText('To review', { exact: true })).toBeVisible()
  await column.getByRole('button', { name: 'Mark all complete…' }).click()

  const dialog = page.getByRole('dialog')
  await expect(dialog.getByRole('heading', { name: 'Mark 42 sessions complete?' })).toBeVisible()
  await expect(dialog).toContainText('2 sessions of other members are not included.')
  await expect(dialog.getByRole('heading', { name: '1 has a close warning and is left out' })).toBeVisible()
  await expect(dialog).toContainText('1 message from Profile the checkout page is unread or arrived in the last 30 minutes. Closing means the agent never reads any still unread.')
  await expect(dialog).toContainText('Check a session to close it anyway.')
  await expect(dialog.getByRole('button', { name: 'Cancel' })).toBeFocused()
  await expect(dialog.getByRole('button', { name: '42 without warnings' })).toBeVisible()

  await dialog.getByRole('checkbox', { name: 'Rename the billing webhooks' }).click()
  await expect(dialog.getByRole('heading', { name: '1 has a close warning and is closing anyway' })).toBeVisible()
  await dialog.getByRole('button', { name: 'Mark 43 complete' }).click()

  await expect(page.getByText('Marked 43 complete.')).toBeVisible()
  await expect(dialog).toBeHidden()
  expect(closes).toEqual([[...own.map((run) => ({ run_id: run.id, status_seq: 3 })), { run_id: warned.id, status_seq: 3, acknowledge: ['messages#1'] }]])
})
