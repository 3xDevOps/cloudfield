// A session whose checkout the server parked, against a real server and
// gateway. Parking needs a VM sandbox whose Git work fails its checks, so
// the session's record, the server's `parked-checkouts` feature and what
// run.parks answers are planted here; what is under test is what the page
// shows the session's member under its header and what its buttons send.
// The screenshots land in the test's output directory, dark, at desktop
// and phone width.

import type { Browser, Page } from '@playwright/test'
import { type Aether, expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

test.use({ colorScheme: 'dark' })

const box = (page: Page) => page.getByRole('status', { name: 'Parked checkout' })

const parked = {
  checkout: 'run-parked-1', manifest: 'a3'.repeat(32), size: 3 * 1024 ** 3, sha256: '5e'.repeat(32),
  at: new Date(Date.now() - 20 * 60_000).toISOString(), reason: 'The server could not verify all the Git work in this sandbox.', readable: true,
}

type Planted = { url: string; run: Record<string, unknown>; sent: string[]; answer: { parked: unknown[]; incomplete?: Record<string, unknown> } }

/** The session `run-parked-1` of the signed-in member, with `answer` as what run.parks says; `sent` is what a page sent beyond reads. */
async function plant(aether: Aether, answer: Planted['answer'], sandbox: Record<string, unknown>): Promise<Planted> {
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server, await aether.seedRepo('shop'), 'shop')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const owner = await memberID(alice)
  const at = new Date(Date.now() - 40 * 60_000).toISOString()
  const run = {
    id: 'run-parked-1', workspace_id: workspaces[0].id, member_id: owner, account_member_id: owner,
    task: 'Add retry to the nightly export job', title: 'Add retry to the nightly export job', harness: 'claude', mode: 'tui',
    status: 'needs-attention', reason: 'agent exited', status_seq: 5, branch: 'cloudfield/run-parked-1', last_commit: '5f3e2a1c9b',
    created_at: at, started_at: at, finished_at: null, status_changed_at: at, sandbox,
  }
  return { url: `${alice.url}&run=${run.id}&view=session`, run, sent: [], answer }
}

/** Opens the planted session in `page`. */
async function show(page: Page, planted: Planted) {
  const { run } = planted
  await page.route('**/api/v1/server.info', async (route) => {
    const info = await (await route.fetch()).json()
    await route.fulfill({ json: { ...info, features: [...(info.features ?? []), 'parked-checkouts'] } })
  })
  await page.route('**/api/v1/run.list', (route) => route.fulfill({ json: { runs: [run] } }))
  await page.route('**/api/v1/run.get', (route) => route.fulfill({ json: { run } }))
  await page.route('**/api/v1/run.room.list', (route) => route.fulfill({ json: { messages: [] } }))
  await page.route('**/api/v1/run.room.status', (route) => route.fulfill({ json: { workspace_id: run.workspace_id, run_id: run.id, protected: false, watchers: [], queued_steers: 0 } }))
  await page.route('**/api/v1/run.children', (route) => route.fulfill({ json: {
    root_run_id: run.id, children: [], limits: { max_live: 4 },
    usage: { runs: 1, metered_runs: 0, unmetered_runs: 1, input_tokens: 0, output_tokens: 0, cost_usd: 0, by_account: [] },
  } }))
  await page.route('**/api/v1/run.parks', (route) => route.fulfill({ json: planted.answer }))
  await page.route('**/api/v1/run.parks.discard', (route) => {
    planted.sent.push(`run.parks.discard ${route.request().postData()}`)
    planted.answer = { parked: [] }
    return route.fulfill({ json: {} })
  })
  await page.route('**/api/v1/run.parks.retry', (route) => {
    planted.sent.push(`run.parks.retry ${route.request().postData()}`)
    return route.fulfill({ json: {} })
  })
  await page.route('**/api/v1/run.resume', (route) => {
    planted.sent.push(`run.resume ${route.request().postData()}`)
    return route.fulfill({ json: { run } })
  })
  await page.goto(planted.url)
}

/** The same session on a phone, with its parked checkout row open, saved at `path`. */
async function phoneShot(browser: Browser, planted: Planted, title: RegExp, path: string) {
  const phone = await browser.newContext({ colorScheme: 'dark', viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true })
  try {
    const small = await phone.newPage()
    await show(small, planted)
    await box(small).getByRole('button', { name: title }).tap()
    await expect(box(small)).toContainText('Only you can see or use this.')
    await small.screenshot({ path, animations: 'disabled' })
  } finally {
    await phone.close()
  }
}

