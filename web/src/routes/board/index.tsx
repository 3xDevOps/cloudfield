import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { ChartGantt, Columns3, Ellipsis, Layers2, List, Network, type LucideIcon } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { OwnerFilter } from '@/components/owner-filter'
import { SidePanelToggle } from '@/components/shell/side-panel'
import { WorkspaceSwitcher } from '@/components/shell/workspace-switcher'
import { SysboxNudge } from '@/components/sysbox-nudge'
import { Callout } from '@/components/ui/callout'
import { useMarkAllComplete } from '@/components/mark-all-complete'
import { Menu, MenuContent, MenuItem, MenuTrigger } from '@/components/ui/menu'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Tooltip } from '@/components/ui/tooltip'
import { ViewHeader } from '@/components/view-header'
import { clearDonePlan } from '@/lib/commands'
import { idleArchivePlan } from '@/lib/idle-archive'
import { useIsMobile } from '@/lib/breakpoints'
import { useDelayed } from '@/lib/hooks'
import { useKeybindings } from '@/lib/keybindings'
import { cn } from '@/lib/utils'
import { endedBadly, groupLabel } from '@/lib/status'
import { BoardMap } from '@/routes/board/board-map'
import { openCard } from '@/routes/board/card-action'
import { Column, type Placeholder } from '@/routes/board/column'
import { useCardGlide, useMoveGlide } from '@/routes/board/glide'
import { BoardLanes } from '@/routes/board/lanes/board-lanes'
import { BoardOverlaps } from '@/routes/board/overlaps/overlaps-view'
import { ListHeader } from '@/routes/board/run-row'
import { quietToggle, SummaryRow } from '@/routes/board/summary'
import { ProposalsReadError, useOpenProposals } from '@/routes/members/sign-ins'
import { agentDisplayNames, useAgentList } from '@/routes/agents/use-agents'
import { EmptyBoard } from '@/routes/board/empty-board'
import { registerRoute } from '@/routes/registry'
import { finishedRuns, useBoard, workspaceRuns, type BoardCard, type BoardColumn } from '@/routes/board/selectors'
import { useStore } from '@/store'
import { useCapability, useOwnerFilter, useSelf, useStateContext } from '@/store/hooks'
import { useOlderRuns } from '@/store/run-history'
import type { BoardView } from '@/store/ui'

const views: { value: BoardView; label: string; Icon: LucideIcon }[] = [
  { value: 'board', label: 'Board', Icon: Columns3 },
  { value: 'list', label: 'List', Icon: List },
  { value: 'map', label: 'Map', Icon: Network },
  { value: 'lanes', label: 'Lanes', Icon: ChartGantt },
  { value: 'overlaps', label: 'Overlaps', Icon: Layers2 },
]

/** Three 200px columns, their two 8px gaps and the 16px page gutters. */
const boardMinWidth = 648
/** The toolbar with every view's word: Show sidebar, the title, the owner filter, the side panel toggle and a status pill of three counts. */
const wordsMinWidth = 776

