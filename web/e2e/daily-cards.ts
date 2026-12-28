// Daily cards for the dashboard suite. The Assistant that raises them runs
// in the member's environment container with a provider sign-in, which CI
// does not have, so these specs answer assistant.status, assistant.confirm,
// assistant.prompt and the Assistant's stream with the server's card and
// record shapes (internal/protocol/daily_card.go), add a waiting card to
// attention.list as internal/sshd/daily_attention.go lists it, and send the
// assistant.cards event the server sends when a card waits or ends. The
// server, gateway, workspace and every other call are the real ones. The
// server's cards are covered by the daily_* tests in internal/sshd and
// internal/assistant.

import type { BrowserContext, Locator, Page, Route, WebSocketRoute } from '@playwright/test'
import { type Cloudfield, expect, type Member } from './fixtures'
import { seedWorkspace } from './harness/setup'
import type { ServerOptions } from './harness/server'

/** The server options a daily card needs. */
export const dailyOptions: ServerOptions = { args: ['--assistant-access', '--assistant-actions'] }

export interface DailyCard {
  title: string
  target: { kind: string; id: string; label: string }
  lines: { label: string; value: string }[]
  body?: { kind: 'text' | 'diff' | 'command' | 'table'; label: string; text?: string; rows?: string[][]; times?: number[] }
  facts: { name: string; label: string; value: string }[]
  confirm?: string
  keep?: string
  lost?: string
  warning?: string
}

export interface Card {
  id: string
  method: string
  /** The Assistant's tool and input that raised the card, as its stream shows the call. */
  tool: string
  input: Record<string, unknown>
  summary: string
  daily: DailyCard
  reason?: string
}

/**
 * The card's target label keeps a line of its own beside or below the method, and the
 * card's input starts on the first screen, not below a header the label stretched.
 */
export async function headerHolds(card: Locator, daily: DailyCard) {
  const label = (await card.getByText(daily.target.label, { exact: true }).boundingBox())!
  expect(label.width).toBeGreaterThanOrEqual(100)
  if (daily.body) await expect(card.getByRole('region', { name: new RegExp(`^${daily.body.label}`) }).getByRole('heading')).toBeInViewport()
}

/**
 * Waits until a click at the button's centre reaches the button. The conversation list takes no clicks while it
 * scrolls, as it does to keep its end in view when an error line takes room under it.
 */
export async function reachable(button: Locator) {
  await expect.poll(() => button.evaluate((el) => {
    const box = el.getBoundingClientRect()
    return el.contains(document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2))
  })).toBe(true)
}

const at = (offset = 0) => new Date(Date.now() + offset).toISOString()

/** A signed-in member with one workspace, `shop`. */
export async function shop(cloudfield: Cloudfield): Promise<{ alice: Member; workspace: { id: string; name: string } }> {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('shop'), 'shop')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string; name: string }[] }>('workspace.list')
  return { alice, workspace: workspaces[0]! }
}

