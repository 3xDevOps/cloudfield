import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { toast } from 'sonner'
import { useShallow } from 'zustand/react/shallow'
import { Plus, Settings } from '@/components/icons'
import { useConnectionProblem } from '@/components/shell/connection'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { EmptyState } from '@/components/ui/empty-state'
import { FailureCallout } from '@/components/ui/failure-callout'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { ViewHeader } from '@/components/view-header'
import { api, type Api } from '@/lib/api'
import { useIsMobile } from '@/lib/breakpoints'
import { useLayoutGlide } from '@/lib/flip'
import { message } from '@/lib/format'
import { prefersReducedMotion, useDelayed } from '@/lib/hooks'
import { type Motion, play, playEntrance } from '@/lib/motion'
import { allowed } from '@/lib/permissions'
import type { MemoryAddResult, MemoryItem, MemoryKind } from '@/lib/types'
import { agentDisplayNames, useAgentList } from '@/routes/agents/use-agents'
import { Composer } from '@/routes/memory/add-note'
import { BriefRegion, BriefToggle } from '@/routes/memory/brief'
import { FooterBand, hintKey, Line, RowHint, UndoBar } from '@/routes/memory/footer'
import { ContextPanel } from '@/routes/memory/context-panel'
import { NoteList } from '@/routes/memory/list'
import { MemoryHistory } from '@/routes/memory/history'
import { capNotice, listed, tabCounts, type Filter } from '@/routes/memory/model'
import { NoteDialog } from '@/routes/memory/note'
import { NoteRow } from '@/routes/memory/row'
import { Overview } from '@/routes/memory/overview'
import { ShowBar } from '@/routes/memory/toolbar'
import { useNotes } from '@/routes/memory/use-notes'
import { useRemoval } from '@/routes/memory/use-removal'
import { registerRoute, type RouteProps } from '@/routes/registry'
import { useStore } from '@/store'
import { useCapability, useHeaderPrimary, useSelf } from '@/store/hooks'

const searchDelay = 250
const noticeMs = 4000
/** Rows that arrive together from elsewhere enter one by one only when this few; more just appear. */
const maxEntrances = 5

const glides = {
  pin: { duration: '--duration-glide', easing: '--ease-glide' },
  remove: { duration: '--duration-130', easing: '--ease-linear' },
  undo: { duration: '--duration-250', easing: '--ease-pop' },
} satisfies Record<string, Motion>

type Draft = { replaces?: MemoryItem; reopen: boolean }

const nearest = (row: Element, fallback: HTMLElement | null) =>
  (row.nextElementSibling ?? row.previousElementSibling)?.querySelector<HTMLElement>('[data-card-open]') ?? fallback

