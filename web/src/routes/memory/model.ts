import { isAdminRole } from '@/lib/permissions'
import type { Member, MemoryItem, MemoryKind, MemorySearchParams, MemorySource } from '@/lib/types'

/** protocol.MemoryBriefMaxBytes */
export const briefMaxBytes = 3 << 10
/** protocol.MemoryMaxBodyBytes */
export const noteMaxBytes = 1 << 10
/** protocol.MemorySearchMaxLimit */
export const listLimit = 100
/** store.MemoryPinWorkspaceBytes, store.MemoryPinMemberBytes and store.MemoryPinLineOverhead */
export const pinBudget = { workspace: 1 << 10, member: 512 } as const
export const pinOverhead = 64

export function byteLength(text: string): number {
  return new TextEncoder().encode(text).length
}

/** What a pin costs its budget: its title plus the line around it. */
export const pinCost = (title: string) => byteLength(title) + pinOverhead

export type Show = 'all' | 'pinned' | 'superseded'
/** The Show slice, narrowed by at most one kind and one source; memory.search applies all three. */
export type Filter = { show: Show; kind?: MemoryKind; source?: MemorySource }

export const allNotes: Filter = { show: 'all' }
export const filterKey = (f: Filter) => [f.show, f.kind ?? '', f.source ?? ''].join('/')
export const narrowed = (f: Filter) => f.show !== 'all' || Boolean(f.kind || f.source)

export const kindLabel: Record<MemoryKind, string> = {
  decision: 'Decision',
  convention: 'Convention',
  gotcha: 'Gotcha',
  preference: 'Preference',
  outcome: 'Outcome',
}

export const kinds = Object.keys(kindLabel) as MemoryKind[]

/** The Filter menu's names for each source, plural as a group of notes. */
export const sourceGroups: Record<MemorySource, string> = {
  agent: 'Agent notes',
  member: 'Typed by people',
  answer: 'Answers',
  report: 'Session reports',
}

export const sources = Object.keys(sourceGroups) as MemorySource[]

type Self = { id: string | null; role: Member['role'] | null }

/** The author, followed through a member merge as the server does. */
function author(item: MemoryItem, mergedInto: Record<string, string>): string | undefined {
  return item.author_id && (mergedInto[item.author_id] ?? item.author_id)
}

/** Mirrors the server: a member note is its pinner's, or unpinned its author's; only they or an admin change it. */
export function mayChange(item: MemoryItem, self: Self, mergedInto: Record<string, string>): boolean {
  if (item.scope !== 'member' || self.role === null || isAdminRole(self.role)) return true
  return (item.pinned_at ? item.pinned_by : author(item, mergedInto)) === self.id
}

/** A member pin makes the note the pinner's: a member note only its owner's, a workspace note only its author's or an admin's. */
export function mayPinForSelf(item: MemoryItem, self: Self, mergedInto: Record<string, string>): boolean {
  if (self.role === null) return true
  if (item.scope === 'member') return (item.pinned_at ? item.pinned_by : author(item, mergedInto)) === self.id
  return isAdminRole(self.role) || author(item, mergedInto) === self.id
}

export const writableKinds = ['decision', 'convention', 'gotcha', 'preference'] as const

export function superseded(item: MemoryItem): boolean {
  return Boolean(item.superseded_by || item.invalid_at)
}

/** Where a note came from, in the row's words: "Claude Code note", "Your answer", "Typed by Bob". */
export function sourceWords(item: MemoryItem, who: string, agents: Record<string, string>): string {
  switch (item.source) {
    case 'agent': return `${item.harness ? agents[item.harness] ?? item.harness : 'Agent'} note`
    case 'answer': return who === 'you' ? 'Your answer' : `${who}’s answer`
    case 'report': return 'Session report'
    case 'member': return `Typed by ${who}`
  }
}

/** The reads behind a filter, which memory.search applies: every pinned
 * match, then the newest or best matches. Pinned needs only the first, and
 * Superseded only the second, since a replaced note is never pinned. */
export function reads(workspaceID: string, words: string, filter: Filter): MemorySearchParams[] {
  const read: MemorySearchParams = {
    workspace_id: workspaceID,
    limit: listLimit,
    ...(words ? { words } : {}),
    ...(filter.kind ? { kind: filter.kind } : {}),
    ...(filter.source ? { source: filter.source } : {}),
    ...(filter.show === 'superseded' ? { replaced: true } : {}),
  }
  if (filter.show === 'pinned') return [{ ...read, pinned: true }]
  return filter.show === 'superseded' ? [read] : [{ ...read, pinned: true }, read]
}

