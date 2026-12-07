import { type ReactNode, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { toast } from 'sonner'
import { useShallow } from 'zustand/react/shallow'
import { ListFilter } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Checkbox } from '@/components/ui/checkbox'
import { CountBadge } from '@/components/ui/count-badge'
import { Label } from '@/components/ui/label'
import { Menu, MenuCheckboxItem, MenuContent, MenuTrigger } from '@/components/ui/menu'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { SlidingIndicator } from '@/components/ui/sliding-indicator'
import { Switch } from '@/components/ui/switch'
import { errorSentence } from '@/lib/format'
import { coarsePointer, useDelayed, useElementSize, useMediaQuery } from '@/lib/hooks'
import { runLabel, stateLabel, type PresentationState } from '@/lib/status'
import { useAnnouncement } from '@/lib/use-announcement'
import { cn, focusRingInset } from '@/lib/utils'
import { maxSpan, minSpan, presetOf, tickInterval, widerWindow, windowSpan } from '@/routes/board/lanes/axis'
import { laneEdges, mailOf } from '@/routes/board/lanes/edges'
import { trackGutter } from '@/routes/board/lanes/lane-row'
import { LanesView } from '@/routes/board/lanes/lanes'
import { Legend } from '@/routes/board/lanes/legend'
import { buildLanes, coarseMetrics, fineMetrics, reuseLanes, type LanesModel, type RunLane } from '@/routes/board/lanes/model'
import { statusChanges } from '@/routes/board/lanes/segments'
import { useLaneAgents, useLaneHistory } from '@/routes/board/lanes/use-lane-data'
import { useMapRuns, type BoardCard } from '@/routes/board/selectors'
import { useStore } from '@/store'
import { useStateContext } from '@/store/hooks'
import { historyBudgetFor, laneEdgeKinds, laneWindows, type LaneEdgeKind, type LaneWindow } from '@/store/lanes'
import { readFinishedSince, useOlderRuns } from '@/store/run-history'

const phone = '(max-width: 767px)'
const minute = 60_000

const edgeWords: Record<LaneEdgeKind, string> = {
  message: 'Agent messages',
  overlap: 'Overlaps',
}

const announced = new Set<PresentationState>(['needs-you', 'failed', 'interrupted', 'ready', 'completed', 'merged'])
const urgent = new Set<PresentationState>(['needs-you', 'failed', 'interrupted'])
const word = (state: PresentationState) => stateLabel[state]
const canShowAgents = (card: BoardCard) => card.run.acp === true

function useNow(interval: number): number {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    setNow(Date.now())
    const timer = setInterval(() => setNow(Date.now()), interval)
    return () => clearInterval(timer)
  }, [interval])
  return now
}

function WindowControl({ value, custom, onChange }: { value: LaneWindow; custom: boolean; onChange: (window: LaneWindow) => void }) {
  return (
    <div
      role="radiogroup"
      aria-label="Time window"
      className="relative flex h-7 items-center gap-0.5 rounded-control bg-chrome p-0.75 coarse:h-11"
      onKeyDown={(event) => {
        if (event.key !== 'ArrowRight' && event.key !== 'ArrowLeft') return
        event.preventDefault()
        const next = laneWindows[(laneWindows.indexOf(value) + (event.key === 'ArrowRight' ? 1 : -1) + laneWindows.length) % laneWindows.length]
        onChange(next)
        event.currentTarget.querySelector<HTMLElement>(`[data-indicator-key="${next}"]`)?.focus()
      }}
    >
      <SlidingIndicator activeKey={custom ? undefined : value} className="rounded-chip bg-raised ring-1 ring-seam" />
      {laneWindows.map((key) => {
        const checked = !custom && key === value
        return (
          <Button
            key={key}
            variant="ghost"
            size="sm"
            role="radio"
            aria-checked={checked}
            tabIndex={checked || (custom && key === value) ? 0 : -1}
            data-indicator-key={key}
            className={cn(focusRingInset, 'relative h-full rounded-chip px-2 shadow-none hover:bg-transparent coarse:min-w-11', checked ? 'text-text' : 'text-muted')}
            onClick={() => onChange(key)}
          >
            {key}
          </Button>
        )
      })}
      {custom && <span className="relative px-2 text-ui text-muted">Custom</span>}
    </div>
  )
}

const needsKey = 'section:needs-you'