export function Board() {
  const { columns, archivedCards, hiddenByOwner } = useBoard()
  const activeWorkspace = useStore((s) => s.activeWorkspace)
  const owner = useOwnerFilter()
  const self = useStore((s) => s.info?.member.id)
  const markAll = useMarkAllComplete({ workspaceID: activeWorkspace || undefined })
  const view = useStore((s) => s.boardViews[s.activeWorkspace] ?? 'board')
  const setView = useStore((s) => s.setBoardView)
  const hydrated = useStore((s) => s.hydrated)
  const error = useStore((s) => (s.hydrated ? null : s.hydrationError))
  const dead = useStore((s) => s.streamDead)
  const { agents, error: agentsError } = useAgentList()
  const [showArchived, setShowArchived] = useState(false)
  const [focusedCard, setFocusedCard] = useState<Element | null>(null)
  const area = useRef<HTMLDivElement>(null)
  const listScroll = useRef<HTMLDivElement>(null)
  const [measure, room] = usePanelRoom()
  const fits = room !== 'narrow'
  const mobile = useIsMobile()
  const areaRef = useCallback((node: HTMLDivElement | null) => {
    area.current = node
    measure(node)
  }, [measure])

  const olderFinished = useOlderRuns(activeWorkspace, false)
  const olderArchived = useOlderRuns(activeWorkspace, true, showArchived)
  const archivedCount = archivedCards.length + olderArchived.left
  useEffect(() => {
    setShowArchived(false)
  }, [activeWorkspace])
  useEffect(() => {
    if (archivedCount === 0) setShowArchived(false)
  }, [archivedCount])

  const { toAccept, unplanned } = useOpenProposals()
  const mergeError = useStore((s) => s.mergeProposalsError)
  const merges = useMemo(() => [...toAccept, ...unplanned], [toAccept, unplanned])
  const total = columns.reduce((n, c) => n + c.cards.length, 0) + olderFinished.left + archivedCount + merges.length
  const unreachable = error !== null
  const loading = useDelayed(!hydrated && !unreachable && total === 0)
  const placeholder: Placeholder = loading ? 'skeleton' : hydrated ? 'empty' : 'none'
  const agentNames = agentDisplayNames(agents)

  const tab: BoardView = view === 'list' && !fits ? 'board' : view
  const layout: BoardView = view === 'map' || view === 'lanes' || view === 'overlaps' ? view : fits && view === 'board' ? 'board' : 'list'
  const cardsLaidOut = layout === 'board' || layout === 'list'
  const column = (key: BoardColumn['key']) => columns.find((c) => c.key === key)!
  // A list folds Finished, so the sessions awaiting review get a group of their own.
  const listed = layout === 'list' && !showArchived
  const review: BoardColumn = { key: 'review', label: groupLabel.review, cards: column('finished').cards.filter((card) => card.group === 'review') }
  // Mark all complete offers only the member's own sessions; the group also lists other members'.
  const markAllButton = review.cards.some((card) => card.run.member_id === self) && markAll.button
  const finished = showArchived
    ? { ...column('finished'), cards: archivedCards }
    : listed ? { ...column('finished'), cards: column('finished').cards.filter((card) => card.group !== 'review') } : column('finished')
  const needsYou = column('needs-you').cards.length + merges.length
  const ownerHidden = hiddenByOwner && column('working').cards.length + column('finished').cards.length + olderFinished.left + archivedCount === 0

  const captureLayout = useCardGlide(area, layout)
  useMoveGlide(captureLayout, !cardsLaidOut || !hydrated ? [] : [column('needs-you'), ...(listed ? [review] : []), column('working'), finished], [activeWorkspace, owner, showArchived, layout].join(' '))
  const choose = (value: string) => {
    const next = value as BoardView
    if (cardsLaidOut && (next === 'board' || next === 'list')) captureLayout()
    setView(activeWorkspace, next)
  }

  const navigate = useStore((s) => s.navigate)
  const pick = (card: BoardCard) => (card.group === 'needs-you' ? openCard(card, navigate) : navigate('run', { runId: card.run.id }))
  const working = column('working').cards
  const paused = working.filter((card) => card.state === 'paused').length
  const summary = (
    <SummaryRow
      needsYou={column('needs-you').cards}
      merges={merges}
      failed={finished.cards.filter((card) => endedBadly(card.state))}
      failedLeft={(showArchived ? olderArchived : olderFinished).failed}
      working={working.length - paused}
      paused={paused}
      onPick={pick}
    />
  )
  const notices = (
    <div className="flex shrink-0 flex-col gap-2 empty:hidden">
      {mergeError && <ProposalsReadError />}
      <SysboxNudge />
    </div>
  )
  // The first run shows its one way in, with no views to switch between and nobody's sessions to filter.
  const firstRun = cardsLaidOut && hydrated && total === 0 && !hiddenByOwner

  let body: ReactNode
  if (layout === 'map' || layout === 'lanes') {
    body = layout === 'map'
      ? <BoardMap agentNames={agentNames} merges={merges} notices={notices} />
      : <BoardLanes agentNames={agentNames} merges={merges} notices={notices} />
  } else if (unreachable && total === 0) {
    body = (
      <div className="flex flex-col gap-3 px-4 pt-3">
        {notices}
        <Callout role="alert" tone="failed" title="Cannot reach the server">
          {dead ? error : 'Retrying.'}
        </Callout>
      </div>
    )
  } else if (layout === 'overlaps') {
    body = <BoardOverlaps summary={summary} notices={notices} agentNames={agentNames} />
  } else if (hydrated && total === 0) {
    body = (
      <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto px-4 pt-3 pb-4">
        {notices}
        <EmptyBoard agents={agentsError === null ? agents : 'unknown'} hiddenByOwner={hiddenByOwner} />
      </div>
    )
  } else {
    const list = layout === 'list' ? listScroll : undefined
    const groups = (
      <>
        <Column column={column('needs-you')} merges={merges} placeholder={placeholder} agentNames={agentNames} listScroll={list} />
        {listed && review.cards.length > 0 && (
          <Column column={review} placeholder={placeholder} agentNames={agentNames} listScroll={list} actions={markAllButton} />
        )}
        <Column column={column('working')} placeholder={placeholder} ownerHidden={ownerHidden} agentNames={agentNames} listScroll={list} />
        {(!listed || finished.cards.length > 0 || olderFinished.left > 0 || archivedCount > 0) && <Column
          column={finished}
          label={showArchived ? 'Archived' : undefined}
          archived={showArchived}
          unread={(showArchived ? olderArchived : olderFinished).left}
          placeholder={placeholder}
          ownerHidden={ownerHidden}
          agentNames={agentNames}
          listScroll={list}
          startsFolded={layout === 'list'}
          actions={!showArchived && <FinishedMenu />}
          reviewAction={markAllButton}
          footer={
            <FinishedFooter
              archived={archivedCount}
              older={showArchived ? olderArchived : olderFinished}
              showingArchived={showArchived}
              onToggleArchived={() => setShowArchived((shown) => !shown)}
            />
          }
        />}
      </>
    )
    body = layout === 'board' ? (
      <div className="flex min-h-0 flex-1 flex-col gap-3 px-4 pt-3 pb-4">
        {summary}
        {notices}
        <div className="flex min-h-0 flex-1 items-start gap-2">{groups}</div>
      </div>
    ) : (
      <div className="flex min-h-0 flex-1 flex-col">
        <div className="flex shrink-0 flex-col gap-3 px-4 pt-3">
          {summary}
          {notices}
        </div>
        <div ref={listScroll} className="@container min-h-0 flex-1 overflow-x-hidden overflow-y-auto px-4 pt-1 pb-4">
          <ListHeader />
          <div className="flex flex-col gap-1">{groups}</div>
        </div>
      </div>
    )
  }

  return (
    <Tabs value={tab} onValueChange={choose} asChild>
      <div ref={areaRef} className="flex h-full min-w-0 flex-col">
        <ViewHeader title="Home" parents={[{ node: <WorkspaceSwitcher crumb /> }]} titleAdornment={!firstRun && (
          <TabsList look="segmented" aria-label="Board view">
            {views.filter((choice) => fits || choice.value !== 'list').map(({ value, label, Icon }) => {
              // Short of room on a desktop only the chosen view keeps its word; a phone wraps the switch onto a row of its own.
              // The tooltip stays mounted and only empties: disabling it unwraps the tab, which drops keyboard focus.
              const bare = room !== 'wide' && !mobile && value !== tab
              return (
                <Tooltip key={value} content={bare && label} disabled={mobile}>
                  <TabsTrigger value={value}>
                    <Icon />
                    <span className={cn(bare && 'sr-only')}>{label}</span>
                  </TabsTrigger>
                </Tooltip>
              )
            })}
          </TabsList>
        )} actions={!firstRun && <><OwnerFilter />{layout === 'overlaps' && <SidePanelToggle />}</>} />
        <TabsContent
          key={tab}
          value={tab}
          className="flex min-w-0 flex-1 flex-col"
          onFocus={(event) => setFocusedCard(event.target.closest('[data-run-id]'))}
          onBlur={(event) => {
            if (!(event.relatedTarget instanceof Element && event.currentTarget.contains(event.relatedTarget))) setFocusedCard(null)
          }}
        >
          {body}
          {focusedCard?.isConnected && <CardKeys card={focusedCard} />}
        </TabsContent>
        <span role="status" aria-live="polite" aria-atomic="true" className="sr-only">
          {needsYou === 1 ? '1 needs you' : `${needsYou} need you`}
        </span>
        {markAll.dialog}
      </div>
    </Tabs>
  )
}

