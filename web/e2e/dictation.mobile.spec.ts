// Dictation in the Assistant composer on a narrow phone, against a real
// gateway and server. The server has no speech model here, so server.info is
// answered with the dictation feature and dictation.transcribe is held open,
// to stay in Transcribing; Chromium's fake microphone supplies the audio. The
// Assistant is answered as mid-turn, so its composer shows Stop and Queue
// beside the dictation controls.

import type { Page } from '@playwright/test'
import { signInAdmin } from './harness/setup'
import { expect, test } from './mobile'

test.use({
  launchOptions: { args: ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream'] },
  permissions: ['microphone'],
  viewport: { width: 320, height: 640 },
})

/** Starts dictating, then checks Cancel is on screen and taps it while recording, and again while transcribing. */
async function cancelWhileRecordingAndTranscribing(page: Page, width: number) {
  const assistant = page.locator('#assistant')
  await expect(assistant.getByRole('textbox', { name: 'Message the assistant' })).toBeVisible()
  await expect(assistant.getByRole('button', { name: 'Stop', exact: true })).toBeVisible()
  await expect(assistant.getByRole('button', { name: 'Queue', exact: true })).toBeVisible()
  const mic = assistant.getByRole('button', { name: 'Dictate' })
  const cancel = assistant.getByRole('button', { name: 'Cancel dictation' })
  const onScreen = async () => {
    const box = (await cancel.boundingBox())!
    expect(box.x, `Cancel at ${width} px`).toBeGreaterThanOrEqual(0)
    expect(box.x + box.width, `Cancel at ${width} px`).toBeLessThanOrEqual(width)
  }

  await mic.tap()
  await expect(mic).toHaveAttribute('aria-pressed', 'true')
  await onScreen()
  await cancel.tap()
  await expect(mic).toHaveAttribute('aria-pressed', 'false')
  await expect(cancel).toHaveCount(0)

  await mic.tap()
  await expect(mic).toHaveAttribute('aria-pressed', 'true')
  // Long enough for the fake device to deliver a few worklet chunks.
  await page.waitForTimeout(1_000)
  await mic.tap()
  await expect(mic).toContainText('Transcribing…')
  await onScreen()
  await cancel.tap()
  await expect(mic).toHaveAttribute('aria-pressed', 'false')
  await expect(cancel).toHaveCount(0)
}

test('Cancel dictation stays on screen and works in a running Assistant composer at 320 px, and at 360 px with Larger text', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  await signInAdmin(alice, aether.server)
  await page.route('**/api/v1/server.info', async (route) => {
    const info = await (await route.fetch()).json()
    await route.fulfill({ json: { ...info, features: [...(info.features ?? []), 'dictation'] } })
  })
  await page.route('**/api/v1/dictation.transcribe', () => {})
  await page.route('**/api/v1/assistant.status', (route) => route.fulfill({
    json: { state: 'running', agent: 'claude', agents: [{ name: 'claude', display_name: 'Claude Code', ready: true }], confirmations: [], auto_approve: false, suggest_auto_approve: false, share_view: true },
  }))
  await page.routeWebSocket(/\/ws\/assistant/, (ws) => {
    ws.onMessage(() => ws.send(JSON.stringify({ ok: true, seq: 0, replay: 0, epoch: 0, live: true, has_control: false, state: { turn_in_flight: true, queued: 0, pending: [], prompt_images: false } })))
  })

  await page.goto(alice.url)
  await page.getByRole('button', { name: 'Assistant', exact: true }).first().tap()
  await cancelWhileRecordingAndTranscribing(page, 320)

  // Settings → Text size → Larger, as the store keeps it.
  await page.evaluate(() => {
    const stored = JSON.parse(localStorage.getItem('aether.ui') ?? 'null') ?? { state: {}, version: 15 }
    stored.state.textSize = 'larger'
    localStorage.setItem('aether.ui', JSON.stringify(stored))
  })
  await page.setViewportSize({ width: 360, height: 640 })
  await page.reload()
  await expect(page.locator('html')).toHaveAttribute('data-text-size', 'larger')
  // The sheet may come back open after the reload.
  const box = page.locator('#assistant').getByRole('textbox', { name: 'Message the assistant' })
  await expect(page.getByRole('button', { name: 'Assistant', exact: true }).or(box).first()).toBeVisible()
  if (!(await box.isVisible())) await page.getByRole('button', { name: 'Assistant', exact: true }).first().tap()
  await cancelWhileRecordingAndTranscribing(page, 360)
})
