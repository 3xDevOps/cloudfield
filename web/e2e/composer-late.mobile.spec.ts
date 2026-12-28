// The message box on a phone while the server is slow to answer, against a
// real gateway and server. The session and its agent stream are answered in
// the browser with a turn running, three to-dos and a subagent; server.info
// offers dictation, and the message and the interrupt are held open, so their
// buttons read "Still waiting for the server…". New session on a narrow
// phone, where no tooltip opens, shows why Launch is off in full.

import type { Locator, Page } from '@playwright/test'
import { memberID, seedWorkspace, signInAdmin } from './harness/setup'
import { expect, test } from './mobile'

const runID = 'run-composer-late'
const stillWaiting = 'Still waiting for the server…'

async function offerDictation(page: Page) {
  await page.route('**/api/v1/server.info', async (route) => {
    const info = await (await route.fetch()).json()
    await route.fulfill({ json: { ...info, features: [...(info.features ?? []), 'dictation'] } })
  })
}

/** How far a button's content runs past its own edge or past the row's, and how far one button reaches into the next. */
const crowding = (row: Locator) => row.evaluate((element) => {
  const edge = element.getBoundingClientRect().right
  const buttons = [...element.querySelectorAll('button')].filter((button) => button.getBoundingClientRect().width > 0)
  const rects = buttons.map((button) => button.getBoundingClientRect()).sort((a, b) => a.left - b.left)
  return {
    spill: Math.round(Math.max(0, ...rects.map((rect) => rect.right - edge), ...buttons.map((button) => button.scrollWidth - button.clientWidth - 2))),
    overlap: Math.round(Math.max(0, ...rects.slice(1).map((rect, index) => rects[index]!.right - rect.left))),
  }
})

test('a held message or interrupt shortens its words and keeps the tools and the shelf on one line', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  const id = await memberID(alice)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const now = new Date().toISOString()
  const run = {
    id: runID, workspace_id: workspaces[0].id, member_id: id, account_member_id: id,
    task: 'Fix the header', title: 'Fix the header', harness: 'claude', mode: 'acp', acp: true,
    status: 'running', state: 'working', status_seq: 1, branch: `cloudfield/${runID}`,
    created_at: now, started_at: now, finished_at: null,
  }
  await offerDictation(page)
  await page.route('**/api/v1/run.list', async (route) => {
    const list = await (await route.fetch()).json()
    await route.fulfill({ json: { ...list, runs: [...(list.runs ?? []), run] } })
  })
  await page.route('**/api/v1/run.get', (route) => (route.request().postDataJSON()?.run_id === runID ? route.fulfill({ json: { run } }) : route.fallback()))
  await page.route('**/api/v1/run.inject', () => {})
  await page.route('**/api/v1/run.acp.cancel', () => {})
  await page.routeWebSocket(new RegExp(`/ws/acp/${runID}`), (ws) => {
    let opened = false
    ws.onMessage(() => {
      if (opened) return
      opened = true
      const plan = [
        { content: 'Read the header', status: 'completed', priority: 'medium' },
        { content: 'Fix the header', status: 'in_progress', priority: 'medium' },
        { content: 'Run the tests', status: 'pending', priority: 'medium' },
      ]
      const items = [
        { seq: 1, epoch: 0, time: now, turn: 1, kind: 'turn_start' },
        { seq: 2, epoch: 0, time: now, turn: 1, kind: 'plan', plan },
        {
          seq: 3, epoch: 0, time: now, turn: 1, kind: 'tool_call',
          tool_call: { id: 'call-agent', title: 'Check the styles', tool_kind: 'think', tool_name: 'Task', status: 'in_progress', raw_input: { description: 'Check the styles', prompt: 'Check the styles', subagent_type: 'general-purpose' } },
        },
      ]
      const head = {
        ok: true, seq: 3, replay: items.length, epoch: 0, live: true, has_control: true, control_generation: 1,
        state: { turn_in_flight: true, queued: 0, pending: [], last_activity: now, prompt_images: true, plan },
      }
      ws.send([head, ...items.map((item) => ({ seq: item.seq, item }))].map((frame) => JSON.stringify(frame)).join('\n'))
    })
  })

  await page.goto(`${alice.url}&run=${runID}`)
  const tools = page.locator('[data-slot=composer-tools]')
  const shelf = page.locator('[data-slot=composer-shelf]')
  await expect(page.getByRole('region', { name: 'To-dos', exact: true }).getByRole('button')).toBeVisible({ timeout: 30_000 })
  await expect(page.getByRole('region', { name: 'Subagents and workflows' }).getByRole('button')).toBeVisible()
  await expect(tools.getByRole('button', { name: 'Dictate' })).toBeVisible()

  // A 412px phone leaves the box 384px: the send button's word still shows, beside Dictate and Cancel.
  await page.getByRole('combobox', { name: 'Message the agent' }).fill('one more thing')
  await tools.getByRole('button', { name: 'Queue', exact: true }).tap()
  await expect(tools.getByRole('button', { name: stillWaiting })).toBeVisible({ timeout: 15_000 })
  await expect(tools.getByRole('button', { name: 'Cancel', exact: true })).toBeVisible()
  expect(await crowding(tools), 'the tools beside a held message').toEqual({ spill: 0, overlap: 0 })

  await tools.getByRole('button', { name: 'Cancel', exact: true }).tap()
  // 340px leaves the shelf too little room for the to-dos, the subagent and the whole word on Interrupt.
  await page.setViewportSize({ width: 340, height: 800 })
  await shelf.getByRole('button', { name: 'Interrupt the agent' }).tap()
  await expect(shelf.getByText(stillWaiting)).toBeAttached({ timeout: 15_000 })
  expect(await crowding(shelf), 'the shelf beside a held interrupt').toEqual({ spill: 0, overlap: 0 })
})

test('New session on a narrow phone shows why Launch is off in full', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 320, height: 640 })
  const alice = await cloudfield.member('alice')
  // Signed in with no workspace: the shell, not onboarding, and Launch off until one is added.
  await signInAdmin(alice, cloudfield.server)
  await offerDictation(page)
  await page.goto(alice.url)
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'New session' }).tap()
  const launch = page.getByRole('region', { name: 'New session' })
  await expect(launch.getByRole('button', { name: 'Dictate' })).toBeVisible()
  const reason = launch.locator('[data-slot=composer-tools] p[role=status]')
  await expect(reason).toHaveText('Add a workspace to launch in.')
  expect(await reason.evaluate((line) => line.scrollWidth - line.clientWidth), 'the part of the reason cut off').toBeLessThanOrEqual(0)
})
