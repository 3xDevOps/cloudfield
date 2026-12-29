// Activity reads the real workspace log and the real agent-message history,
// and its one Filter popover is a Radix popover holding Radix selects, which
// only a real browser stacks and dismisses the way a person meets them.

import { mkdirSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import { expect, test } from './fixtures'
import { runCoordCLI, waitForCoordCLI } from './harness/coord'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

test.skip(!dockerReachable(), 'the session that writes the log needs a reachable Docker daemon')

test('Activity narrows the log from one filter and switches to agent messages', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', {
    workspace_id: workspaces[0].id,
    harness: 'fake',
    mode: 'headless',
    task: 'write the activity fixture',
  })

  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(alice.url)
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'Activity', exact: true }).click()
  const feed = page.getByRole('region', { name: 'Activity feed' })
  const rows = feed.getByRole('listitem')
  const runState = /Run queued|Session starting|Working|Waiting for agents|Waiting for CI|Waiting for process|Waiting|Needs you|Finished: review|Completed|Failed|Disconnected|Stopped/
  await expect(rows.filter({ hasText: 'Working' }).first()).toBeVisible({ timeout: 120_000 })
  await expect(rows.filter({ hasText: 'Completed' }).first()).toBeVisible()
  await expect(rows.filter({ hasText: 'Session instructions' }).first()).toBeVisible()
  await expect(feed.getByText(/run\.status|needs-attention/)).toHaveCount(0)
  await alice.api.rpc('run.protect', { run_id: run.id, protected: true })
  await alice.api.rpc('run.protect', { run_id: run.id, protected: false })

  // Every read of a filter opens with a probe past the log head; holding or
  // failing it shows what the list holds before the new filter's rows arrive.
  let probe: 'pass' | 'hold' | 'fail' | 'far' = 'pass'
  let pages: 'pass' | 'fail' = 'pass'
  let probes = 0
  let release = () => {}
  let held = Promise.resolve()
  const hold = () => {
    probe = 'hold'
    held = new Promise<void>((resolve) => { release = resolve })
  }
  await page.route('**/api/v1/workspace.timeline', async (route) => {
    if (route.request().postDataJSON().after_seq !== Number.MAX_SAFE_INTEGER) {
      return pages === 'fail' ? route.fulfill({ status: 500 }) : route.continue()
    }
    probes++
    if (probe === 'fail') return route.fulfill({ status: 500 })
    if (probe === 'far') return route.fulfill({ json: { events: [], next_seq: 10_000, more: false } })
    if (probe === 'hold') await held
    return route.continue()
  })
  const filter = page.getByRole('dialog')
  const show = async (option: string) => {
    await page.getByRole('button', { name: /^Filter/ }).click()
    await filter.getByLabel('Show').click()
    await page.getByRole('option', { name: option }).click()
    await page.keyboard.press('Escape')
    await expect(filter).toBeHidden()
  }

  hold()
  await show('Session state')
  await expect(page.getByRole('button', { name: 'Filter, 1 active' })).toBeVisible()
  await expect(feed.getByRole('status', { name: 'Loading activity' })).toBeVisible()
  await expect(rows).toHaveCount(0)
  probe = 'pass'
  release()
  await expect(rows.first()).toBeVisible()
  await expect(rows.filter({ hasNotText: runState })).toHaveCount(0)

  // Session title: a type the finished session no longer writes, so no live
  // event lands in the list.
  probe = 'fail'
  await show('Session title')
  await expect(page.getByRole('alert').filter({ hasText: 'workspace.timeline: 500' })).toBeVisible()
  await expect(rows).toHaveCount(0)
  probe = 'pass'

  // A head far past the window, then a failed first page: Load older stays
  // disabled until a forward page lands, so it never reads under a floor the
  // rows on screen do not reach.
  const older = page.getByRole('button', { name: 'Load older' })
  probe = 'far'
  pages = 'fail'
  await show('Session state')
  await expect(page.getByRole('alert').filter({ hasText: 'workspace.timeline: 500' })).toBeVisible()
  await expect(older).toBeDisabled()
  probe = 'pass'
  pages = 'pass'

  // A live event lands after the probe failed: the next read opens this
  // filter's window at the head, not where Session state's read stopped, so
  // the earlier protection changes show beside the live one.
  probe = 'fail'
  await show('Session protection')
  await expect(page.getByRole('alert').filter({ hasText: 'workspace.timeline: 500' })).toBeVisible()
  await expect(older).toBeDisabled()
  probe = 'pass'
  await alice.api.rpc('run.protect', { run_id: run.id, protected: true })
  await expect(page.getByRole('alert').filter({ hasText: 'workspace.timeline: 500' })).toHaveCount(0)
  const { events: protections } = await alice.api.rpc<{ events: unknown[] }>('workspace.timeline', {
    workspace_id: workspaces[0].id, types: ['run.protected'], after_seq: 0, limit: 200,
  })
  await expect(rows).toHaveCount(protections.length)
  await expect(rows.filter({ hasText: 'You removed the session’s protection' })).toHaveCount(1)

  await show('Session state')
  await expect(rows.first()).toBeVisible()
  await expect(rows.filter({ hasNotText: runState })).toHaveCount(0)

  await page.getByRole('button', { name: 'More activity options' }).click()
  await page.getByRole('menuitemcheckbox', { name: 'Raw events' }).click()
  await expect(rows.first()).toContainText('run.status')
  await expect(rows.first()).toContainText('"to":')

  await page.getByRole('button', { name: 'Filter, 1 active' }).click()
  await filter.getByLabel('Show').click()
  await page.getByRole('option', { name: 'Agent messages' }).click()
  await page.keyboard.press('Escape')
  await expect(page.getByRole('searchbox', { name: 'Search agent messages' })).toBeVisible()
  await expect(page.getByRole('heading', { name: 'No agent messages yet' })).toBeVisible()
  await expect(page.getByText(/coord\.messages\.list/)).toHaveCount(0)

  // Back to the filters the list was read for: their rows stay while they are read again.
  hold()
  const probed = probes
  await show('Session state')
  await expect.poll(() => probes).toBeGreaterThan(probed)
  await expect(rows.first()).toContainText('run.status')
  await expect(feed.getByRole('status', { name: 'Loading activity' })).toHaveCount(0)
  probe = 'pass'
  release()
})

