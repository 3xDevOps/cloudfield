import type { MemoryItem } from '@/lib/types'
import { kindLabel, kinds, sourceWords, superseded } from '@/routes/memory/model'

export type Cluster = { key: string; title: string; items: MemoryItem[] }

/** Where in the repository a path sits: its first two folders, its only folder, or the file at the root. */
export function topic(path: string): string {
  const parts = path.split('/').filter(Boolean)
  if (parts.length <= 1) return parts[0] ?? path
  return `${parts.slice(0, Math.min(2, parts.length - 1)).join('/')}/`
}

/** The Map's clusters: by the place a note's first cited file sits, or by kind. Live notes lead, newest first. */
export function clusters(items: MemoryItem[], byKind: boolean): Cluster[] {
  const groups = new Map<string, Cluster>()
  for (const item of items) {
    const key = byKind ? item.kind : item.files?.length ? topic(item.files[0]) : ''
    const group = groups.get(key) ?? { key, title: byKind ? `${kindLabel[item.kind]}s` : key || 'No cited files', items: [] }
    group.items.push(item)
    groups.set(key, group)
  }
  for (const group of groups.values()) {
    group.items.sort((a, b) => Number(superseded(a)) - Number(superseded(b)) || b.created_at.localeCompare(a.created_at))
  }
  const list = [...groups.values()]
  return byKind
    ? list.sort((a, b) => kinds.indexOf(a.key as MemoryItem['kind']) - kinds.indexOf(b.key as MemoryItem['kind']))
    : list.sort((a, b) => Number(!a.key) - Number(!b.key) || b.items.length - a.items.length || a.title.localeCompare(b.title))
}

export type Source = { key: string; title: string; meta: string; harness?: string; items: MemoryItem[] }

/** Where notes came from: the session that wrote them, or the person who typed or answered them. */
export function sources(items: MemoryItem[], runTitle: (id: string) => string | undefined, who: (item: MemoryItem) => string, agents: Record<string, string>): Source[] {
  const map = new Map<string, Source>()
  for (const item of items) {
    const key = sourceKey(item)
    const name = who(item)
    const source = map.get(key) ?? (item.run_id
      ? { key, title: runTitle(item.run_id) || 'A session', meta: [item.harness && (agents[item.harness] ?? item.harness), name.charAt(0).toUpperCase() + name.slice(1)].filter(Boolean).join(' / '), harness: item.harness, items: [] }
      : { key, title: sourceWords(item, name, agents), meta: 'in the dashboard', items: [] })
    source.items.push(item)
    map.set(key, source)
  }
  return [...map.values()]
}

export const sourceKey = (item: MemoryItem) => (item.run_id ? `run:${item.run_id}` : `${item.source}:${item.author_id ?? ''}`)

// Only compare the selected note, never every pair of notes in the workspace.
export function connections(note: MemoryItem, items: MemoryItem[]) {
  const files = new Set(note.files)
  const links: { item: MemoryItem; reason: string }[] = []
  for (const item of items) {
    if (item.id === note.id) continue
    const reason = item.superseded_by === note.id ? 'Earlier version'
      : note.superseded_by === item.id ? 'Later version'
      : note.run_id && note.run_id === item.run_id ? 'Same session'
      : note.pr_url && note.pr_url === item.pr_url ? 'Same PR'
      : item.files?.find((path) => files.has(path))
    if (reason) links.push({ item, reason })
  }
  return links
}
