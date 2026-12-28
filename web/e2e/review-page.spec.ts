// The Review page against a real server and gateway. The finished session,
// what closing it affects and the server's end of it are answered in the
// browser, as finish-box.spec.ts does: a reported success cannot be produced
// without an agent, and what is under test is that the page lists it, counts
// it, opens it and sends the decision, then shows the end the server reports.

import type { Page, WebSocketRoute } from '@playwright/test'
import { type Cloudfield, expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

const iso = (minutesAgo: number) => new Date(Date.now() - minutesAgo * 60_000).toISOString()

async function open(page: Page, cloudfield: Cloudfield): Promise<{ sent: string[]; finishEnd: () => void }> {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('shop'), 'shop')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const workspace = workspaces[0].id
  const owner = await memberID(alice)
  let run: Record<string, unknown> = {
    id: 'run-review-1', workspace_id: workspace, member_id: owner, account_member_id: owner, task: 'Add retry to the nightly export job', title: 'Add retry to the nightly export job',
    harness: 'claude', mode: 'tui', status: 'needs-attention', state: 'finished', reason: 'agent reported success', review: 'ready', review_changed_at: iso(30),
    status_seq: 3, branch: 'cloudfield/run-review-1', base_branch: 'main', created_at: iso(120), started_at: iso(120), finished_at: null, status_changed_at: iso(30),
    finish_unopened: true, outcome_unseen: true,
  }
  let socket: WebSocketRoute | undefined
  await page.routeWebSocket(/\/ws\/events/, (ws) => {
    ws.connectToServer()
    socket = ws
  })
  // Seq 0 is outside the server's own sequence, so the page applies these without replaying.
  const deliver = (type: string, payload: Record<string, unknown>) => socket!.send(JSON.stringify({
    id: `evt-${type}-${run.status_seq}`, seq: 0, time: new Date().toISOString(), workspace_id: workspace, run_id: 'run-review-1', actor_id: '', type, payload,
  }))
  const sent: string[] = []
  const json = (body: unknown) => ({ json: body })
  let ended: Record<string, unknown> = {}
  await page.route('**/api/v1/run.review', (route) => {
    sent.push(`run.review ${JSON.stringify(route.request().postDataJSON())}`)
    ended = { ...run, status: 'completed', state: undefined, review: 'accepted', reason: 'closed', finished_at: iso(0), status_changed_at: iso(0), last_commit: '5f3e2a1c9b7d', sandbox: { state: 'none' }, status_seq: 4 }
    deliver('run.sleep', { sandbox: { state: 'ending', step: 'Saving work' } })
    return route.fulfill(json({ run: ended }))
  })
  await page.route('**/api/v1/run.list', (route) => route.fulfill(json({ runs: [run] })))
  await page.route('**/api/v1/run.get', (route) => route.fulfill(json({ run })))
  await page.route('**/api/v1/run.close_check', (route) => route.fulfill(json({ runs: [{ run_id: 'run-review-1', warnings: [], merged_pull_request: false }] })))
  await page.route('**/api/v1/run.seen', (route) => {
    sent.push('run.seen')
    return route.fulfill(json({ id: 'run-review-1', outcome_unseen: false, finish_unopened: false }))
  })
  await page.route('**/api/v1/workspace.timeline', (route) => route.fulfill(json({
    events: [{ id: 'ev-1', seq: 1, time: iso(30), workspace_id: workspace, run_id: 'run-review-1', actor_id: '', type: 'workspace.timeline', payload: { kind: 'report', outcome: 'success', summary: 'The export retries three times with backoff.' } }],
    next_seq: 2,
    more: false,
  })))
  await page.goto(`${alice.url}&page=review`)
  return {
    sent,
    finishEnd: () => {
      run = ended
      deliver('run.status', { to: ended.status, reason: ended.reason, review: ended.review, status_seq: ended.status_seq })
      deliver('run.sleep', { sandbox: { state: 'none' } })
    },
  }
}

test('a finished session waits in Review with its count, opens with its report, and Mark complete closes it out', async ({ page, cloudfield }) => {
  const planted = await open(page, cloudfield)
  const tabs = page.getByRole('navigation', { name: 'Main navigation' })
  await expect(tabs.getByRole('button', { name: 'Review, 1 to review' })).toHaveAttribute('aria-current', 'page')
  const list = page.getByRole('navigation', { name: 'Sessions to review' })
  await expect(list.getByRole('button', { name: /Add retry to the nightly export job/ })).toHaveAttribute('aria-current', 'true')

  const result = page.getByRole('article', { name: 'Add retry to the nightly export job' })
  await expect(result.getByRole('region', { name: 'What it did' })).toContainText('The export retries three times with backoff.')
  // Opening it here opens the result, as the session page does.
  await expect.poll(() => planted.sent).toContain('run.seen')

  const finish = result.getByRole('region', { name: 'Finish' })
  await finish.getByRole('button', { name: 'Mark complete' }).click()
  await expect.poll(() => planted.sent).toContain('run.review {"run_id":"run-review-1","action":"complete"}')
  // Under the pointer the receipt stays until the decision bar shows the end.
  const receipt = page.locator('[data-sonner-toast]').filter({ hasText: 'Marked complete' })
  await receipt.hover()
  planted.finishEnd()

  await expect(finish).toContainText('Marked complete')
  await expect(finish).toContainText('Work is on cloudfield/run-review-1 at 5f3e2a1c.')
  // It comes to rest above the docked decision, whose buttons it would cover.
  await expect.poll(async () => {
    const [toast, bar] = [await receipt.boundingBox(), await finish.boundingBox()]
    return toast && bar ? Math.round(toast.y + toast.height - bar.y) : Number.POSITIVE_INFINITY
  }).toBeLessThanOrEqual(0)
  await expect(list).toContainText('Nothing else to review')
  await expect(tabs.getByRole('button', { name: 'Review', exact: true })).toBeVisible()
})