export function BoardLanes({ agentNames }: { agentNames: Record<string, string> }) {
  const workspace = useStore((s) => s.activeWorkspace)
  const workspaceName = useStore((s) => s.workspaces[s.activeWorkspace]?.name ?? s.activeWorkspace)
  const allWorkspaces = useStore((s) => s.boardMapAllWorkspaces)
  const setAllWorkspaces = useStore((s) => s.setBoardMapAllWorkspaces)
  const mineOnly = useStore((s) => s.mineOnly)
  const setMineOnly = useStore((s) => s.setMineOnly)
  const hydrated = useStore((s) => s.hydrated)
  const error = useStore((s) => (s.hydrated ? null : s.hydrationError))
  const dead = useStore((s) => s.streamDead)
  const prefs = useStore(useShallow((s) => ({ window: s.laneWindow, group: s.laneGroup, hidden: s.laneHidden })))
  const { setLaneWindow, setLaneGroup, setLaneHidden, setLaneOpen, setLaneFinishedHidden } = useStore.getState()
  const overlaps = useStore((s) => s.overlaps)
  const ctx = useStateContext()
  const scope = allWorkspaces ? '' : workspace
  const { cards, archivedCards } = useMapRuns(scope)
  const [showArchived, setShowArchived] = useState(false)
  useEffect(() => { setShowArchived(false) }, [scope])
  const archivedCount = archivedCards.length + useOlderRuns(scope, true, showArchived).left
  useEffect(() => { if (!archivedCount) setShowArchived(false) }, [archivedCount])
  const laneScope = useStore((s) => s.laneScopes[scope])
  const finishedHidden = laneScope?.finishedHidden === true
  // Archived lists only finished sessions, so asking for it shows them.
  const hideFinished = finishedHidden && !showArchived
  const visible = useMemo(
    () => (showArchived ? [...cards.filter((card) => card.group !== 'finished'), ...archivedCards] : cards),
    [showArchived, cards, archivedCards],
  )

  const preset = prefs.window ?? (cards.some((card) => card.group === 'working') ? '1h' : '6h')
  const [custom, setCustom] = useState<number | null>(null)
  const [end, setEnd] = useState<number | null>(null)
  const span = custom ?? windowSpan[preset]
  const [sizeRef, size] = useElementSize<HTMLElement>()
  const compact = useMediaQuery(phone)
  const metrics = useMediaQuery(coarsePointer) ? coarseMetrics : fineMetrics
  const labelWidth = compact ? Math.min(160, Math.max(112, Math.round(size.width * 0.36))) : 240
  const width = Math.max(120, size.width - labelWidth - trackGutter)
  const now = useNow(tickInterval(span, width))
  const following = end === null || end >= now
  const timeWindow = useMemo(() => {
    const stop = following ? now : end!
    return { start: stop - span, end: stop }
  }, [following, now, end, span])

  const workspaces = useMemo(() => [...new Set(visible.map((card) => card.run.workspace_id))].sort(), [visible])
  // A lane is drawn for each subsession too, so every finished session is read back to the window, a page at a time.
  const paged = useStore(useShallow((s) => Object.keys(s.runsLeft).filter((id) => !scope || id === scope)))
  const snapshot = useStore((s) => s.runSnapshots)
  const windowStart = Math.floor(timeWindow.start / minute) * minute
  useEffect(() => {
    // One toast: the window moves each minute, and so would a failing read's.
    for (const id of paged) readFinishedSince(useStore, id, windowStart).catch((err: unknown) => toast.error(errorSentence(err), { id: 'lanes-older' }))
  }, [paged, snapshot, windowStart])
  const history = useLaneHistory(workspaces, windowStart, historyBudgetFor(span))
  // Load more was pressed and its read has not ended.
  const [more, setMore] = useState(false)
  useEffect(() => { if (!history.loading) setMore(false) }, [history.loading])
  const loadingMore = more && history.loading
  const { agents, toggle: toggleAgents, retry: retryAgents } = useLaneAgents()
  // Needs you is folded for this visit only: a remembered fold would hide the next session to need you.
  const [needsOpen, setNeedsOpen] = useState<boolean>()
  const open = useMemo(() => {
    const out = new Map(Object.entries(laneScope?.open ?? {}))
    if (needsOpen !== undefined) out.set(needsKey, needsOpen)
    return out
  }, [laneScope?.open, needsOpen])

  const changes = useMemo(() => statusChanges(history.events), [history.events])
  const floor = useCallback((id: string) => {
    const h = history.byWorkspace.get(id)
    // A read that failed before any history arrived says nothing; one that failed part-way keeps the boundary it reached.
    return !h || (h.error && h.floor === Infinity) ? -Infinity : h.floor
  }, [history.byWorkspace])
  // The finished rows the server holds past the pages read: all older than the window, so each section counts them as ended before it.
  const unread = useStore(useShallow((s) => {
    let rows = 0
    let mine = 0
    for (const [id, left] of Object.entries(s.runsLeft)) {
      if (scope && id !== scope) continue
      rows += showArchived ? left.archived : left.finished
      mine += showArchived ? left.archivedMine : left.finishedMine
    }
    return { rows: s.mineOnly ? mine : rows, mine }
  }))
  const previousModel = useRef<LanesModel | null>(null)
  const model = useMemo(() => {
    previousModel.current = reuseLanes(buildLanes({
      cards: visible,
      ctx,
      changes,
      floor,
      window: timeWindow,
      now,
      group: prefs.group,
      open,
      agents,
      canShowAgents,
      archived: showArchived,
      hideFinished,
      unread,
    }), previousModel.current)
    return previousModel.current
  }, [visible, ctx, changes, floor, timeWindow, now, prefs.group, open, agents, showArchived, hideFinished, unread])
  const g = useMemo(() => ({ window: timeWindow, width, labelWidth, compact, metrics }), [timeWindow, width, labelWidth, compact, metrics])

  const hidden = useMemo(() => new Set<LaneEdgeKind>(prefs.hidden), [prefs.hidden])
  const mail = useMemo(() => mailOf(history.events), [history.events])
  const edgeInput = useMemo(() => ({
    drawn: model.drawn,
    mail,
    window: timeWindow,
    now,
    bucket: (24 * span) / width,
    overlaps,
  }), [model.drawn, mail, timeWindow, now, span, width, overlaps])
  const edges = useMemo(() => laneEdges({ ...edgeInput, hidden }), [edgeInput, hidden])

  const announceItems = useMemo(
    () => new Map(visible.map((card) => [card.run.id, { state: card.group === 'needs-you' ? 'needs-you' as const : card.state, label: runLabel(card.run) }])),
    [visible],
  )
  const announcement = useAnnouncement(announceItems, announced, urgent, word)

  const total = cards.length + archivedCount
  const loading = useDelayed(!hydrated && error === null && total === 0)
  const wider = widerWindow(span)
  const windowWord = custom === null ? `the last ${preset}` : 'this window'
  const choose = (key: LaneWindow) => {
    setLaneWindow(key)
    setCustom(null)
  }
  const hiddenByMine = mineOnly && Object.values(ctx.runs).some((run) => (!scope || run.workspace_id === scope) && run.member_id !== ctx.viewerID)

  let body
  if (error !== null && total === 0) {
    body = <div className="p-4"><Callout role="alert" tone="failed" title="Cannot reach the server">{dead ? error : 'Retrying.'}</Callout></div>
  } else if (loading) {
    body = (
      <div className="flex flex-col gap-2 p-4">
        <p role="status" className="text-ui-sm text-muted">Loading sessions…</p>
        {[0, 1, 2, 3].map((i) => <Skeleton key={i} className="h-6" />)}
      </div>
    )
  } else if (visible.length === 0) {
    body = (
      <div className="flex flex-col items-start gap-2 p-4 text-ui-sm text-muted">
        <p>No sessions in this view.</p>
        {hiddenByMine && <Button variant="link" size="sm" onClick={() => setMineOnly(false)}>Show everyone&apos;s sessions</Button>}
      </div>
    )
  } else {
    body = (
      <>
        {model.inWindow === 0 && (
          <div className="flex shrink-0 flex-wrap items-center gap-2 px-4 pt-3 text-ui-sm text-muted">
            {model.hidden > 0 ? (
              <>
                <p>Only finished sessions ran in {windowWord}.</p>
                <Button variant="link" size="sm" onClick={() => setLaneFinishedHidden(scope, false)}>Show finished</Button>
              </>
            ) : (
              <>
                <p>Nothing ran in {windowWord}.</p>
                {wider && <Button variant="link" size="sm" onClick={() => choose(wider)}>Show {wider}</Button>}
              </>
            )}
          </div>
        )}
        <LanesView
          model={model}
          edges={edges}
          edgeInput={edgeInput}
          overlapsShown={!hidden.has('overlap')}
          g={g}
          now={now}
          agentNames={agentNames}
          widen={wider}
          onWiden={() => wider && choose(wider)}
          onToggle={(key, value) => (key === needsKey ? setNeedsOpen(value) : setLaneOpen(scope, key, value))}
          onAgents={toggleAgents}
          onRetryAgents={(runID) => void retryAgents(runID)}
          canShowAgents={(lane: RunLane) => canShowAgents(lane.card)}
          onPan={(ms) => setEnd((current) => {
            const next = (current ?? Date.now()) + ms
            return next >= Date.now() ? null : next
          })}
          onZoom={(factor, anchor) => {
            const next = Math.min(maxSpan, Math.max(minSpan, span * factor))
            const stop = anchor + ((timeWindow.end - anchor) * next) / span
            const matched = presetOf(next)
            if (matched) choose(matched)
            else setCustom(next)
            setEnd(stop >= Date.now() ? null : stop)
          }}
          onNow={() => setEnd(null)}
        />
      </>
    )
  }

  const filtersOn = Number(allWorkspaces && workspace !== '') + Number(mineOnly) + Number(showArchived) + prefs.hidden.length + Number(prefs.group === 'owner') + Number(hideFinished)
  const scopeControl = (
    <Select value={scope ? 'workspace' : 'all'} onValueChange={(value) => setAllWorkspaces(value === 'all')}>
      <SelectTrigger id="lanes-scope" aria-label={compact ? undefined : 'Lanes workspace scope'} className={compact ? 'w-full' : 'w-40'}><SelectValue /></SelectTrigger>
      <SelectContent>
        {workspace && <SelectItem value="workspace">{workspaceName}</SelectItem>}
        <SelectItem value="all">All workspaces</SelectItem>
      </SelectContent>
    </Select>
  )
  const mineControl = <Button variant={mineOnly ? 'secondary' : 'ghost'} size="sm" aria-pressed={mineOnly} onClick={() => setMineOnly(!mineOnly)} hint="Mine filters Working and Finished. Needs you always includes every workspace.">Mine</Button>
  const archivedControl = (archivedCount > 0 || showArchived) && (
    <Button variant="ghost" size="sm" aria-pressed={showArchived} onClick={() => setShowArchived(!showArchived)}>
      {showArchived ? 'Back to Finished' : `Archived (${archivedCount})`}
    </Button>
  )
  const showControl = (
    <Menu>
      <MenuTrigger asChild>
        <Button variant="ghost" size="sm">Show</Button>
      </MenuTrigger>
      <MenuContent align="start">
        {laneEdgeKinds.map((kind) => (
          <MenuCheckboxItem
            key={kind}
            checked={!hidden.has(kind)}
            onSelect={(event) => event.preventDefault()}
            onCheckedChange={(checked) => setLaneHidden(checked ? prefs.hidden.filter((k) => k !== kind) : [...prefs.hidden, kind])}
          >
            {edgeWords[kind]}
          </MenuCheckboxItem>
        ))}
      </MenuContent>
    </Menu>
  )
  const finishedControl = (
    <div className="flex items-center gap-2">
      <Switch id="lanes-finished" checked={!hideFinished} disabled={showArchived} onCheckedChange={(checked) => setLaneFinishedHidden(scope, !checked)} />
      <Label htmlFor="lanes-finished" className="text-ui-sm">Show finished</Label>
    </div>
  )
  const groupControl = (
    <Select value={prefs.group} onValueChange={(value) => setLaneGroup(value === 'owner' ? 'owner' : 'status')}>
      <SelectTrigger id="lanes-group" aria-label={compact ? undefined : 'Group lanes by'} className={compact ? 'w-full' : 'w-28'}><SelectValue /></SelectTrigger>
      <SelectContent>
        <SelectItem value="status">By status</SelectItem>
        <SelectItem value="owner">By owner</SelectItem>
      </SelectContent>
    </Select>
  )

  return (
    <section ref={sizeRef} aria-label="Session lanes view" className="flex min-h-0 min-w-0 flex-1 flex-col">
      <header className="flex flex-wrap items-center gap-2 border-b border-seam px-4 py-2">
        <h2 className={cn('text-ui-sm font-medium', compact && 'sr-only')}>Sessions <span className="text-muted tabular-nums">{model.inWindow}</span></h2>
        {compact ? (
          <>
            <WindowControl value={preset} custom={custom !== null} onChange={choose} />
            <PhoneFilters
              filtersOn={filtersOn}
              onReset={() => {
                setLaneFinishedHidden(scope, false)
                setLaneFinishedHidden(workspace, false)
                setAllWorkspaces(false)
                setMineOnly(false)
                setShowArchived(false)
                setLaneHidden([])
                setLaneGroup('status')
              }}
            >
              <div className="flex flex-col gap-1">
                <Label htmlFor="lanes-scope">Workspace</Label>
                {scopeControl}
              </div>
              <div className="flex flex-col gap-1">
                <Label htmlFor="lanes-group">Group</Label>
                {groupControl}
              </div>
              <div className="flex flex-col">
                <SwitchRow id="lanes-mine" label="Only mine" checked={mineOnly} onChange={setMineOnly} />
                <p className="text-ui-sm text-muted">Mine filters Working and Finished. Needs you always includes every workspace.</p>
              </div>
              {(archivedCount > 0 || showArchived) && (
                <SwitchRow id="lanes-archived" label={`Archived (${archivedCount})`} checked={showArchived} onChange={setShowArchived} />
              )}
              <fieldset className="flex flex-col gap-1">
                <legend className="mb-1 text-ui-sm text-muted">Show</legend>
                <SwitchRow id="lanes-finished" label="Finished sessions" checked={!hideFinished} disabled={showArchived} onChange={(checked) => setLaneFinishedHidden(scope, !checked)} />
                {laneEdgeKinds.map((kind) => (
                  <label key={kind} className="flex min-h-11 cursor-pointer items-center gap-2 text-ui">
                    <Checkbox checked={!hidden.has(kind)} onCheckedChange={(checked) => setLaneHidden(checked === true ? prefs.hidden.filter((k) => k !== kind) : [...prefs.hidden, kind])} />
                    {edgeWords[kind]}
                  </label>
                ))}
              </fieldset>
            </PhoneFilters>
          </>
        ) : (
          <>
            {scopeControl}
            {mineControl}
            {archivedControl}
            <WindowControl value={preset} custom={custom !== null} onChange={choose} />
            {showControl}
            {groupControl}
            {finishedControl}
            <Legend />
          </>
        )}
        {!following && <Button variant="secondary" size="sm" onClick={() => setEnd(null)}>Now</Button>}
        {history.loading && !loadingMore && <span role="status" className="text-ui-sm text-muted">Loading history…</span>}
        {(loadingMore || (!history.loading && history.capped)) && (
          // One item, so the label and its button wrap together; on a phone it takes a row of its own.
          <span className={cn('flex items-center gap-2', compact && 'basis-full')}>
            <span className="text-ui-sm text-muted">Older history not loaded</span>
            {/* Both labels share one cell, so the toolbar does not move while the read runs. */}
            <Button variant="secondary" size="sm" disabled={loadingMore} onClick={() => { setMore(true); history.more() }}>
              <span className="grid">
                <span aria-hidden={loadingMore} className={cn('[grid-area:1/1]', loadingMore && 'invisible')}>Load more</span>
                <span aria-hidden={!loadingMore} className={cn('[grid-area:1/1]', !loadingMore && 'invisible')}>Loading…</span>
              </span>
            </Button>
            {loadingMore && <span role="status" className="sr-only">Loading older history…</span>}
          </span>
        )}
      </header>
      {history.error && (
        <div className="shrink-0 px-4 pt-3">
          <Callout role="alert" tone="failed" title="Session history" actions={<Button variant="secondary" size="sm" onClick={history.retry}>Retry</Button>}>
            {history.error}
          </Callout>
        </div>
      )}
      {body}
      <span role="status" aria-live="polite" aria-atomic="true" className="sr-only">{announcement}</span>
    </section>
  )
}

