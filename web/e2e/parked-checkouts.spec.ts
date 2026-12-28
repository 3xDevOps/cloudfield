// A session whose checkout the server parked, against a real server and
// gateway. Parking needs a VM sandbox whose Git work fails its checks, so
// the session's record, the server's `parked-checkouts` feature and what
// run.parks answers are planted here; what is under test is what the page
// shows the session's member under its header and what its buttons send.
// The other reads of the session's page that a planted record has no rows
// for are answered empty. The screenshots land in the test's output
// directory, dark, at desktop and phone width.

import type { Browser, Locator, Page } from '@playwright/test'
import { type Cloudfield, expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

test.use({ colorScheme: 'dark' })

const box = (page: Page) => page.getByRole('status', { name: 'Parked checkout' })

const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString()

const parked = {
  checkout: 'run-parked-1', manifest: 'a3'.repeat(32), size: 3 * 1024 ** 3, sha256: '5e'.repeat(32), at: ago(20), readable: true,
  reason: 'The server could not verify all the Git work in this sandbox: the archive of cloudfield/run-parked-1 lacks commit 5f3e2a1c9b.',
}

const unfinished = 'copy the checkout disk: write /srv/parks/run-parked-1.img: no space left on device'

const ownerOnly = 'Only you, the session owner, can see or use this.'
const kept = `${ownerOnly} The server keeps it until you discard it, a resumed sandbox's work is saved, or the session is deleted.`

/** Whether all of `target` is on screen, with no scroller cutting any of it off. */
const inView = (target: Locator) => target.evaluate((el) => new Promise<boolean>((resolve) => {
  new IntersectionObserver(([entry], observer) => {
    observer.disconnect()
    resolve(entry.intersectionRatio === 1)
  }).observe(el)
}))

type Planted = { url: string; run: Record<string, unknown>; sent: string[]; answer: { parked: unknown[]; incomplete?: Record<string, unknown> } }

/** The session `run-parked-1` of the signed-in member, with `answer` as what run.parks says; `sent` is what a page sent beyond reads. */
async function plant(cloudfield: Cloudfield, answer: Planted['answer'], sandbox: Record<string, unknown>): Promise<Planted> {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('shop'), 'shop')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const owner = await memberID(alice)
  const run = {
    id: 'run-parked-1', workspace_id: workspaces[0].id, member_id: owner, account_member_id: owner, launched_by: owner,
    task: 'Add retry to the nightly export job', title: 'Add retry to the nightly export job', harness: 'claude', mode: 'tui',
    status: 'needs-attention', state: 'answered', cause: 'report', finish_unopened: false, status_seq: 5, branch: 'cloudfield/run-parked-1', last_commit: '5f3e2a1c9b',
    created_at: ago(90), started_at: ago(90), finished_at: null, status_changed_at: ago(50), sandbox,
  }
  return { url: `${alice.url}&run=${run.id}&view=session`, run, sent: [], answer }
}

