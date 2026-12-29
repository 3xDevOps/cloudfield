// A session the server ended, planted in the browser for the specs about it.
// A server restart that interrupts a session cannot be produced in a test, so
// the session, the server's attention.list item for it and what closing it
// affects are answered here; what is under test is what the dashboard shows
// and how it clears.

import type { Page } from '@playwright/test'
import type { Cloudfield } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

const iso = (minutesAgo: number) => new Date(Date.now() - minutesAgo * 60_000).toISOString()

/** The filled buttons outside the shell's New session: a `primary` button paints `bg-action`, and a disabled one takes no press. */
export const filledButtons = (page: Page) => page.getByRole('main').locator('[data-slot="button"].bg-action:visible:enabled')

export interface Planted {
  /** run.resume calls the page sent. */
  resumes: number
}

/**
 * Unless `held`, the first read of the session list leaves the session out, as one beyond its first page would be.
 * `change` replaces fields of the planted session; no ended status needs attention on its own.
 */
export async function plantEnded(page: Page, cloudfield: Cloudfield, held = true, change: Record<string, unknown> = {}): Promise<{ url: string; planted: Planted }> {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('shop'), 'shop')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const workspace = workspaces[0].id
  const owner = await memberID(alice)
  let run: Record<string, unknown> = {
    id: 'run-ended-1', workspace_id: workspace, member_id: owner, account_member_id: owner,
    task: 'Add retry to the nightly export job', title: 'Add retry to the nightly export job', harness: 'claude', mode: 'tui',
    status: 'interrupted', reason: 'server restarted', status_seq: 5, branch: 'cloudfield/run-ended-1', finish_unopened: true, last_commit: '5f3e2a1c9b',
    created_at: iso(120), started_at: iso(120), finished_at: iso(20), status_changed_at: iso(20), sandbox: { state: 'none' },
    ...change,
  }
  const planted: Planted = { resumes: 0 }
  const json = (body: unknown) => ({ json: body })
  const history = [{ workspace_id: workspace, finished: 0, finished_mine: 0, archived: 0, archived_mine: 0, failed: 0, failed_mine: 0, archived_failed: 0, archived_failed_mine: 0 }]
  await page.route('**/api/v1/run.list', (route) => {
    const { ids } = (route.request().postDataJSON() ?? {}) as { ids?: string[] }
    if (ids) return route.fulfill(json({ runs: ids.includes(run.id as string) ? [run] : [] }))
    return route.fulfill(json(held ? { runs: [run] } : { runs: [], history }))
  })
  await page.route('**/api/v1/run.get', (route) => route.fulfill(json({ run })))
  await page.route('**/api/v1/run.seen', (route) => {
    run = { ...run, finish_unopened: false }
    return route.fulfill(json({ run }))
  })
  await page.route('**/api/v1/attention.list', (route) => route.fulfill(json({ items: [] })))
  await page.route('**/api/v1/run.resume', (route) => {
    planted.resumes++
    return route.fulfill(json({}))
  })
  await page.route('**/api/v1/run.close_check', (route) => {
    const { run_ids } = route.request().postDataJSON() as { run_ids: string[] }
    return route.fulfill(json({
      runs: run_ids.map((id) => ({
        run_id: id, merged_pull_request: false,
        warnings: [
          { kind: 'pull_request', url: 'https://github.com/acme/shop/pull/412', number: 412, observed_at: iso(25), detail: `Pull request acme/shop#412 was open, not merged, when Cloudfield last checked ${iso(25)}` },
          { kind: 'unmerged_work', detail: 'Commits on cloudfield/run-ended-1 are not merged into main. The branch stays; merge it or open a pull request' },
        ],
      })),
    }))
  })
  return { url: alice.url, planted }
}
