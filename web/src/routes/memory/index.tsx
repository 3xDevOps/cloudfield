import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { toast } from 'sonner'
import { useShallow } from 'zustand/react/shallow'
import { BookMarked, Brain, Network, Plus, ScrollText, X } from '@/components/icons'
import { useConnectionProblem } from '@/components/shell/connection'
import { SidePanel, SidePanelToggle, useSidePanelDocks } from '@/components/shell/side-panel'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Dialog, DialogContent, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { FailureCallout } from '@/components/ui/failure-callout'
import { crumbLook } from '@/components/ui/pane-header'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { ViewHeader } from '@/components/view-header'
import { api, type Api } from '@/lib/api'
import { useIsMobile } from '@/lib/breakpoints'
import { useLayoutGlide } from '@/lib/flip'
import { message } from '@/lib/format'
import { prefersReducedMotion, useDelayed } from '@/lib/hooks'
import { type Motion, play, playEntrance } from '@/lib/motion'
import { allowed } from '@/lib/permissions'
import type { MemoryAddResult, MemoryItem } from '@/lib/types'
import { cn } from '@/lib/utils'
import { agentDisplayNames, useAgentList } from '@/routes/agents/use-agents'
import { KnowledgeView, useKnowledgeOn, WriteRuleButton } from '@/routes/knowledge'
import { Composer } from '@/routes/memory/add-note'
import { BriefSummary, BriefView, pinsUsed, ShapeBrief } from '@/routes/memory/brief'
import { MemoryHistory, partialHistory, useHistory } from '@/routes/memory/history'
import { allNotes, briefMaxBytes, byteLength, capNotice, counts, datedPages, filterKey, listed, narrowed, type Filter, type Grouping } from '@/routes/memory/model'
import { NoteDetail } from '@/routes/memory/note'
import { Column, Controls, EmptyNotes, NoteList, Pager } from '@/routes/memory/notes'
import { NoteRow } from '@/routes/memory/row'
import { useNotes, type Load } from '@/routes/memory/use-notes'
import { undoMs, useRemoval } from '@/routes/memory/use-removal'
import { registerRoute, type RouteProps } from '@/routes/registry'
import { useStore } from '@/store'
import { useCapability, usePageRoute, useSelf } from '@/store/hooks'

const searchDelay = 250
/** Rows that arrive together from elsewhere enter one by one only when this few; more just appear. */
const maxEntrances = 5
const undoToast = 'memory-removed'

const glides = {
  pin: { duration: '--duration-glide', easing: '--ease-glide' },
  remove: { duration: '--duration-130', easing: '--ease-linear' },
  undo: { duration: '--duration-250', easing: '--ease-pop' },
} satisfies Record<string, Motion>

type View = 'notes' | 'map' | 'brief' | 'knowledge'
type Draft = { replaces?: MemoryItem }

/** Older addresses name Overview, List and Timeline, which are Notes now. */
const viewOf = (tab?: string): View => (tab === 'map' || tab === 'brief' || tab === 'knowledge' ? tab : 'notes')

/** The note after this one in the whole list, else the one before it; never its own copy under another file's fold. */
function nearest(list: HTMLElement, id: string, fallback: HTMLElement | null): HTMLElement | null {
  const rows = [...list.querySelectorAll<HTMLElement>('[data-card-open]')]
  const other = (button: HTMLElement) => button.closest<HTMLElement>('[data-glide-key]')?.dataset.glideKey !== id
  const at = rows.findIndex((button) => !other(button))
  if (at < 0) return fallback
  return rows.slice(at + 1).find(other) ?? rows[at - 1] ?? fallback
}

/** How full the brief is, as a 13px ring beside the view's name. */
function Ring({ share }: { share: number }) {
  return (
    <svg aria-hidden viewBox="0 0 16 16" className="size-3.25 -rotate-90">
      <circle cx="8" cy="8" r="6" fill="none" strokeWidth="2.5" className="stroke-seam" />
      <circle cx="8" cy="8" r="6" fill="none" strokeWidth="2.5" pathLength={100} strokeDasharray={`${Math.min(100, share * 100)} 100`} className="stroke-accent" />
    </svg>
  )
}

