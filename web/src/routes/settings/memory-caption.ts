import type { MemoryEntry, MemorySourceKind, MemoryTrust } from '@/lib/memory-types'

const dayFormat = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short' })
const yearFormat = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', year: 'numeric' })
const timeFormat = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit', hour12: false })

/** "today 09:41", "14 Dec", or "14 Dec 2025" outside the current year. */
export function memoryDate(iso: string, now = new Date(), withToday = true): string {
  const at = new Date(iso)
  if (withToday && at.toDateString() === now.toDateString()) return `today ${timeFormat.format(at)}`
  return at.getFullYear() === now.getFullYear() ? dayFormat.format(at) : yearFormat.format(at)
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

function session(e: MemoryEntry): string {
  return e.source_title ? `the session ${e.source_title}` : 'a session'
}

/** Where the person said it, for an entry or a rule in their own words. */
export function saidLine(source: string, on: string): string {
  if (source === 'setup') return `You answered this on ${on} on the setup screen`
  if (source === 'import') return `Imported on ${on}`
  return source === 'settings' ? `You wrote this on ${on} in Settings` : `You said this on ${on} in the Assistant`
}

function start(e: MemoryEntry, on: string): string {
  const source = sourceOf(e.source).kind
  if (source === 'setup' || source === 'import' || e.written_by === 'person') return saidLine(source, on)
  if (e.written_by === 'server') {
    const from = source === 'card' ? 'from an approval card' : source === 'grant' ? 'from a grant' : "from your answer to a session's question"
    return `Recorded by the server on ${on} ${from}`
  }
  if (e.trust === 'team' || e.trust === 'outside') {
    const read = e.trust === 'team' ? 'after reading text from your team' : 'after reading text from outside your team'
    return `Your Assistant wrote this on ${on} ${read}${e.source_title ? ` (${e.source_title})` : ''}`
  }
  if (!e.confirmed) {
    const from = source === 'session' ? session(e) : source === 'card' ? 'an approval card' : 'your words'
    return `Your Assistant noticed this on ${on} from ${from}`
  }
  if (source === 'session') return `Your Assistant wrote this on ${on} from ${session(e)}`
  return `Your Assistant wrote this on ${on} in the Assistant, from your words`
}

function used(count: number): string {
  if (count === 0) return 'not used'
  return count === 1 ? 'used once' : `used ${count} times`
}

/** The entry's caption: who wrote it, when and where, then why, until when and how often it was used. */
export function memoryCaption(e: MemoryEntry, now = new Date()): string {
  const parts = [start(e, memoryDate(e.said_at ?? e.created_at, now, false))]
  if (e.reason) parts.push(`because ${e.reason}${e.reason_by === 'assistant' ? " (the Assistant's summary)" : ''}`)
  if (e.until) parts.push(`until ${/^\d{4}-\d{2}-\d{2}$/.test(e.until) ? memoryDate(`${e.until}T00:00:00Z`, now, false) : e.until_title ?? e.until}`)
  if (e.written_by === 'assistant' && !e.confirmed && e.trust !== 'team' && e.trust !== 'outside') parts.push('inferred')
  parts.push(used(e.use_count ?? 0))
  if (e.kept_at) parts.push(`kept by you on ${memoryDate(e.kept_at, now, false)}`)
  return parts.join(' · ')
}
