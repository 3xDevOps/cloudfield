import type { MemoryItem, MemoryKind } from '@/lib/types'
import { kindLabel } from '@/routes/memory/model'

export type Cluster = { key: string; title: string; items: MemoryItem[]; kind: MemoryKind | 'file' }

export function clusters(items: MemoryItem[], files: boolean): Cluster[] {
  const groups = new Map<string, Cluster>()
  for (const item of items) {
    const keys = files ? new Set(item.files?.length ? item.files : ['']) : [item.kind]
    for (const key of keys) {
      let group = groups.get(key)
      if (!group) {
        const title = files ? key || 'No cited files' : `${kindLabel[item.kind]}s`
        group = { key, title, kind: files ? 'file' : item.kind, items: [] }
        groups.set(key, group)
      }
      group.items.push(item)
    }
  }
  return [...groups.values()].sort((a, b) => b.items.length - a.items.length || a.title.localeCompare(b.title))
}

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
