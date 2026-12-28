// Dictation on a narrow phone, against a real gateway and server. The server
// has no speech model here, so server.info is answered with the dictation
// feature and dictation.transcribe is held open, to stay in Transcribing;
// Chromium's fake microphone supplies the audio. Cancel dictation must stay on
// screen and be the only control its target covers, in each of the three
// boxes that dictate: the running Assistant's, a Standard session's and New
// session's.

import type { Locator, Page } from '@playwright/test'
import { memberID, seedWorkspace, signInAdmin } from './harness/setup'
import { expect, test } from './mobile'

test.use({
  launchOptions: { args: ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream'] },
  permissions: ['microphone'],
  viewport: { width: 320, height: 640 },
})

// A 1x1 PNG.
const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==', 'base64')

async function offerDictation(page: Page) {
  await page.route('**/api/v1/server.info', async (route) => {
    const info = await (await route.fetch()).json()
    await route.fulfill({ json: { ...info, features: [...(info.features ?? []), 'dictation'] } })
  })
  await page.route('**/api/v1/dictation.transcribe', () => {})
}

/** Taps the mic in `scope` and waits for Recording itself: the level meter, which Starting mic does not show. */
async function record(scope: Locator) {
  await scope.getByRole('button', { name: 'Dictate', pressed: false }).tap()
  await expect(scope.locator('[data-slot="dictation-meter"]').first()).toBeVisible()
}

/** Every point Cancel dictation answers a tap at, checked at the four corners of its hit box, inset 1 px. */
async function expectWholeTargetOnScreen(cancel: Locator) {
  const corners = await cancel.evaluate((button) => {
    const box = button.getBoundingClientRect()
    const after = getComputedStyle(button, '::after')
    const out = (side: string) => Math.max(0, -(Number.parseFloat(side) || 0))
    const hit = { left: box.left - out(after.left), top: box.top - out(after.top), right: box.right + out(after.right), bottom: box.bottom + out(after.bottom) }
    return [[hit.left + 1, hit.top + 1], [hit.right - 1, hit.top + 1], [hit.left + 1, hit.bottom - 1], [hit.right - 1, hit.bottom - 1]].map(([x, y]) => ({
      x, y,
      onScreen: x >= 0 && y >= 0 && x <= window.innerWidth && y <= window.innerHeight,
      hits: document.elementFromPoint(x, y)?.closest('button') === button,
    }))
  })
  for (const corner of corners) expect(corner, 'a corner of the Cancel dictation hit box').toMatchObject({ onScreen: true, hits: true })
}

/** Every word in the pill shows whole, and the turn's own buttons stay on screen beside it. */
async function expectWholePill(mic: Locator, beside: Locator[]) {
  const cut = await mic.evaluate((button) => [...button.querySelectorAll('span')].filter((span) => span.scrollWidth > span.clientWidth).map((span) => span.textContent))
  expect(cut, 'words cut in the dictation pill').toEqual([])
  for (const button of beside) await expect(button).toBeInViewport({ ratio: 1 })
}

async function cancelWhileRecordingAndTranscribing(page: Page) {
  const assistant = page.locator('#assistant')
  await expect(assistant.getByRole('textbox', { name: 'Message the assistant' })).toBeVisible()
  await expect(assistant.getByRole('button', { name: 'Stop', exact: true })).toBeVisible()
  await expect(assistant.getByRole('button', { name: 'Queue', exact: true })).toBeVisible()
  const mic = assistant.getByRole('button', { name: 'Dictate' })
  const cancel = assistant.getByRole('button', { name: 'Cancel dictation' })

  await record(assistant)
  await expectWholeTargetOnScreen(cancel)
  await cancel.tap()
  await expect(mic).toHaveAttribute('aria-pressed', 'false')
  await expect(cancel).toHaveCount(0)

  await record(assistant)
  // Long enough for the fake device to deliver a few worklet chunks.
  await page.waitForTimeout(1_000)
  await mic.tap()
  await expect(mic).toContainText('Transcribing…')
  await expectWholePill(mic, [assistant.getByRole('button', { name: 'Stop', exact: true }), assistant.getByRole('button', { name: 'Queue', exact: true })])
  await expectWholeTargetOnScreen(cancel)
  await cancel.tap()
  await expect(mic).toHaveAttribute('aria-pressed', 'false')
  await expect(cancel).toHaveCount(0)
}

test('Cancel dictation stays on screen and works in a running Assistant composer at 320 px, and at 360 px with Larger text', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await signInAdmin(alice, cloudfield.server)
  await offerDictation(page)
  await page.route('**/api/v1/assistant.status', (route) => route.fulfill({
    json: { state: 'running', agent: 'claude', agents: [{ name: 'claude', display_name: 'Claude Code', ready: true }], confirmations: [], auto_approve: false, suggest_auto_approve: false, share_view: true },
  }))
  await page.routeWebSocket(/\/ws\/assistant/, (ws) => {
    ws.onMessage(() => ws.send(JSON.stringify({ ok: true, seq: 0, replay: 0, epoch: 0, live: true, has_control: false, state: { turn_in_flight: true, queued: 0, pending: [], prompt_images: false } })))
  })

  await page.goto(alice.url)
  await page.getByRole('button', { name: 'Assistant', exact: true }).first().tap()
  await cancelWhileRecordingAndTranscribing(page)

  // Settings → Text size → Larger, as the store keeps it.
  await page.evaluate(() => {
    const stored = JSON.parse(localStorage.getItem('cloudfield.ui') ?? 'null') ?? { state: {}, version: 15 }
    stored.state.textSize = 'larger'
    localStorage.setItem('cloudfield.ui', JSON.stringify(stored))
  })
  await page.setViewportSize({ width: 360, height: 640 })
  await page.reload()
  await expect(page.locator('html')).toHaveAttribute('data-text-size', 'larger')
  // The sheet may come back open after the reload.
  const box = page.locator('#assistant').getByRole('textbox', { name: 'Message the assistant' })
  await expect(page.getByRole('button', { name: 'Assistant', exact: true }).or(box).first()).toBeVisible()
  if (!(await box.isVisible())) await page.getByRole('button', { name: 'Assistant', exact: true }).first().tap()
  await cancelWhileRecordingAndTranscribing(page)
})

