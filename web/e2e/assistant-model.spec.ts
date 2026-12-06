// Settings → Assistant → Model against a real gateway and server. The
// assistant's status and stream are scripted as in
// assistant-approval-rules.mobile.spec.ts, and agent.models is answered
// here, since the real one probes an agent in the member's environment.
// Saving a choice is answered here too: the server checks it against that
// same probe (internal/assistant/model_test.go covers the server side).

import type { Page, Route } from '@playwright/test'
import type { Member } from './fixtures'
import { expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

const json = (route: Route, body: unknown) =>
  route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) })

const models = {
  source: 'agent',
  default_label: 'Opus 5.5',
  models: [
    { id: 'opus', name: 'Opus 5.5', description: 'For complex work and everyday tasks' },
    { id: 'sonnet', name: 'Sonnet 5.5', description: 'Most efficient for simpler tasks' },
  ],
}

const refusal = 'assistant: unknown model: claude does not offer "opus-9"; it offers opus, sonnet'

interface Plant {
  agent?: boolean
  stored?: string
  listFails?: boolean
  refuse?: boolean
  reading?: boolean
}

async function plant(page: Page, alice: Member, { agent = true, stored, listFails, refuse, reading }: Plant) {
  const status = agent
    ? { state: 'idle', agent: 'claude', agents: [{ name: 'claude', display_name: 'Claude Code', ready: true }], auto_approve: false, suggest_auto_approve: false, share_view: true, approval_chosen: true, confirmations: [] }
    : { state: 'setup', agents: [{ name: 'claude', display_name: 'Claude Code', ready: false, reason: 'Not signed in for the assistant.' }], auto_approve: false, suggest_auto_approve: false, share_view: true, confirmations: [] }
  await page.route('**/api/v1/assistant.status', (route) => json(route, status))
  await page.routeWebSocket(/\/ws\/assistant/, (ws) => {
    ws.onMessage(() => ws.send([{ ok: true, seq: 0, replay: 0, epoch: 0, live: true, has_control: false, state: { turn_in_flight: false, queued: 0, pending: [], prompt_images: false } }, { status }].map((f) => JSON.stringify(f)).join('\n')))
  })
  await page.route('**/api/v1/agent.models', (route) => json(route, listFails
    ? { source: 'none', models: [], error: 'claude did not report its models; update Claude Code' }
    : models))
  const settings = { auto_approve: false, suggest_auto_approve: false, suggestion_off: false, share_view: true, approval_chosen: true }
  await page.route('**/api/v1/assistant.settings', (route) => {
    const params = route.request().postDataJSON() as { model?: string }
    if (params.model === undefined) {
      if (reading) return new Promise<void>(() => {})
      return json(route, stored ? { ...settings, model: stored, model_agent: 'claude' } : settings)
    }
    if (refuse) return route.fulfill({ status: 400, contentType: 'application/json', body: JSON.stringify({ error: { code: -32602, message: refusal } }) })
    return json(route, { ...settings, model: params.model, model_agent: 'claude' })
  })
  const url = new URL(alice.url)
  url.searchParams.set('page', 'settings')
  url.searchParams.set('id', 'assistant')
  await page.goto(url.toString())
}

const picker = (page: Page) => page.getByRole('region', { name: 'Model' }).getByRole('combobox', { name: 'Model the assistant uses' })

async function shoot(page: Page, name: string) {
  if (!process.env.AETHER_SCREENSHOT_DIR) return
  const open = page.getByRole('dialog', { name: 'Models' })
  // An open list makes the rest of the page inert, so it is shot where it opened.
  if (await open.isVisible()) await open.evaluate((el) => Promise.all(el.getAnimations({ subtree: true }).map((a) => a.finished)))
  else await page.getByRole('region', { name: 'Model' }).scrollIntoViewIfNeeded()
  await page.screenshot({ path: `${process.env.AETHER_SCREENSHOT_DIR}/assistant-model-${name}-${page.viewportSize()?.width}.png` })
}

test('a member picks the assistant’s model and it saves for the assistant’s agent', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  await alice.api.local('link.apply', { addr: aether.server.addr, name: alice.name })
  await plant(page, alice, {})
  await expect(picker(page)).toHaveText('Agent default')
  await picker(page).click()
  // The pick shows before the save answers, so the request is the proof.
  const saved = page.waitForRequest((request) => request.url().endsWith('/assistant.settings') && 'model' in (request.postDataJSON() as object))
  await page.getByRole('option', { name: /^Sonnet 5.5/ }).click()
  expect((await saved).postDataJSON()).toEqual({ model: 'sonnet', model_agent: 'claude' })
  await expect(picker(page)).toBeEnabled()
  await expect(picker(page)).toHaveText('Sonnet 5.5')
})

