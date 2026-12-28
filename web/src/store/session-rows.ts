import type { NoticeTone, Tone } from '@/components/ui/status-dot'
import type { SessionItem, SessionRequest, SessionScreen, SessionToolCall } from '@/lib/session-types'
import type { RoomCause, RoomMention } from '@/lib/types'
import { toolTenses } from '@/store/activity'
import { segmentTurn, type Part, type Step, type WorkItem, type WorkStatus } from '@/store/session-steps'

export type Delivery = 'Queued' | 'Waits for the sandbox' | 'Waits for the agent' | 'Waits for a conversation' | 'Sent' | 'Not sent' | 'Delivery uncertain' | 'Denied' | 'Cancelled'

export interface MessageImageRef {
  messageID: string
  index: number
}

/** Whether an attachment path is one terminal.file returned rather than a
 * terminal.image one. */
export function isAttachedFile(path: string): boolean {
  return /\/\.cloudfield\/terminal-files\/[0-9a-f]{32}\/[^/]+$/.test(path)
}

/** Native ACP pictures split the Markdown stream at their character offset. */
export type ReplyImage = { offset: number; uri?: string; error?: string }

export type SessionRow = (
  | {
      kind: 'user'
      id: string
      at: string
      body: string
      mentions?: RoomMention[]
      images?: MessageImageRef[]
      /** Container paths of attached files that are not images. */
      files?: string[]
      authorID?: string
      /** The room message's via: a connector client such as ChatGPT, `the Assistant` or `agent mail`. */
      via?: string
      /** The Assistant transcript's door a prompt came through when not a named connector, such as phone. */
      door?: string
      delivery?: Delivery
      /** Why the message still waits for the agent; its author may take it back meanwhile. */
      cause?: RoomCause
      deliverAfter?: string
      behindTurnSince?: string
      failure?: string
      /** The session item's row id, when a room message's id replaced it. */
      itemID?: string
      /** The session item of a message that started a turn, which an unwind can go back to. */
      seq?: number
    }
  | { kind: 'note'; id: string; at: string; authorID: string; authorName?: string; via?: string; body: string; mentions?: RoomMention[]; question?: boolean; pending?: boolean }
  | { kind: 'assistant'; id: string; at: string; text: string; pictures?: ReplyImage[]; streaming: boolean; outcome?: Extract<SessionRow, { kind: 'finished' }> }
  | {
      kind: 'steps'
      id: string
      at: string
      /** When the segment began, for the live header's elapsed time. */
      start: string
      steps: Step[]
      summary: string
      icons: string[]
      failed: number
      running: number
      plan?: { done: number; total: number }
      agents: string[]
      /** From its start to the end of its last step, once that is a second or more. */
      took?: number
      /** The last segment of a turn still open. */
      current: boolean
      live?: LiveActivity
    }
  | { kind: 'subagents'; id: string; at: string; ids: string[] }
  | { kind: 'live'; id: string; at: string; label: string; tone: Tone }
  | { kind: 'terminal-note'; id: string; at: string }
  | {
      kind: 'request'
      id: string
      at: string
      answer: 'input' | 'reply'
      title: string
      body?: string
      mentions?: RoomMention[]
      authorID?: string
      via?: string
      reply?: { id: string; authorID: string; via?: string; body: string; mentions?: RoomMention[] }
    }
  | { kind: 'event'; id: string; at: string; text: string; detail?: string; tone?: NoticeTone; report?: true; full?: true; plain?: true; previousAgent?: string }
  | { kind: 'finished'; id: string; at: string; text: string; tone: Tone }
  | { kind: 'agent-message'; id: string; at: string; messageID: string }
  | { kind: 'screen'; id: string; at: string; seq: number; screen: SessionScreen }
  | { kind: 'unwound'; id: string; at: string; seq: number; messages: number; undoable: boolean; files: boolean }
) & {
  /** An unwind took it out of the agent's conversation. */
  unwound?: true
}

