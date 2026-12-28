// Dictation in a session composer against a real gateway and server. The
// server has no speech model here, so server.info is answered with the
// dictation features and dictation.transcribe and dictation.stream with fixed
// text; Chromium's fake microphone supplies the audio. The run is one the
// server never launched, added to run.list and run.get, so the composer
// renders without Docker.

import type { Page } from '@playwright/test'
import { type Cloudfield, expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'
import { SessionViews } from './pages/session-views'

test.use({
  launchOptions: { args: ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream'] },
  permissions: ['microphone'],
})

const runID = 'run-dictation'

/** Opens the session composer with `features` added to server.info, the draft typed and the caret after "parser". */
async function openComposer(page: Page, cloudfield: Cloudfield, features: string[]) {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  const id = await memberID(alice)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string; name: string }[] }>('workspace.list')
  const now = new Date().toISOString()
  const run = {
    id: runID,
    workspace_id: workspaces[0].id,
    member_id: id,
    account_member_id: id,
    task: 'tidy the importer',
    title: 'Tidy the importer',
    harness: 'claude',
    mode: 'tui',
    status: 'running',
    state: 'working',
    status_seq: 1,
    branch: 'cloudfield/run-dictation',
    created_at: now,
    started_at: now,
    finished_at: null,
  }

  await page.route('**/api/v1/server.info', async (route) => {
    const info = await (await route.fetch()).json()
    await route.fulfill({ json: { ...info, features: [...(info.features ?? []), ...features] } })
  })
  await page.route('**/api/v1/run.list', async (route) => {
    const list = await (await route.fetch()).json()
    await route.fulfill({ json: { ...list, runs: [...(list.runs ?? []), run] } })
  })
  await page.route('**/api/v1/run.get', async (route) => {
    if (route.request().postDataJSON()?.run_id !== runID) return route.fallback()
    await route.fulfill({ json: { run } })
  })
  const sent: string[] = []
  await page.route(/\/api\/v1\/run\.(inject|room\.post)$/, async (route) => {
    sent.push(route.request().url())
    await route.abort()
  })

  await page.setViewportSize({ width: 1280, height: 800 })
  await page.goto(`${alice.url}&run=${runID}`)
  await new SessionViews(page).show('Chat')
  const box = page.getByRole('textbox', { name: 'Message the agent' })
  await box.fill('Rewrite the parser then ship it')
  await box.evaluate((el: HTMLTextAreaElement) => el.setSelectionRange(18, 18))
  await box.focus()
  return { box, sent }
}

test('a dictated message lands at the caret of the session composer, unsent', async ({ page, cloudfield }) => {
  const uploads: { audio_base64: string; hints: string[] }[] = []
  await page.route('**/api/v1/dictation.transcribe', async (route) => {
    uploads.push(route.request().postDataJSON())
    if (uploads.length > 1) return route.fulfill({ status: 503, json: { error: { code: -32004, message: 'dictation is busy: 2 requests queued; try again' } } })
    await route.fulfill({ json: { text: 'and keep the old parser' } })
  })
  const { box, sent } = await openComposer(page, cloudfield, ['dictation'])

  await page.getByRole('button', { name: 'Dictate', pressed: false }).click()
  const stop = page.getByRole('button', { name: 'Dictate', pressed: true })
  await expect(stop).toBeVisible()
  await expect(page.getByRole('status').filter({ hasText: /^Recording/ })).toBeAttached()
  // The press leaves focus in the box, so a phone's keyboard stays up, and Enter cannot send mid-recording.
  await expect(box).toBeFocused()
  await box.press('Enter')
  // Long enough for the fake device to deliver a few worklet chunks.
  await page.waitForTimeout(1_000)
  await stop.click()

  await expect(box).toHaveValue('Rewrite the parser and keep the old parser then ship it')
  await expect(box).toBeFocused()
  expect(await box.evaluate((el: HTMLTextAreaElement) => el.selectionStart)).toBe('Rewrite the parser and keep the old parser'.length)
  const wav = Buffer.from(uploads[0].audio_base64, 'base64')
  expect(wav.toString('ascii', 0, 4)).toBe('RIFF')
  expect(wav.readUInt16LE(22)).toBe(1)
  expect(wav.readUInt32LE(24)).toBe(16_000)
  expect(wav.readUInt32LE(40)).toBeGreaterThan(16_000)
  expect(uploads[0].hints).toEqual(expect.arrayContaining(['project', 'Tidy the importer']))

  // A failure shows the server's words above the box and leaves the draft and focus where they were.
  await page.getByRole('button', { name: 'Dictate', pressed: false }).click()
  await page.waitForTimeout(500)
  await page.getByRole('button', { name: 'Dictate', pressed: true }).click()
  await expect(page.getByRole('alert').filter({ hasText: 'dictation is busy: 2 requests queued; try again' })).toBeVisible()
  await expect(box).toBeFocused()
  await expect(box).toHaveValue('Rewrite the parser and keep the old parser then ship it')
  expect(uploads).toHaveLength(2)
  expect(sent).toEqual([])
})