test('a parked checkout shows its member the reason, with Resume, Export and Discard', async ({ page, aether, browser }, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const planted = await plant(aether, { parked: [parked] }, { state: 'none' })
  await show(page, planted)
  const session = page.getByRole('main')
  const summary = box(page).getByRole('button', { name: /Checkout parked.*3\.0 GB kept on the server/ })
  await expect(summary).toHaveAttribute('aria-expanded', 'false')
  await expect(box(page).getByRole('button', { name: 'Resume', exact: true })).toBeVisible()
  await expect(box(page).getByRole('button', { name: 'Export', exact: true })).toBeVisible()
  await expect(box(page).getByRole('button', { name: 'Discard…' })).toBeVisible()
  await summary.click()
  await expect(box(page)).toContainText('The server could not verify all the Git work in this sandbox. It parked the whole checkout as a disk image 20 minutes ago: 3.0 GB (3221225472 bytes).')
  await expect(box(page)).toContainText(`SHA-256: ${parked.sha256}`)
  await expect(box(page)).toContainText('Resume starts a new sandbox from the parked checkout. Export downloads the raw disk image as it is. Discard deletes it and any work saved only there.')
  await expect(box(page)).toContainText('Only you can see or use this.')
  await page.screenshot({ path: testInfo.outputPath('parked-checkout-desktop.png'), animations: 'disabled' })

  await page.route('**/api/runs/run-parked-1/parks/**', (route) => {
    planted.sent.push(`export ${new URL(route.request().url()).pathname} token=${/^token=.+/.test(route.request().postData() ?? '')}`)
    return route.fulfill({ status: 409, json: { error: { message: 'the parked checkout changed since it was shown; nothing was done. Open the session again to see what the server keeps now' } } })
  })
  await box(page).getByRole('button', { name: 'Export', exact: true }).click()
  await expect(box(page).getByRole('alert')).toHaveText('Export failed: the parked checkout changed since it was shown; nothing was done. Open the session again to see what the server keeps now')
  expect(planted.sent).toEqual([`export /api/runs/run-parked-1/parks/${parked.checkout}/${parked.manifest} token=true`])
  expect(page.url()).toContain('run=run-parked-1')

  await phoneShot(browser, planted, /Checkout parked/, testInfo.outputPath('parked-checkout-390.png'))

  await session.getByRole('button', { name: 'Discard…' }).click()
  const dialog = page.getByRole('alertdialog', { name: 'Discard the parked checkout?' })
  await expect(dialog).toContainText('This deletes the disk image the server parked for this session, and any work saved only there. The session\'s next sandbox starts from its last recorded commit. This cannot be undone.')
  await dialog.getByRole('button', { name: 'Discard', exact: true }).click()
  await expect(box(page)).toHaveCount(0)
  expect(planted.sent.at(-1)).toBe(`run.parks.discard ${JSON.stringify({ run_id: 'run-parked-1', parked: [{ checkout: parked.checkout, manifest: parked.manifest }] })}`)
})

test('a park that did not finish offers its member Retry and nothing that touches the disks', async ({ page, aether, browser }, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const retryAt = new Date(Date.now() + 10 * 60_000).toISOString()
  const planted = await plant(aether, { parked: [], incomplete: { retry_at: retryAt } }, { state: 'releasing', retry_at: retryAt })
  await show(page, planted)
  await box(page).getByRole('button', { name: /Checkout not parked yet.*next try/ }).click()
  await expect(box(page)).toContainText('The server could not finish parking this session\'s checkout. It removed nothing: the sandbox\'s disks stay on the server until the park is complete and checked.')
  await expect(box(page)).toContainText('Retry tries again now; the server also tries again by itself, next')
  await expect(box(page).getByRole('button')).toHaveText([/Checkout not parked yet/, 'Retry'])
  await page.screenshot({ path: testInfo.outputPath('park-incomplete-desktop.png'), animations: 'disabled' })
  await phoneShot(browser, planted, /Checkout not parked yet/, testInfo.outputPath('park-incomplete-390.png'))
  await box(page).getByRole('button', { name: 'Retry', exact: true }).click()
  await expect.poll(() => planted.sent).toEqual(['run.parks.retry {"run_id":"run-parked-1"}'])
})