/** Opens the planted session in `page`. */
async function show(page: Page, planted: Planted) {
  const { run } = planted
  // This session has no terminal to attach to.
  await page.routeWebSocket(new RegExp(`/ws/attach/${run.id}`), () => {})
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
  await page.route('**/api/v1/run.saved_branches', (route) => route.fulfill({ json: { branches: [] } }))
  await page.route('**/api/v1/dev.terminal.list', (route) => route.fulfill({ json: { terminals: [] } }))
  await page.route('**/api/v1/run.held', (route) => route.fulfill({ json: { lines: [] } }))
  await page.route('**/api/v1/knowledge.delivery', (route) => route.fulfill({ json: { switched_on: false } }))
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

/**
 * The same session on a phone 390 wide: folded, the row shows its whole name and `buttons` under it, and open, every line
 * down to `last` with nothing cut off. `shots` are the folded and the open picture, and `asking`, when given, that of the
 * confirmation Discard… opens, which is then cancelled.
 */
async function phoneShots(browser: Browser, planted: Planted, title: RegExp, buttons: string[], last: string, shots: [string, string], asking?: string) {
  const phone = await browser.newContext({ colorScheme: 'dark', viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true })
  try {
    const small = await phone.newPage()
    await show(small, planted)
    const summary = box(small).getByRole('button', { name: title })
    await expect(summary).toBeInViewport({ ratio: 1 })
    expect(await summary.evaluate((row) => row.scrollWidth <= row.clientWidth)).toBe(true)
    await expect(box(small).getByRole('button')).toHaveText([title, ...buttons])
    for (const name of buttons) await expect(box(small).getByRole('button', { name, exact: true })).toBeInViewport({ ratio: 1 })
    await small.screenshot({ path: shots[0], animations: 'disabled' })
    await summary.tap()
    await expect(box(small).getByText(last)).toBeInViewport({ ratio: 1 })
    for (const name of buttons) await expect(box(small).getByRole('button', { name, exact: true })).toBeInViewport({ ratio: 1 })
    expect(await box(small).evaluate((banner) => banner.scrollHeight <= banner.clientHeight)).toBe(true)
    await expect(box(small).getByText('Scroll for more')).toHaveCount(0)
    await expect(box(small).locator('[data-more]')).toHaveCount(0)
    await small.screenshot({ path: shots[1], animations: 'disabled' })
    if (asking) {
      await box(small).getByRole('button', { name: 'Discard…' }).tap()
      const dialog = small.getByRole('alertdialog', { name: 'Discard the parked checkout?' })
      await expect(dialog.getByRole('button', { name: 'Discard', exact: true })).toBeInViewport({ ratio: 1 })
      await small.screenshot({ path: asking, animations: 'disabled' })
      await dialog.getByRole('button', { name: 'Cancel' }).tap()
      await expect(dialog).toHaveCount(0)
    }
  } finally {
    await phone.close()
  }
}

test('a parked checkout shows its member the reason, with Resume, Export and Discard', async ({ page, cloudfield, browser }, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const planted = await plant(cloudfield, { parked: [parked] }, { state: 'none', released_at: ago(20) })
  await page.clock.setFixedTime(new Date(Date.parse(parked.at) + 20 * 60_000))
  await show(page, planted)
  const session = page.getByRole('main')
  const summary = box(page).getByRole('button', { name: /Checkout parked.*3\.0 GB kept on the server/ })
  await expect(summary).toHaveAttribute('aria-expanded', 'false')
  await expect(box(page).getByRole('button')).toHaveText([/Checkout parked/, 'Resume', 'Export', 'Discard…'])
  await expect(session.getByText(/from the parked checkout\.$/).first()).toBeVisible()
  await expect(session.getByText(/on its branch/)).toHaveCount(0)
  await expect(page.getByText('store: not found')).toHaveCount(0)
  await summary.click()
  await expect(box(page)).toContainText('The server parked the whole checkout as a 3.0 GB disk image 20 minutes ago.')
  await expect(box(page)).toContainText(parked.reason)
  await expect(box(page)).toContainText('To check an export: 3,221,225,472 bytes, SHA-256')
  const digest = box(page).getByTitle(parked.sha256)
  await expect(digest).toHaveText(parked.sha256)
  expect((await digest.boundingBox())!.width).toBeLessThan(160)
  await expect(box(page)).toContainText('Resume starts a new sandbox from the parked checkout. Export downloads the raw disk image as it is. Discard deletes it and any work saved only there.')
  await expect(box(page)).toContainText(kept)
  // All of one short image fits, so nothing says it scrolls and nothing fades.
  await expect(box(page).getByText('Scroll for more')).toHaveCount(0)
  await expect(box(page).locator('[data-more]')).toHaveCount(0)
  await page.screenshot({ path: testInfo.outputPath('parked-checkout-desktop.png'), animations: 'disabled' })

  await page.route('**/api/runs/run-parked-1/parks/**', (route) => {
    planted.sent.push(`export ${new URL(route.request().url()).pathname} token=${/^token=.+/.test(route.request().postData() ?? '')}`)
    return route.fulfill({ status: 409, json: { error: { message: 'the parked checkout changed since it was shown; nothing was done. Open the session again to see what the server keeps now' } } })
  })
  await box(page).getByRole('button', { name: 'Export', exact: true }).click()
  await expect(box(page).getByRole('alert')).toHaveText('Export failed: the parked checkout changed since it was shown; nothing was done. Open the session again to see what the server keeps now')
  expect(planted.sent).toEqual([`export /api/runs/run-parked-1/parks/${parked.checkout}/${parked.manifest} token=true`])
  expect(page.url()).toContain('run=run-parked-1')

  await phoneShots(browser, planted, /Checkout parked.*3\.0 GB kept on the server/, ['Resume', 'Export', 'Discard…'], kept,
    [testInfo.outputPath('parked-checkout-390-folded.png'), testInfo.outputPath('parked-checkout-390.png')], testInfo.outputPath('parked-checkout-discard-390.png'))

  await session.getByRole('button', { name: 'Discard…' }).click()
  const dialog = page.getByRole('alertdialog', { name: 'Discard the parked checkout?' })
  await expect(dialog).toContainText('This deletes the 3.0 GB disk image the server parked for this session. Work saved only there exists nowhere else and is deleted with it. The next sandbox starts from the tip of the session\'s branch. If a checkout is still on the server, nothing is discarded. This cannot be undone.')
  expect(planted.sent).toHaveLength(1)
  await page.screenshot({ path: testInfo.outputPath('parked-checkout-discard-desktop.png'), animations: 'disabled' })
  await dialog.getByRole('button', { name: 'Discard', exact: true }).click()
  await expect(box(page)).toHaveCount(0)
  expect(planted.sent.at(-1)).toBe(`run.parks.discard ${JSON.stringify({ run_id: 'run-parked-1', parked: [{ checkout: parked.checkout, manifest: parked.manifest }] })}`)
})

test('an image the server could not read stays beside a later one it could', async ({ page, cloudfield, browser }, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const older = { ...parked, at: ago(50), readable: false }
  const newer = { ...parked, manifest: 'c5'.repeat(32), sha256: '6f'.repeat(32) }
  const planted = await plant(cloudfield, { parked: [older, newer] }, { state: 'none', released_at: ago(20) })
  const resume = 'Resume starts a new sandbox from the image labelled for it.'
  const keptUnread = `${ownerOnly} The server keeps an image it could not read until you discard it or delete the session. Saving the resumed sandbox's work removes the image Resume uses.`
  const labels = ['Unreadable, export only', 'Resume uses this image']
  await show(page, planted)
  await box(page).getByRole('button', { name: /Checkout parked.*2 images, 6\.0 GB kept on the server/ }).click()
  await expect(page.getByRole('main').getByText(/from the session's branch/)).toHaveCount(0)
  // Each row says what Resume does with its image, in the order the server lists them: the older, unreadable one first.
  await expect(box(page).locator('[data-slot="state-badge"]')).toHaveText(labels)
  await expect(box(page).getByText('To check an export:')).toHaveCount(2)
  // One checkout needs no name on its rows, and the reason both images share is said once.
  await expect(box(page)).not.toContainText('session repository')
  await expect(box(page).getByText(parked.reason)).toHaveCount(1)
  await expect(box(page)).toContainText(resume)
  await expect(box(page)).toContainText(keptUnread)
  await expect(box(page).getByRole('button', { name: 'Export', exact: true })).toHaveCount(2)
  await page.screenshot({ path: testInfo.outputPath('parked-checkouts-unread-desktop.png'), animations: 'disabled' })
  const phone = await browser.newContext({ colorScheme: 'dark', viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true })
  try {
    const small = await phone.newPage()
    await show(small, planted)
    await box(small).getByRole('button', { name: /Checkout parked/ }).tap()
    await expect(box(small)).toContainText(resume)
    await expect(box(small).getByText(keptUnread)).toBeInViewport({ ratio: 1 })
    // Two images of one checkout fit the phone whole: both labels and both Export buttons, with nothing left to scroll to.
    const exports = box(small).getByRole('button', { name: 'Export', exact: true })
    await expect(exports).toHaveCount(2)
    for (const each of await exports.all()) {
      await expect(each).toBeInViewport({ ratio: 1 })
      expect(await inView(each)).toBe(true)
    }
    for (const label of labels) await expect(box(small).getByText(label, { exact: true })).toBeInViewport({ ratio: 1 })
    for (const name of ['Resume', 'Discard…']) await expect(box(small).getByRole('button', { name, exact: true })).toBeInViewport({ ratio: 1 })
    await expect(box(small).getByText('Scroll for more')).toHaveCount(0)
    await expect(box(small).locator('[data-more]')).toHaveCount(0)
    await expect(box(small)).toBeInViewport({ ratio: 1 })
    await small.screenshot({ path: testInfo.outputPath('parked-checkouts-unread-390.png'), animations: 'disabled' })
  } finally {
    await phone.close()
  }
})

test('one image with a long reason scrolls inside the banner on a phone', async ({ cloudfield, browser }) => {
  const long = { ...parked, reason: `${parked.reason} `.repeat(12).trim() }
  const planted = await plant(cloudfield, { parked: [long] }, { state: 'none', released_at: ago(20) })
  const phone = await browser.newContext({ colorScheme: 'dark', viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true })
  try {
    const small = await phone.newPage()
    await show(small, planted)
    await box(small).getByRole('button', { name: /Checkout parked/ }).tap()
    await expect(box(small).getByText('Scroll for more')).toBeVisible()
    await expect(box(small).locator('[data-more]')).toHaveCount(1)
    await expect(box(small)).toBeInViewport({ ratio: 1 })
    await expect(box(small).getByText(kept)).toBeInViewport({ ratio: 1 })
  } finally {
    await phone.close()
  }
})

test('five parked checkouts stay inside the phone screen, and a touch scroll reaches the last Export', async ({ cloudfield, browser }, testInfo) => {
  const five = Array.from({ length: 5 }, (_, n) => ({
    ...parked, checkout: n ? `run-parked-1-extra-${n}` : parked.checkout, ...(n ? { repo: `service-${n}` } : {}), manifest: `${n}a`.repeat(32), sha256: `${n}e`.repeat(32),
    reason: `The server could not verify all the Git work in this sandbox: the archive of cloudfield/run-parked-1 lacks commit 5f3e2a1c9b, which refs/heads/cloudfield/run-parked-1-a-long-branch-name-${n} and 14 other refs under refs/cloudfield/carried/ still reach; its pack objects/pack/pack-${`${n}c`.repeat(20)}.pack did not pass its check.`,
  }))
  const planted = await plant(cloudfield, { parked: five }, { state: 'none', released_at: ago(20) })
  const phone = await browser.newContext({ colorScheme: 'dark', viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true })
  try {
    const small = await phone.newPage()
    await show(small, planted)
    await small.route('**/api/runs/run-parked-1/parks/**', (route) => {
      planted.sent.push(`export ${new URL(route.request().url()).pathname}`)
      return route.fulfill({ status: 409, json: { error: { message: 'the parked checkout changed since it was shown; nothing was done' } } })
    })
    const summary = box(small).getByRole('button', { name: /5 checkouts parked.*15 GB kept on the server/ })
    await summary.tap()
    const exports = box(small).getByRole('button', { name: 'Export', exact: true })
    await expect(exports).toHaveCount(5)
    // Every image here is one Resume restores, so no row needs a label, and a name's colon sits against it.
    await expect(box(small).locator('[data-slot="state-badge"]')).toHaveCount(0)
    expect(await box(small).getByText('service-1', { exact: true }).evaluate((name) => getComputedStyle(name).paddingRight)).toBe('0px')
    await expect(box(small)).toBeInViewport({ ratio: 1 })
    await expect(box(small).getByText(`${ownerOnly} The server keeps them until you discard them, a resumed sandbox's work is saved, or the session is deleted.`)).toBeInViewport({ ratio: 1 })
    await expect(box(small).getByText('Scroll for more')).toBeVisible()
    await expect(exports.last()).not.toBeInViewport()
    await small.screenshot({ path: testInfo.outputPath('parked-checkouts-five-390.png'), animations: 'disabled' })

    // The finger stays inside the list's own box, read from the page without moving it.
    const list = await exports.first().evaluate((el) => {
      let node = el.parentElement!
      while (getComputedStyle(node).overflowY !== 'auto') node = node.parentElement!
      const { left, top, bottom } = node.getBoundingClientRect()
      return { x: left + 24, top: top + 24, bottom: bottom - 24 }
    })
    const finger = await phone.newCDPSession(small)
    for (let swipe = 0; swipe < 15 && !(await inView(exports.last())); swipe++) {
      await finger.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: list.x, y: list.bottom, id: 1 }] })
      for (let step = 1; step <= 10; step++) {
        await finger.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [{ x: list.x, y: list.bottom - (list.bottom - list.top) * step / 10, id: 1 }] })
        await small.evaluate(() => new Promise<void>((resolve) => requestAnimationFrame(() => resolve())))
      }
      await finger.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
      await small.waitForTimeout(300)
    }
    await expect(exports.last()).toBeInViewport({ ratio: 1 })
    await expect(summary).toBeInViewport({ ratio: 1 })
    await expect(box(small)).toBeInViewport({ ratio: 1 })
    await small.screenshot({ path: testInfo.outputPath('parked-checkouts-five-390-last.png'), animations: 'disabled' })
    const last = (await exports.last().boundingBox())!
    await small.touchscreen.tap(last.x + last.width / 2, last.y + last.height / 2)
    await expect.poll(() => planted.sent).toEqual([`export /api/runs/run-parked-1/parks/${five[4].checkout}/${five[4].manifest}`])
  } finally {
    await phone.close()
  }
})

