import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { ChartGantt, Columns3, Ellipsis, List, Network } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { OwnerFilter } from '@/components/owner-filter'
import { SysboxNudge } from '@/components/sysbox-nudge'
import { Callout } from '@/components/ui/callout'
import { useMarkAllComplete } from '@/components/mark-all-complete'
import { Menu, MenuContent, MenuItem, MenuTrigger } from '@/components/ui/menu'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { ViewHeader } from '@/components/view-header'
import { clearDonePlan } from '@/lib/commands'
import { idleArchivePlan } from '@/lib/idle-archive'
import { useDelayed } from '@/lib/hooks'
import { useKeybindings } from '@/lib/keybindings'
import { groupLabel } from '@/lib/status'
import { BoardMap } from '@/routes/board/board-map'
import { Column, type Placeholder } from '@/routes/board/column'
import { useCardGlide, useMoveGlide } from '@/routes/board/glide'
import { BoardLanes } from '@/routes/board/lanes/board-lanes'
import { MergeProposalCard } from '@/routes/board/merge-card'
import { ProposalsReadError, useOpenProposals } from '@/routes/members/sign-ins'
import { agentDisplayNames, useAgentList } from '@/routes/agents/use-agents'
import { EmptyBoard } from '@/routes/board/empty-board'
import { registerRoute } from '@/routes/registry'
import { finishedRuns, useBoard, workspaceRuns, type BoardColumn } from '@/routes/board/selectors'
import { useStore } from '@/store'
import { useCapability, useOwnerFilter, useSelf, useStateContext } from '@/store/hooks'
import { useOlderRuns } from '@/store/run-history'
import type { BoardView } from '@/store/ui'

/** Three 200px columns, their two 8px gaps and the 16px page gutters. */
const boardMinWidth = 648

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
  const [measure, fits] = useFitsColumns()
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
  const layout: BoardView = view === 'map' || view === 'lanes' ? view : fits && view === 'board' ? 'board' : 'list'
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

  let body: ReactNode
  if (layout === 'map' || layout === 'lanes') {
    body = (
      <>
        {merges.length > 0 && (
          <div aria-label="Merge proposals waiting for you" role="region" className="grid max-h-[40%] shrink-0 grid-cols-1 gap-2 overflow-y-auto border-b border-seam p-4 md:grid-cols-2 xl:grid-cols-3">
            {merges.map((proposal) => <MergeProposalCard key={proposal.id} proposal={proposal} />)}
          </div>
        )}
        {layout === 'map' ? <BoardMap agentNames={agentNames} /> : <BoardLanes agentNames={agentNames} />}
      </>
    )
  } else if (unreachable && total === 0) {
    body = (
      <div className="p-4">
        <Callout role="alert" tone="failed" title="Cannot reach the server">
          {dead ? error : 'Retrying.'}
        </Callout>
      </div>
    )
  } else if (hydrated && total === 0) {
    body = (
      <div className="min-h-0 flex-1 overflow-y-auto">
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
          unread={(showArchived ? olderArchived : olderFinished).left}
          placeholder={placeholder}
          ownerHidden={ownerHidden}
          agentNames={agentNames}
          listScroll={list}
          collapsible={layout === 'list'}
          actions={!showArchived && <FinishedMenu />}
          subheader={layout === 'board' && !showArchived && review.cards.length > 0 && (
            <div className="flex h-8 items-center gap-2 pr-0.75 pl-2.25 coarse:h-11">
              <h3 className="min-w-0 truncate text-ui-sm font-medium text-muted">{groupLabel.review} · {review.cards.length}</h3>
              {markAllButton && <div className="ml-auto flex">{markAllButton}</div>}
            </div>
          )}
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
      <div className="flex min-h-0 flex-1 items-start gap-2 p-4">{groups}</div>
    ) : (
      <div ref={listScroll} className="min-h-0 flex-1 overflow-x-hidden overflow-y-auto p-4">
        <div className="flex flex-col gap-2">{groups}</div>
      </div>
    )
  }

  return (
    <Tabs value={tab} onValueChange={choose} asChild>
      <div ref={areaRef} className="flex h-full min-w-0 flex-col">
        {/* A phone's header has room for the owner's avatar beside the view tabs, not their name. */}
        <ViewHeader title="Home" titleAdornment={
          <TabsList look="segmented" aria-label="Board view">
            <TabsTrigger value="board"><Columns3 />Board</TabsTrigger>
            {fits && <TabsTrigger value="list"><List />List</TabsTrigger>}
            <TabsTrigger value="map"><Network />Map</TabsTrigger>
            <TabsTrigger value="lanes"><ChartGantt />Lanes</TabsTrigger>
          </TabsList>
        } actions={<OwnerFilter className="md:w-40 max-md:[&_[data-slot=owner-name]]:sr-only" />} />
        <TabsContent
          key={tab}
          value={tab}
          className="flex min-w-0 flex-1 flex-col"
          onFocus={(event) => setFocusedCard(event.target.closest('[data-run-id]'))}
          onBlur={(event) => {
            if (!(event.relatedTarget instanceof Element && event.currentTarget.contains(event.relatedTarget))) setFocusedCard(null)
          }}
        >
          {mergeError && <div className="shrink-0 px-4 pt-4"><ProposalsReadError /></div>}
          <div className="shrink-0 px-4 pt-4 empty:hidden"><SysboxNudge /></div>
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

/** Whether three columns fit the board's width; re-renders only when that flips. */
function useFitsColumns(): [(node: HTMLDivElement | null) => void, boolean] {
  const [node, setNode] = useState<HTMLDivElement | null>(null)
  const [fits, setFits] = useState(true)
  useLayoutEffect(() => {
    if (!node) return
    // Zero until laid out, as in jsdom: assume the columns fit.
    const measure = (width: number) => setFits(width === 0 || width >= boardMinWidth)
    measure(node.getBoundingClientRect().width)
    const observer = new ResizeObserver(([entry]) => measure(entry.contentRect.width))
    observer.observe(node)
    return () => observer.disconnect()
  }, [node])
  return [setNode, fits]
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
    <div className="flex h-8 items-center gap-3 px-3">
      {older.left > 0 && (
        <Button variant="link" size="sm" disabled={older.reading} onClick={older.more}>
          Show older ({older.left})
        </Button>
      )}
      {toggle && (
        <Button variant="link" size="sm" aria-pressed={showingArchived} onClick={onToggleArchived}>
          {showingArchived ? 'Back to Finished' : `Archived (${archived})`}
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