export function MemoryRoute({ client = api }: RouteProps & { client?: Api }) {
  const navigate = useStore((s) => s.navigate)
  const tab = usePageRoute((route) => route.params.tab)
  const view = viewOf(tab)
  const hydrated = useStore((s) => s.hydrated)
  const activeWorkspace = useStore((s) => s.activeWorkspace)
  const workspaces = useStore(useShallow((s) => Object.values(s.workspaces)))
  const hasPreferences = useCapability().hasMethod('preference.list')
  const problem = useConnectionProblem()
  const mobile = useIsMobile()
  const docked = useSidePanelDocks()
  const { agents } = useAgentList(client)
  const agentNames = useMemo(() => agentDisplayNames(agents), [agents])
  const [picked, setPicked] = useState<string | null>(null)
  // Notes belong to one workspace, so there is no "all" reading.
  const workspaceID = picked && workspaces.some((w) => w.id === picked) ? picked : activeWorkspace || workspaces[0]?.id || ''
  const workspace = workspaces.find((w) => w.id === workspaceID)
  const knowledgeOn = useKnowledgeOn(workspaceID)
  const reach = useStore((s) => s.reachChanges)
  const identity = useStore((s) => s.identityKey)
  const self = useSelf(workspaceID)
  const canWrite = allowed('push', self)
  const selfID = self.id
  const [typed, setTyped] = useState('')
  const [words, setWords] = useState('')
  const [filter, setFilter] = useState<Filter>(allNotes)
  const [grouping, setGrouping] = useState<Grouping>(tab === 'timeline' ? 'newest' : 'kind')
  const [open, setOpen] = useState<string | null>(null)
  const [draft, setDraft] = useState<Draft | null>(null)
  const [writingRule, setWritingRule] = useState(false)
  const [mapItems, setMapItems] = useState<MemoryItem[]>([])
  const [page, setPage] = useState(0)
  const notes = useNotes(client, workspaceID, view === 'notes' ? words : '', view === 'notes' ? filter : allNotes)
  const removal = useRemoval(client, workspaceID, notes.refresh)
  const { load, refresh } = notes
  const dated = view === 'notes' && grouping === 'newest' && !words
  const history = useHistory(client, workspaceID, dated ? notes.all : null, removal.hidden)
  const pages = useMemo(() => datedPages(history.items ?? [], filter), [history.items, filter])
  const at = Math.min(page, Math.max(0, pages.length - 1))

  useLayoutEffect(() => {
    setOpen(null)
    setDraft(null)
  }, [identity])

  const listRef = useRef<HTMLDivElement>(null)
  const addRef = useRef<HTMLButtonElement>(null)
  const searchRef = useRef<HTMLInputElement>(null)
  const opener = useRef<HTMLElement | null>(null)
  const composerOpener = useRef<HTMLElement | null>(null)
  const glideKind = useRef<keyof typeof glides>('pin')
  const capture = useLayoutGlide(listRef, glides[glideKind.current])
  const glide = useCallback((kind: keyof typeof glides) => {
    glideKind.current = kind
    capture()
  }, [capture])

  useEffect(() => {
    const timer = setTimeout(() => setWords(typed.trim()), searchDelay)
    return () => clearTimeout(timer)
  }, [typed])

  useEffect(() => {
    setDraft(null)
    setOpen(null)
    setWritingRule(false)
  }, [workspaceID])

  useEffect(() => setPage(0), [workspaceID, filter, dated])

  // The composer unmounts as it closes, so focus goes back by hand: to what opened it, or to Add note once that is gone.
  const compose = useCallback((next: Draft) => {
    composerOpener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null
    setDraft(next)
  }, [])
  useEffect(() => {
    if (draft || !composerOpener.current) return
    const back = composerOpener.current.isConnected ? composerOpener.current : addRef.current
    composerOpener.current = null
    back?.focus()
  }, [draft])

  const items = useMemo(
    () => (load.kind === 'ready' ? listed(load.items).filter((item) => !removal.hidden.has(item.id)) : []),
    [load, removal.hidden],
  )
  const tally = useMemo(() => (notes.all ? counts(notes.all, removal.hidden) : undefined), [notes.all, removal.hidden])
  const stale = load.kind === 'ready' && (filterKey(load.filter) !== filterKey(filter) || load.words !== words)
  const shownLoad: Load = !dated || load.kind === 'failed'
    ? load
    : history.error
      ? { kind: 'failed', message: history.error }
      : history.items
        ? { kind: 'ready', words: '', filter, items: pages[at] ?? [], newestStart: 0, pinsFull: false, full: false }
        : { kind: 'loading' }
  const skeleton = useDelayed(shownLoad.kind === 'loading' && !notes.waiting)

  // Entrances only for what the viewer did not just read: a new filter or
  // search fades the list in, and a few rows arriving in place enter one by one.
  const shown = useRef<{ key: string; ids: Set<string> } | null>(null)
  const reveal = useRef<{ id: string; flash: boolean } | null>(null)
  // Access checks also run when someone deletes an unrelated session.
  // Preserve the reader's place while the list reloads without cached rows.
  const scroller = useRef<HTMLDivElement>(null)
  const restoreScroll = useRef(0)
  useLayoutEffect(() => {
    restoreScroll.current = scroller.current?.scrollTop ?? 0
  }, [reach])
  useLayoutEffect(() => {
    if (load.kind !== 'ready' || view !== 'notes') return
    const key = [workspaceID, grouping, filterKey(load.filter), load.words].join('\n')
    const before = shown.current
    if (restoreScroll.current && scroller.current) scroller.current.scrollTop = restoreScroll.current
    restoreScroll.current = 0
    shown.current = { key, ids: new Set(items.map((item) => item.id)) }
    // A note added outside this view is not revealed later, when the viewer moves to one that shows it.
    if (before && before.key !== key) reveal.current = null
    const rowOf = (id: string) => listRef.current?.querySelector<HTMLElement>(`[data-glide-key="${id}"]`)
    const target = reveal.current && rowOf(reveal.current.id)
    if (target && reveal.current) {
      target.scrollIntoView({ block: 'nearest' })
      if (reveal.current.flash && !prefersReducedMotion()) {
        // Read here, not through readToken's cache: --selection changes with the theme.
        const selection = getComputedStyle(document.documentElement).getPropertyValue('--selection').trim()
        play(target.querySelector('article') ?? target, [{ backgroundColor: selection }, { backgroundColor: 'transparent' }], { duration: '--duration-1000', easing: '--ease-standard' })
      }
      reveal.current = null
    }
    if (!before || !listRef.current) return
    if (before.key !== key) {
      playEntrance(listRef.current, { motion: { duration: '--duration-220', easing: '--ease-enter', delay: '--duration-100' }, rise: 3 })
      return
    }
    const added = items.filter((item) => !before.ids.has(item.id))
    if (added.length > maxEntrances) return
    added.forEach((item, index) => {
      const row = rowOf(item.id)
      if (row) playEntrance(row, { motion: { duration: '--duration-360', easing: '--ease-enter' }, rise: 4, index })
    })
  }, [load, items, workspaceID, view, grouping])

  const { patch } = notes
  // Stable handlers, so a hover or a keystroke does not re-render every row.
  const togglePin = useCallback(async (item: MemoryItem) => {
    try {
      const { item: next, warnings } = item.pinned_at ? await client.memoryUnpin(workspaceID, item.id) : await client.memoryPin(workspaceID, item.id)
      glide('pin')
      patch(next)
      refresh()
      for (const warning of warnings ?? []) toast.warning(warning)
    } catch (error) {
      toast.error(message(error))
    }
  }, [client, workspaceID, glide, patch, refresh])

  const undo = useCallback(() => {
    glide('undo')
    removal.undo()
  }, [glide, removal])

  // Remove waits out its undo window; the toast goes when it is sent or undone, and a second removal replaces it.
  useEffect(() => {
    if (!removal.pending) {
      toast.dismiss(undoToast)
      return
    }
    toast('Note removed', { id: undoToast, description: removal.pending.title, duration: undoMs, action: { label: 'Undo', onClick: undo } })
  }, [removal.pending, undo])
  // Leaving the page sends a waiting removal at once, so its Undo leaves with the page.
  useEffect(() => () => {
    toast.dismiss(undoToast)
  }, [])

  // A removed row unmounts with its focus, so a keyboard user lands on the next row, else the previous one, else Add note.
  const remove = useCallback((item: MemoryItem) => {
    const next = listRef.current ? nearest(listRef.current, item.id, addRef.current) : addRef.current
    setOpen(null)
    glide('remove')
    removal.remove(item)
    next?.focus()
  }, [glide, removal])

  const showNote = useCallback((id: string) => {
    opener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null
    setOpen(id)
    useStore.getState().setSidePanelOpen(true)
  }, [])
  const openNote = useCallback((item: MemoryItem) => showNote(item.id), [showNote])
  const closeNote = () => {
    setOpen(null)
    const back = opener.current?.isConnected ? opener.current : addRef.current
    back?.focus()
  }
  const row = (item: MemoryItem, showKind: boolean) => (
    <NoteRow item={item} agents={agentNames} canWrite={canWrite} selected={item.id === open} showKind={showKind} onOpen={openNote} onPin={togglePin} />
  )

  const added = (result: MemoryAddResult) => {
    const replaced = draft?.replaces
    const { item } = result
    removal.keep(item.id)
    if (replaced) toast.success('Note replaced', { description: item.title })
    else toast.success(result.duplicate ? 'Already kept' : 'Note added', { description: item.title })
    reveal.current = view === 'notes' ? { id: item.id, flash: Boolean(result.duplicate) } : null
    setDraft(null)
    if (replaced || result.duplicate) showNote(item.id)
    refresh()
  }

  const clearSearch = () => {
    searchRef.current?.focus()
    setTyped('')
    setWords('')
  }

  const ready = Boolean(workspaceID) && load.kind !== 'unsupported' && !notes.waiting
  const knowledge = Boolean(workspace?.knowledge)
  const briefBytes = notes.brief.kind === 'ready' ? byteLength(notes.brief.text) : 0
  const briefName = knowledge ? 'Team brief' : 'Next session'
  const empty = load.kind === 'ready' && !narrowed(load.filter) && !load.words && items.length === 0 && view === 'notes'
  const used = pinsUsed(notes.brief)
  const label = (words: string) => <span className="@max-[44rem]/page:sr-only">{words}</span>

  const views = ready && (
    <RadioPills aria-label="Memory view" value={view} onValueChange={(value) => {
      setOpen(null)
      navigate('memory', value === 'notes' ? {} : { tab: value })
    }}>
      <RadioPillsItem value="notes" aria-label="Notes"><BookMarked aria-hidden />{label('Notes')}{tally?.all && <span aria-hidden className="font-normal text-muted tabular-nums">{tally.all}</span>}</RadioPillsItem>
      <RadioPillsItem value="map" aria-label="Map"><Network aria-hidden />{label('Map')}</RadioPillsItem>
      <RadioPillsItem value="brief" aria-label={briefName}><Ring share={briefBytes / briefMaxBytes} />{label(briefName)}</RadioPillsItem>
      {knowledgeOn && <RadioPillsItem value="knowledge" aria-label="Knowledge"><ScrollText aria-hidden />{label('Knowledge')}</RadioPillsItem>}
    </RadioPills>
  )

  const workspaceSelect = (className: string) => (
    <Select value={workspaceID} onValueChange={setPicked}>
      <SelectTrigger aria-label="Workspace" className={className}>
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        {workspaces.map((w) => <SelectItem key={w.id} value={w.id}>{w.name}</SelectItem>)}
      </SelectContent>
    </Select>
  )
  const workspaceCrumb = workspace && (workspaces.length > 1
    ? { node: workspaceSelect(cn(crumbLook, 'h-7 w-auto gap-1 border-0 bg-transparent shadow-none [&>span]:truncate')) }
    : { label: workspace.name, onClick: () => navigate('board') })

  const actions = workspaceID && (
    <>
      {ready && hasPreferences && (
        <Button variant="ghost" size="sm" hint="Settings > Memory" onClick={() => navigate('settings', { section: 'memory' })}>
          <Brain aria-hidden />
          {label('Assistant memory')}
        </Button>
      )}
      {ready && view === 'knowledge'
        ? knowledgeOn && <WriteRuleButton workspaceID={workspaceID} onClick={() => setWritingRule(true)} />
        : canWrite && ready && (
          <Button ref={addRef} size="sm" onClick={() => compose({})}>
            <Plus aria-hidden />
            Add note
          </Button>
        )}
      {ready && view !== 'knowledge' && <SidePanelToggle />}
    </>
  )

  const detail = open && workspaceID && (
    <NoteDetail
      key={open}
      workspaceID={workspaceID}
      id={open}
      client={client}
      canWrite={canWrite}
      agents={agentNames}
      items={view === 'map' ? mapItems : items}
      used={used}
      focus={docked}
      onOpen={setOpen}
      onChanged={refresh}
      onReplace={(item) => compose({ replaces: item })}
      onRemove={remove}
    />
  )

  const panel = ready && view !== 'knowledge' && (open && detail ? (
    <SidePanel label="Note" tab={<><BookMarked />Note</>} actions={<Button variant="ghost" size="icon-sm" label="Close note" onClick={closeNote}><X /></Button>} onEscape={closeNote}>
      {detail}
    </SidePanel>
  ) : (
    <SidePanel label={briefName} tab={<><ScrollText />{briefName}</>}>
      {view === 'brief'
        ? <ShapeBrief items={items} brief={notes.brief} canWrite={canWrite} onOpen={openNote} onPin={togglePin} />
        : <BriefSummary brief={notes.brief} knowledge={knowledge} hidden={removal.hidden} onOpen={showNote} onShow={() => navigate('memory', { tab: 'brief' })} onRetry={() => void notes.readBrief()} />}
    </SidePanel>
  ))

  return (
    <div className="@container/page flex h-full min-w-0 flex-col">
      <ViewHeader title="Memory" parents={workspaceCrumb ? [workspaceCrumb] : undefined} titleAdornment={views || undefined} actions={actions || undefined} />
      <div ref={scroller} className="min-h-0 flex-1 overflow-y-auto pb-[var(--keyboard-inset,0px)] md:[scrollbar-gutter:stable_both-edges]">
        <Column wide={view === 'map'}>
          {/* A phone drops the crumbs, so the workspace switch moves into the page. */}
          {mobile && workspace && workspaces.length > 1 && workspaceSelect('mb-3 w-auto max-w-full self-start')}
          {notes.waiting && (
            <Callout tone="neutral" role="status">{problem ?? 'Connecting'}. Team memory loads once the server connection is live.</Callout>
          )}
          {hydrated && !workspaceID && <EmptyState framed title="No workspace yet">Team memory belongs to a workspace. Add one to start keeping notes.</EmptyState>}
          {load.kind === 'unsupported' && (
            <Callout tone="neutral" role="status">This server does not keep team memory. Update the server to use it.</Callout>
          )}
          {ready && view === 'notes' && (empty ? <EmptyNotes canWrite={canWrite} onAdd={() => compose({})} /> : (
            <>
              <Controls
                filter={filter}
                onFilter={setFilter}
                grouping={grouping}
                onGrouping={setGrouping}
                counts={words ? undefined : tally}
                typed={typed}
                onTyped={setTyped}
                onClear={clearSearch}
                searchRef={searchRef}
                shown={dated ? pages.reduce((n, list) => n + list.length, 0) : items.length}
                total={tally?.all}
              />
              <NoteList
                load={shownLoad}
                items={dated ? pages[at] ?? [] : items}
                grouping={grouping}
                stale={!dated && stale}
                skeleton={skeleton}
                listRef={listRef}
                notice={dated ? (history.partial ? partialHistory : '') : load.kind === 'ready' ? capNotice(load, load.words) : ''}
                onRetry={!dated ? () => void notes.readList() : load.kind === 'failed' ? refresh : history.retry}
                onReset={() => {
                  setFilter(allNotes)
                  clearSearch()
                }}
                row={row}
              />
              {dated && pages.length > 1 && (
                <Pager pages={pages} at={at} onPage={(next) => {
                  setPage(next)
                  if (scroller.current) scroller.current.scrollTop = 0
                }} />
              )}
            </>
          ))}
          {ready && view === 'map' && (load.kind === 'failed' ? <FailureCallout error={load.message} onRetry={() => void notes.readList()} /> : (
            <MemoryHistory key={workspaceID} client={client} workspaceID={workspaceID} revision={notes.all} hidden={removal.hidden}
              selected={open} agents={agentNames} onOpen={openNote} onItems={setMapItems} />
          ))}
          {ready && view === 'brief' && (
            <BriefView brief={notes.brief} knowledge={knowledge} canWrite={canWrite} onOpen={showNote}
              pinner={(id) => (items.find((note) => note.id === id)?.pinned_by === selfID ? 'you' : undefined)}
              onUnpin={(id) => {
                const item = items.find((note) => note.id === id)
                if (item) void togglePin(item)
              }}
              onRetry={() => void notes.readBrief()} />
          )}
          {ready && view === 'knowledge' && <KnowledgeView client={client} workspaceID={workspaceID} writing={writingRule} onWriting={setWritingRule} />}
        </Column>
      </div>
      {!docked ? detail && (
        <Dialog open onOpenChange={(next) => !next && setOpen(null)}>
          <DialogContent aria-describedby={undefined} className="gap-0 px-0">
            <DialogHeader className="px-4"><DialogTitle>Note</DialogTitle></DialogHeader>
            {detail}
          </DialogContent>
        </Dialog>
      ) : panel}
      {canWrite && draft && (
        <Composer
          key={draft.replaces?.id ?? 'new'}
          workspaceID={workspaceID}
          client={client}
          replaces={draft.replaces}
          onAdded={added}
          onRefresh={refresh}
          onCancel={() => setDraft(null)}
        />
      )}
    </div>
  )
}

registerRoute('memory', MemoryRoute)
