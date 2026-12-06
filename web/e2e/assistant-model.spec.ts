// Settings → Assistant → Model against a real gateway and server. The
// assistant's status and stream are scripted as in
// assistant-approval-rules.mobile.spec.ts, and agent.models is answered
// here, since the real one probes an agent in the member's environment.
// Saving a choice is answered here too: the server checks it against that
// same probe (internal/assistant/model_test.go covers the server side).

import type { Route } from '@playwright/test'
import { expect, test } from './fixtures'

const json = (route: Route, body: unknown) =>
  route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) })

for (const width of [1440, 430, 360]) {
  test(`a member picks the assistant's model at ${width}px`, async ({ page, aether }) => {
    await page.setViewportSize({ width, height: 900 })
    await page.emulateMedia({ colorScheme: 'dark' })
    const alice = await aether.member('alice')
    await alice.api.local('link.apply', { addr: aether.server.addr, name: alice.name })
    const status = { state: 'idle', agent: 'claude', agents: [{ name: 'claude', display_name: 'Claude Code', ready: true }], auto_approve: false, suggest_auto_approve: false, share_view: true, approval_chosen: true, confirmations: [] }
    await page.route('**/api/v1/assistant.status', (route) => json(route, status))
    await page.routeWebSocket(/\/ws\/assistant/, (ws) => {
      ws.onMessage(() => ws.send([{ ok: true, seq: 0, replay: 0, epoch: 0, live: true, has_control: false, state: { turn_in_flight: false, queued: 0, pending: [], prompt_images: false } }, { status }].map((f) => JSON.stringify(f)).join('\n')))
    })
    await page.route('**/api/v1/agent.models', (route) => json(route, {
      source: 'agent',
      default_label: 'Opus 5.5',
      models: [
        { id: 'opus', name: 'Opus 5.5', description: 'For complex work and everyday tasks' },
        { id: 'sonnet', name: 'Sonnet 5.5', description: 'Most efficient for simpler tasks' },
      ],
    }))
    const saves: unknown[] = []
    await page.route('**/api/v1/assistant.settings', (route) => {
      const params = route.request().postDataJSON() as { model?: string }
      if (params.model === undefined) return route.fallback()
      saves.push(params)
      return json(route, { auto_approve: false, suggest_auto_approve: false, suggestion_off: false, share_view: true, approval_chosen: true, model: params.model, model_agent: 'claude' })
    })

    const url = new URL(alice.url)
    url.searchParams.set('page', 'settings')
    url.searchParams.set('id', 'assistant-model')
    await page.goto(url.toString())
    const section = page.getByRole('region', { name: 'Model' })
    const picker = section.getByRole('combobox', { name: 'Model the assistant uses' })
    await expect(picker).toHaveText('Agent default')
    await expect(picker).toBeEnabled()

    await picker.click()
    await page.getByRole('option', { name: /^Sonnet 5.5/ }).click()
    await expect(picker).toHaveText('Sonnet 5.5')
    expect(saves).toEqual([{ model: 'sonnet', model_agent: 'claude' }])
    const box = (await picker.boundingBox())!
    expect(box.x + box.width).toBeLessThanOrEqual(width)
    if (process.env.AETHER_SCREENSHOT_DIR) {
      await section.scrollIntoViewIfNeeded()
      await page.screenshot({ path: `${process.env.AETHER_SCREENSHOT_DIR}/assistant-model-${width}.png` })
      await picker.click()
      await expect(page.getByRole('option', { name: /^Opus 5.5/ })).toBeVisible()
      await page.getByRole('dialog', { name: 'Models' }).evaluate((el) => Promise.all(el.getAnimations({ subtree: true }).map((a) => a.finished)))
      await page.screenshot({ path: `${process.env.AETHER_SCREENSHOT_DIR}/assistant-model-open-${width}.png` })
    }
  })
}
