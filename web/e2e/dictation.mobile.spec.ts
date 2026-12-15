// Dictation in the Assistant composer on a narrow phone, against a real
// gateway and server. The server has no speech model here, so server.info is
// answered with the dictation feature; Chromium's fake microphone supplies
// the audio. The Assistant is answered as mid-turn, so its composer shows
// Stop and Queue beside the dictation controls.

import { signInAdmin } from './harness/setup'
import { expect, test } from './mobile'

test.use({
  launchOptions: { args: ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream'] },
  permissions: ['microphone'],
  viewport: { width: 320, height: 640 },
})

test('Cancel dictation stays on screen and works in a running Assistant composer at 320 px', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  await signInAdmin(alice, aether.server)
  await page.route('**/api/v1/server.info', async (route) => {
    const info = await (await route.fetch()).json()
    await route.fulfill({ json: { ...info, features: [...(info.features ?? []), 'dictation'] } })
  })
  await page.route('**/api/v1/assistant.status', (route) => route.fulfill({
    json: { state: 'running', agent: 'claude', agents: [{ name: 'claude', display_name: 'Claude Code', ready: true }], confirmations: [], auto_approve: false, suggest_auto_approve: false, share_view: true },
  }))
  await page.routeWebSocket(/\/ws\/assistant/, (ws) => {
    ws.onMessage(() => ws.send(JSON.stringify({ ok: true, seq: 0, replay: 0, epoch: 0, live: true, has_control: false, state: { turn_in_flight: true, queued: 0, pending: [], prompt_images: false } })))
  })

  await page.goto(alice.url)
  await page.getByRole('button', { name: 'Assistant', exact: true }).first().tap()
  const assistant = page.locator('#assistant')
  await expect(assistant.getByRole('textbox', { name: 'Message the assistant' })).toBeVisible()
  await expect(assistant.getByRole('button', { name: 'Stop', exact: true })).toBeVisible()
  await expect(assistant.getByRole('button', { name: 'Queue', exact: true })).toBeVisible()

  await assistant.getByRole('button', { name: 'Dictate', pressed: false }).tap()
  const cancel = assistant.getByRole('button', { name: 'Cancel dictation' })
  await expect(cancel).toBeVisible()
  const box = (await cancel.boundingBox())!
  expect(box.x).toBeGreaterThanOrEqual(0)
  expect(box.x + box.width).toBeLessThanOrEqual(320)
  await cancel.tap()
  await expect(assistant.getByRole('button', { name: 'Dictate', pressed: false })).toBeVisible()
  await expect(cancel).toHaveCount(0)
})
