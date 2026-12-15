import type { MemoryEntry, MemoryTrust } from '@/lib/memory-types'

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

function session(e: MemoryEntry): string {
  return e.source_title ? `the session ${e.source_title}` : 'a session'
}

function start(e: MemoryEntry, on: string): string {
  if (e.source_kind === 'setup') return `You answered this on ${on} on the setup screen`
  if (e.source_kind === 'import') return `Imported on ${on}`
  if (e.written_by === 'person') return e.source_kind === 'settings' ? `You wrote this on ${on} in Settings` : `You said this on ${on} in the Assistant`
  if (e.written_by === 'server') {
    const from = e.source_kind === 'card' ? 'from an approval card' : e.source_kind === 'grant' ? 'from a grant' : "from your answer to a session's question"
    return `Recorded by the server on ${on} ${from}`
  }
  if (e.trust === 'team' || e.trust === 'outside') {
    const read = e.trust === 'team' ? 'after reading text from your team' : 'after reading text from outside your team'
    return `Your Assistant wrote this on ${on} ${read}${e.source_title ? ` (${e.source_title})` : ''}`
  }
  if (!e.confirmed) {
    const from = e.source_kind === 'session' ? session(e) : e.source_kind === 'card' ? 'an approval card' : 'your words'
    return `Your Assistant noticed this on ${on} from ${from}`
  }
  if (e.source_kind === 'session') return `Your Assistant wrote this on ${on} from ${session(e)}`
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
  if (e.until_at) parts.push(`until ${memoryDate(e.until_at, now, false)}`)
  else if (e.until_event) parts.push(`until ${e.until_title ?? e.until_event}`)
  if (e.written_by === 'assistant' && !e.confirmed && e.trust !== 'team' && e.trust !== 'outside') parts.push('inferred')
  parts.push(used(e.use_count))
  if (e.kept_at) parts.push(`kept by you on ${memoryDate(e.kept_at, now, false)}`)
  return parts.join(' · ')
}
