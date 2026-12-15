// What only a live Assistant makes on the Rules page: an enforced rule
// (saved from the Assistant's rule request), a kept restriction (an
// enforced rule whose words were forgotten) and an approval card a rule
// raised. These rows and cards are added to the real server's answers;
// every rule a person types, edits, switches, lapses, removes or forgets is
// the real server's.

import type { Page, WebSocketRoute } from '@playwright/test'
import type { MemberRule } from '../src/lib/member-rule-types'

const iso = (offset: number) => new Date(Date.now() + offset).toISOString()

// The server writes a rule's end as its last day, "Sat 19 Dec".
const lastDay = (at: string) => new Date(Date.parse(at) - 24 * 3_600_000).toLocaleDateString('en-GB', { weekday: 'short', day: 'numeric', month: 'short', timeZone: 'UTC' })

const untilAt = `${iso(5 * 24 * 3_600_000).slice(0, 10)}T00:00:00Z`

/** An enforced rule as the server lists it, scoped to shop, with the sentence the server writes for its predicate; test data only. */
export function enforcedRule(over: Partial<MemberRule> = {}): MemberRule {
  return {
    id: 'rul-agent-mig',
    words: 'ask me about database migrations first',
    held: false,
    direction: 'narrow',
    enforcement: 'enforced',
    sentence: `I ask you first before I merge pull requests in shop whose changes touch \`**/migrations/**\`, until ${lastDay(untilAt)}.`,
    workspace_id: 'ws-shop',
    workspace_name: 'shop',
    until_at: untilAt,
    said_at: iso(-3_600_000),
    source: 'message',
    reason: 'we are mid-freeze',
    reason_by: 'person',
    applied_count: 1,
    state: 'active',
    ended_reason: '',
    lapsed: false,
    from_preference: false,
    keeps_history: true,
    versions: 1,
    created_at: iso(-3_600_000),
    changed_at: iso(-3_600_000),
    ...over,
  }
}

/** A kept restriction: an enforced narrowing whose words were forgotten. */
export const heldRule = (sentence: string, over: Partial<MemberRule> = {}) =>
  enforcedRule({ id: 'rul-agent-hold', words: '', reason: '', held: true, held_at: iso(-60_000), sentence, until_at: undefined, ...over })

type Sent = { method: string; params: Record<string, unknown> }

/** Lists `rows` before the server's own rules and answers the calls that name one of them; every other call reaches the server. */
export async function agentRules(page: Page, rows: MemberRule[]) {
  let listed = rows
  const sent: Sent[] = []
  await page.route('**/api/v1/assistant.memory.rules.*', async (route) => {
    const method = new URL(route.request().url()).pathname.split('/').pop()!
    const params = (route.request().postDataJSON() ?? {}) as Record<string, unknown>
    if (method === 'assistant.memory.rules.list') {
      // A list still in flight when the test ends finds the server gone.
      const response = await route.fetch().catch(() => null)
      if (!response) return route.abort().catch(() => {})
      const real = await response.json()
      return route.fulfill({ json: { ...real, rules: [...listed, ...real.rules] } })
    }
    const row = listed.find((r) => r.id === params.id)
    if (!row) return route.continue()
    sent.push({ method, params })
    switch (method) {
      case 'assistant.memory.rules.read':
        return route.fulfill({ json: { rule: row, chain: [row], events: [] } })
      case 'assistant.memory.rules.lift_hold':
        listed = listed.filter((r) => r.id !== row.id)
        return route.fulfill({ json: { rule: { ...row, state: 'retired', ended_reason: 'lifted' } } })
      default:
        return route.fulfill({ status: 404, json: { error: { code: -32004, message: `${method}: only the Assistant makes rule ${row.id} in this test` } } })
    }
  })
  return { sent }
}

/** The Assistant's status with `cards` waiting, pushed again by `set` as the server does when a card is answered. */
export async function agentCards(page: Page, cards: Record<string, unknown>[]) {
  const status = (confirmations: Record<string, unknown>[]) => ({
    state: 'idle',
    agent: 'claude',
    agents: [{ name: 'claude', display_name: 'Claude Code', ready: true }],
    confirmations,
    auto_approve: false,
    suggest_auto_approve: false,
    share_view: true,
    approval_chosen: true,
  })
  let current = status(cards)
  let socket: WebSocketRoute | undefined
  await page.route('**/api/v1/assistant.status', (route) => route.fulfill({ json: current }))
  await page.routeWebSocket(/\/ws\/assistant/, (ws) => {
    socket = ws
    ws.onMessage(() => ws.send(JSON.stringify({ ok: true, seq: 0, replay: 0, epoch: 0, live: true, has_control: false, state: { turn_in_flight: false, queued: 0, pending: [], prompt_images: false } })))
  })
  return {
    set: (next: Record<string, unknown>[]) => {
      current = status(next)
      socket?.send(JSON.stringify({ status: current }))
    },
  }
}