/** Each note once, pinned first; each group keeps the server's order, best match or newest. */
export function listed(items: MemoryItem[]): MemoryItem[] {
  const seen = new Set<string>()
  const kept = items.filter((item) => !seen.has(item.id) && seen.add(item.id))
  return [...kept.filter((item) => item.pinned_at), ...kept.filter((item) => !item.pinned_at)]
}

/** One read pair's answer: the notes and whether either read stopped at the limit. */
export type Listing = { items: MemoryItem[]; newestStart: number; pinsFull: boolean; full: boolean }

/** Counts from the unfiltered All pair, keyed `all`, `pinned`, `kind:<kind>`
 * and `source:<source>`. A count is shown only while it is exact: a read that
 * stopped at the limit makes it "100+", and once the newest read is cut off
 * kinds and sources reach past it, so they get none. Superseded never has
 * one, since the pair leaves replaced notes out. */
export function counts({ items, pinsFull, full }: Listing, hidden: ReadonlySet<string>): Record<string, string> {
  const live = listed(items).filter((item) => !hidden.has(item.id))
  const result: Record<string, string> = {
    all: full ? `${listLimit}+` : String(live.length),
    pinned: pinsFull ? `${listLimit}+` : String(live.filter((item) => item.pinned_at).length),
  }
  if (full) return result
  for (const kind of kinds) result[`kind:${kind}`] = String(live.filter((item) => item.kind === kind).length)
  for (const source of sources) result[`source:${source}`] = String(live.filter((item) => item.source === source).length)
  return result
}

/** What a read pair that stopped at the limit holds; empty when neither did. */
export function capNotice({ pinsFull, full }: Listing, words: string): string {
  if (!pinsFull && !full) return ''
  const pins = pinsFull ? `The ${listLimit} ${words ? 'best pinned matches' : 'newest pinned notes'}` : `Every pinned ${words ? 'match' : 'note'}`
  const rest = full ? `, then the ${listLimit} ${words ? 'best matches' : 'newest notes'}` : ''
  return `${pins}${rest}.${words ? '' : ' Search to find older ones.'}`
}

/** Notes a page of Newest first holds, which reads every note rather than the newest 100. */
export const pageSize = 48

/** What the filter keeps of every note, newest first, a page at a time; memory.search applies the same rules. */
export function datedPages(items: MemoryItem[], filter: Filter): MemoryItem[][] {
  const kept = items
    .filter((item) => (filter.show === 'superseded') === superseded(item) && (filter.show !== 'pinned' || Boolean(item.pinned_at))
      && (!filter.kind || item.kind === filter.kind) && (!filter.source || item.source === filter.source))
    .sort((a, b) => b.created_at.localeCompare(a.created_at))
  const pages: MemoryItem[][] = []
  for (let at = 0; at < kept.length; at += pageSize) pages.push(kept.slice(at, at + pageSize))
  return pages
}

export type Grouping = 'kind' | 'file' | 'newest'

export type Group = { key: string; title: string; items: MemoryItem[] }

const day = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' })

/** The day heading of Newest first: Today, Yesterday, then the date. */
export function dayTitle(iso: string, now = new Date()): string {
  const at = new Date(iso)
  const start = (d: Date) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()
  const days = Math.round((start(now) - start(at)) / 86_400_000)
  return days === 0 ? 'Today' : days === 1 ? 'Yesterday' : day.format(at)
}

/** The notes in folds: one per kind in a fixed order, one per cited path
 * (a note under each path it cites), or one per day newest first. Each fold
 * keeps the list's order, so pinned notes lead their fold. */
export function groups(items: MemoryItem[], by: Grouping, now = new Date()): Group[] {
  const map = new Map<string, Group>()
  const add = (key: string, title: string, item: MemoryItem) => {
    const group = map.get(key) ?? { key, title, items: [] }
    group.items.push(item)
    map.set(key, group)
  }
  if (by === 'newest') {
    for (const item of [...items].sort((a, b) => b.created_at.localeCompare(a.created_at))) add(dayTitle(item.created_at, now), dayTitle(item.created_at, now), item)
    return [...map.values()]
  }
  for (const item of items) {
    if (by === 'kind') add(item.kind, `${kindLabel[item.kind]}s`, item)
    else for (const path of item.files?.length ? new Set(item.files) : ['']) add(path, path || 'No cited files', item)
  }
  const list = [...map.values()]
  return by === 'kind'
    ? list.sort((a, b) => kinds.indexOf(a.key as MemoryKind) - kinds.indexOf(b.key as MemoryKind))
    : list.sort((a, b) => Number(!a.key) - Number(!b.key) || a.title.localeCompare(b.title))
}