test('a confirmation whose image was replaced offers only Close', async ({ page, cloudfield }, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const planted = await plant(cloudfield, { parked: [parked] }, { state: 'none', released_at: ago(20) })
  await show(page, planted)
  const refusal = 'the parked checkout changed since it was shown; nothing was done. Open the session again to see what the server keeps now'
  const later = { ...parked, manifest: 'c5'.repeat(32), sha256: '6f'.repeat(32) }
  await page.route('**/api/v1/run.parks.discard', (route) => {
    planted.sent.push(`run.parks.discard ${route.request().postData()}`)
    planted.answer = { parked: [later] }
    return route.fulfill({ status: 409, json: { error: { code: -32003, message: refusal } } })
  })
  await box(page).getByRole('button', { name: 'Discard…' }).click()
  const dialog = page.getByRole('alertdialog', { name: 'Discard the parked checkout?' })
  await dialog.getByRole('button', { name: 'Discard', exact: true }).click()
  await expect(dialog).toContainText('What the server keeps parked for this session changed while this was open. Close this, then press Discard… to see what it would delete now.')
  await expect(dialog.getByRole('alert')).toContainText(refusal)
  await expect(dialog.getByRole('button')).toHaveText(['Close'])
  await page.screenshot({ path: testInfo.outputPath('parked-checkout-discard-changed-desktop.png'), animations: 'disabled' })
  await dialog.getByRole('button', { name: 'Close' }).click()
  await box(page).getByRole('button', { name: 'Discard…' }).click()
  await dialog.getByRole('button', { name: 'Discard', exact: true }).click()
  await expect.poll(() => planted.sent).toEqual([parked, later].map((p) => `run.parks.discard ${JSON.stringify({ run_id: 'run-parked-1', parked: [{ checkout: p.checkout, manifest: p.manifest }] })}`))
})

