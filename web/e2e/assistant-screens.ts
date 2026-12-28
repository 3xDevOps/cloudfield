// The Assistant's recommend, order and open screens against a real gateway
// and server. The Assistant runs in the member's environment with a real
// provider sign-in, which CI does not have, so its status and stream are
// scripted as in assistant-script.ts, and the stream carries the screen
// items the server writes for cloudfield_present (internal/present covers the
// checks and the item). attention.list is answered here with the questions
// the screens name, so a question can leave it as an answer would. The
// server's Docker offer is answered as unsupported, so pictures show only
// what they are of.

import type { Page, WebSocketRoute } from '@playwright/test'
import type { Cloudfield } from './fixtures'
import { expect } from './fixtures'
import { seedWorkspace } from './harness/setup'

const status = { state: 'idle', agent: 'claude', agents: [{ name: 'claude', display_name: 'Claude Code', ready: true }], auto_approve: false,
  suggest_auto_approve: false, share_view: true, approval_chosen: true, confirmations: [] }

const options = (...labels: string[]) => labels.map((label, i) => ({ id: `opt-${i + 1}`, label }))

export const questions = {
  migration: { id: 'q-migration', version: 1, text: 'Which migration runs first?', source: 'ask', urgency: 'blocking',
    state: 'open', answers: true, options: options('Orders table first', 'Payments table first'), pick: 'opt-1', reason: 'Orders is smaller.', recommends: 'opt-2' },
  colour: { id: 'q-colour', version: 1, text: 'Which colour is the checkout button?', source: 'ask', urgency: 'soon', state: 'open', answers: true,
    options: options('Green', 'Blue') },
  copy: { id: 'q-copy', version: 1, text: 'What does the empty cart say?', source: 'ask', urgency: 'soon', state: 'open', answers: true,
    options: options('Your cart is empty', 'Nothing here yet'), recommends: 'none' },
  release: { id: 'q-release', version: 1, group: { id: 'release', name: 'release 4.2' }, text: 'Which day does 4.2 ship?', source: 'ask', urgency: 'soon',
    state: 'open', answers: true, options: options('Tuesday', 'Thursday'), pick: 'opt-1', reason: 'QA is free on Monday.', recommends: 'opt-2' },
}

export interface Planted {
  workspace: string
  /** Sets the questions attention.list answers with. */
  list: (ids: (keyof typeof questions)[]) => void
  /** Whether attention.list carries the Assistant's recommendations, as the server does once a recommend is stored. */
  recommending: (on: boolean) => void
  /** Sends the turn holding the three screens on the page's nth Assistant stream. */
  screens: (connection?: number) => Promise<void>
}

export async function plantScreens(page: Page, cloudfield: Cloudfield): Promise<{ url: string; planted: Planted }> {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('shop'), 'shop')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const workspace = workspaces[0]!.id
  let listed: (keyof typeof questions)[] = ['migration', 'colour', 'copy']
  let recommending = true
  await page.route('**/api/v1/attention.list', (route) => route.fulfill({ json: {
    items: listed.map((key) => ({ kind: 'ask', run_id: 'run-checkout', workspace_id: workspace, title: 'Checkout redesign', harness: 'claude',
      reason: 'Asks you', since: '2026-12-16T09:00:00Z', question: recommending ? questions[key] : { ...questions[key], recommends: undefined } })),
  } }))
  await page.route('**/api/v1/server.sysbox.status', (route) => route.fulfill({ json: { state: 'unsupported' } }))
  await page.route('**/api/v1/assistant.status', (route) => route.fulfill({ json: status }))
  let socket: WebSocketRoute | undefined
  let greeted = 0
  await page.routeWebSocket(/\/ws\/assistant/, (ws) => {
    socket = ws
    let first = true
    ws.onMessage(() => {
      ws.send([{ ok: true, seq: 0, replay: 0, epoch: 0, live: true, has_control: false,
      state: { turn_in_flight: false, queued: 0, pending: [], prompt_images: false } }, { status }].map((f) => JSON.stringify(f)).join('\n'))
      if (first) greeted++
      first = false
    })
  })
  let seq = 0
  const frame = (kind: string, fields: Record<string, unknown>) => {
    seq++
    return { seq, item: { seq, epoch: 0, time: new Date().toISOString(), turn: 1, kind, ...fields } }
  }
  const screen = (id: string, fields: Record<string, unknown>) => frame('screen', { screen: { request_id: id, state: 'shown', workspace_id: workspace, ...fields } })
  const planted: Planted = {
    workspace,
    list: (ids) => { listed = ids },
    recommending: (on) => { recommending = on },
    screens: async (connection = 1) => {
      // After the page's header and the reply to it, so the stream takes the items as live.
      await expect.poll(() => greeted).toBeGreaterThanOrEqual(connection)
      seq = 0
      socket!.send([
        frame('turn_start', {}),
        frame('message', { message: { role: 'user', message_id: 'u1', text: 'What should I answer first?', complete: true } }),
        screen('prs-order', { kind: 'order', reason: 'These three hold the release; the migration first.', question_ids: ['q-migration', 'q-colour', 'q-copy'],
          lines: ['Migration order for the orders table', 'Button colour on checkout', 'Copy on the empty cart'] }),
        screen('prs-recommend', { kind: 'recommend', reason: 'payments has no foreign keys into orders', question_ids: ['q-migration'], option: 'opt-2', version: 1 }),
        screen('prs-open', { kind: 'open', reason: 'The rule you saved yesterday is on the Memory page.', target: { kind: 'page', page: 'memory' } }),
        frame('turn_end', { stop_reason: 'end_turn' }),
      ].map((f) => JSON.stringify(f)).join('\n'))
    },
  }
  return { url: alice.url, planted }
}

/** Saves a dark screenshot under CLOUDFIELD_SCREENSHOT_DIR, for the pull request. */
export async function shoot(page: Page, name: string) {
  const dir = process.env.CLOUDFIELD_SCREENSHOT_DIR || process.env.CLOUDFIELD_SCREENSHOT_DIR
  if (!dir) return
  await expect(page.getByText(/^Saved state from/)).toBeHidden()
  await page.screenshot({ path: `${dir}/assistant-screens-${name}-${page.viewportSize()?.width}.png` })
}