/** Whether the panel fits the board's three columns, and its toolbar every view's word too; re-renders only when that changes. */
function usePanelRoom(): [(node: HTMLDivElement | null) => void, 'narrow' | 'columns' | 'wide'] {
  const [node, setNode] = useState<HTMLDivElement | null>(null)
  const [room, setRoom] = useState<'narrow' | 'columns' | 'wide'>('wide')
  useLayoutEffect(() => {
    if (!node) return
    // Zero until laid out, as in jsdom: assume everything fits.
    const measure = (width: number) => setRoom(width === 0 || width >= wordsMinWidth ? 'wide' : width >= boardMinWidth ? 'columns' : 'narrow')
    measure(node.getBoundingClientRect().width)
    const observer = new ResizeObserver(([entry]) => measure(entry.contentRect.width))
    observer.observe(node)
    return () => observer.disconnect()
  }, [node])
  return [setNode, room]
}

function CardKeys({ card }: { card: Element }) {
  const control = (selector: string) => card.querySelector<HTMLElement>(selector)
  const press = (selector: string) => () => control(selector)?.click()
  useKeybindings('card', {
    ...(control('[data-card-action="reply"]') && { 'card-reply': press('[data-card-action="reply"]') }),
    'card-open': press('[data-card-open]'),
  })
  return null
}

