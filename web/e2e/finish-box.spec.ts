// The finish box on a session's page, against a real server and gateway.
// The session, what closing it affects and the server's end of it are
// answered in the browser: a merged pull request, a sleeping sandbox and a
// teammate's session cannot be produced in a test, and what is under test is
// what the box says and sends in each state, and that the page shows the
// end the server reports, not a status of its own. agent-outcome.spec.ts
// closes a real session through it.

import type { Locator, Page, Route, WebSocketRoute } from '@playwright/test'
import { type Cloudfield, expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

test.use({ colorScheme: 'dark' })

const iso = (minutesAgo: number) => new Date(Date.now() - minutesAgo * 60_000).toISOString()

const unmerged = { kind: 'unmerged_work', detail: 'Commits on cloudfield/run-finish-1 are not merged into main. The branch stays; merge it or open a pull request' }

const saved = 'Work is on cloudfield/run-finish-1 at 5f3e2a1c.'

interface State {
  run?: Record<string, unknown>
  check?: { merged_pull_request?: boolean; warnings?: unknown[] }
  /** The session is another member's, Bob's. */
  teammate?: boolean
  /** The session has changed files, which the composer's shelf counts. */
  changed?: boolean
  /** The session's stream: an unfinished to-do list with a long to-do in hand, and a subagent. */
  plan?: boolean
}

interface Planted {
  /** The close, review, archive and resume calls the page sent, as `method params`. */
  sent: string[]
  /** Sends the rest of the end a close started, as the server would once the work is saved: the status it wrote, then the sandbox gone. */
  finishEnd: () => void
}

async function open(page: Page, cloudfield: Cloudfield, state: State): Promise<Planted> {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('shop'), 'shop')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const workspace = workspaces[0].id
  const owner = state.teammate ? 'mem-bob' : await memberID(alice)
  const base = {
    id: 'run-finish-1', workspace_id: workspace, member_id: owner, account_member_id: owner, task: 'Add retry to the nightly export job', title: 'Add retry to the nightly export job',
    harness: 'claude', mode: 'tui', status: 'needs-attention', state: 'finished', reason: 'agent reported success', review: 'ready', review_changed_at: iso(30),
    status_seq: 3, branch: 'cloudfield/run-finish-1', base_branch: 'main', created_at: iso(120), started_at: iso(120), finished_at: null, status_changed_at: iso(30),
  }
  const runs: Record<string, unknown>[] = [
    { ...base, ...state.run },
    { ...base, id: 'run-finish-2', member_id: await memberID(alice), title: 'Rename the billing webhooks', task: 'Rename the billing webhooks', status_changed_at: iso(50) },
  ]
  let socket: WebSocketRoute | undefined
  await page.routeWebSocket(/\/ws\/events/, (ws) => {
    ws.connectToServer()
    socket = ws
  })
  // Seq 0 is outside the server's own sequence, so the page applies these without replaying.
  const deliver = (type: string, payload: Record<string, unknown>) => socket!.send(JSON.stringify({
    id: `evt-${type}-${runs[0].status_seq}`, seq: 0, time: new Date().toISOString(), workspace_id: workspace, run_id: 'run-finish-1', actor_id: '', type, payload,
  }))
  let ended: Record<string, unknown> = {}
  const planted: Planted = {
    sent: [],
    finishEnd: () => {
      runs[0] = ended
      deliver('run.status', { to: ended.status, reason: ended.reason, review: ended.review, status_seq: ended.status_seq })
      deliver('run.sleep', { sandbox: { state: 'none' } })
    },
  }
  const json = (body: unknown) => ({ json: body })
  const sent = (route: Route, method: string) => {
    const params = route.request().postDataJSON() as Record<string, unknown>
    planted.sent.push(`${method} ${JSON.stringify(params)}`)
    return params
  }
  const closed = { state: undefined, reason: 'closed', finished_at: iso(0), status_changed_at: iso(0), asleep_since: undefined, asleep_saved: undefined, last_commit: '5f3e2a1c9b7d', sandbox: { state: 'none' } }
  const closes = (method: string, change: (params: Record<string, unknown>) => Record<string, unknown>) =>
    page.route(`**/api/v1/${method}`, (route) => {
      ended = { ...runs[0], ...closed, status_seq: (runs[0].status_seq as number) + 1, ...change(sent(route, method)) }
      deliver('run.sleep', { sandbox: { state: 'ending', step: 'Saving work' } })
      return route.fulfill(json({ run: ended }))
    })
  await closes('run.close', (params) => ({ status: params.outcome }))
  await closes('run.review', () => ({ status: 'completed', review: 'accepted' }))
  await page.route('**/api/v1/run.resume', (route) => {
    sent(route, 'run.resume')
    return route.fulfill(json({}))
  })
  await page.route('**/api/v1/run.archive', (route) => {
    const params = sent(route, 'run.archive')
    runs[0] = { ...runs[0], status_seq: (runs[0].status_seq as number) + 1, archived_at: params.archived ? iso(0) : undefined }
    return route.fulfill(json({ run: runs[0] }))
  })
  await page.route('**/api/v1/run.list', (route) => route.fulfill(json({ runs })))
  await page.route('**/api/v1/run.get', (route) => {
    const { run_id } = route.request().postDataJSON() as { run_id: string }
    return route.fulfill(json({ run: runs.find((run) => run.id === run_id) }))
  })
  await page.route('**/api/v1/run.close_check', (route) => {
    const { run_ids } = route.request().postDataJSON() as { run_ids: string[] }
    return route.fulfill(json({ runs: run_ids.map((id) => ({ run_id: id, warnings: [], merged_pull_request: false, ...(id === 'run-finish-1' && state.check) })) }))
  })
  if (state.changed) {
    await page.route('**/api/v1/workspace.timeline', (route) => {
      const query = route.request().postDataJSON() as { run_id?: string; types?: string[] }
      if (query.run_id !== 'run-finish-1' || !query.types?.includes('run.diff')) return route.continue()
      const files = Array.from({ length: 18 }, (_, i) => ({ path: `src/export/step-${i + 1}.ts`, status: 'M', additions: i === 0 ? 36 : 28, deletions: i === 0 ? 6 : 3 }))
      return route.fulfill(json({ events: [{ id: 'diff-1', seq: 1, time: iso(30), workspace_id: workspace, run_id: 'run-finish-1', actor_id: '', type: 'run.diff', payload: { files } }], next_seq: 2, more: false }))
    })
  }
  if (state.plan) {
    await page.routeWebSocket(/\/ws\/acp/, (ws) => {
      let opened = false
      ws.onMessage(() => {
        if (opened) return
        opened = true
        const now = iso(30)
        const plan = [
          { content: 'Read the billing module', status: 'completed', priority: 'medium' },
          { content: 'Round the invoice totals to cents and update the export tests', status: 'in_progress', priority: 'medium' },
        ]
        const items = [
          { seq: 1, epoch: 0, time: now, turn: 1, kind: 'turn_start' },
          { seq: 2, epoch: 0, time: now, turn: 1, kind: 'plan', plan },
          { seq: 3, epoch: 0, time: now, turn: 1, kind: 'tool_call', tool_call: { id: 'call-agent', title: 'Check the exports', tool_kind: 'think', tool_name: 'Task', status: 'completed', raw_input: { description: 'Check the exports', prompt: 'Check the exports', subagent_type: 'general-purpose' } } },
        ]
        const head = { ok: true, seq: 3, replay: items.length, epoch: 0, live: true, has_control: true, control_generation: 1, state: { turn_in_flight: false, queued: 0, pending: [], last_activity: now, prompt_images: true, plan } }
        ws.send([head, ...items.map((item) => ({ seq: item.seq, item }))].map((frame) => JSON.stringify(frame)).join('\n'))
      })
    })
  }
  await page.route('**/api/v1/run.seen', (route) => route.fulfill(json({})))
  if (state.teammate) {
    await page.route('**/api/v1/member.list', async (route) => {
      const body = await (await route.fetch()).json() as { members: unknown[] }
      return route.fulfill(json({ ...body, members: [...body.members, { id: 'mem-bob', display_name: 'Bob', color: '#89b4fa', role: 'collaborator' }] }))
    })
  }
  await page.goto(`${alice.url}&run=run-finish-1`)
  return planted
}

