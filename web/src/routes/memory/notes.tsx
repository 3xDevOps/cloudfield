import { useState, type ReactNode, type Ref, type RefObject } from 'react'
import { ChevronDown, Group, ListFilter, Plus, X } from '@/components/icons'
import { CopyableCommand } from '@/components/copyable-command'
import { Button } from '@/components/ui/button'
import { Collapsible, CollapsibleContent, CollapsibleTrigger, HowItWorks } from '@/components/ui/collapsible'
import { EmptyState } from '@/components/ui/empty-state'
import { FailureCallout } from '@/components/ui/failure-callout'
import { SearchField } from '@/components/ui/input'
import { Menu, MenuContent, MenuLabel, MenuRadioGroup, MenuRadioItem, MenuSeparator, MenuTrigger } from '@/components/ui/menu'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import type { MemoryItem, MemoryKind, MemorySource } from '@/lib/types'
import { cn } from '@/lib/utils'
import {
  dayTitle, groups, kindLabel, kinds, narrowed, pageSize, sourceGroups, sources,
  type Filter, type Grouping, type Show,
} from '@/routes/memory/model'
import { kindIcons } from '@/routes/memory/row'
import type { Load } from '@/routes/memory/use-notes'
import { useCommandName } from '@/store/hooks'

const shows: { value: Show; label: string }[] = [
  { value: 'all', label: 'All' },
  { value: 'pinned', label: 'Pinned' },
  { value: 'superseded', label: 'Superseded' },
]

const groupings: { value: Grouping; label: string }[] = [
  { value: 'kind', label: 'Kind' },
  { value: 'file', label: 'File' },
  { value: 'newest', label: 'Newest first' },
]

/** The column every view of Memory sits in, under the page title. */
export function Column({ wide = false, className, children }: { wide?: boolean; className?: string; children: ReactNode }) {
  return (
    <div className={cn('mx-auto flex w-full min-w-0 flex-col px-4 pt-4 pb-8 md:px-6 md:pt-12', !wide && 'max-w-260', className)}>
      <p aria-hidden className="mb-4 text-page-title text-text max-md:hidden">Memory</p>
      {children}
    </div>
  )
}

