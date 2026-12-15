// A scripted stand-in for the member's rules on the server. Until the
// server answers assistant.memory.rules.* these specs answer it the way its
// method tables say: per member, newest first, with the hold, lapse and
// waiting fields the Rules page reads. server.info is the real server's with
// the release feature added; everything else is the real gateway and server.

import type { Page, WebSocketRoute } from '@playwright/test'
import type { MemberRule } from '../src/lib/member-rule-types'

const day = 24 * 3_600_000
const iso = (offset: number) => new Date(Date.now() + offset).toISOString()
const date = (offset: number) => iso(offset).slice(0, 10)

/** A rule as the server lists it; test data only. */
export function rule(over: Partial<MemberRule> = {}): MemberRule {
  return {
    id: 'rul-mig',
    words: 'ask me about database migrations first',
    held: false,
    direction: 'narrow',
    enforcement: 'enforced',
    sentence: 'Asks you before anything in shop that changes files under db/migrations/.',
    workspace_id: 'ws-shop',
    workspace_name: 'shop',
    until_at: date(4 * day),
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

export const lapsedRule = (over: Partial<MemberRule> = {}) =>
  rule({ id: 'rul-pci', words: "don't launch new sessions on the payments service until the PCI review is done", sentence: 'Asks you before launching sessions in shop.', until_at: date(-3 * day), said_at: iso(-14 * day), state: 'retired', ended_reason: 'lapsed', lapsed: true, ...over })

export const assistantStatus = (over: Record<string, unknown> = {}) => ({
  state: 'idle',
  agent: 'claude',
  agents: [{ name: 'claude', display_name: 'Claude Code', ready: true }],
  confirmations: [],
  auto_approve: false,
  suggest_auto_approve: false,
  share_view: true,
  approval_chosen: true,
  ...over,
})

type Sent = { method: string; params: Record<string, unknown> }

/** Answers the rules methods for one member's page from `rules`, and records what the page sent. */
export async function scriptRules(page: Page, initial: MemberRule[], status: Record<string, unknown> = assistantStatus()) {
  let rules = initial
  let current = status
  let socket: WebSocketRoute | undefined
  const sent: Sent[] = []
  const missing = (id: string) => ({ status: 404, json: { error: { code: -32004, message: `rule ${id} not found` } } })
  const changed = (id: string, over: Partial<MemberRule>) => {
    rules = rules.map((r) => (r.id === id ? { ...r, ...over, changed_at: new Date().toISOString() } : r))
    return rules.find((r) => r.id === id)!
  }

  await page.route('**/api/v1/server.info', async (route) => {
    const info = await (await route.fetch()).json()
    await route.fulfill({ json: { ...info, features: [...(info.features ?? []), 'assistant-memory'] } })
  })
  await page.route('**/api/v1/assistant.status', (route) => route.fulfill({ json: current }))
  await page.routeWebSocket(/\/ws\/assistant/, (ws) => {
    socket = ws
    ws.onMessage(() => ws.send(JSON.stringify({ ok: true, seq: 0, replay: 0, epoch: 0, live: true, has_control: false, state: { turn_in_flight: false, queued: 0, pending: [], prompt_images: false } })))
  })
  await page.route('**/api/v1/assistant.memory.rules.**', (route) => {
    const method = new URL(route.request().url()).pathname.split('/').pop()!
    const params = (route.request().postDataJSON() ?? {}) as Record<string, unknown>
    sent.push({ method, params })
    const id = params.id as string
    const known = rules.some((r) => r.id === id)
    switch (method) {
      case 'assistant.memory.rules.list':
        return route.fulfill({ json: { rules, budget: { bytes: 900, limit: 6144, left_ids: [] } } })
      case 'assistant.memory.rules.read': {
        const found = rules.find((r) => r.id === id)
        return found ? route.fulfill({ json: { rule: found, chain: [found], events: [] } }) : route.fulfill(missing(id))
      }
      case 'assistant.memory.rules.add': {
        const added = rule({ id: `rul-added-${rules.length}`, words: params.words as string, enforcement: 'judged', sentence: undefined, source: 'settings', reason: (params.reason as string) ?? '', until_at: undefined, workspace_id: undefined, workspace_name: undefined, applied_count: 0, said_at: new Date().toISOString() })
        rules = [added, ...rules]
        return route.fulfill({ json: { rule: added } })
      }
      case 'assistant.memory.rules.set_state':
        return known ? route.fulfill({ json: { rule: changed(id, { state: params.state as 'active' | 'off', ended_reason: params.state === 'off' ? 'off' : '' }) } }) : route.fulfill(missing(id))
      case 'assistant.memory.rules.edit': {
        if (!known) return route.fulfill(missing(id))
        const old = rules.find((r) => r.id === id)!
        const next = { ...old, id: `${id}-2`, words: (params.words as string) ?? old.words, versions: old.versions + 1, state: 'active' as const, ended_reason: '' as const, lapsed: false, created_at: new Date().toISOString(), changed_at: new Date().toISOString(), ...(params.until !== undefined && { until_at: (params.until as { at?: string } | null)?.at }) }
        rules = [next, ...rules.filter((r) => r.id !== id)]
        return route.fulfill({ json: { rule: next } })
      }
      case 'assistant.memory.rules.remove':
        return known ? route.fulfill({ json: { rule: changed(id, { reviewed_at: new Date().toISOString() }) } }) : route.fulfill(missing(id))
      case 'assistant.memory.rules.lift_hold':
        return known ? route.fulfill({ json: { rule: changed(id, { state: 'retired', ended_reason: 'lifted' }) } }) : route.fulfill(missing(id))
      default:
        return route.fulfill(missing(id))
    }
  })

  return {
    sent,
    /** The server's side of a change made elsewhere, such as Forget of a rule's words. */
    set: (next: MemberRule[]) => {
      rules = next
    },
    /** Pushes a new assistant status, as the server does when a card is raised or answered. */
    status: (next: Record<string, unknown>) => {
      current = next
      socket?.send(JSON.stringify({ status: next }))
    },
  }
}