/** Answers for one page, or for every page of a context: one member's clients, sharing one Assistant. */
export async function plantDaily(page: Page | BrowserContext) {
  const confirmed: { confirmation_id: string; approve: boolean; daily_digest?: string }[] = []
  // Cards waiting, and approved ones still running, which the server keeps listed until their call ends.
  const waiting = new Map<string, { card: Card; created_at: string; expires_at: string; decided_at?: string; state?: 'approved' | 'running' }>()
  // When each ended card was asked again, as the server marks it with the prompt that asks.
  const askedAgain: Record<string, string> = {}
  const assistants = new Set<WebSocketRoute>()
  const events = new Set<WebSocketRoute>()
  let failNext = false
  let seq = 0
  let turn = 0
  let calls = 0

  const confirmation = ({ card, created_at, expires_at, decided_at, state = 'running' }: { card: Card; created_at: string; expires_at: string; decided_at?: string; state?: 'approved' | 'running' }) => ({
    id: card.id,
    method: card.method,
    summary: card.summary,
    params: card.input,
    created_at,
    expires_at,
    ...(card.reason && { reason: card.reason }),
    daily: card.daily,
    daily_digest: `digest-${card.id}`,
    ...(decided_at ? { state, decided_at } : { state: 'pending' }),
  })
  const status = (state = 'idle') => ({
    state,
    agent: 'claude',
    agents: [{ name: 'claude', display_name: 'Claude Code', ready: true }],
    confirmations: [...waiting.values()].map(confirmation),
    auto_approve: false,
    suggest_auto_approve: false,
    approval_chosen: true,
    share_view: true,
    ...(Object.keys(askedAgain).length > 0 && { asked_again: { ...askedAgain } }),
  })
  const frame = (kind: string, fields: Record<string, unknown>) => {
    seq++
    return { seq, item: { seq, epoch: 0, time: at(), turn, kind, ...fields } }
  }
  const call = (card: Card, state: string) => frame('tool_call', {
    tool_call: { id: `call-${card.id}`, title: card.tool, tool_kind: 'other', status: state, tool_name: `mcp__cloudfield__${card.tool}`, raw_input: card.input },
  })
  // What the stream has carried, which a stream opened later replays, as the server's does.
  const history: unknown[] = []
  const stream = (...frames: unknown[]) => {
    history.push(...frames)
    for (const ws of assistants) ws.send(frames.map((f) => JSON.stringify(f)).join('\n'))
  }
  // Seq 0 is outside the server's own sequence, so the page applies it without replaying.
  const cardsChanged = () => events.forEach((ws) => ws.send(JSON.stringify({ id: `evt-cards-${++calls}`, seq: 0, time: at(), workspace_id: '', run_id: '', actor_id: '', type: 'assistant.cards', payload: null })))

  await page.route('**/api/v1/assistant.status', (route) => route.fulfill({ json: status(waiting.size > 0 ? 'running' : 'idle') }))
  const prompts: string[] = []
  await page.route('**/api/v1/assistant.prompt', (route) => {
    const { text, ask_again: card } = route.request().postDataJSON() as { text: string; ask_again?: string }
    if (failNext) {
      failNext = false
      return route.fulfill({ status: 503, json: { error: { code: -32004, message: 'assistant.prompt: the assistant is not running' } } })
    }
    if (card && askedAgain[card]) {
      return route.fulfill({ status: 409, json: { error: { code: -32003, message: `assistant.prompt: card ${card} was already asked again at ${askedAgain[card]}` } } })
    }
    if (card) askedAgain[card] = at()
    prompts.push(text)
    turn++
    stream(frame('turn_start', {}), frame('message', { message: { role: 'user', message_id: `prompt-${prompts.length}`, text, complete: true } }), { status: status() })
    return route.fulfill({ json: {} })
  })
  await page.route('**/api/v1/assistant.confirm', (route) => {
    confirmed.push(route.request().postDataJSON() as (typeof confirmed)[number])
    return route.fulfill({ json: {} })
  })
  let reading = 0
  let readAt = 0
  await page.route('**/api/v1/attention.list', async (route) => {
    reading++
    try {
      return await listed(route)
    } finally {
      reading--
      readAt = Date.now()
    }
  })
  const listed = async (route: Route) => {
    // A read still in flight when the test ends has no gateway left to answer it.
    const answer = await route.fetch().catch(() => undefined)
    if (!answer) return route.abort()
    const body = await answer.json() as { items?: unknown[] }
    const cards = [...waiting.values()].filter((w) => !w.decided_at).map(({ card, created_at, expires_at }) => ({
      kind: 'assistant_card', run_id: '', workspace_id: '', harness: '', title: card.daily.title, reason: card.daily.target.label, since: created_at,
      card: { id: card.id, expires_at },
    }))
    return route.fulfill({ response: answer, json: { ...body, items: [...cards, ...(body.items ?? [])] } })
  }
  await page.routeWebSocket(/\/ws\/assistant/, (ws) => {
    let acked = false
    ws.onMessage(() => {
      ws.send(JSON.stringify({ ok: true, seq: 0, replay: 0, epoch: 0, live: true, has_control: false, state: { turn_in_flight: false, queued: 0, pending: [], prompt_images: false } }))
      if (acked) return
      acked = true
      if (history.length > 0) ws.send(history.map((f) => JSON.stringify(f)).join('\n'))
      assistants.add(ws)
    })
    ws.onClose(() => assistants.delete(ws))
  })
  await page.routeWebSocket(/\/ws\/events/, (ws) => {
    ws.connectToServer()
    events.add(ws)
    ws.onClose(() => events.delete(ws))
  })

  return {
    confirmed,
    /** The prompts the page sent, each streamed back as the member's message in a turn of its own. */
    prompts,
    /** The next prompt fails as an Assistant that is not running refuses it, and takes nothing. */
    failNextPrompt: () => {
      failNext = true
    },
    /** The card waits: its call runs in a new turn of the Assistant's, after `prompt` when given, and Needs you hears of it. */
    raise: (card: Card, prompt?: string) => {
      waiting.set(card.id, { card, created_at: at(), expires_at: at(600_000) })
      turn++
      const asked = prompt ? [frame('message', { message: { role: 'user', message_id: `ask-${card.id}`, text: prompt, complete: true } })] : []
      stream(frame('turn_start', {}), ...asked, call(card, 'in_progress'), { status: status('running') })
      cardsChanged()
    },
    /** The turn that raised the card ends while the card still waits, as when the Assistant was stopped; a later approval still runs it. */
    turnEnds: (card: Card) => {
      stream(call(card, 'failed'), frame('turn_end', { stop_reason: 'cancelled' }), { status: status() })
    },
    /**
     * The person approved the card and its call runs, or with `state` approved has not started yet: the server records
     * the approval under the action id the end uses.
     */
    approve: (card: Card, state: 'approved' | 'running' = 'running') => {
      const was = waiting.get(card.id)
      if (was) waiting.set(card.id, { ...was, decided_at: at(), state })
      const record = {
        id: `rec-${card.id}`, method: card.method, summary: card.summary, target: { run_id: card.input.run_id, workspace_id: card.input.workspace_id },
        outcome: 'approved', approval: 'card', confirmation_id: card.id, created_at: was?.created_at ?? at(), decided_at: at(), daily: card.daily,
      }
      stream({ status: status('running') }, frame('notice', { notice: { severity: 'info', title: `Approved: ${card.summary}`, action: record } }))
      cardsChanged()
    },
    /** The card ends as the server records it: done, a fact changed, declined or expired; the Assistant then says `reply` when given. */
    end: (card: Card, outcome: 'succeeded' | 'failed' | 'declined' | 'expired', error?: string, reply?: string) => {
      const was = waiting.get(card.id)
      waiting.delete(card.id)
      const record = {
        id: `rec-${card.id}`, method: card.method, summary: card.summary, target: { run_id: card.input.run_id, workspace_id: card.input.workspace_id },
        outcome, approval: 'card', confirmation_id: card.id, created_at: was?.created_at ?? at(), decided_at: at(), finished_at: at(),
        ...(error && { error, again: true }), daily: card.daily,
      }
      const title = { declined: 'Declined', failed: 'Not run', expired: 'Expired', succeeded: 'Approved' }[outcome] + `: ${card.summary}`
      stream(
        { status: status('running') },
        frame('notice', { notice: { severity: outcome === 'failed' ? 'error' : 'info', title, action: record } }),
        call(card, outcome === 'succeeded' ? 'completed' : 'failed'),
        ...(reply ? [frame('message', { message: { role: 'assistant', message_id: `reply-${card.id}`, text: reply, complete: true } })] : []),
        frame('turn_end', { stop_reason: 'end_turn' }),
        { status: status() },
      )
      cardsChanged()
    },
    /** Both live sockets of each of `clients` pages are open, so a raise reaches them at once. */
    connected: async (clients = 1) => {
      await expect.poll(() => events.size >= clients && assistants.size >= clients).toBe(true)
    },
    eventsOpen: async () => {
      await expect.poll(() => events.size > 0).toBe(true)
    },
    /** Needs you was read, and no read has been in flight for a second. */
    settled: async () => {
      await expect.poll(() => reading === 0 && readAt > 0 && Date.now() - readAt > 1000).toBe(true)
    },
  }
}

