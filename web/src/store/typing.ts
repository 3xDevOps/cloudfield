import { pruneRuns } from '@/store/runs'
import type { SliceCreator } from '@/store/slice'

export const typingTtlMs = 30_000
export const typingActiveMs = 1_600
const legacyTtlMs = 6_000

interface Typer {
  sourceID: string
  since: number
  until: number
  activeUntil: number
  text: string
}

export interface TypingSlice {
  /** Ephemeral: who is typing in each run's composer. Never persisted or counted. */
  typing: Record<string, Record<string, Typer>>
  noteTyping: (runID: string, memberID: string, now?: number, text?: string, idle?: boolean, sourceID?: string) => void
  /** Without a member, the whole run's entries go. */
  clearTyping: (runID: string, memberID?: string, sourceID?: string) => void
}

export const createTypingSlice: SliceCreator<TypingSlice> = (set, get, store) => {
  // Expire the text even if nobody has a view mounted or ever sends again.
  let expiry: number | undefined
  let due = Infinity
  function schedule(until: number, now: number) {
    if (until >= due) return
    window.clearTimeout(expiry)
    due = until
    expiry = window.setTimeout(() => {
      due = Infinity
      const now = Date.now()
      const { typing, clearTyping } = get()
      for (const runID in typing) {
        for (const [id, entry] of Object.entries(typing[runID]!)) {
          if (entry.until <= now) clearTyping(runID, id)
          else schedule(entry.until, now)
        }
      }
    }, until - now)
  }

  store.subscribe((s, prev) => {
    // Persist hydrates synchronously during store creation, before a previous state exists.
    if (!prev) return
    if (s.identityKey !== prev.identityKey || s.info?.member.id !== prev.info?.member.id || (prev.hydrated && !s.hydrated)) {
      if (prev.info || prev.identityKey) set({ typing: {}, presence: s.presence === prev.presence ? [] : s.presence })
    } else if (prev.connection === 'live' && s.connection !== 'live') {
      // A stop missed during a gap will never be replayed.
      set({ typing: {} })
    } else if (s.runs !== prev.runs) {
      const typing = pruneRuns(s.typing, (id) => id in s.runs)
      if (typing !== s.typing) set({ typing })
    }
    if (s.typing !== prev.typing && expiry !== undefined && !Object.keys(s.typing).length) {
      window.clearTimeout(expiry)
      expiry = undefined
      due = Infinity
    }
  })

  return {
    typing: {},
    noteTyping: (runID, memberID, now = Date.now(), text = '', idle = false, sourceID = '') => {
      const { typing, info } = get()
      if (memberID === info?.member.id) return
      const previous = typing[runID]?.[memberID]
      const held = previous && previous.until > now ? previous : undefined
      // Only an edit, not an idle renewal in another tab, can replace a live draft.
      if (idle && held && held.sourceID !== sourceID) return
      const until = now + (text ? typingTtlMs : legacyTtlMs)
      const activeUntil = idle ? held?.activeUntil ?? 0 : now + (text ? typingActiveMs : legacyTtlMs)
      const entry = { since: held?.since ?? now, until, activeUntil, text, sourceID }
      schedule(until, now)
      set({ typing: { ...typing, [runID]: { ...typing[runID], [memberID]: entry } } })
    },
    clearTyping: (runID, memberID, sourceID) => {
      const { typing } = get()
      const current = typing[runID]
      if (!current || (memberID !== undefined && !current[memberID])) return
      if (memberID && sourceID !== undefined && current[memberID]?.sourceID !== sourceID) return
      const next = { ...typing }
      if (memberID !== undefined && Object.keys(current).length > 1) {
        next[runID] = { ...current }
        delete next[runID][memberID]
      } else delete next[runID]
      set({ typing: next })
    },
  }
}

/** Live drafts (including resting ones), longest first, never `selfID`. */
export function activeTypers(entries: Record<string, Typer> | undefined, now: number, selfID: string): string[] {
  return Object.entries(entries ?? {})
    .filter(([id, t]) => id !== selfID && t.until > now)
    .sort(([a, x], [b, y]) => x.since - y.since || a.localeCompare(b))
    .map(([id]) => id)
}

/** Discord's wording: up to three names, then "Several people". Empty for nobody. */
export function typingLabel(names: string[]): string {
  switch (names.length) {
    case 0:
      return ''
    case 1:
      return `${names[0]} is typing`
    case 2:
      return `${names[0]} and ${names[1]} are typing`
    case 3:
      return `${names[0]}, ${names[1]} and ${names[2]} are typing`
    default:
      return 'Several people are typing'
  }
}

/** The next change in activity or visibility. */
export function nextTypingExpiry(entries: Record<string, Typer> | undefined, now: number): number | undefined {
  let next = Infinity
  for (const id in entries) {
    const { activeUntil, until } = entries[id]!
    if (until > now) next = Math.min(next, activeUntil > now ? activeUntil : until)
  }
  return next === Infinity ? undefined : next
}
