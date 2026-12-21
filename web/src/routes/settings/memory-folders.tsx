import type { ComponentType, ReactNode } from 'react'
import { Archive, BookMarked, ChevronRight, CircleCheck, EyeOff, Hourglass, ListTodo, Lock, RotateCcw, Shield, ShieldOff } from '@/components/icons'
import { FadeStrip } from '@/components/ui/fade-strip'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { Button } from '@/components/ui/button'
import { ListRow } from '@/components/ui/list-row'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import type { Api } from '@/lib/api'
import type { MemoryEntry, MemoryListParams, MemoryListResult } from '@/lib/memory-types'

export type Folder = {
  folder: string
  label: string
  Icon: ComponentType<{ className?: string }>
  /** Who writes the folder, under its list header. */
  writer: string
  /** Read-only folders: the note under the list header, beside a lock. */
  note?: string
  /** The body can be edited here. */
  edit: boolean
  /** New entry is offered. */
  add: boolean
  count: number
}

type Fixed = Omit<Folder, 'count'>

const fixed: Fixed[] = [
  { folder: 'rules/', label: 'Rules', Icon: Shield, writer: 'You, in your own words', edit: false, add: false },
  { folder: 'decisions/', label: 'Decisions', Icon: CircleCheck, writer: 'The server, from your answers, cards and grants', note: 'Written by the server from your answers, cards and grants. Read-only.', edit: false, add: false },
  { folder: 'lessons/', label: 'Lessons', Icon: RotateCcw, writer: 'The server starts them; your Assistant completes them; you can edit', edit: true, add: false },
  { folder: 'procedures/', label: 'Procedures', Icon: ListTodo, writer: 'Your Assistant writes them; you can edit', edit: true, add: true },
  { folder: 'context/', label: 'Context', Icon: BookMarked, writer: 'Your Assistant writes them; you can edit', edit: true, add: true },
  { folder: 'promises/', label: 'Promises', Icon: Hourglass, writer: 'Your Assistant writes them; the server closes them', edit: true, add: false },
  { folder: 'private/', label: 'Private', Icon: EyeOff, writer: 'You or your Assistant, in your own conversation', edit: true, add: true },
]

export const quarantinedKey = ':quarantined'
export const reviewKey = ':review'

/** Every folder in its fixed order with its active count. */
export function memoryFolders(list: MemoryListResult | null): Folder[] {
  const counts = new Map((list?.folders ?? []).map((f) => [`${f.folder}/`, f]))
  return fixed.map((f) => ({ ...f, count: counts.get(f.folder)?.active ?? 0 }))
}

const dayMs = 24 * 60 * 60 * 1000
/** As the server counts Keep or remove: active entries neither used nor kept for 60 days. */
const reviewDays = 60
/** A rule's words leave on Rules and a decision is read-only, so neither is offered to keep or remove. */
const kept = new Set<MemoryEntry['kind']>(['rule', 'decision'])

/** Whole days since the entry was last used or kept, else since it was written. */
export const unusedDays = (e: MemoryEntry, now = Date.now()) => Math.floor((now - Date.parse(e.last_used_at ?? e.created_at)) / dayMs)

async function listAll(client: Api, params: MemoryListParams): Promise<MemoryEntry[]> {
  const out: MemoryEntry[] = []
  let page: string | undefined
  do {
    const listed = await client.assistantMemoryList({ ...params, page })
    out.push(...(listed.entries ?? []))
    page = listed.next_page
  } while (page)
  return out
}

/** A list's entries: a folder's without its quarantined ones, every folder's quarantined ones, or the Keep or remove list. */
export async function listEntries(client: Api, key: string, now = Date.now()): Promise<MemoryEntry[]> {
  if (key === quarantinedKey || key === reviewKey) {
    const quarantined = key === quarantinedKey
    const { folders = [] } = await client.assistantMemoryList()
    const lists = await Promise.all(folders
      .filter((f) => (quarantined ? f.quarantined : f.active) > 0)
      .map((f) => listAll(client, { folder: f.folder, state: quarantined ? 'quarantined' : 'active' })))
    const all = lists.flat().sort((a, b) => b.updated_at.localeCompare(a.updated_at))
    if (quarantined) return all
    return all.filter((e) => !kept.has(e.kind) && unusedDays(e, now) >= reviewDays)
  }
  const entries = await listAll(client, { folder: key.slice(0, -1) })
  return entries.filter((e) => e.state !== 'quarantined')
}

/** The folder an address or path names: `procedures/` for `procedures/x.md@2`. */
export function folderOf(entry: string): string {
  return entry.slice(0, entry.indexOf('/') + 1)
}

export const readOnly = (f: Folder) => f.note !== undefined

export function folderName(f: Folder): string {
  return `${f.label}, ${entries(f.count)}${readOnly(f) ? ', read-only' : ''}`
}

function Trailing({ count, lock, opens }: { count: number; lock?: boolean; opens?: boolean }) {
  return (
    <span className="flex items-center gap-1">
      {count}
      {lock && <Lock aria-hidden />}
      {opens && <ChevronRight aria-hidden className="size-3" />}
    </span>
  )
}

type Props = {
  folders: Folder[]
  quarantined: number
  review: number
  selected: string
  onSelect: (key: string) => void
  onRules: () => void
  onTeam: () => void
}

