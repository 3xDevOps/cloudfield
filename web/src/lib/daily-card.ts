/** What a daily card acts on, as the server read it (protocol.DailyTarget). */
export interface DailyTarget {
  kind: 'run' | 'workspace' | 'question' | 'environment' | 'terminal' | 'memory' | 'server' | 'member'
  id: string
  label: string
}

export interface DailyLine {
  label: string
  value: string
}

/** The input the card decides, whole: at most 32 KiB and 1,000 lines, refused by the server above that, never cut. */
export interface DailyBody {
  kind: 'text' | 'diff' | 'command' | 'table'
  label: string
  text?: string
  /** A table's rows; the first is the header. */
  rows?: string[][]
  /** Table columns whose cells are RFC 3339 times, shown in the dashboard's clock. */
  times?: number[]
}

/** A fact the card pins, read again when the card runs: a change runs nothing. */
export interface DailyFact {
  name: string
  label: string
  value: string
}

/** The server-written payload of a card for one of the Assistant's daily actions (protocol.DailyCard). */
export interface DailyCard {
  title: string
  target: DailyTarget
  lines: DailyLine[]
  body?: DailyBody
  facts: DailyFact[]
  /** The primary button: the action and its object, such as "Push 2 commits". */
  confirm?: string
  /** The secondary button: what stays, such as "Keep it running". */
  keep?: string
  /** What an irreversible action loses; set, the card uses the danger button and offers no rule. */
  lost?: string
  /** One line beside the buttons, such as a launch with permission prompts set to allow. */
  warning?: string
}

/** How a card that no longer waits ended. */
export type DailyEnd =
  | { state: 'done'; where?: string; at: string; result?: string }
  | { state: 'stale'; why: string; detail?: string }
  | { state: 'expired' }

export function bodyBytes(text: string): number {
  return new TextEncoder().encode(text).length
}

export function lineCount(text: string): number {
  return text === '' ? 0 : text.replace(/\n$/, '').split('\n').length
}

/**
 * A drive card's step table with each step its batch sent marked, read from how the batch ended: every step when it
 * is done, those before the step it stopped at or up to the step it stopped after, and none when the end names no step.
 */
export function markSent(daily: DailyCard, end: DailyEnd): DailyCard {
  const rows = daily.body?.kind === 'table' ? daily.body.rows : undefined
  if (!daily.body || !rows) return daily
  const stopped = end.state === 'stale' ? /^Stopped (at|after) step (\d+):/.exec(end.why) : null
  const sent = end.state === 'done' ? rows.length - 1 : stopped ? Number(stopped[2]) - (stopped[1] === 'at' ? 1 : 0) : 0
  return { ...daily, body: { ...daily.body, rows: rows.map((row, i) => (i === 0 || i > sent ? row : [`✓ ${row[0] ?? ''}`, ...row.slice(1)])) } }
}