const box = (page: Page) => page.getByRole('region', { name: 'Finish' })

/** While the server saves the work the session reads Closing and the box steps aside; then it shows the status the close wrote and where the work is. */
async function ends(page: Page, planted: Planted, words: string) {
  await expect(page.locator('[data-slot="callout"]').filter({ hasText: 'Closing… Saving work to cloudfield/run-finish-1', visible: true })).toBeVisible()
  await expect(page.getByRole('status').filter({ hasText: /^Closing$/ })).toBeVisible()
  await expect(box(page)).toHaveCount(0)
  planted.finishEnd()
  await expect(box(page)).toContainText(words)
  await expect(box(page)).toContainText(saved)
}

test('work merged into its base closes as merged, then Archive opens the next session to review', async ({ page, cloudfield }) => {
  const planted = await open(page, cloudfield, { check: { merged_pull_request: true, warnings: [unmerged] } })
  await expect(box(page)).toContainText('Finished / merged into main')
  await expect(box(page)).not.toContainText('are not merged')
  await box(page).getByRole('button', { name: 'Close as merged' }).click()
  await ends(page, planted, 'Merged')
  expect(planted.sent).toEqual(['run.close {"run_id":"run-finish-1","outcome":"merged"}'])
  await box(page).getByRole('button', { name: 'Archive' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Rename the billing webhooks' })).toBeAttached()
  expect(planted.sent[1]).toBe('run.archive {"run_id":"run-finish-1","archived":true}')
  await expect(box(page)).toContainText('Finished / ready for review')
})

test('a session can finish successfully without merging its commits', async ({ page, cloudfield }) => {
  const planted = await open(page, cloudfield, { check: { warnings: [unmerged] } })
  const row = box(page).getByRole('button', { name: 'Finished / commits not merged into main' })
  await expect(row).toBeVisible()
  expect((await box(page).boundingBox())!.height).toBeLessThanOrEqual(38)
  await row.click()
  await expect(box(page).getByText('Commits on cloudfield/run-finish-1 are not merged into main. The branch stays; merge it or open a pull request.')).toBeVisible()
  await expect(box(page).getByRole('button', { name: 'Close anyway' })).toHaveCount(0)
  await box(page).getByRole('button', { name: 'Mark complete' }).click()
  await ends(page, planted, 'Marked complete')
  await expect(page.getByRole('alertdialog')).toHaveCount(0)
  expect(planted.sent).toEqual(['run.review {"run_id":"run-finish-1","action":"complete"}'])
})

/** Where each element starts and ends, to the pixel. */
const edges = async (locator: Locator) => (await locator.evaluateAll((els) => els.map((el) => {
  const box = el.getBoundingClientRect()
  return { left: Math.round(box.left), right: Math.round(box.right), top: Math.round(box.top), bottom: Math.round(box.bottom) }
})))[0]

test('a finished session that sleeps shows its close and its Resume at once, on one grid', async ({ page, cloudfield }, testInfo) => {
  const planted = await open(page, cloudfield, { changed: true, run: { mode: 'acp', acp: true, asleep_since: iso(25) }, check: { merged_pull_request: true, warnings: [unmerged] } })
  const shelf = page.locator('[data-slot="composer-shelf"]')
  const asleep = shelf.getByRole('button', { name: /^Asleep since .*, processes stopped$/ })
  const resume = shelf.getByRole('button', { name: 'Resume', exact: true })
  const files = shelf.getByRole('button', { name: /^18 files changed/ })
  for (const [name, width] of [['desktop', 1440], ['430', 430], ['360', 360]] as const) {
    await page.setViewportSize({ width, height: 900 })
    for (const control of [box(page).getByRole('button', { name: 'Close as merged' }), asleep, resume, files]) await expect(control).toBeInViewport()
    const [mark, icon, bar, row] = [await edges(box(page).locator('svg').first()), await edges(files.locator('svg').first()), await edges(shelf), await edges(box(page))]
    expect(Math.abs(mark.left - icon.left)).toBeLessThanOrEqual(1)
    expect([row.left, row.right]).toEqual([bar.left, bar.right])
    expect(row.bottom).toBeLessThanOrEqual(bar.top)
    const items = [await edges(files), await edges(asleep), await edges(resume)]
    expect(new Set(items.map((item) => item.top)).size).toBe(1)
    expect(items[0].right).toBeLessThanOrEqual(items[1].left)
    expect(items[1].right).toBeLessThanOrEqual(items[2].left)
    await page.screenshot({ path: testInfo.outputPath(`finished-asleep-${name}.png`), animations: 'disabled' })
  }
  // Its explanation opens above the shelf's items, and one list is open at a time.
  await asleep.click()
  await expect(shelf.getByText(/^Cloudfield stopped the idle container\./)).toBeVisible()
  await files.click()
  await expect(shelf.getByText(/^Cloudfield stopped the idle container\./)).toBeHidden()
  await resume.click()
  await expect.poll(() => planted.sent).toEqual(['run.resume {"run_id":"run-finish-1"}'])
})

test('an unfinished session that sleeps keeps its sleep readable beside its to-dos, subagents and files', async ({ page, cloudfield }, testInfo) => {
  await open(page, cloudfield, { changed: true, plan: true, run: { mode: 'acp', acp: true, state: 'waiting', reason: '', review: undefined, asleep_since: iso(25) } })
  const shelf = page.locator('[data-slot="composer-shelf"]')
  const asleep = shelf.getByRole('button', { name: /^Asleep since/ })
  const items = [
    page.getByRole('region', { name: 'To-dos', exact: true }).getByRole('button'),
    page.getByRole('region', { name: 'Subagents and workflows' }).getByRole('button'),
    shelf.getByRole('button', { name: /^18 files changed/ }),
    asleep,
    shelf.getByRole('button', { name: 'Resume', exact: true }),
  ]
  for (const [name, width, words] of [['desktop', 1440, /^Asleep since/], ['600', 600, /^Asleep/], ['430', 430, /^Asleep/], ['360', 360, undefined]] as const) {
    await page.setViewportSize({ width, height: 900 })
    for (const item of items) await expect(item).toBeInViewport()
    if (words) await expect.poll(() => asleep.evaluate((el) => (el as HTMLElement).innerText.trim())).toMatch(words)
    const cut = await asleep.locator('span').first().evaluate((el) => el.scrollWidth - el.clientWidth)
    expect(cut, `the sleep's words cut at ${width}px`).toBeLessThanOrEqual(1)
    const boxes = await Promise.all(items.map(edges))
    boxes.slice(1).forEach((box, i) => expect(box.left, `item ${i + 1} clear of the one before at ${width}px`).toBeGreaterThanOrEqual(boxes[i].right))
    await page.screenshot({ path: testInfo.outputPath(`asleep-with-to-dos-${name}.png`), animations: 'disabled' })
  }
})

test('on a phone the close keeps a word, and opening its detail on a short screen keeps its row in view', async ({ page, cloudfield }, testInfo) => {
  await page.setViewportSize({ width: 360, height: 420 })
  await open(page, cloudfield, { changed: true, run: { mode: 'acp', acp: true, asleep_since: iso(25), wake_error: 'scheduler: insufficient host memory headroom: 1.2 GiB available' }, check: { merged_pull_request: true, warnings: [unmerged] } })
  const close = box(page).getByRole('button', { name: 'Close as merged' })
  await expect(close.locator('[data-short]')).toBeVisible()
  const failed = page.locator('[data-slot="session-notices"]').getByRole('button', { name: /^Wake failed/ })
  await expect(failed).toBeInViewport({ ratio: 1 })
  const row = box(page).getByRole('button', { name: /^Finished/ })
  await row.click()
  await expect(row).toHaveAttribute('aria-expanded', 'true')
  await expect(row).toBeInViewport({ ratio: 1 })
  await expect(close).toBeInViewport({ ratio: 1 })
  await page.screenshot({ path: testInfo.outputPath('finish-opened-short-360.png'), animations: 'disabled' })
  // A stack taller than its room starts at its first, most pressing row.
  await page.setViewportSize({ width: 360, height: 180 })
  await page.reload()
  await expect(failed).toBeAttached()
  expect(await page.locator('[data-slot="session-notices"]').evaluate((el) => [el.scrollTop, el.scrollHeight > el.clientHeight])).toEqual([0, true])
})

test('a failed wake and a finished session each keep a row of their own', async ({ page, cloudfield }, testInfo) => {
  await open(page, cloudfield, { changed: true, run: { mode: 'acp', acp: true, asleep_since: iso(25), wake_error: 'scheduler: insufficient host memory headroom: 1.2 GiB available' }, check: { merged_pull_request: true, warnings: [unmerged] } })
  const failed = page.locator('[data-slot="session-notices"] [data-slot="callout"]').filter({ hasText: 'Wake failed' })
  for (const [name, width] of [['desktop', 1440], ['430', 430], ['360', 360]] as const) {
    await page.setViewportSize({ width, height: 900 })
    await expect(failed).toBeInViewport()
    await expect(box(page).getByRole('button', { name: 'Close as merged' })).toBeInViewport()
    expect((await edges(failed)).bottom).toBeLessThanOrEqual((await edges(box(page))).top)
    await page.screenshot({ path: testInfo.outputPath(`finished-wake-failed-${name}.png`), animations: 'disabled' })
  }
})

test('a sleeping session says the close starts its sandbox without the agent, beside its sleep', async ({ page, cloudfield }) => {
  const planted = await open(page, cloudfield, { run: { asleep_since: iso(25), asleep_saved: true } })
  await expect(page.getByText(/^Asleep since /)).toBeVisible()
  await expect(box(page).getByRole('button', { name: 'Mark complete' })).toHaveAccessibleDescription(/Asleep: closing starts its sandbox again, without the agent, to commit its files\./)
  await box(page).getByRole('button', { name: 'Mark complete' }).click()
  await ends(page, planted, 'Marked complete')
  expect(planted.sent).toEqual(['run.review {"run_id":"run-finish-1","action":"complete"}'])
})

test('a session whose sandbox is gone offers a plain Resume beside the close, whose press asks the server to resume it', async ({ page, cloudfield }) => {
  const planted = await open(page, cloudfield, { run: { sandbox: { state: 'none', released_at: iso(60) } } })
  const resume = box(page).getByRole('button', { name: 'Resume', exact: true })
  await expect(box(page).getByRole('button', { name: 'Mark complete' })).toBeVisible()
  await expect(resume).toBeVisible()
  await expect(resume).not.toHaveClass(/(^|\s)bg-action(\s|$)/)
  await resume.click()
  await expect.poll(() => planted.sent).toEqual(['run.resume {"run_id":"run-finish-1"}'])
})

test('an admin closes a teammate’s session from its page, told whose it is', async ({ page, cloudfield }) => {
  const planted = await open(page, cloudfield, { teammate: true, check: { merged_pull_request: true } })
  await expect(box(page)).toContainText('Bob’s session / merged into main')
  await expect(box(page).getByRole('button', { name: 'Close as merged' })).toHaveAccessibleDescription(/The close is recorded in your name\.$/)
  await box(page).getByRole('button', { name: 'Close as merged' }).click()
  await ends(page, planted, 'Merged')
  expect(planted.sent).toEqual(['run.close {"run_id":"run-finish-1","outcome":"merged"}'])
})

test('a close over unread mail asks in a dialog that lists it', async ({ page, cloudfield }) => {
  const mail = { kind: 'messages', count: 1, run_ids: ['run-finish-2'], detail: '1 message from run-finish-2 (Rename the billing webhooks)' }
  const planted = await open(page, cloudfield, { check: { warnings: [unmerged, mail] } })
  await expect(box(page).getByRole('button', { name: 'Finished / commits not merged into main / 1 unread or recent message from another session' })).toBeVisible()
  await box(page).getByRole('button', { name: 'Close anyway…' }).click()
  const dialog = page.getByRole('alertdialog', { name: 'Close this session anyway?' })
  await expect(dialog).toContainText('1 message from')
  await expect(dialog).toContainText('Close anyway commits any uncommitted files to cloudfield/run-finish-1, closes the session and removes its sandbox with the files git ignores. The branch stays; Resume starts a new sandbox on it.')
  expect(planted.sent).toEqual([])
  await dialog.getByRole('button', { name: 'Close anyway' }).click()
  await ends(page, planted, 'Marked complete')
  expect(planted.sent).toEqual(['run.review {"run_id":"run-finish-1","action":"complete"}'])
})
