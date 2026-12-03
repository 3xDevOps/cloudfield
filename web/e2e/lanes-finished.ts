// Shared by the Lanes finished-session specs: sessions in known states at known
// times, answered in the browser, because a lane layout needs both.

import type { Locator, Page, WebSocketRoute } from '@playwright/test'
import { type Aether, expect } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

const minute = 60_000

type Plant = { id: string; task: string; owner: 'alice' | 'bob'; start: number; end?: number; end_status?: 'completed' | 'failed'; review?: boolean; parent?: string }

/** One working parent with six subsessions, five finished sessions (one failed), three Finished: review, and bob owning some of each. Minutes ago. */
const plants: Plant[] = [
  { id: 'lead', task: 'Lead the checkout rewrite', owner: 'alice', start: 50 },
  { id: 'sub-work-1', task: 'Rewrite the cart reducer', owner: 'alice', start: 45, parent: 'lead' },
  { id: 'sub-work-2', task: 'Port the payment form', owner: 'alice', start: 30, parent: 'lead' },
  { id: 'sub-done-1', task: 'Extract the price helpers', owner: 'alice', start: 40, end: 35, end_status: 'completed', parent: 'lead' },
  { id: 'sub-done-2', task: 'Move the tax tables', owner: 'alice', start: 36, end: 25, end_status: 'completed', parent: 'lead' },
  { id: 'sub-done-3', task: 'Delete the old coupon code', owner: 'alice', start: 28, end: 20, end_status: 'completed', parent: 'lead' },
  { id: 'sub-failed', task: 'Migrate the order table', owner: 'alice', start: 32, end: 22, end_status: 'failed', parent: 'lead' },
  { id: 'bob-work', task: 'Profile the checkout page', owner: 'bob', start: 42 },
  { id: 'done-1', task: 'Tidy CODEOWNERS', owner: 'alice', start: 55, end: 48, end_status: 'completed' },
  { id: 'done-2', task: 'Bump the lint rules', owner: 'alice', start: 44, end: 38, end_status: 'completed' },
  { id: 'done-3', task: 'Fix the footer links', owner: 'bob', start: 33, end: 26, end_status: 'completed' },
  { id: 'done-failed', task: 'Upgrade the build image', owner: 'bob', start: 24, end: 18, end_status: 'failed' },
  { id: 'done-5', task: 'Write the release notes', owner: 'alice', start: 15, end: 10, end_status: 'completed' },
  { id: 'review-1', task: 'Add the order export', owner: 'alice', start: 20, review: true },
  { id: 'review-2', task: 'Speed up the product search', owner: 'bob', start: 14, review: true },
  { id: 'review-3', task: 'Localise the receipt', owner: 'alice', start: 8, review: true },
]

type Run = Record<string, unknown> & { id: string; workspace_id: string }

/** Each page's events socket, so a test can deliver a live event the way the server would. */
const sockets = new WeakMap<Page, WebSocketRoute>()
let liveSeq = 1_000_000

/** Run `id` changes status live; the event carries the state the view shows, and `run.get` agrees. Fake events use seq 0 far away from the real ones. */
export async function deliverStatus(page: Page, runs: Run[], id: string, to: string) {
  const known = runs.find((run) => run.id === id)!
  const done = to === 'completed' || to === 'failed'
  const asks = to === 'needs-attention'
  const run = {
    ...known, status: to, state: done ? to : asks ? 'needs-you' : 'working', finished_at: done ? new Date().toISOString() : null,
    ...(asks ? { reason: 'needs input: Which payment provider should the form call?' } : {}),
  }
  await page.route('**/api/v1/run.get', (route) => route.fulfill({ json: { run } }))
  sockets.get(page)!.send(JSON.stringify({
    id: `evt-live-${liveSeq}`, seq: 0, time: new Date().toISOString(), workspace_id: known.workspace_id, run_id: id, actor_id: '',
    type: 'run.status', payload: { to, state: run.state, reason: run.reason, status_seq: liveSeq++ },
  }))
}

/**
 * Plants alice's workspace (alice is the viewer, bob a second member) with the sessions above and opens Lanes.
 * Returns the lane tree and the planted runs, and what the spec needs to find a lane by its key.
 */
export async function plantFinishedLanes(page: Page, aether: Aether) {
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server.addr, await aether.seedRepo('shop'), 'shop')
  const bob = await aether.member('bob')
  await bob.api.local('link.apply', { addr: aether.server.addr, invite: await aether.invite(alice), name: 'bob' })
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const workspace = workspaces[0].id
  const owners = { alice: await memberID(alice), bob: await memberID(bob) }
  const now = Date.now()
  const iso = (minutesAgo: number) => new Date(now - minutesAgo * minute).toISOString()
  const runs: Run[] = plants.map((p) => {
    const member = owners[p.owner]
    const base = {
      id: `run-fin-${p.id}`, workspace_id: workspace, member_id: member, account_member_id: member, task: p.task, harness: 'claude', mode: 'tui',
      status_seq: 0, branch: `cloudfield/run-fin-${p.id}`, created_at: iso(p.start), started_at: iso(p.start),
      ...(p.parent ? { parent_run_id: `run-fin-${p.parent}` } : {}),
    }
    if (p.end_status) return { ...base, status: p.end_status, state: p.end_status, finished_at: iso(p.end!) }
    if (p.review) return { ...base, status: 'running', state: 'finished', finished_at: null }
    return { ...base, status: 'running', state: 'working', finished_at: null }
  })
  await page.route('**/api/v1/run.list', (route) => route.fulfill({ json: { runs } }))
  await page.route('**/api/v1/workspace.timeline', (route) => route.fulfill({ json: { events: [], next_seq: 1, more: false } }))
  await page.routeWebSocket(/\/ws\/events/, (socket) => {
    socket.connectToServer()
    sockets.set(page, socket)
  })
  await page.goto(alice.url)
  const tree = page.getByRole('tree', { name: 'Session lanes' })
  const lane = (key: string): Locator => tree.locator(`[role=treeitem][data-key="${key}"]`)
  return {
    tree, runs, workspace, owners, lane,
    runKey: (id: string) => `run:${workspace}:run-fin-${id}`,
    familyKey: `family:run:${workspace}:run-fin-lead`,
    openLanes: (phone: boolean) => openLanes(page, phone, tree),
  }
}

async function openLanes(page: Page, phone: boolean, tree: Locator) {
  // The view choice is kept per workspace; a click before the workspace settles can be undone.
  await expect(async () => {
    if (phone) {
      await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'Sessions' }).tap()
      await page.getByRole('radio', { name: 'Lanes' }).tap()
    } else {
      await page.getByRole('tab', { name: 'Lanes' }).click()
    }
    await expect(tree.getByRole('treeitem').first()).toBeVisible({ timeout: 2000 })
  }).toPass()
}