test('a session closed while its park is unfinished keeps the reason and Retry for its member', async ({ page, cloudfield, browser }, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const retryAt = new Date(Date.now() + 10 * 60_000).toISOString()
  const planted = await plant(cloudfield, { parked: [], incomplete: { retry_at: retryAt, reason: unfinished } },
    { state: 'ending', step: 'Saving work', error: 'the server could not finish removing the sandbox', retry_at: retryAt })
  await show(page, planted)
  await box(page).getByRole('button', { name: /Checkout not parked yet.*next try/ }).click()
  await expect(box(page).getByText(unfinished, { exact: true })).toBeVisible()
  await expect(box(page)).toContainText('Retry tries now. The server retries by itself at ')
  await expect(box(page)).toContainText('Closing the session finishes once parking does, and these disks stay on the server until then.')
  await expect(box(page)).not.toContainText('Resume')
  await expect(box(page)).toContainText(ownerOnly)
  await expect(box(page).getByRole('button')).toHaveText([/Checkout not parked yet/, 'Retry'])
  await page.screenshot({ path: testInfo.outputPath('park-incomplete-closing-desktop.png'), animations: 'disabled' })
  await phoneShots(browser, planted, /Checkout not parked yet.*next try/, ['Retry'], ownerOnly,
    [testInfo.outputPath('park-incomplete-closing-390-folded.png'), testInfo.outputPath('park-incomplete-closing-390.png')])
  await box(page).getByRole('button', { name: 'Retry', exact: true }).click()
  await expect.poll(() => planted.sent).toEqual(['run.parks.retry {"run_id":"run-parked-1"}'])
})