const states: { name: string; widths: number[]; plant: Plant; act?: (page: Page) => Promise<void> }[] = [
  { name: 'stored', widths: [1440, 430, 360], plant: { stored: 'sonnet' }, act: async (page) => { await expect(picker(page)).toHaveText('Sonnet 5.5') } },
  { name: 'default', widths: [1440, 360], plant: {}, act: async (page) => { await expect(picker(page)).toHaveText('Agent default') } },
  {
    name: 'open', widths: [1440, 360], plant: { stored: 'sonnet' },
    act: async (page) => {
      await picker(page).click()
      await expect(page.getByRole('option', { name: /^Opus 5.5/ })).toBeVisible()
    },
  },
  {
    name: 'refused', widths: [1440, 360], plant: { refuse: true },
    act: async (page) => {
      await picker(page).click()
      await page.getByPlaceholder('Search or enter a model id…').fill('opus-9')
      await page.getByRole('option', { name: 'Use “opus-9”' }).click()
      await expect(page.getByRole('region', { name: 'Model' }).getByRole('alert')).toHaveText(refusal.replace('assistant: ', ''))
      await expect(picker(page)).toHaveText('Agent default')
    },
  },
  {
    name: 'list-failed', widths: [1440, 360], plant: { listFails: true },
    act: async (page) => {
      await picker(page).click()
      await expect(page.getByText('claude did not report its models; update Claude Code')).toBeVisible()
    },
  },
  {
    name: 'unlisted', widths: [1440, 360], plant: { stored: 'claude-retired-4' },
    act: async (page) => { await expect(page.getByText('Not in Claude Code’s list now.', { exact: false })).toBeVisible() },
  },
  {
    name: 'no-agent', widths: [1440, 360], plant: { agent: false },
    act: async (page) => { await expect(page.getByText('Choose the assistant’s agent first: open the assistant and sign in.')).toBeVisible() },
  },
  {
    name: 'loading', widths: [1440, 360], plant: { reading: true },
    act: async (page) => {
      await expect(page.getByText('Reading the setting…').first()).toBeVisible()
      await expect(picker(page)).toHaveCount(0)
    },
  },
]

for (const state of states) {
  for (const width of state.widths) {
    test(`the model setting, ${state.name}, at ${width}px`, async ({ page, aether }) => {
      await page.setViewportSize({ width, height: 900 })
      await page.emulateMedia({ colorScheme: 'dark' })
      const alice = await aether.member('alice')
      await alice.api.local('link.apply', { addr: aether.server.addr, name: alice.name })
      await plant(page, alice, state.plant)
      await state.act?.(page)
      await shoot(page, state.name)
    })
  }
}

// The launch dialog's Model field uses the same picker. AETHER_SHOT_LABEL
// names a before or after build in the file name.
for (const width of [1440, 360]) {
  test(`the launch dialog's closed Model field at ${width}px`, async ({ page, aether }) => {
    await page.setViewportSize({ width, height: 900 })
    await page.emulateMedia({ colorScheme: 'dark' })
    const alice = await aether.member('alice')
    await seedWorkspace(alice, aether.server.addr, await aether.seedRepo('project'))
    aether.installClaudeACPMock(await memberID(alice))
    await page.route('**/api/v1/agent.models', (route) => json(route, models))
    await page.goto(alice.url)
    const listed = page.waitForResponse((response) => response.url().includes('/agent.models'))
    await page.getByRole('button', { name: 'New session' }).or(page.getByRole('button', { name: 'New', exact: true })).first().click()
    const dialog = page.getByRole('dialog', { name: 'New session' })
    const model = dialog.getByRole('combobox', { name: 'Model' })
    // A phone keeps Model under More options.
    const more = dialog.getByRole('button', { name: /^More options/ })
    await expect(model.or(more).first()).toBeVisible()
    if (await more.isVisible()) await more.click()
    await listed
    await expect(model).toHaveText(process.env.AETHER_SHOT_LABEL === 'before' ? 'Agent default' : 'Agent default · Opus 5.5')
    if (process.env.AETHER_SCREENSHOT_DIR) {
      await model.scrollIntoViewIfNeeded()
      await page.screenshot({ path: `${process.env.AETHER_SCREENSHOT_DIR}/launch-model-${width}-${process.env.AETHER_SHOT_LABEL ?? 'after'}.png` })
    }
  })
}