/** Desktop at 1280 and wider: one column of folder rows. */
export function FolderColumn({ folders, quarantined, review, selected, onSelect, onRules, onTeam }: Props) {
  return (
    <nav aria-label="Memory folders" className="flex min-h-0 min-w-0 flex-col gap-px overflow-y-auto border-r border-seam bg-chrome p-2">
      {quarantined > 0 && (
        <ListRow selected={selected === quarantinedKey} leading={<ShieldOff className="!text-state-warning" />} trailing={quarantined} aria-label={`Quarantined, ${entries(quarantined)}`} onClick={() => onSelect(quarantinedKey)}>Quarantined</ListRow>
      )}
      {review > 0 && (
        <ListRow selected={selected === reviewKey} leading={<Archive />} trailing={review} aria-label={`Keep or remove, ${entries(review)}`} onClick={() => onSelect(reviewKey)}>Keep or remove</ListRow>
      )}
      {(quarantined > 0 || review > 0) && <div aria-hidden className="my-1.5 border-t border-seam" />}
      {folders.map((f) => (
        <ListRow
          key={f.folder}
          selected={selected === f.folder}
          leading={<f.Icon />}
          trailing={<Trailing count={f.count} lock={readOnly(f)} opens={f.folder === 'rules/'} />}
          aria-label={folderName(f)}
          onClick={() => (f.folder === 'rules/' ? onRules() : onSelect(f.folder))}
        >
          {f.label}
        </ListRow>
      ))}
      <Button variant="link" className="mt-2 self-start px-2 text-ui-sm" onClick={onTeam}>Open Team memory</Button>
    </nav>
  )
}

/** From 768 to 1279: the folders as one row of pills above the panes. */
export function FolderStrip({ folders, quarantined, review, selected, onSelect, onRules, onTeam }: Props) {
  return (
    <FadeStrip className="flex items-center gap-2 border-b border-seam p-2">
      <RadioPills aria-label="Memory folders" className="max-w-none flex-nowrap" value={selected} onValueChange={(key) => (key === 'rules/' ? onRules() : onSelect(key))}>
        {quarantined > 0 && <RadioPillsItem value={quarantinedKey}><ShieldOff className="text-state-warning" />Quarantined<span className="text-muted tabular-nums">{quarantined}</span></RadioPillsItem>}
        {review > 0 && <RadioPillsItem value={reviewKey}><Archive />Keep or remove<span className="text-muted tabular-nums">{review}</span></RadioPillsItem>}
        {folders.map((f) => (
          <RadioPillsItem key={f.folder} value={f.folder} aria-label={folderName(f)}>
            <f.Icon />{f.label}<span className="text-muted tabular-nums">{f.count}</span>{readOnly(f) && <Lock aria-hidden />}
          </RadioPillsItem>
        ))}
      </RadioPills>
      <Button variant="link" className="shrink-0 text-ui-sm" onClick={onTeam}>Open Team memory</Button>
    </FadeStrip>
  )
}

function PhoneRow({ name, onOpen, children }: { name: string; onOpen: () => void; children: ReactNode }) {
  return (
    <InsetListItem onOpen={onOpen} className="min-h-11 py-0">
      <span aria-hidden className="flex min-w-0 flex-1 items-center gap-3">{children}</span>
      <span className="sr-only">{name}</span>
      <ChevronRight aria-hidden className="size-4 text-muted" />
    </InsetListItem>
  )
}

const entries = (n: number) => `${n} ${n === 1 ? 'entry' : 'entries'}`

/** A phone: Quarantined and Keep or remove in the warning tone, then every folder as a 44 px row. */
export function PhoneFolderList({ folders, quarantined, review, onSelect, onRules, onTeam }: Omit<Props, 'selected'>) {
  return (
    <div className="flex flex-col gap-3">
      {(quarantined > 0 || review > 0) && (
        <InsetList className="border-state-warning/(--tone-ring) bg-state-warning/(--tone-wash)">
          {quarantined > 0 && (
            <PhoneRow name={`Quarantined, ${entries(quarantined)}`} onOpen={() => onSelect(quarantinedKey)}>
              <ShieldOff className="size-4 shrink-0 text-state-warning" />
              <span className="min-w-0 flex-1 text-ui text-text">Quarantined <span className="text-muted tabular-nums">{quarantined}</span></span>
            </PhoneRow>
          )}
          {review > 0 && (
            <PhoneRow name={`Keep or remove, ${entries(review)}`} onOpen={() => onSelect(reviewKey)}>
              <Archive className="size-4 shrink-0 text-muted" />
              <span className="min-w-0 flex-1 text-ui text-text">Keep or remove <span className="text-muted tabular-nums">{review}</span></span>
            </PhoneRow>
          )}
        </InsetList>
      )}
      <InsetList aria-label="Memory folders">
        {folders.map((f) => (
          <PhoneRow key={f.folder} name={folderName(f)} onOpen={() => (f.folder === 'rules/' ? onRules() : onSelect(f.folder))}>
            <f.Icon className="size-4 shrink-0 text-muted" />
            <span className="min-w-0 flex-1 truncate text-ui text-text">{f.label}</span>
            <span className="flex items-center gap-1 text-ui-sm text-muted tabular-nums">
              {f.count}
              {readOnly(f) && <Lock className="size-3" />}
            </span>
          </PhoneRow>
        ))}
      </InsetList>
      <Button variant="link" className="self-start text-ui-sm coarse:h-11" onClick={onTeam}>Open Team memory</Button>
    </div>
  )
}

