import type { MemoryEntry, MemorySourceKind, MemoryTrust } from '@/lib/memory-types'
import { runLabel } from '@/lib/status'
import { useStore } from '@/store'

const dayFormat = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short' })
const yearFormat = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', year: 'numeric' })
const timeFormat = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit', hour12: false })

/** "today 09:41", "14 Dec", or "14 Dec 2025" outside the current year. */
export function memoryDate(iso: string, now = new Date(), withToday = true): string {
  const at = new Date(iso)
  if (withToday && at.toDateString() === now.toDateString()) return `today ${timeFormat.format(at)}`
  return at.getFullYear() === now.getFullYear() ? dayFormat.format(at) : yearFormat.format(at)
}

/** A session's title from the dashboard's runs, else its id. */
export function useRunTitle(): (id: string) => string {
  const runs = useStore((s) => s.runs)
  return (id) => (runs[id] ? runLabel(runs[id]) : id)
}

export const trustWords: Record<MemoryTrust, string> = {
  person: 'from you',
  server: 'from the server',
  own: 'from your own sessions',
  team: 'from your team',
  outside: 'from outside your team',
}

/** The kind and ref of an entry's `source`, `<kind>:<ref>` or the kind alone. */
export function sourceOf(source: string): { kind: MemorySourceKind; ref?: string } {
  const at = source.indexOf(':')
  return at < 0 ? { kind: source as MemorySourceKind } : { kind: source.slice(0, at) as MemorySourceKind, ref: source.slice(at + 1) }
}

/** "until Fix checkout ends" or "until Fix checkout's work is merged", for `session_ended:<id>` or `session_merged:<id>`. */
export function untilEvent(event: string, title: (id: string) => string): string | undefined {
  const [kind, session] = event.split(':')
  if (!session) return undefined
  return kind === 'session_merged' ? `until ${title(session)}'s work is merged` : `until ${title(session)} ends`
}

/** Where the person said it, for an entry or a rule in their own words. */
export function saidLine(source: string, on: string): string {
  if (source === 'setup') return `You answered this on ${on} on the setup screen`
  if (source === 'import') return `Imported on ${on}`
  return source === 'settings' ? `You wrote this on ${on} in Settings` : `You said this on ${on} in the Assistant`
}

function sessionOf(e: MemoryEntry, title: (id: string) => string): string | undefined {
  const { kind, ref } = sourceOf(e.source)
  return kind === 'session' && ref ? `the session ${title(ref)}` : undefined
}

/** What a quarantined entry was written after reading: its session, the one source the server names in M1. */
export function readIn(e: MemoryEntry, title: (id: string) => string): string | undefined {
  return sessionOf(e, title)
}

function start(e: MemoryEntry, on: string, title: (id: string) => string): string {
  const source = sourceOf(e.source).kind
  const session = sessionOf(e, title) ?? 'a session'
  if (source === 'setup' || source === 'import' || e.written_by === 'person') return saidLine(source, on)
  if (e.written_by === 'server') {
    const from = source === 'card' ? 'from an approval card' : source === 'grant' ? 'from a grant' : "from your answer to a session's question"
    return `Recorded by the server on ${on} ${from}`
  }
  if (e.trust === 'team' || e.trust === 'outside') {
    const read = e.trust === 'team' ? 'after reading text from your team' : 'after reading text from outside your team'
    const where = readIn(e, title)
    return `Your Assistant wrote this on ${on} ${read}${where ? ` (${where})` : ''}`
  }
  if (!e.confirmed) {
    const from = source === 'session' ? session : source === 'card' ? 'an approval card' : 'your words'
    return `Your Assistant noticed this on ${on} from ${from}`
  }
  if (source === 'session') return `Your Assistant wrote this on ${on} from ${session}`
  return `Your Assistant wrote this on ${on} in the Assistant, from your words`
}

function used(count: number): string {
  if (count === 0) return 'not used'
  return count === 1 ? 'used once' : `used ${count} times`
}

/** The entry's caption: who wrote it, when and where, then why, until when and how often it was used. `title` names a session by its id. */
export function memoryCaption(e: MemoryEntry, now = new Date(), title: (id: string) => string = (id) => id): string {
  const parts = [start(e, memoryDate(e.said_at ?? e.created_at, now, false), title)]
  if (e.reason) parts.push(`because ${e.reason}${e.reason_by === 'assistant' ? " (the Assistant's summary)" : ''}`)
  if (e.until) parts.push(/^\d{4}-\d{2}-\d{2}$/.test(e.until) ? `until ${memoryDate(`${e.until}T00:00:00Z`, now, false)}` : untilEvent(e.until, title) ?? `until ${e.until}`)
  if (e.written_by === 'assistant' && !e.confirmed && e.trust !== 'team' && e.trust !== 'outside') parts.push('inferred')
  parts.push(used(e.use_count ?? 0))
  if (e.kept_at) parts.push(`kept by you on ${memoryDate(e.kept_at, now, false)}`)
  if (e.unreached) parts.push('Scoped to a workspace you no longer reach; not loaded')
  return parts.join(' · ')
}
