// An ended session whose branch Cloudfield did not publish, against a real
// server and gateway. A publish refused at the workspace's bound needs a
// session's commits over it, so the session's record, with the server's
// publish_note, is answered here; what is under test is that the page
// shows the note under the session's header, apart from the reason.

import { expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

const note = 'Cloudfield did not publish branch cloudfield/run-export-retry-1: its new commits are 612368384 bytes, over 536870912 bytes (512 MiB), this workspace\'s bound. ' +
  'The commits stay with the session\'s checkout, and the server, when it starts and then every hour, publishes them once the bound is raised. ' +
  'To raise it, an operator runs on the server: sudo git -C /var/lib/aether/repos/ws-example.git config receive.maxInputSize <bytes>'

test('an ended session shows the branch Cloudfield did not publish under its header', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server.addr, await aether.seedRepo('shop'), 'shop')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const owner = await memberID(alice)
  const at = new Date(Date.now() - 20 * 60_000).toISOString()
  const run = {
    id: 'run-export-retry-1', workspace_id: workspaces[0].id, member_id: owner, account_member_id: owner,
    task: 'Add retry to the nightly export job', title: 'Add retry to the nightly export job', harness: 'claude', mode: 'tui',
    status: 'abandoned', reason: 'closed by member', status_seq: 5, branch: 'cloudfield/run-export-retry-1', last_commit: '5f3e2a1c9b',
    created_at: at, started_at: at, finished_at: at, status_changed_at: at, publish_note: note,
  }
  await page.route('**/api/v1/run.list', (route) => route.fulfill({ json: { runs: [run] } }))
  await page.route('**/api/v1/run.get', (route) => route.fulfill({ json: { run } }))
  await page.route('**/api/v1/run.room.list', (route) => route.fulfill({ json: { messages: [] } }))
  await page.route('**/api/v1/run.room.status', (route) => route.fulfill({ json: { workspace_id: run.workspace_id, run_id: run.id, protected: false, watchers: [], queued_steers: 0 } }))
  await page.route('**/api/v1/run.children', (route) => route.fulfill({ json: {
    root_run_id: run.id, children: [], limits: { max_live: 4 },
    usage: { runs: 1, metered_runs: 0, unmetered_runs: 1, input_tokens: 0, output_tokens: 0, cost_usd: 0, by_account: [] },
  } }))
  await page.goto(`${alice.url}&run=${run.id}&view=session`)

  const shown = page.getByRole('status').filter({ hasText: 'Cloudfield did not publish branch cloudfield/run-export-retry-1' })
  await expect(shown).toBeVisible()
  await expect(shown).toContainText('sudo git -C /var/lib/aether/repos/ws-example.git config receive.maxInputSize <bytes>')
  await expect(page.getByText('could not be read')).toHaveCount(0)
})