export interface Turn {
  turn: number
  items: SessionItem[]
  closed: boolean
}

const inboxWake = /^(?:Cloudfield|Cloudfield) has \d+ unacknowledged inbox item\(s\)\./

/** What the server's own wake-up prompt reads as, or undefined for a person's message. */
export function wakeText(prompt: string): string | undefined {
  if (inboxWake.test(prompt)) return 'Woken by new agent messages'
  return undefined
}

const launchTools = ['Agent', 'Task', 'Workflow']

export function isLaunch(call: SessionToolCall): boolean {
  return Boolean(call.subagent) || launchTools.includes(call.tool_name ?? '')
}

export function toolStatus(call: SessionToolCall): WorkStatus {
  if (call.status === 'failed' || (call.exit_code !== undefined && call.exit_code !== 0)) return 'failed'
  return call.status === 'completed' ? 'done' : 'running'
}

function toolTarget(call: SessionToolCall): string {
  const path = call.locations?.[0]?.path ?? call.diffs?.[0]?.path
  if (path && call.tool_kind !== 'execute') return path
  const [present, past] = toolTenses({ tool: call.tool_kind })
  const first = call.title.split(' ', 1)[0]!
  const verbs = [present, past, call.tool_kind, 'Edit', 'Write', 'Run', 'Search', 'Fetch'].map((verb) => verb?.toLowerCase())
  return verbs.includes(first.toLowerCase()) && call.title.length > first.length ? call.title.slice(first.length + 1) : call.title
}

export function toolLabel(call: SessionToolCall, status: WorkStatus): string {
  const [present, past] = toolTenses({ tool: call.tool_kind ?? 'other' })
  return `${status === 'running' ? present : past} ${toolTarget(call)}`.trimEnd()
}

interface ToolTrack {
  call: SessionToolCall
  first: SessionItem
  last: SessionItem
  output: string
  truncated: boolean
}

function lookupTarget(call: SessionToolCall): string | undefined {
  switch (call.tool_kind) {
    case 'read':
      return call.locations?.[0]?.path
    case 'search':
      return toolTarget(call)
    case 'fetch': {
      const url = (call.raw_input as Record<string, unknown> | undefined)?.url
      return typeof url === 'string' ? url : toolTarget(call)
    }
  }
}

const builtInKinds = new Set(['read', 'edit', 'delete', 'move', 'search', 'execute', 'think', 'fetch', 'switch_mode'])

export function toolResult(call: SessionToolCall): unknown {
  const text = (call.content ?? []).filter((c) => c.type === 'text' && c.text).map((c) => c.text).join('\n\n')
  return text || call.raw_output
}

function workItem(turn: number, track: ToolTrack, ended: boolean, waiting: boolean): WorkItem {
  const { call } = track
  const reported = toolStatus(call)
  const status = ended && reported === 'running' ? 'done' : reported
  const took = Date.parse(track.last.time) - Date.parse(track.first.time)
  const name = builtInKinds.has(call.tool_kind ?? '') ? undefined : call.tool_name
  return {
    id: `${turn}:${call.id}`,
    tool: call.tool_kind ?? 'other',
    label: toolLabel(call, status),
    status,
    at: track.first.time,
    durationMs: status === 'running' || took < quietDuration ? undefined : took,
    seq: track.last.seq,
    truncated: track.truncated,
    target: name ? toolTarget(call) : lookupTarget(call),
    name,
    command: call.tool_kind === 'execute' ? call.title : undefined,
    output: track.output || undefined,
    exitCode: call.exit_code,
    diffs: call.diffs?.length ? call.diffs : undefined,
    input: call.tool_kind === 'execute' || call.diffs?.length ? undefined : call.raw_input,
    result: call.tool_kind === 'execute' || call.diffs?.length ? undefined : toolResult(call),
    waiting: waiting && status === 'running' ? true : undefined,
  }
}