test('a tap on Insert a template beside a Standard session composer opens templates and the recording goes on', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  const id = await memberID(alice)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const now = new Date().toISOString()
  const run = {
    id: 'run-dictation-phone', workspace_id: workspaces[0].id, member_id: id, account_member_id: id,
    task: 'tidy the importer', title: 'Tidy the importer', harness: 'claude', mode: 'tui', status: 'running', state: 'working',
    status_seq: 1, branch: 'cloudfield/run-dictation-phone', created_at: now, started_at: now, finished_at: null,
  }
  await offerDictation(page)
  await page.route('**/api/v1/run.list', async (route) => {
    const list = await (await route.fetch()).json()
    await route.fulfill({ json: { ...list, runs: [...(list.runs ?? []), run] } })
  })
  await page.route('**/api/v1/run.get', async (route) => {
    if (route.request().postDataJSON()?.run_id !== run.id) return route.fallback()
    await route.fulfill({ json: { run } })
  })

  await page.setViewportSize({ width: 360, height: 740 })
  await page.goto(`${alice.url}&run=${run.id}&view=session`)
  const box = page.getByRole('textbox', { name: 'Message the agent' })
  await box.fill('tidy the importer')
  await record(page.locator('body'))

  // Near its right edge, next to the dictation controls.
  const template = page.getByRole('button', { name: 'Insert a template' })
  const area = (await template.boundingBox())!
  await template.tap({ position: { x: area.width - 5, y: area.height / 2 } })
  await expect(page.getByRole('dialog', { name: 'Insert a template' })).toBeVisible()
  await expect(page.locator('[data-slot="dictation-meter"]').first()).toBeAttached()
  // The open dialog hides the page from the accessibility tree, so the mic is found by its attributes.
  await expect(page.locator('[data-dictation] button[aria-label="Dictate"][aria-pressed="true"]')).toBeAttached()
})

test('a tap on Remove image beside New session dictation removes the image and the recording goes on', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  await offerDictation(page)
  await page.route('**/api/v1/agent.list', (route) => route.fulfill({ json: { agents: [{ name: 'claude', display_name: 'Claude Code', source: 'shipped', installed: true, login_found: true, enhanced: 'adapter', enhanced_installed: true, default_mode: 'acp' }] } }))

  await page.goto(alice.url)
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'New session' }).tap()
  const dialog = page.getByRole('region', { name: 'New session' })
  await dialog.getByLabel('Task').fill('match the header to these screenshots')
  await dialog.getByLabel('Choose images to attach').setInputFiles(['one', 'two', 'three'].map((name) => ({ name: `${name}.png`, mimeType: 'image/png', buffer: png })))
  const images = dialog.getByRole('list', { name: 'Attached images' }).getByRole('listitem')
  await expect(images).toHaveCount(3)
  await record(dialog)

  await dialog.getByRole('button', { name: /^Remove image 2:/ }).tap()
  await expect(images).toHaveCount(2)
  await expect(dialog.locator('[data-slot="dictation-meter"]').first()).toBeVisible()
  await expect(dialog.getByRole('button', { name: 'Dictate', pressed: true })).toBeVisible()
})