test('live dictation shows the words greyed in the box while recording', async ({ page, cloudfield }) => {
  const calls: { session: string; seq: number; audio_base64?: string; more?: boolean; final?: boolean; cancel?: boolean }[] = []
  let hear = () => {}
  const listening = new Promise<void>((resolve) => { hear = resolve })
  let understand = () => {}
  const spoken = new Promise<void>((resolve) => { understand = resolve })
  let decodes = 0
  await page.route('**/api/v1/dictation.stream', async (route) => {
    const params = route.request().postDataJSON()
    calls.push(params)
    const answer = (committed: string, tentative: string) => route.fulfill({ json: { committed, tentative } })
    if (params.cancel) return answer('', '')
    if (params.final) return answer('and keep the old parser', '')
    if (params.seq === 0) {
      await listening
      return answer('', '')
    }
    if (params.more) return answer('', '')
    if (++decodes === 1) return answer('', 'and keep')
    await spoken
    return answer('and keep', 'the old')
  })
  const { box, sent } = await openComposer(page, cloudfield, ['dictation', 'dictation.live'])
  const veil = page.locator('[data-slot="dictation-veil"]')
  const greyed = veil.locator('[data-slot="dictation-live"]')

  await page.getByRole('button', { name: 'Dictate', pressed: false }).click()
  await expect(page.getByRole('button', { name: 'Dictate', pressed: true })).toBeVisible()
  await expect(box).toHaveValue('Rewrite the parser Listening… then ship it')
  await expect(greyed).toHaveText('Listening…')
  // The veil lies exactly over the box, scrolled with it, with a tint on the dictated words only.
  const [over, under] = await Promise.all([veil.boundingBox(), box.boundingBox()])
  for (const side of ['x', 'y', 'width', 'height'] as const) expect(Math.abs(over![side] - under![side])).toBeLessThan(1)
  expect(await veil.evaluate((el) => getComputedStyle(el).color)).toBe('rgba(0, 0, 0, 0)')
  expect(await greyed.evaluate((el) => getComputedStyle(el).backgroundColor)).not.toBe('rgba(0, 0, 0, 0)')

  hear()
  await expect(box).toHaveValue('Rewrite the parser and keep then ship it')
  await expect(greyed).toHaveText('and keep')
  await box.press('x')
  await expect(box).toHaveValue('Rewrite the parser and keep then ship it')

  understand()
  await expect(box).toHaveValue('Rewrite the parser and keep the old then ship it')
  await page.getByRole('button', { name: 'Dictate', pressed: true }).click()
  await expect(box).toHaveValue('Rewrite the parser and keep the old parser then ship it')
  await expect(veil).toHaveCount(0)
  await expect(box).toBeFocused()
  expect(await box.evaluate((el: HTMLTextAreaElement) => el.selectionStart)).toBe('Rewrite the parser and keep the old parser'.length)
  const first = calls.filter((call) => call.session === calls[0].session)
  expect(first.map((call) => call.seq)).toEqual(first.map((_, i) => i))
  expect(first.at(-1)?.final).toBe(true)
  for (const call of first) expect(Buffer.from(call.audio_base64 ?? '', 'base64').length).toBeLessThanOrEqual(44_000)
  expect(first.some((call) => call.audio_base64)).toBe(true)

  // Escape puts the box back as it was and drops the session.
  await page.getByRole('button', { name: 'Dictate', pressed: false }).click()
  await expect(greyed).toBeVisible()
  await box.press('Escape')
  await expect(box).toHaveValue('Rewrite the parser and keep the old parser then ship it')
  await expect(veil).toHaveCount(0)
  await expect.poll(() => calls.some((call) => call.cancel && call.session !== calls[0].session)).toBe(true)
  expect(sent).toEqual([])
})