/** Search first, then Show, Filter with its chips and Group, then the count while narrowed. */
export function Controls({ filter, onFilter, grouping, onGrouping, counts, typed, onTyped, onClear, searchRef, shown, total }: {
  filter: Filter
  onFilter: (filter: Filter) => void
  grouping: Grouping
  onGrouping: (grouping: Grouping) => void
  /** From the unfiltered list; absent while searching, since they describe the workspace. */
  counts?: Record<string, string>
  typed: string
  onTyped: (typed: string) => void
  onClear: () => void
  searchRef: RefObject<HTMLInputElement | null>
  shown: number
  total?: string
}) {
  const chip = (label: string, name: string, clear: () => void) => (
    <span className="inline-flex h-7 shrink-0 items-center gap-1 rounded-chip bg-soft pl-2 text-ui-sm text-text">
      {label}
      <Button variant="ghost" size="icon-sm" label={`Remove ${name}`} className="size-4 rounded-chip" onClick={clear}><X className="size-3" /></Button>
    </span>
  )
  return (
    // A phone gives the search a line of its own; elsewhere Filter and Group drop their words before anything wraps.
    <div role="toolbar" aria-label="Notes controls" className="@container flex min-w-0 items-center gap-2 max-md:flex-col max-md:items-stretch">
      <SearchField
        ref={searchRef}
        aria-label="Search notes"
        placeholder="Search notes"
        className="w-56 min-w-36 shrink-[100] max-md:w-full"
        value={typed}
        onChange={(e) => onTyped(e.target.value)}
        onKeyDown={(e) => {
          if (e.key !== 'Escape' || !typed || e.nativeEvent.isComposing) return
          e.preventDefault()
          e.stopPropagation()
          onClear()
        }}
      >
        {typed && (
          <Button variant="ghost" size="icon-sm" label="Clear search" className="absolute right-0.5" onClick={onClear}>
            <X />
          </Button>
        )}
      </SearchField>
      <div className="flex min-w-0 flex-auto items-center gap-2">
      <RadioPills aria-label="Show" value={filter.show} onValueChange={(show) => onFilter({ ...filter, show: show as Show })} className="min-w-0">
        {shows.map(({ value, label }) => (
          <RadioPillsItem key={value} value={value}>
            {label}
            {counts?.[value] && <> <span className="font-normal text-muted tabular-nums">{counts[value]}</span></>}
          </RadioPillsItem>
        ))}
      </RadioPills>
      <Menu>
        <MenuTrigger asChild>
          <Button variant="ghost" size="sm" fold="@max-[40rem]:sr-only"><ListFilter />Filter</Button>
        </MenuTrigger>
        <MenuContent align="start">
          <MenuLabel>Kind</MenuLabel>
          <MenuRadioGroup value={filter.kind ?? ''} onValueChange={(kind) => onFilter({ ...filter, kind: (kind || undefined) as MemoryKind | undefined })}>
            <MenuRadioItem value="">Any kind</MenuRadioItem>
            {kinds.map((kind) => {
              const Icon = kindIcons[kind]
              return (
                <MenuRadioItem key={kind} value={kind} icon={<Icon />}>
                  {kindLabel[kind]}
                  {counts?.[`kind:${kind}`] && <> <span className="ml-auto pl-3 text-ui-sm text-muted tabular-nums">{counts[`kind:${kind}`]}</span></>}
                </MenuRadioItem>
              )
            })}
          </MenuRadioGroup>
          <MenuSeparator />
          <MenuLabel>Where it came from</MenuLabel>
          <MenuRadioGroup value={filter.source ?? ''} onValueChange={(source) => onFilter({ ...filter, source: (source || undefined) as MemorySource | undefined })}>
            <MenuRadioItem value="">Anywhere</MenuRadioItem>
            {sources.map((source) => (
              <MenuRadioItem key={source} value={source}>
                {sourceGroups[source]}
                {counts?.[`source:${source}`] && <> <span className="ml-auto pl-3 text-ui-sm text-muted tabular-nums">{counts[`source:${source}`]}</span></>}
              </MenuRadioItem>
            ))}
          </MenuRadioGroup>
        </MenuContent>
      </Menu>
      {(filter.kind || filter.source) && (
        <div data-flow className="flex min-w-0 flex-wrap items-center gap-2">
          {filter.kind && chip(kindLabel[filter.kind], `${kindLabel[filter.kind]} filter`, () => onFilter({ ...filter, kind: undefined }))}
          {filter.source && chip(sourceGroups[filter.source], `${sourceGroups[filter.source]} filter`, () => onFilter({ ...filter, source: undefined }))}
        </div>
      )}
      <Menu>
        <MenuTrigger asChild>
          <Button variant="ghost" size="sm" aria-label={`Group by ${groupings.find((g) => g.value === grouping)!.label}`} fold="@max-[40rem]:sr-only">
            <Group aria-hidden />
            <span className="text-muted @max-[40rem]:sr-only">Group</span>
            {groupings.find((g) => g.value === grouping)!.label}
            <ChevronDown className="size-3" />
          </Button>
        </MenuTrigger>
        <MenuContent align="start">
          <MenuRadioGroup value={grouping} onValueChange={(value) => onGrouping(value as Grouping)}>
            {groupings.map(({ value, label }) => <MenuRadioItem key={value} value={value}>{label}</MenuRadioItem>)}
          </MenuRadioGroup>
        </MenuContent>
      </Menu>
      {/* The All read leaves replaced notes out, so Superseded has no total to count against. */}
      {(typed || narrowed(filter)) && filter.show !== 'superseded' && total && (
        <span className="ml-auto shrink-0 text-ui-sm text-icon-faint tabular-nums">{`${shown} of ${total}`}</span>
      )}
      </div>
    </div>
  )
}

/** A fold of notes: chevron, the group's name, its count and how many lead it pinned. */
function Fold({ title, icon, items, row }: { title: string; icon?: ReactNode; items: MemoryItem[]; row: (item: MemoryItem) => ReactNode }) {
  const [open, setOpen] = useState(true)
  const pinned = items.filter((item) => item.pinned_at).length
  return (
    <Collapsible open={open} onOpenChange={setOpen} asChild>
      <li className="min-w-0">
        <CollapsibleTrigger className="h-7.5 gap-2 px-2.5 coarse:h-11 [&>svg:first-child]:size-3.5 [&>svg:first-child]:text-icon-faint">
          {icon && <span className="flex shrink-0">{icon}</span>}
          <span className="min-w-0 truncate font-medium text-text">{title}</span>
          <span className="shrink-0 text-ui-sm text-muted tabular-nums">{items.length}</span>
          {pinned > 0 && <span className="shrink-0 text-ui-sm text-icon-faint">{`${pinned} pinned`}</span>}
        </CollapsibleTrigger>
        <CollapsibleContent>
          <ul aria-label={title} className="flex min-w-0 flex-col gap-px pb-2 pl-6">
            {items.map((item) => (
              <li key={item.id} className="min-w-0">
                <div data-glide-key={item.id}>{row(item)}</div>
              </li>
            ))}
          </ul>
        </CollapsibleContent>
      </li>
    </Collapsible>
  )
}

/**
 * The notes in folds: by kind, by cited file or by day, or one fold of best
 * matches while searching. Skeleton rows on a slow first read, the failure
 * with Retry, or an empty state. While a new filter or search is read, the
 * old list stays, dimmed.
 */