export const wakeCard = (runID: string, label: string): Card => ({
  id: 'card-wake',
  method: 'run.wake',
  tool: 'cloudfield_session_control',
  input: { action: 'wake', run_id: runID },
  summary: `Resume session ${label}`,
  reason: 'You asked to pick this session up again this morning.',
  daily: {
    title: 'Resume session',
    target: { kind: 'run', id: runID, label },
    lines: [{ label: 'Then', value: 'A new sandbox starts on your account.' }],
    facts: [{ name: 'sandbox', label: 'Sandbox', value: 'none' }],
    confirm: 'Resume',
  },
})

export const answerCard = (runID: string, label: string): Card => ({
  id: 'card-answer',
  method: 'question.answer',
  tool: 'cloudfield_answer',
  input: { run_id: runID, answer_id: 'q-merge', option_id: 'merge', version: 1 },
  summary: `Answer the question of session ${label}: Merge now`,
  daily: {
    title: 'Answer the question',
    target: { kind: 'run', id: runID, label },
    lines: [{ label: 'Answer', value: 'Merge now' }],
    facts: [{ name: 'question_version', label: 'Version', value: '1' }],
    confirm: 'Answer',
  },
})

/** The session replaced the question an answer card was for. */
export const replacedAnswer = 'Nothing was run: the session replaced this question; it is at version 2 now.'

