import { useId } from 'react'
import { Lock, Plus } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { RelativeTime } from '@/components/ui/relative-time'
import { SectionLabel } from '@/components/ui/section-label'
import type { MemoryEntry } from '@/lib/memory-types'
import { cn } from '@/lib/utils'
import { memoryDate } from '@/routes/settings/memory-caption'
import { type Folder, readOnly } from '@/routes/settings/memory-folders'

const weekMs = 7 * 24 * 60 * 60 * 1000

/** The file name without its folder and `.md`. */
export const nameOf = (path: string) => path.replace(/^.*\//, '').replace(/\.md$/, '')

/** The body's first line of text, without Markdown marks. */
export function firstLine(body: string): string {
  return body.split('\n').map((line) => line.replace(/^#+\s*|^[-*]\s+|^\d+\.\s+/, '').replace(/[*`_]/g, '').trim()).find(Boolean) ?? ''
}

/** At most two, in this order. */
export function entryBadges(e: MemoryEntry): string[] {
  return [
    e.share === 'shareable' && 'Shareable',
    e.share === 'private' && 'Private',
    e.written_by === 'assistant' && !e.confirmed && e.state === 'active' && 'Inferred',
    e.state === 'superseded' && 'Superseded',
    e.state === 'retired' && 'Retired',
    e.state === 'quarantined' && 'Quarantined',
  ].filter((b): b is string => typeof b === 'string').slice(0, 2)
}

export function EntryDate({ at, now = new Date() }: { at: string; now?: Date }) {
  if (now.getTime() - Date.parse(at) < weekMs) return <RelativeTime at={at} className="shrink-0 text-ui-sm text-muted tabular-nums" />
  return <span className="shrink-0 text-ui-sm text-muted tabular-nums">{memoryDate(at, now, false)}</span>
}

function EntryRow({ entry, selected, phone, onOpen }: { entry: MemoryEntry; selected: boolean; phone?: boolean; onOpen: () => void }) {
  const badges = entryBadges(entry)
  const second = firstLine(entry.body)
  return (
    <InsetListItem onOpen={onOpen} data-entry={entry.id} aria-current={selected || undefined} className={cn('flex-col items-stretch gap-0.5 py-2 coarse:min-h-15', phone && 'px-4', selected && 'bg-selection')}>
      <span aria-hidden className="flex min-w-0 items-baseline gap-2">
        <span className="min-w-0 flex-1 truncate font-code text-ui text-text">{nameOf(entry.path)}</span>
        <EntryDate at={entry.updated_at} />
      </span>
      <span aria-hidden className="flex min-w-0 items-center gap-1.5">
        <span className={cn('min-w-0 flex-1 truncate text-ui-sm', selected ? 'text-text' : 'text-muted')}>{second}</span>
        {badges.map((b) => <Badge key={b} tone={b === 'Quarantined' ? 'warning' : 'neutral'}>{b}</Badge>)}
      </span>
      <span className="sr-only">{[nameOf(entry.path), memoryDate(entry.updated_at, new Date(), false), ...badges].join(', ')}</span>
    </InsetListItem>
  )
}

/** The folder's header: name and count, who writes it or its read-only note, and New entry where a person may add. */
export function FolderHeader({ folder, phone, onNew }: { folder: Folder; phone?: boolean; onNew?: () => void }) {
  const add = folder.add && onNew && <Button size="sm" variant="secondary" onClick={onNew}><Plus />New entry</Button>
  return (
    <div className={cn('flex flex-col gap-1 pt-3 pb-2', phone ? 'px-4' : 'px-3')}>
      {phone
        ? add && <span className="self-start">{add}</span>
        : (
          <div className="flex min-h-7 items-center justify-between gap-2">
            <SectionLabel as="h3" tabIndex={-1} data-list-heading className="outline-none">{folder.label} <span className="tabular-nums">{folder.count}</span></SectionLabel>
            {add}
          </div>
        )}
      {readOnly(folder) ? (
        <p className="flex items-start gap-1 text-ui-sm text-muted">
          <span className="flex h-lh shrink-0 items-center"><Lock aria-hidden className="size-3 shrink-0" /></span>
          <span>{folder.note}</span>
        </p>
      ) : (
        <p className="text-ui-sm text-muted">{folder.writer}</p>
      )}
    </div>
  )
}

/** The entries of one folder, newest change first; superseded and retired ones under Show N older. */
export function EntryList({ folder, entries, selected, phone, onOpen }: { folder: Folder; entries: MemoryEntry[]; selected?: string; phone?: boolean; onOpen: (e: MemoryEntry) => void }) {
  const listID = useId()
  const current = entries.filter((e) => e.state === 'active')
  const older = entries.filter((e) => e.state === 'superseded' || e.state === 'retired')
  if (entries.length === 0) {
    return <p className={cn('py-2 text-ui text-muted', phone ? 'px-4' : 'px-3')}>{`No ${folder.label.toLowerCase()} yet.`}</p>
  }
  return (
    <>
      {current.length > 0 && (
        <InsetList id={listID} aria-label={folder.label} className="rounded-none border-x-0 border-b-0">
          {current.map((e) => <EntryRow key={e.id} entry={e} selected={e.id === selected} phone={phone} onOpen={() => onOpen(e)} />)}
        </InsetList>
      )}
      {older.length > 0 && (
        <Collapsible defaultOpen={older.some((e) => e.id === selected)} className={cn('border-t border-seam py-1', phone ? 'px-4' : 'px-2')}>
          <CollapsibleTrigger className="text-muted">{`Show ${older.length} older`}</CollapsibleTrigger>
          <CollapsibleContent>
            <InsetList aria-label={`${folder.label}, older`} className={cn('rounded-none border-x-0 border-b-0', phone ? '-mx-4' : '-mx-2')}>
              {older.map((e) => <EntryRow key={e.id} entry={e} selected={e.id === selected} phone={phone} onOpen={() => onOpen(e)} />)}
            </InsetList>
          </CollapsibleContent>
        </Collapsible>
      )}
    </>
  )
}