export function NoteList({ load, items, grouping, stale, skeleton, listRef, notice, onRetry, onReset, row }: {
  load: Load
  items: MemoryItem[]
  grouping: Grouping
  stale: boolean
  skeleton: boolean
  listRef: Ref<HTMLDivElement>
  notice: string
  onRetry: () => void
  onReset: () => void
  row: (item: MemoryItem, showKind: boolean) => ReactNode
}) {
  const searching = load.kind === 'ready' && Boolean(load.words)
  const folds = searching ? [{ key: 'matches', title: 'Best matches', items }] : groups(items, grouping)
  return (
    <div
      ref={listRef}
      aria-busy={stale}
      className={cn('@container/notes flex min-w-0 flex-col gap-1 pt-4 transition-opacity duration-200 motion-reduce:transition-none', stale && 'opacity-muted')}
    >
      {load.kind === 'loading' && skeleton && (
        <div role="status" aria-label="Loading notes" className="flex flex-col gap-1.5 px-2.5 py-1">
          {[60, 45, 52, 38].map((width) => (
            <div key={width} className="flex h-(--row-height) items-center gap-3">
              <Skeleton className="h-2.5 rounded-full" style={{ width: `${width}%` }} />
              <Skeleton className="ml-auto h-2.5 w-6 rounded-full" />
            </div>
          ))}
        </div>
      )}
      {load.kind === 'failed' && <FailureCallout error={load.message} onRetry={onRetry} />}
      {load.kind === 'ready' && items.length === 0 && (load.words || narrowed(load.filter)) && (
        <EmptyState title="No notes match" action={<Button variant="quiet" onClick={onReset}>Clear filters</Button>} className="py-10 [overflow-wrap:anywhere]" />
      )}
      {items.length > 0 && (
        <ul aria-label="Notes" className="flex min-w-0 flex-col gap-1">
          {folds.map((fold) => {
            const Icon = grouping === 'kind' && !searching ? kindIcons[fold.key as MemoryKind] : undefined
            return (
              <Fold key={fold.key} title={fold.title} icon={Icon && <Icon aria-hidden className="size-3.5 shrink-0 text-icon-faint" />} items={fold.items}
                row={(item) => row(item, searching || grouping !== 'kind')} />
            )
          })}
        </ul>
      )}
      {notice && <p role="status" className="px-2.5 pt-2 text-ui-sm text-muted">{notice}</p>}
    </div>
  )
}

/** Newest first's pages: Newer, a jump to any page by its dates and place, Older. */
export function Pager({ pages, at, onPage }: { pages: MemoryItem[][]; at: number; onPage: (page: number) => void }) {
  const range = (page: MemoryItem[], n: number) => {
    const [first, last] = [dayTitle(page[0].created_at), dayTitle(page.at(-1)!.created_at)]
    return `${first === last ? first : `${first} - ${last}`} (${n * pageSize + 1}-${n * pageSize + page.length})`
  }
  return (
    <nav aria-label="Pages" className="flex min-w-0 items-center gap-2 pt-3">
      <Button variant="secondary" size="sm" disabled={at === 0} onClick={() => onPage(at - 1)}>Newer</Button>
      <Select value={String(at)} onValueChange={(page) => onPage(Number(page))}>
        <SelectTrigger aria-label="Jump to date" className="w-auto min-w-0"><SelectValue /></SelectTrigger>
        <SelectContent>
          {pages.map((page, n) => <SelectItem key={n} value={String(n)}>{range(page, n)}</SelectItem>)}
        </SelectContent>
      </Select>
      <Button variant="secondary" size="sm" disabled={at === pages.length - 1} onClick={() => onPage(at + 1)}>Older</Button>
    </nav>
  )
}

/** A workspace with no notes yet: what fills it, the one action, how it works and the command. */
export function EmptyNotes({ canWrite, onAdd }: { canWrite: boolean; onAdd: () => void }) {
  const cli = useCommandName()
  return (
    <div className="flex flex-col gap-4 pt-4">
      <EmptyState
        framed
        className="w-full"
        title="No notes yet"
        action={canWrite && <Button variant="secondary" size="sm" onClick={onAdd}><Plus />Add the first note</Button>}
      >
        Decisions, conventions and gotchas for the team. Sessions search every note; pinned titles go into new sessions&apos; briefs.
      </EmptyState>
      <HowItWorks>
        <p>Agents write notes as they work, your answers in Needs you become notes, and you add them here or from a terminal.</p>
        <p>Every session in the workspace can search every note. A pinned note&apos;s title goes into each new session&apos;s brief.</p>
        <CopyableCommand command={`${cli} memory add --kind convention "Use bun in web/; never npm."`} />
      </HowItWorks>
    </div>
  )
}