/** A turn's stop reason as Session words and the tone they read in. */
export const stopText: Record<string, [string, Tone]> = {
  end_turn: ['Finished', 'done'],
  cancelled: ['Cancelled', 'paused'],
  interrupted: ['Interrupted', 'failed'],
  max_tokens: ['Stopped: the reply reached its token limit', 'failed'],
  max_turn_requests: ['Stopped: too many model requests in one turn', 'failed'],
  refusal: ['The model provider refused this turn', 'failed'],
}

/** Log times are not exact: a tool call that settled faster than this is shown as instant. */
export const quietDuration = 50

function seconds(ms: number): string {
  const s = Math.round(ms / 1000)
  return s < 60 ? `${s}s` : `${Math.floor(s / 60)}m ${s % 60}s`
}

type Slot =
  | { kind: 'step'; step: Step }
  | { kind: 'reset'; id: string; at: string; change?: SessionItem['agent_change'] }
  | { kind: 'message'; id: string; role: string; first: SessionItem; last: SessionItem; text: string; pictures?: ReplyImage[]; images: MessageImageRef[]; files: string[]; complete: boolean }
  | { kind: 'tool'; id: string }
  | { kind: 'agent'; id: string }

function imageRefs(item: SessionItem): MessageImageRef[] {
  const images: MessageImageRef[] = []
  for (const content of item.message?.attachments ?? []) {
    if (content.type !== 'image' || !content.uri) continue
    const match = /^cloudfield:\/\/room\/([^/?#\s]+)\/([0-9]+)$/.exec(content.uri)
    if (!match || match[0] !== content.uri) continue
    const index = Number(match[2])
    if (!Number.isSafeInteger(index)) continue
    try {
      const messageID = decodeURIComponent(match[1]!)
      if (!images.some((image) => image.messageID === messageID && image.index === index)) images.push({ messageID, index })
    } catch {
      // A malformed escaped ID is not an authenticated room reference.
    }
  }
  return images
}

function fileRefs(item: SessionItem): string[] {
  const files: string[] = []
  for (const content of item.message?.attachments ?? []) {
    if (content.type !== 'resource_link' || !content.uri?.startsWith('file://')) continue
    try {
      const path = decodeURIComponent(new URL(content.uri).pathname)
      if (isAttachedFile(path) && !files.includes(path)) files.push(path)
    } catch {
      // A malformed URI is not a file Cloudfield attached.
    }
  }
  return files
}

function appendImages(images: MessageImageRef[], incoming: MessageImageRef[]): void {
  for (const image of incoming) {
    if (!images.some((held) => held.messageID === image.messageID && held.index === image.index)) images.push(image)
  }
}

export function turnRows(turn: Turn): SessionRow[] {
  const slots: Slot[] = []
  const messages = new Map<string, Extract<Slot, { kind: 'message' }>>()
  const tools = new Map<string, ToolTrack>()
  const requests = new Map<string, { request: SessionRequest; item: SessionItem }>()
  let plan: Extract<Step, { kind: 'plan' }> | null = null
  let started: SessionItem | null = null
  let ended: SessionItem | null = null

  for (const item of turn.items) {
    switch (item.kind) {
      case 'turn_start':
        started = item
        break
      case 'turn_end':
        ended = item
        break
      case 'message':
      case 'thought': {
        const m = item.message
        if (!m) break
        const key = `${item.kind}:${turn.turn}:${m.message_id}`
        let slot = messages.get(key)
        if (!slot) {
          slot = { kind: 'message', id: key, role: item.kind === 'thought' ? 'thought' : m.role, first: item, last: item, text: '', images: [], files: [], complete: false }
          messages.set(key, slot)
          slots.push(slot)
          if (slot.role === 'user') plan = null
        }
        slot.text += m.text
        slot.last = item
        slot.complete ||= Boolean(m.complete)
        if (slot.role === 'user') {
          appendImages(slot.images, imageRefs(item))
          for (const file of fileRefs(item)) if (!slot.files.includes(file)) slot.files.push(file)
        } else if (slot.role === 'assistant' && m.attachments) {
          for (const part of m.attachments) {
            const resource = part.type === 'resource_link' || part.type === 'resource'
            if (part.type !== 'image' && !(resource && part.mime_type?.startsWith('image/'))) continue
            slot.pictures ??= []
            slot.pictures.push({ offset: slot.text.length, uri: part.uri, error: part.text })
          }
        }
        break
      }
      case 'tool_call': {
        const call = item.tool_call
        if (!call) break
        const track = tools.get(call.id)
        if (track) {
          track.call = { ...call, output: undefined }
          track.output += call.output ?? ''
          track.last = item
          track.truncated ||= Boolean(item.truncated)
          break
        }
        tools.set(call.id, { call, first: item, last: item, output: call.output ?? '', truncated: Boolean(item.truncated) })
        slots.push({ kind: isLaunch(call) ? 'agent' : 'tool', id: call.id })
        break
      }
      case 'plan':
        if (!plan) {
          plan = { kind: 'plan', id: `plan:${turn.turn}:${item.seq}`, at: item.time, entries: [] }
          slots.push({ kind: 'step', step: plan })
        }
        plan.entries = item.plan ?? []
        break
      case 'request': {
        const request = item.request
        if (!request) break
        if (!requests.has(request.id)) {
          slots.push({ kind: 'step', step: { kind: 'answered', id: `req:${turn.turn}:${request.id}`, at: item.time, request } })
        }
        requests.set(request.id, { request, item })
        break
      }
      case 'notice':
        if (item.notice) {
          slots.push({ kind: 'step', step: {
            kind: 'event',
            id: `ev:${item.seq}`,
            at: item.time,
            text: item.notice.title,
            detail: item.notice.description,
            tone: item.notice.severity === 'error' ? 'failed' : item.notice.severity === 'warning' ? 'warning' : 'neutral',
            // Keep quoted questions and interruption errors whole, outside later work and without turning agent text into links.
            ...(plainNotice.test(item.notice.title) ? { full: true as const, plain: true as const } : {}),
          } })
        }
        break
      case 'mode_change':
        if (turn.turn > 0 && item.mode) slots.push({ kind: 'step', step: { kind: 'event', id: `ev:${item.seq}`, at: item.time, text: `Mode set to ${item.mode}` } })
        break
      case 'screen':
        if (item.screen) slots.push({ kind: 'step', step: { kind: 'screen', id: `screen:${item.screen.request_id || item.seq}`, at: item.time, seq: item.seq, screen: item.screen } })
        break
      case 'reset':
        slots.push({ kind: 'reset', id: `ev:${item.seq}`, at: item.time, change: item.agent_change })
        plan = null
        break
    }
  }

  const isEnded = turn.closed || ended !== null
  const waitingOn = new Set([...requests.values()].flatMap(({ request }) => (request.status === 'pending' && request.tool_call_id ? [request.tool_call_id] : [])))
  const parts: Part[] = []
  const step = (s: Step) => parts.push({ kind: 'step', step: s })
  const opening = slots.find((slot) => slot.kind === 'message' && slot.role === 'user')
  let agents: string[] = []
  const flushAgents = () => {
    if (agents.length === 0) return
    step({ kind: 'subagents', id: `agents:${turn.turn}:${agents[0]}`, at: tools.get(agents[0]!)!.first.time, ids: agents })
    agents = []
  }
  for (const slot of slots) {
    if (slot.kind === 'agent') {
      agents.push(slot.id)
      continue
    }
    flushAgents()
    if (slot.kind === 'tool') {
      const track = tools.get(slot.id)!
      const entry = workItem(turn.turn, track, isEnded && !(ended && track.last.seq > ended.seq), waitingOn.has(slot.id))
      step({ kind: 'tool', id: entry.id, at: entry.at, entry })
      continue
    }
    if (slot.kind === 'reset') {
      const text = slot.change ? `Switched from ${slot.change.previous} to ${slot.change.harness}` : 'New agent conversation'
      parts.push({ kind: 'boundary', row: { kind: 'event', id: slot.id, at: slot.at, text, previousAgent: slot.change?.previous } })
      continue
    }
    if (slot.kind === 'step') {
      const held = slot.step
      if (held.kind === 'answered') {
        const latest = requests.get(held.request.id)!.request
        if (latest.status === 'pending') continue
        const call = latest.tool_call_id ? tools.get(latest.tool_call_id)?.call : undefined
        step({ ...held, request: latest, command: call?.tool_kind === 'execute' ? call.title : undefined })
      } else step(held)
      continue
    }
    const at = slot.first.time
    if (slot.role === 'user') {
      const attached = slot.images.length > 0 || slot.files.length > 0
      const boundary = (row: SessionRow) => parts.push({ kind: 'boundary', row })
      const wake = attached ? undefined : wakeText(slot.text)
      if (wake) boundary({ kind: 'event', id: slot.id, at, text: wake })
      else boundary({ kind: 'user', id: slot.id, at, body: slot.text, ...(started && slot === opening ? { seq: slot.first.seq } : {}), ...(slot.images.length ? { images: slot.images } : {}), ...(slot.files.length ? { files: slot.files } : {}) })
    } else if (slot.role === 'thought') {
      const thought = Date.parse(slot.last.time) - Date.parse(at)
      step({ kind: 'thought', id: slot.id, at, text: slot.text, streaming: !slot.complete && !ended, ...(thought >= 1000 ? { durationMs: thought } : {}) })
    } else if (slot.pictures || slot.text.trim()) {
      step({ kind: 'narration', id: slot.id, at, text: slot.text, pictures: slot.pictures, streaming: !slot.complete && !ended })
    }
  }
  flushAgents()

  let outcome: Extract<SessionRow, { kind: 'finished' }> | undefined
  if (ended) {
    const [text, tone] = stopText[ended.stop_reason ?? ''] ?? [`Stopped: ${ended.stop_reason ?? 'unknown reason'}`, 'failed']
    const elapsed = started ? Date.parse(ended.time) - Date.parse(started.time) : 0
    const took = elapsed >= 1000 ? ` in ${seconds(elapsed)}` : ''
    outcome = { kind: 'finished', id: `end:${turn.turn}`, at: ended.time, text: `${text}${tone === 'failed' ? '' : took}`, tone }
  }
  return segmentTurn(turn.turn, parts, { start: started?.time, open: !isEnded, outcome })
}

/** A later screen item with the same request id replaces the state an
 * earlier one drew, in the earlier one's place; it may come in a later turn. */
export function latestScreens(rows: SessionRow[]): SessionRow[] {
  const latest = new Map<string, Extract<SessionRow, { kind: 'screen' }>>()
  for (const row of rows) {
    if (row.kind !== 'screen') continue
    const held = latest.get(row.id)
    if (!held || row.seq > held.seq) latest.set(row.id, row)
  }
  if (latest.size === rows.filter((row) => row.kind === 'screen').length) return rows
  const drawn = new Set<string>()
  return rows.flatMap((row): SessionRow[] => {
    if (row.kind !== 'screen') return [row]
    if (drawn.has(row.id)) return []
    drawn.add(row.id)
    const last = latest.get(row.id)!
    return [last === row ? row : { ...row, seq: last.seq, screen: last.screen }]
  })
}

const frozen = new WeakMap<Turn, SessionRow[]>()

const plainNotice = /^(Codex questions? dismissed|Turn interrupted|Enhanced agent exited|Agent connection lost|Agent killed|Agent exited|Agent restarted|Sandbox stopped)$/

export function rowsOfTurn(turn: Turn): SessionRow[] {
  if (!turn.closed) return turnRows(turn)
  let rows = frozen.get(turn)
  if (!rows) {
    rows = turnRows(turn)
    frozen.set(turn, rows)
  }
  return rows
}

export interface LiveActivity {
  label: string
  tone: Tone
}

export function liveActivity(turn: Turn | undefined): LiveActivity | null {
  if (!turn || turn.closed || !turn.items.some((item) => item.kind === 'turn_start')) return null
  const running = new Map<string, SessionToolCall>()
  const asking = new Map<string, SessionRequest>()
  let last: SessionItem | undefined
  for (const item of turn.items) {
    if (item.kind === 'tool_call' && item.tool_call) {
      const call = item.tool_call
      if (toolStatus(call) === 'running') running.set(call.id, call)
      else running.delete(call.id)
    }
    if (item.kind === 'request' && item.request) {
      if (item.request.status === 'pending') asking.set(item.request.id, item.request)
      else asking.delete(item.request.id)
    }
    if (item.kind !== 'usage' && item.kind !== 'commands' && item.kind !== 'config_options') last = item
  }
  const request = [...asking.values()].at(-1)
  if (request?.kind === 'permission') {
    const call = request.tool_call_id ? running.get(request.tool_call_id) : undefined
    return { label: `Waiting for your approval: ${call ? toolTarget(call) : request.title}`, tone: 'needs-you' }
  }
  if (request) return { label: 'Waiting for your answer', tone: 'needs-you' }
  const current = [...running.values()].filter((call) => !isLaunch(call)).at(-1)
  if (current) return { label: toolLabel(current, 'running'), tone: 'working' }
  const agents = [...running.values()].length
  if (agents) return { label: `Waiting on ${agents} ${agents === 1 ? 'subagent' : 'subagents'}`, tone: 'working' }
  if (last?.kind === 'thought' && !last.message?.complete) return { label: 'Thinking', tone: 'working' }
  if (last?.kind === 'message' && last.message?.role === 'assistant' && !last.message.complete) return null
  return { label: 'Working', tone: 'working' }
}

function turnIndex(turns: Turn[], turn: number): number {
  let low = 0
  let high = turns.length - 1
  while (low <= high) {
    const mid = (low + high) >> 1
    const held = turns[mid]!.turn
    if (held === turn) return mid
    if (held < turn) low = mid + 1
    else high = mid - 1
  }
  return -1
}

/** `home` names the earlier turn a snapshot of an older tool call belongs to. */
export function appendItems(turns: Turn[], items: SessionItem[], home?: (item: SessionItem) => number | undefined): Turn[] {
  if (items.length === 0) return turns
  const next = turns.slice()
  let open = next.at(-1)
  let copied = false
  const homeCopied = new Set<number>()
  for (const item of items) {
    const homeTurn = home?.(item)
    const at = homeTurn !== undefined && homeTurn < item.turn ? turnIndex(next, homeTurn) : -1
    if (at !== -1) {
      if (at === next.length - 1) {
        if (!copied) {
          open = { ...open!, items: open!.items.slice() }
          next[at] = open
          copied = true
        }
        open!.items.push(item)
      } else {
        if (!homeCopied.has(at)) {
          next[at] = { ...next[at]!, items: next[at]!.items.slice() }
          homeCopied.add(at)
        }
        next[at]!.items.push(item)
      }
      continue
    }
    if (!open || item.turn !== open.turn) {
      if (open && !open.closed) {
        next[next.length - 1] = { ...open, closed: true }
      }
      open = { turn: item.turn, items: [], closed: false }
      next.push(open)
      copied = true
    } else if (!copied) {
      open = { ...open, items: open.items.slice() }
      next[next.length - 1] = open
      copied = true
    }
    open.items.push(item)
    if (item.kind === 'turn_end') open.closed = true
  }
  return next
}

/** A held turn can predate the page: a late snapshot keeps its call's
 * first turn after a trim. Such turns are joined by number. */
export function prependItems(turns: Turn[], older: SessionItem[], home?: (item: SessionItem) => number | undefined): Turn[] {
  if (older.length === 0) return turns
  const paged = new Set(older.map((item) => item.turn))
  const away = new Map<number, SessionItem[]>()
  const page = older.filter((item) => {
    const to = home?.(item)
    if (to === undefined || to >= item.turn || paged.has(to) || turnIndex(turns, to) === -1) return true
    away.set(to, [...(away.get(to) ?? []), item])
    return false
  })
  if (away.size) {
    turns = turns.map((turn) => (away.has(turn.turn) ? { ...turn, items: [...away.get(turn.turn)!, ...turn.items] } : turn))
  }
  if (page.length === 0) return turns
  const head = appendItems([], page, home)
  const out: Turn[] = []
  let at = 0
  for (const page of head) {
    while (at < turns.length && turns[at]!.turn < page.turn) out.push(turns[at++]!)
    const held = turns[at]
    if (held?.turn === page.turn) {
      out.push({ ...held, items: [...page.items, ...held.items] })
      at++
    } else out.push({ ...page, closed: true })
  }
  return [...out, ...turns.slice(at)]
}

/** Drops items below floor, lowered so a user's image metadata stays with
 * any of its retained message segments. Items are compared by seq, not
 * position, because a late tool call snapshot joins an earlier turn. */
export function trimTurns(turns: Turn[], floor: number): { turns: Turn[]; floor: number } {
  const messages = new Set<string>()
  for (const turn of turns) {
    for (const item of turn.items) if (item.seq >= floor && item.message?.role === 'user') messages.add(item.message.message_id)
  }
  for (const turn of turns) {
    for (const item of turn.items) if (item.seq < floor && item.message && messages.has(item.message.message_id)) floor = item.seq
  }
  const kept = turns.flatMap((turn) => {
    if (turn.items.every((item) => item.seq >= floor)) return [turn]
    const items = turn.items.filter((item) => item.seq >= floor)
    return items.length ? [{ ...turn, items }] : []
  })
  return { turns: kept, floor }
}

export function replaceItem(turns: Turn[], whole: SessionItem): Turn[] {
  return turns.map((turn) => {
    const index = turn.items.findIndex((item) => item.seq === whole.seq)
    if (index === -1) return turn
    const items = turn.items.slice()
    items[index] = whole
    return { ...turn, items }
  })
}

export interface Rehome {
  id: string
  from: number
  to: number
}

export function rehome(turns: Turn[], moves: Rehome[]): Turn[] {
  const byFrom = new Map<number, Map<string, number>>()
  for (const { id, from, to } of moves) {
    if (turnIndex(turns, from) === -1 || turnIndex(turns, to) === -1) continue
    const ids = byFrom.get(from) ?? new Map<string, number>()
    ids.set(id, to)
    byFrom.set(from, ids)
  }
  let next = turns
  for (const [from, ids] of byFrom) {
    const source = turnIndex(next, from)
    const stay: SessionItem[] = []
    const moved = new Map<number, SessionItem[]>()
    for (const item of next[source]!.items) {
      const to = item.kind === 'tool_call' ? ids.get(item.tool_call?.id ?? '') : undefined
      if (to === undefined) stay.push(item)
      else moved.set(to, [...(moved.get(to) ?? []), item])
    }
    if (moved.size === 0) continue
    if (next === turns) next = turns.slice()
    next[source] = { ...next[source]!, items: stay }
    for (const [to, list] of moved) {
      const target = turnIndex(next, to)
      next[target] = { ...next[target]!, items: [...next[target]!.items, ...list] }
    }
  }
  return next
}