export const launchCard = (workspace: { id: string; name: string }): Card => {
  const task = 'Add a retry with backoff to the nightly export job'
  const starts = `Claude Code (Enhanced) in ${workspace.name} on your account`
  const head = `Launch ${starts}`
  return {
    id: 'card-launch',
    method: 'run.launch',
    tool: 'cloudfield_launch_session',
    input: { workspace_id: workspace.id, harness: 'claude', mode: 'acp', task, permission_prompts: 'allow' },
    summary: `${head}, tool requests always allowed: "${task}"`,
    daily: {
      title: `Launch Claude Code in ${workspace.name}`,
      target: { kind: 'workspace', id: workspace.id, label: workspace.name },
      body: { kind: 'text', label: 'Task', text: task },
      lines: [
        { label: 'Launch', value: starts },
        { label: 'Always allow', value: 'Cloudfield answers every tool request from this session and its subsessions with allow once, and does not ask you.' },
      ],
      facts: [],
      confirm: 'Launch with Always allow',
      warning: 'This session will run tools without asking you.',
    },
  }
}

const editRun = 'run-login-redirect'
const editLabel = 'Limit the login redirect to same-origin paths'

export const editDiff = [
  '--- a/web/src/auth/redirect.ts',
  '+++ b/web/src/auth/redirect.ts',
  '@@ -1,9 +1,13 @@',
  ' export function nextPath(next: string | null): string {',
  '-  if (!next) return \'/\'',
  '-  return next',
  '+  if (!next || !next.startsWith(\'/\') || next.startsWith(\'//\')) return \'/\'',
  '+  const url = new URL(next, window.location.origin)',
  '+  if (url.origin !== window.location.origin) return \'/\'',
  '+  if (url.pathname === \'/login\') return \'/\'',
  '+  return url.pathname + url.search + url.hash',
  ' }',
  ' ',
  ' export function loginURL(next: string): string {',
  '   return `/login?next=${encodeURIComponent(next)}`',
  ' }',
  ' ',
].join('\n')

export const editCard: Card = {
  id: 'card-edit',
  method: 'daily.checkout.change',
  tool: 'cloudfield_checkout_change',
  input: { action: 'write', run_id: editRun, path: 'web/src/auth/redirect.ts' },
  summary: `Edit web/src/auth/redirect.ts: ${editLabel}`,
  reason: 'The redirect test fails on an absolute URL; this keeps next to same-origin paths.',
  daily: {
    title: 'Edit web/src/auth/redirect.ts',
    target: { kind: 'run', id: editRun, label: editLabel },
    lines: [{ label: 'Session', value: 'yours' }, { label: 'File', value: 'web/src/auth/redirect.ts' }],
    body: { kind: 'diff', label: 'Diff', text: editDiff },
    facts: [{ name: 'file_sha256', label: 'SHA-256 of web/src/auth/redirect.ts', value: 'b4c1e0f6a2d9c7e3815f0a4b6d2e9c1f' }],
    confirm: 'Save edit',
  },
}