test('a park that did not finish offers its member Retry and nothing that touches the disks', async ({ page, cloudfield, browser }, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const retryAt = new Date(Date.now() + 10 * 60_000).toISOString()
  const planted = await plant(cloudfield, { parked: [], incomplete: { retry_at: retryAt, reason: unfinished } }, { state: 'releasing', step: 'Saving work', retry_at: retryAt })
  await show(page, planted)
  const session = page.getByRole('main')
  await box(page).getByRole('button', { name: /Checkout not parked yet.*next try/ }).click()
  await expect(box(page)).toContainText('The server could not finish parking this session\'s checkout. It removed nothing: the sandbox\'s disks stay on the server until the park is complete and checked.')
  await expect(box(page).getByText(unfinished, { exact: true })).toBeVisible()
  await expect(box(page)).toContainText('Retry tries now. The server retries by itself at ')
  await expect(box(page)).toContainText('Resume does not skip the park: the new sandbox starts once parking finishes, and these disks stay on the server until then.')
  await expect(box(page)).toContainText(ownerOnly)
  await expect(box(page).getByRole('button')).toHaveText([/Checkout not parked yet/, 'Retry'])
  await expect.poll(() => session.getByText('Checkout not parked yet').count()).toBeGreaterThan(1)
  await expect(session.getByText(/Freeing the sandbox/)).toHaveCount(0)
  await expect(session.getByText(/once parking finishes\.$/).first()).toBeVisible()
  await expect(page.getByText('store: not found')).toHaveCount(0)
  await page.screenshot({ path: testInfo.outputPath('park-incomplete-desktop.png'), animations: 'disabled' })
  await phoneShots(browser, planted, /Checkout not parked yet.*next try/, ['Retry'], ownerOnly,
    [testInfo.outputPath('park-incomplete-390-folded.png'), testInfo.outputPath('park-incomplete-390.png')])
  await box(page).getByRole('button', { name: 'Retry', exact: true }).click()
  await expect.poll(() => planted.sent).toEqual(['run.parks.retry {"run_id":"run-parked-1"}'])
})
