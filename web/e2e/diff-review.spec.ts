// Review comments on the Changes view against a real server: the agent writes
// a file, the reviewer comments on a line and on a dragged range, and the one
// message they become reaches the agent's terminal. A snapshot that fails
// shows its error beside the diff until the next one succeeds. A message the
// reviewer sends becomes a point the diff can start from.

import { renameSync, rmSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'
import { SessionViews } from './pages/session-views'

// Writes the file under review, then echoes each line its terminal receives.
const agent = `sleep 1
printf 'first\\nsecond\\nthird\\n' > review.txt
echo agent-ready
while IFS= read -r line; do
  echo "agent read: $line"
done`

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

test('comments on the diff reach the agent as one message', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  const repo = await aether.seedRepo('project')
  await seedWorkspace(alice, aether.server.addr, repo)
  aether.installAgent(await memberID(alice), 'claude', agent)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', {
    workspace_id: workspaces[0].id,
    harness: 'claude',
    task: 'write the file under review',
  })

  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(`${alice.url}&run=${run.id}&view=changes`)
  const file = page.getByRole('region', { name: 'review.txt' })
  const refresh = page.getByRole('button', { name: 'Refresh', exact: true })
  await expect(async () => {
    await refresh.click()
    await expect(file).toBeVisible({ timeout: 2000 })
  }).toPass({ timeout: 3 * 60 * 1000 })
  await expect(page.getByRole('group', { name: 'Review' })).toHaveCount(0)

  const gutter = (code: string) => file.locator('[data-line]').filter({ hasText: code }).locator('[data-slot="line-gutter"]')
  await gutter('second').click()
  await page.getByRole('textbox', { name: 'Comment on review.txt:2' }).fill('say why')
  await page.getByRole('button', { name: 'Comment', exact: true }).click()
  await expect(file.getByRole('article', { name: 'Comment on review.txt:2' })).toContainText('say why')

  await gutter('first').hover()
  await page.mouse.down()
  await gutter('third').hover()
  await page.mouse.up()
  const range = page.getByRole('textbox', { name: 'Comment on review.txt:1-3' })
  await expect(range).toBeFocused()
  await range.fill('tighten these')
  await range.press('ControlOrMeta+Enter')

  const bar = page.getByRole('group', { name: 'Review' })
  await expect(bar).toContainText('2 comments')
  await bar.getByRole('button', { name: 'Send to agent', exact: true }).click()
  // The owner of a run nobody controls sends at once, so this beats the 45
  // seconds a message without the lease would wait.
  await expect(bar.getByRole('status')).toContainText(/^Sent 2 comments to /)
  await expect(file.getByRole('article')).toHaveCount(0)

  const { messages } = await alice.api.rpc<{ messages: { kind: string; body: string; state: string }[] }>(
    'run.room.list', { workspace_id: workspaces[0].id, run_id: run.id },
  )
  expect(messages.filter((message) => message.kind === 'steer_request')).toEqual([expect.objectContaining({
    state: 'sent',
    body: [
      "2 review comments on your changes. Each quotes the diff lines it is about; line numbers are the new file's unless marked removed.",
      '',
      '1. review.txt:1-3',
      '```diff',
      '+first',
      '+second',
      '+third',
      '```',
      'tighten these',
      '',
      '2. review.txt:2',
      '```diff',
      '+second',
      '```',
      'say why',
    ].join('\n'),
  })])

  await bar.getByRole('button', { name: 'Open the chat', exact: true }).click()
  const views = new SessionViews(page)
  await expect(views.tab('Chat')).toHaveAttribute('aria-selected', 'true')
  await expect(page.getByRole('log', { name: 'Chat' })).toContainText('tighten these')

  await views.show('Terminal')
  await expect(page.locator('.xterm-rows:not([data-aether-frozen-view] *)')).toContainText('agent read: say why')
})

test('a failed snapshot says the diff is not current until one succeeds', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  const repo = await aether.seedRepo('project')
  await seedWorkspace(alice, aether.server.addr, repo)
  aether.installAgent(await memberID(alice), 'claude', agent)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', {
    workspace_id: workspaces[0].id,
    harness: 'claude',
    task: 'write the file under review',
  })

  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(`${alice.url}&run=${run.id}&view=changes`)
  const refresh = page.getByRole('button', { name: 'Refresh', exact: true })
  await expect(async () => {
    await refresh.click()
    await expect(page.getByRole('region', { name: 'review.txt' })).toBeVisible({ timeout: 2000 })
  }).toPass({ timeout: 3 * 60 * 1000 })

  // A file in place of the session's snapshot store fails every snapshot.
  const checkout = path.join(aether.server.dataDir, 'checkouts', run.id)
  renameSync(`${checkout}.diffsnap`, `${checkout}.away`)
  writeFileSync(`${checkout}.diffsnap`, '')
  writeFileSync(path.join(checkout, 'later.txt'), 'later\n')
  const line = new SessionViews(page).panel('Changes').getByText(/^Diff not current since .+: .+/)
  await expect(line).toBeVisible({ timeout: 60_000 })

  rmSync(`${checkout}.diffsnap`)
  renameSync(`${checkout}.away`, `${checkout}.diffsnap`)
  await expect(line).toBeHidden({ timeout: 60_000 })
})

test('the diff since a message leaves out what the session had changed before it', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  const repo = await aether.seedRepo('project')
  await seedWorkspace(alice, aether.server.addr, repo)
  // Writes one file, then a second once a message arrives.
  aether.installAgent(await memberID(alice), 'claude', `sleep 1
printf 'first\\n' > before.txt
echo agent-ready
while IFS= read -r line; do
  printf 'second\\n' > after.txt
done`)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', {
    workspace_id: workspaces[0].id,
    harness: 'claude',
    task: 'write two files',
  })

  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(`${alice.url}&run=${run.id}&view=changes`)
  const refresh = page.getByRole('button', { name: 'Refresh', exact: true })
  const shows = async (name: string) =>
    expect(async () => {
      await refresh.click()
      await expect(page.getByRole('region', { name })).toBeVisible({ timeout: 2000 })
    }).toPass({ timeout: 3 * 60 * 1000 })
  await shows('before.txt')
  // The diff since the message starts at the last recorded snapshot, which trails the file by seconds.
  await expect.poll(async () => {
    const page = await alice.api.rpc<{ events: { payload: { tree?: string; files?: { path: string }[] } }[] }>(
      'workspace.timeline', { workspace_id: workspaces[0].id, run_id: run.id, types: ['run.diff'], newest: true },
    )
    return page.events.some((event) => event.payload.tree && event.payload.files?.some((file) => file.path === 'before.txt'))
  }, { timeout: 60_000 }).toBe(true)

  await alice.api.rpc('run.inject', { run_id: run.id, message: 'now write the second file', idempotency_key: `compare-${run.id}` })
  await shows('after.txt')

  await page.getByRole('button', { name: 'All changes', exact: true }).click()
  await page.getByRole('option', { name: /now write the second file/ }).click()
  await expect(page.getByRole('button', { name: /^Since / })).toBeVisible()
  await expect(page.getByRole('region', { name: 'after.txt' })).toBeVisible()
  await expect(page.getByRole('region', { name: 'before.txt' })).toHaveCount(0)

  await page.getByRole('button', { name: /^Since / }).click()
  await page.getByRole('option', { name: /^All changes/ }).click()
  await expect(page.getByRole('region', { name: 'before.txt' })).toBeVisible()
})