export function MemoryRoute({ client = api }: RouteProps & { client?: Api }) {
  const navigate = useStore((s) => s.navigate)
  const tab = useStore((s) => s.route.params.tab)
  const view = tab === 'list' || tab === 'map' || tab === 'timeline' ? tab : 'overview'
  const [initialKind, setInitialKind] = useState<MemoryKind>()
  const hydrated = useStore((s) => s.hydrated)
  const activeWorkspace = useStore((s) => s.activeWorkspace)
  const workspaces = useStore(useShallow((s) => Object.values(s.workspaces)))
  const hasPreferences = useCapability().hasMethod('preference.list')
  const problem = useConnectionProblem()
  const mobile = useIsMobile()
  const { agents } = useAgentList(client)
  const agentNames = useMemo(() => agentDisplayNames(agents), [agents])
  const [picked, setPicked] = useState<string | null>(null)
  // Notes belong to one workspace, so there is no "all" reading.
  const workspaceID = picked && workspaces.some((w) => w.id === picked) ? picked : activeWorkspace || workspaces[0]?.id || ''
  const reach = useStore((s) => s.reachChanges)
  const identity = useStore((s) => s.identityKey)
  const canWrite = allowed('push', useSelf(workspaceID))
  const [typed, setTyped] = useState('')
  const [words, setWords] = useState('')
  const [filter, setFilter] = useState<Filter>('all')
  const [open, setOpen] = useState<string | null>(null)
  const [draft, setDraft] = useState<Draft | null>(null)
  const [edited, setEdited] = useState(false)
  const [briefOpen, setBriefOpen] = useState(false)
  const [lookID, setLookID] = useState<string | null>(null)
  const [notice, setNotice] = useState('')
  const notes = useNotes(client, workspaceID, view === 'list' ? words : '', view === 'list' ? filter : 'all')
  const removal = useRemoval(client, workspaceID, notes.refresh)
  const { load, refresh } = notes

  useLayoutEffect(() => {
    setOpen(null)
    setDraft(null)
    setNotice('')
  }, [identity])

  const listRef = useRef<HTMLDivElement>(null)
  const addRef = useRef<HTMLButtonElement>(null)
  const searchRef = useRef<HTMLInputElement>(null)
  const noteRef = useRef<HTMLTextAreaElement>(null)
  const refocusAdd = useRef(false)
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
    if (!notice) return
    const timer = setTimeout(() => setNotice(''), noticeMs)
    return () => clearTimeout(timer)
  }, [notice])

  useEffect(() => {
    setDraft(null)
    setOpen(null)
    setLookID(null)
    setInitialKind(undefined)
  }, [workspaceID])

  useEffect(() => {
    if (draft || !refocusAdd.current) return
    refocusAdd.current = false
    addRef.current?.focus()
  }, [draft])

  const items = useMemo(
    () => (load.kind === 'ready' ? listed(load.items).filter((item) => !removal.hidden.has(item.id)) : []),
    [load, removal.hidden],
  )
  const counts = useMemo(() => (notes.all ? tabCounts(notes.all, removal.hidden) : {}), [notes.all, removal.hidden])
  const stale = load.kind === 'ready' && (load.filter !== filter || load.words !== words)
  const skeleton = useDelayed(load.kind === 'loading' && !notes.waiting)

  // Entrances only for what the viewer did not just read: a new filter or
  // search fades the list in, and a few rows arriving in place enter one by one.
  const shown = useRef<{ key: string; ids: Set<string> } | null>(null)
  const reveal = useRef<{ id: string; flash: boolean } | null>(null)
  // Access checks also run when someone deletes an unrelated session.
  // Preserve the reader's place while the list reloads without cached rows.
  const restoreScroll = useRef(0)
  useLayoutEffect(() => {
    restoreScroll.current = listRef.current?.scrollTop ?? 0
  }, [reach])
  useLayoutEffect(() => {
    if (load.kind !== 'ready') return
    const key = [workspaceID, view, load.filter, load.words].join('\n')
    const before = shown.current
    if (restoreScroll.current && listRef.current && view === 'list') listRef.current.scrollTop = restoreScroll.current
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
      listRef.current.scrollTop = 0
      playEntrance(listRef.current, { motion: { duration: '--duration-220', easing: '--ease-enter', delay: '--duration-100' }, rise: 3 })
      return
    }
    const added = items.filter((item) => !before.ids.has(item.id))
    if (added.length > maxEntrances) return
    added.forEach((item, index) => {
      const row = rowOf(item.id)
      if (row) playEntrance(row, { motion: { duration: '--duration-360', easing: '--ease-enter' }, rise: 4, index })
    })
  }, [load, items, workspaceID, view])

  const { patch } = notes
  const startRemoval = removal.remove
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

  const hide = useCallback((item: MemoryItem) => {
    glide('remove')
    startRemoval(item)
  }, [glide, startRemoval])

  // A removed row unmounts with its focus, so a keyboard user lands on the next row, else the previous one, else Add note.
  const listItem = useCallback((id: string) => listRef.current?.querySelector(`[data-glide-key="${id}"]`)?.closest('li'), [])

  const remove = useCallback((item: MemoryItem) => {
    const row = listItem(item.id)
    const next = row?.contains(document.activeElement) ? nearest(row, addRef.current ?? noteRef.current) : null
    hide(item)
    next?.focus()
  }, [hide, listItem])

  const draftHeld = useRef(false)
  draftHeld.current = Boolean(draft) && edited
  // Swapping the open composer would throw away what the viewer typed.
  const keepDraft = useCallback(() => {
    if (draftHeld.current) toast('Finish or cancel the note you are writing first.')
    return draftHeld.current
  }, [])

  const openNote = useCallback((item: MemoryItem) => setOpen(item.id), [])
  const lookAt = useCallback((item: MemoryItem | null) => setLookID(item?.id ?? null), [])
  const replace = useCallback((item: MemoryItem) => {
    if (!keepDraft()) setDraft({ replaces: item, reopen: false })
  }, [keepDraft])
  const row = (item: MemoryItem) => (
    <NoteRow
      item={item}
      agents={agentNames}
      canWrite={canWrite}
      onOpen={openNote}
      onLook={lookAt}
      onPin={togglePin}
      onReplace={replace}
      onRemove={remove}
    />
  )

  // Where focus goes once the detail closes: undefined restores the row that opened it, null leaves it in place.
  const afterDialog = useRef<HTMLElement | null | undefined>(undefined)

  const undo = () => {
    glide('undo')
    removal.undo()
  }

  const closeDraft = useCallback(() => {
    refocusAdd.current = true
    setDraft(null)
  }, [])

  const added = (result: MemoryAddResult) => {
    const old = draft?.replaces?.id
    const id = result.item.id
    removal.keep(id)
    setNotice(old
      ? `Replaced ${old} with ${id}${result.duplicate ? ', which already held this text' : ''}`
      : result.duplicate ? `Already kept as ${id}` : `Added ${id}`)
    reveal.current = view === 'list' ? { id, flash: Boolean(result.duplicate) } : null
    if (draft?.reopen || (view !== 'list' && result.duplicate)) {
      setDraft(null)
      setOpen(id)
    } else {
      closeDraft()
    }
    refresh()
  }

  const clearSearch = () => {
    const target = searchRef.current ?? noteRef.current
    target?.focus()
    setTyped('')
    setWords('')
  }

  const look = lookID ? items.find((item) => item.id === lookID) : undefined
  const footer = (() => {
    if (removal.pending) return { key: `undo\n${removal.pending.id}`, node: <UndoBar item={removal.pending} onUndo={undo} /> }
    if (notice) return { key: `notice\n${notice}`, node: <Line>{notice}</Line> }
    if (view !== 'list') return { key: '', node: null }
    if (look) return { key: `look\n${hintKey(look)}`, node: <RowHint item={look} /> }
    if (load.kind !== 'ready' || items.length === 0) return { key: '', node: null }
    const text = capNotice(load, load.words)
      || (load.words
        ? `${items.length} ${items.length === 1 ? 'match' : 'matches'} for “${load.words}”`
        : `${items.length} ${items.length === 1 ? 'note' : 'notes'} · ${items.filter((item) => item.pinned_at).length} pinned`)
    return { key: text, node: <Line>{text}</Line> }
  })()

  const ready = Boolean(workspaceID) && load.kind !== 'unsupported' && !notes.waiting
  const knowledge = Boolean(workspaces.find((w) => w.id === workspaceID)?.knowledge)
  useHeaderPrimary(ready && canWrite)
  const addButton = canWrite && !draft && (
    <Button ref={addRef} onClick={() => setDraft({ reopen: false })}>
      <Plus aria-hidden />
      Add note
    </Button>
  )
  const toggleBrief = () => {
    if (!briefOpen) void notes.readBrief()
    setBriefOpen(!briefOpen)
  }
  const controls = workspaceID && (
    <>
      {workspaces.length > 1 && (
        <Select value={workspaceID} onValueChange={setPicked}>
          <SelectTrigger aria-label="Workspace" className="w-36 max-w-full">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {workspaces.map((w) => <SelectItem key={w.id} value={w.id}>{w.name}</SelectItem>)}
          </SelectContent>
        </Select>
      )}
      {ready && hasPreferences && (
        <Button variant="ghost" size="sm" hint="Settings → Memory" onClick={() => useStore.getState().navigate('settings', { section: 'memory' })}>
          <Settings aria-hidden />
          <span className="sm:max-lg:sr-only">Private preferences</span>
        </Button>
      )}
      {load.kind !== 'unsupported' && view !== 'overview' && <BriefToggle brief={notes.brief} open={briefOpen} onToggle={toggleBrief} />}
    </>
  )

  return (
    <div className="flex h-full min-w-0 flex-col">
      <ViewHeader title="Memory" actions={(!mobile && controls) || undefined} />
      <div className="flex min-h-0 flex-1 flex-col pb-[var(--keyboard-inset,0px)] sm:px-6 sm:py-4">
        <div className="mx-auto flex min-h-0 w-full max-w-6xl flex-1 flex-col overflow-hidden bg-canvas sm:rounded-panel sm:border sm:border-seam">
          {mobile && controls && (
            <div role="toolbar" aria-label="Memory actions" className="flex shrink-0 flex-wrap items-center justify-between gap-x-2 border-b border-seam px-3 py-1">{controls}</div>
          )}
          {notes.waiting && (
            <Callout tone="neutral" role="status" className="m-4">{problem ?? 'Connecting'}. Team memory loads once the server connection is live.</Callout>
          )}
          {hydrated && !workspaceID && <EmptyState title="No workspace yet.">Team memory belongs to a workspace. Add one to start keeping notes.</EmptyState>}
          {load.kind === 'unsupported' && (
            <Callout tone="neutral" role="status" className="m-4">This server does not keep team memory. Update the server to use it.</Callout>
          )}
          {ready && (
            <Tabs value={view} className="@container/explorer flex min-h-0 flex-1 flex-col" onValueChange={(value) => {
              setInitialKind(undefined)
              navigate('memory', value === 'overview' ? {} : { tab: value })
            }}>
              <div className="flex shrink-0 flex-wrap items-center justify-between gap-x-2 border-b border-seam px-3 py-1 sm:px-4">
                <TabsList aria-label="Memory view" className="h-10">
                  <TabsTrigger value="overview">Overview</TabsTrigger>
                  <TabsTrigger value="map">Map</TabsTrigger>
                  <TabsTrigger value="timeline">Timeline</TabsTrigger>
                  <TabsTrigger value="list">List</TabsTrigger>
                </TabsList>
                {view !== 'list' && addButton}
              </div>
              <BriefRegion brief={notes.brief} knowledge={knowledge} open={briefOpen} onRetry={() => void notes.readBrief()} />
              {canWrite && draft ? (
                <Composer
                  key={draft.replaces?.id ?? 'new'}
                  workspaceID={workspaceID}
                  client={client}
                  replaces={draft.replaces}
                  onAdded={added}
                  onRefresh={refresh}
                  onCancel={closeDraft}
                  noteRef={noteRef}
                  onChange={setEdited}
                />
              ) : view === 'list' && (
                <ShowBar
                  filter={filter}
                  onFilter={setFilter}
                  counts={words ? undefined : counts}
                  typed={typed}
                  onTyped={setTyped}
                  onClear={clearSearch}
                  searchRef={searchRef}
                >
                  {addButton}
                </ShowBar>
              )}
              <TabsContent key={view} value={view} className="flex min-w-0 flex-1 flex-col">
                {view === 'list' ? (
                  <NoteList
                    load={load}
                    items={items}
                    stale={stale}
                    skeleton={skeleton}
                    listRef={listRef}
                    onRetry={() => void notes.readList()}
                    onReset={() => {
                      setFilter('all')
                      clearSearch()
                    }}
                    row={row}
                  />
                ) : (
                  <div ref={listRef} key={workspaceID} className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-3 pb-4 sm:px-4">
                    {load.kind === 'failed' ? <FailureCallout error={load.message} onRetry={() => void notes.readList()} />
                      : view === 'overview' ? (
                        <div className="pt-4">
                          {load.kind === 'ready' && load.filter === 'all' && !load.words ? (
                            <Overview items={items} recent={load.items.slice(load.newestStart).filter((item) => !removal.hidden.has(item.id))} row={row} onMap={(kind) => {
                              setInitialKind(kind)
                              navigate('memory', { tab: 'map' })
                            }} onList={() => navigate('memory', { tab: 'list' })}>
                              <ContextPanel brief={notes.brief} knowledge={knowledge} hidden={removal.hidden} open={briefOpen}
                                onOpen={setOpen} onPreview={toggleBrief} onRetry={() => void notes.readBrief()} />
                            </Overview>
                          ) : <p role="status" className="text-muted">Reading notes…</p>}
                        </div>
                      ) : (
                        <MemoryHistory client={client} workspaceID={workspaceID} revision={notes.all} hidden={removal.hidden}
                          view={view} agents={agentNames} initialKind={initialKind} onOpen={openNote} />
                      )}
                  </div>
                )}
              </TabsContent>
              <FooterBand swapKey={footer.key}>{footer.node}</FooterBand>
            </Tabs>
          )}
        </div>
      </div>
      {open && workspaceID && (
        <NoteDialog
          workspaceID={workspaceID}
          id={open}
          client={client}
          canWrite={canWrite}
          agents={agentNames}
          onOpen={setOpen}
          onChanged={refresh}
          onReplace={(item) => {
            if (keepDraft()) return
            afterDialog.current = null
            setOpen(null)
            setDraft({ replaces: item, reopen: true })
          }}
          onRemove={(item) => {
            const row = listItem(item.id)
            if (row) afterDialog.current = nearest(row, addRef.current ?? noteRef.current)
            setOpen(null)
            hide(item)
          }}
          onClose={() => setOpen(null)}
          onCloseAutoFocus={(event) => {
            if (afterDialog.current === undefined) return
            event.preventDefault()
            afterDialog.current?.focus()
            afterDialog.current = undefined
          }}
        />
      )}
    </div>
  )
}

registerRoute('memory', MemoryRoute)