function SwitchRow({ id, label, checked, disabled, onChange }: { id: string; label: string; checked: boolean; disabled?: boolean; onChange: (checked: boolean) => void }) {
  return (
    <div className="flex min-h-11 items-center justify-between gap-3">
      <Label htmlFor={id}>{label}</Label>
      <Switch id={id} checked={checked} disabled={disabled} onCheckedChange={onChange} />
    </div>
  )
}

/** A phone's lane filters behind one button, which counts those changed from the defaults. */
function PhoneFilters({ filtersOn, onReset, children }: { filtersOn: number; onReset: () => void; children: ReactNode }) {
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button variant={filtersOn ? 'secondary' : 'ghost'} size="sm" aria-label={filtersOn ? `Filters, ${filtersOn} changed` : 'Filters'} className={cn(filtersOn > 0 && 'text-accent')}>
          <ListFilter />
          Filters
          {filtersOn > 0 && <CountBadge aria-hidden>{filtersOn}</CountBadge>}
        </Button>
      </PopoverTrigger>
      <PopoverContent align="end" aria-label="Lane filters" className="flex w-72 flex-col gap-3">
        {children}
        <div className="flex items-center justify-between gap-2 border-t border-seam pt-2">
          <Legend />
          <Button variant="ghost" size="sm" disabled={filtersOn === 0} onClick={onReset}>Reset</Button>
        </div>
      </PopoverContent>
    </Popover>
  )
}