test('Activity shows real agent messages and narrows them to one thread', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  const aliceID = await memberID(alice)
  cloudfield.installAgent(aliceID, 'claude', 'sleep 600')
  cloudfield.installAgent(aliceID, 'codex', 'sleep 600')
  const claudeHome = path.join(cloudfield.server.memberHome(aliceID), '.claude')
  mkdirSync(claudeHome, { recursive: true })
  writeFileSync(path.join(claudeHome, '.credentials.json'), '{}\n')
  cloudfield.giveCodexLogin(aliceID)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run: parent } = await alice.api.rpc<{ run: { id: string } }>('run.launch', {
    workspace_id: workspaces[0].id, task: 'activity message fixture', harness: 'claude', mode: 'tui',
  })
  await waitForCoordCLI(parent.id, cloudfield.server.dataDir)
  const child = runCoordCLI<{ run_id: string }>(parent.id, [
    'subsession', 'start', '--harness', 'codex', '--mode', 'standard', '--purpose', 'Answer one question',
    '--task', 'Answer one question.', '--idempotency-key', 'activity-child',
  ]).run_id
  await waitForCoordCLI(child, cloudfield.server.dataDir)
  runCoordCLI(parent.id, ['send', '--to', child, '--idempotency-key', 'activity-send', '--body', 'Start with the parser.'])
  const { question_id: question } = runCoordCLI<{ question_id: string }>(child, ['ask', '--to', parent.id, '--idempotency-key', 'activity-ask', '--body', 'Which parser?'])
  runCoordCLI(parent.id, ['reply', '--question-id', question, '--idempotency-key', 'activity-reply', '--body', 'The JSON one.'])

  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(alice.url)
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'Activity', exact: true }).click()
  await page.getByRole('button', { name: 'Filter', exact: true }).click()
  await page.getByRole('dialog').getByLabel('Show').click()
  await page.getByRole('option', { name: 'Agent messages' }).click()
  await page.keyboard.press('Escape')

  const history = page.getByRole('region', { name: 'Agent messages' })
  const ask = history.getByRole('article', { name: `Question ${question}` })
  await expect(ask).toBeVisible({ timeout: 30_000 })
  await expect(ask).toContainText('Which parser?')
  await expect(ask.getByRole('img', { name: 'to' })).toBeVisible()
  await expect(ask).toContainText(/Sent|Delivered|Acknowledged/)
  await expect(history.getByRole('article')).toHaveCount(3)

  await page.getByRole('searchbox', { name: 'Search agent messages' }).fill('which')
  await expect(history.getByRole('article')).toHaveCount(1)
  await page.getByRole('searchbox', { name: 'Search agent messages' }).fill('')

  await ask.getByRole('button', { name: 'Thread', exact: true }).click()
  await expect(history.getByRole('article')).toHaveCount(2)
  await expect(history).toContainText('The JSON one.')
  await expect(history).not.toContainText('Start with the parser.')
})