/** `older` are the sessions of the list shown that the server has not been asked for yet. */
function FinishedFooter({
  archived,
  older,
  showingArchived,
  onToggleArchived,
}: {
  archived: number
  older: { left: number; reading: boolean; more: () => void }
  showingArchived: boolean
  onToggleArchived: () => void
}) {
  const toggle = archived > 0 || showingArchived
  if (!toggle && older.left === 0) return null
  return (
    <div className="flex items-center gap-0.5 pt-0.5">
      {older.left > 0 && (
        <Button variant="ghost" size="card" className={quietToggle} busy={older.reading} onClick={older.more}>
          Show older ({older.left})
        </Button>
      )}
      {toggle && (
        <Button variant="ghost" size="card" className={quietToggle} aria-pressed={showingArchived} onClick={onToggleArchived}>
          {showingArchived ? 'Back to Finished' : `Show archived (${archived})`}
        </Button>
      )}
    </div>
  )
}

function FinishedMenu() {
  const ctx = useStateContext()
  const caps = useCapability()
  const activeWorkspace = useStore((s) => s.activeWorkspace)
  const self = useSelf(activeWorkspace)
  const openDialog = useStore((s) => s.openPaletteDialog)
  const canArchive = clearDonePlan(finishedRuns(activeWorkspace, ctx), caps, self).eligible.length > 0 ||
    idleArchivePlan(workspaceRuns(activeWorkspace, ctx), ctx, caps, self).done.length > 0
  if (!canArchive) return null

  return (
    <Menu>
      <MenuTrigger asChild>
        <Button variant="ghost" size="icon-sm" label="More finished-session actions">
          <Ellipsis />
        </Button>
      </MenuTrigger>
      <MenuContent align="end">
        <MenuItem onSelect={() => openDialog('clear-done')}>Archive finished sessions…</MenuItem>
      </MenuContent>
    </Menu>
  )
}

registerRoute('board', Board)
