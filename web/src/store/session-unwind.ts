import type { SessionItem } from '@/lib/session-types'
import { rowsOfTurn, turnRows, type SessionRow, type Turn } from '@/store/session-rows'

/** The items `from` up to and including the unwind `to`, which are out of the agent's conversation. */
interface Cut {
  from: number
  to: number
  messages: number
  /** The items between an unwind and its undo: nothing to show. */
  undo: boolean
}

export interface Unwinds {
  /** Oldest first; one an outer cut holds is left out. */
  cuts: Cut[]
  /** The unwind that can still be undone. */
  undoable?: number
  /** The item the agent's conversation began at: an unwind goes back to a later one. Infinity once a command cleared it. */
  start: number
}

// What internal/acphost/unwind.go UnwindPoints stops at or refuses.
const startsAnew = (item: SessionItem) => item.kind === 'reset' ||
  (item.kind === 'message' && item.message?.role === 'user' && /^\s*\/(clear|reset|new)(\s|$)/.test(item.message.text)) ||
  (item.kind === 'notice' && item.notice?.title === 'Switched from Standard')

const marks = new WeakMap<Turn, SessionItem[]>()

function marksOf(turn: Turn): SessionItem[] {
  let held = marks.get(turn)
  if (!held) {
    held = turn.items.filter((item) => item.kind === 'unwind' || startsAnew(item))
    if (turn.closed) marks.set(turn, held)
  }
  return held
}

export function unwindsOf(turns: Turn[]): Unwinds {
  let cuts: Cut[] = []
  let undoable: number | undefined
  const starts: SessionItem[] = []
  for (const item of turns.flatMap(marksOf)) {
    if (!item.unwind) {
      starts.push(item)
      if (item.kind === 'notice' || item.agent_change) undoable = undefined
      continue
    }
    const { from, undo = false, messages = 0 } = item.unwind
    if (undo) cuts = cuts.filter((cut) => cut.to !== from)
    cuts.push({ from, to: item.seq, messages, undo })
    undoable = undo ? undefined : item.seq
  }
  const start = starts.filter(({ seq }) => !cuts.some((cut) => seq >= cut.from && seq <= cut.to)).at(-1)
  const wentOn = turns.at(-1)?.items.some((item) => item.kind === 'turn_start' && item.seq > (undoable ?? Infinity))
  return {
    cuts: cuts.filter((cut) => !cuts.some((outer) => outer !== cut && outer.from <= cut.from && outer.to >= cut.to)),
    undoable: wentOn ? undefined : undoable,
    start: start?.kind === 'message' ? Infinity : start?.seq ?? 0,
  }
}

const frozen = new WeakMap<Turn, { key: string; rows: SessionRow[] }>()

/** A turn's rows, with those an unwind took out marked and each unwind's own row after them. */
export function rowsWithUnwinds(turn: Turn, { cuts, undoable }: Unwinds): SessionRow[] {
  const touching = cuts.filter((cut) => turn.items.some((item) => item.seq >= cut.from && item.seq <= cut.to))
  if (touching.length === 0) return rowsOfTurn(turn)
  const key = touching.map((cut) => `${cut.from}-${cut.to}${cut.to === undoable ? 'u' : ''}`).join()
  const held = frozen.get(turn)
  if (held?.key === key) return held.rows
  const rows: SessionRow[] = []
  let after = -1
  for (const cut of touching) {
    rows.push(...turnRows({ ...turn, items: turn.items.filter((item) => item.seq > after && item.seq < cut.from) }))
    after = cut.to
    if (cut.undo) continue
    rows.push(...turnRows({ ...turn, items: turn.items.filter((item) => item.seq >= cut.from && item.seq <= cut.to) }).map((row) => ({ ...row, unwound: true as const })))
    const marker = turn.items.find((item) => item.seq === cut.to)
    if (marker) rows.push({ kind: 'unwound', id: `unwound:${cut.to}`, at: marker.time, seq: cut.to, messages: cut.messages, undoable: cut.to === undoable, files: !!marker.unwind?.files })
  }
  rows.push(...turnRows({ ...turn, items: turn.items.filter((item) => item.seq > after) }))
  if (turn.closed) frozen.set(turn, { key, rows })
  return rows
}

const stays = (row: SessionRow) => row.kind === 'note' || (row.kind === 'user' && row.delivery !== undefined && row.delivery !== 'Sent')

/**
 * Folds what each unwind took out behind the unwind's row, with the agent messages of that time, and shows it
 * below that row while the row is open. People's notes and messages the agent never got stay in view.
 */
export function foldUnwound(rows: SessionRow[], expanded: Record<string, boolean> | undefined): SessionRow[] {
  if (!rows.some((row) => row.kind === 'unwound')) return rows
  const out: SessionRow[] = []
  let folded: SessionRow[] = []
  for (const row of rows) {
    if (row.kind === 'unwound') {
      out.push(row, ...(expanded?.[row.id] ? folded : []))
      folded = []
    } else if (stays(row) || (folded.length === 0 && !row.unwound)) out.push(row)
    else folded.push(row.unwound ? row : { ...row, unwound: true })
  }
  return [...out, ...folded]
}

/** The unwind whose shut row `foldUnwound` hides the message `id` behind. */
export function unwindHiding(rows: SessionRow[], id: string): string | undefined {
  const at = rows.findIndex((row) => row.id === id)
  return at === -1 ? undefined : rows.slice(at).find((row) => row.kind === 'unwound')?.id
}
