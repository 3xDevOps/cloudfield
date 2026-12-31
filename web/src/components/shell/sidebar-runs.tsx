import { createContext, memo, use, useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { useShallow } from 'zustand/react/shallow'
import { toast } from 'sonner'
import { reopen } from '@/components/failure'
import { openToSide } from '@/components/tiles/area'
import { useTileDrag } from '@/components/tiles/drag'
import { RunActions, type MenuPoint } from '@/components/run-actions'
import { RunDetails, RunDetailsGroup } from '@/components/shell/run-details'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Avatar } from '@/components/ui/avatar'
import { Button, coarseTarget } from '@/components/ui/button'
import { ArrowUpRight, AtSign, Check, ChevronRight, Columns2, Copy, MessageSquare, Network, Play } from '@/components/icons'
import { OwnerHiddenLine } from '@/components/owner-filter'
import { MachineLabel, usePlacement } from '@/components/machine-label'
import { ProtectedMark } from '@/components/protected-mark'
import { ListRow } from '@/components/ui/list-row'
import { RelativeTime } from '@/components/ui/relative-time'
import { Skeleton } from '@/components/ui/skeleton'
import { SlidingIndicator } from '@/components/ui/sliding-indicator'
import { StatusMark } from '@/components/ui/status-dot'
import { useClockText } from '@/lib/clock'
import { copyText } from '@/lib/clipboard'
import { clockTime, timeAgo } from '@/lib/format'
import { useIsMobile } from '@/lib/breakpoints'
import { formatKeys } from '@/lib/keybindings'
import { coarsePointer, useDelayed, useMediaQuery } from '@/lib/hooks'
import { memberName, resolveMember } from '@/lib/member-name'
import { markMentionsSeen, openMention, useAttention, useMentions } from '@/routes/needs-you/attention'
import { needsYou, type StateContext } from '@/lib/needs-you'
import { useRowResumes } from '@/lib/resume'
import { endedTurns, groupLabel, groupOf, markOf, type PresentationState, type RunGroup, runLabel, type StateCause, stateLabel, stateWords, toneOf, turnEnded } from '@/lib/status'
import { chevronTurn, cn, focusRingInset } from '@/lib/utils'
import { opensOnly, targetRoute, useRowResume } from '@/routes/board/card-action'
import { isRunRoute } from '@/routes/run/views'
import { useStore, type RootState } from '@/store'
import { cleanupAccess, useAccountNeeds, useOwnerFilter, useRun, useRunPeople, useSidebarGroups, useStale, useStateContext } from '@/store/hooks'
import { useOlderRuns, useSubsessions } from '@/store/run-history'
import { isTerminal, type RunRecord } from '@/store/runs'
import { childRunCount, childRunsText, hiddenByOwner, ownedBy, type RunTree, type SidebarGroup, type TreeSummary } from '@/store/selectors'
import { onScreenRuns } from '@/store/tiles'
import type { Route } from '@/store/ui'
import type { AttentionMention, RunWait } from '@/lib/types'

export const runRowSelector = '#sidebar-runs [data-run-row]'

/** Whether a session is the route's, or the active tab of a tile on screen beside it. */
function onScreen(s: RootState, runID: string): boolean {
  return s.route.name === 'run' && (s.route.params.runId === runID || onScreenRuns(s.tilesCramped ? { ...s.tiles, maximized: true } : s.tiles).includes(runID))
}

export function needsYouRoute(run: RunRecord, ctx: StateContext): Route {
  return targetRoute(run, needsYou(run, ctx)?.target(run))
}

function childRunCounts({ counts }: TreeSummary): string {
  return [
    counts.working > 0 && `${counts.working} working`,
    counts.needsYou > 0 && `${counts.needsYou} needs you`,
    counts.failed > 0 && `${counts.failed} failed`,
    counts.waiting > 0 && `${counts.waiting} waiting`,
    counts.ended > 0 && endedTurns(counts.ended),
    counts.done > 0 && `${counts.done} done`,
  ].filter(Boolean).join(' / ')
}

function useRovingRows(region: React.RefObject<HTMLElement | null>) {
  const last = useRef<Element | null>(null)
  useLayoutEffect(() => {
    const rows = [...(region.current?.querySelectorAll<HTMLElement>('[data-run-row]') ?? [])]
    const active =
      rows.find((row) => row === last.current) ??
      rows.find((row) => row.getAttribute('aria-current') === 'page') ??
      rows[0]
    for (const row of rows) row.tabIndex = row === active ? 0 : -1
  })
  const onFocus = useCallback((event: React.FocusEvent) => {
    if (event.target instanceof HTMLElement && event.target.dataset.runRow !== undefined) {
      last.current = event.target
      for (const row of region.current?.querySelectorAll<HTMLElement>('[data-run-row]') ?? []) {
        row.tabIndex = row === event.target ? 0 : -1
      }
    }
  }, [region])
  const onKeyDown = useCallback((event: React.KeyboardEvent) => {
    const rows = [...(region.current?.querySelectorAll<HTMLElement>('[data-run-row]') ?? [])]
    const index = rows.indexOf(event.target as HTMLElement)
    if (index === -1) return
    const next =
      event.key === 'ArrowDown' ? Math.min(rows.length - 1, index + 1)
        : event.key === 'ArrowUp' ? Math.max(0, index - 1)
          : event.key === 'Home' ? 0
            : event.key === 'End' ? rows.length - 1
              : null
    if (next === null) return
    event.preventDefault()
    rows[next]?.focus()
  }, [region])
  return { onFocus, onKeyDown }
}

interface RowMenu {
  runID: string
  at: MenuPoint | null
}

/** The row whose menu is open, and how a row opens its own. One menu serves the list, so it outlives a row that moves to another group. */
const RowMenuContext = createContext<{ openID?: string; open: (runID: string, at: MenuPoint) => void }>({ open: () => {} })

function RowMenuHost({ menu, onClose }: { menu: RowMenu; onClose: () => void }) {
  const run = useRun(menu.runID)
  const coarse = useMediaQuery(coarsePointer)
  const mobile = useIsMobile()
  const beside = !coarse && !mobile
  if (!run) return null
  return (
    <RunActions
      run={run}
      row
      at={menu.at}
      onAtClose={onClose}
      returnTo={() => document.querySelector<HTMLElement>(`${runRowSelector}[data-run-row="${run.id}"]`)}
      views={beside ? [{ id: 'open-side', label: 'Open to the side', Icon: Columns2, onSelect: () => openToSide(run.id) }] : []}
      extra={[{ id: 'copy-id', label: 'Copy session ID', Icon: Copy, onSelect: () => void copyText(run.id, null) }]}
    />
  )
}

// A family moves between groups on each turn, remounting its rows.
interface Folds {
  open: Record<string, boolean>
  toggle: (key: string, defaultOpen?: boolean) => void
}

type ListGroup = Omit<SidebarGroup, 'key'> & { key: RunGroup | 'ended' }

/** The list shows the quiet turns of Finished as a group of their own, right under Needs you. */
function withTurnEnded(groups: SidebarGroup[]): ListGroup[] {
  const ended = groups.find((group) => group.key === 'finished')?.runs.filter(turnEnded) ?? []
  if (ended.length === 0) return groups
  const rest = groups.flatMap((group) => {
    if (group.key !== 'finished') return [group]
    const runs = group.runs.filter((tree) => !turnEnded(tree))
    return runs.length > 0 ? [{ ...group, runs, count: runs.length }] : []
  })
  return [
    ...rest.filter((group) => group.key === 'needs-you'),
    { key: 'ended', label: stateLabel.ended, runs: ended, count: ended.length },
    ...rest.filter((group) => group.key !== 'needs-you'),
  ]
}

export function SidebarRuns({ regroup }: { regroup?: (groups: SidebarGroup[]) => SidebarGroup[] } = {}) {
  const cleanup = useStore((s) => !!cleanupAccess(s))
  const current = useStore((s) => s.route.name === 'sessions' && s.route.params.view === 'cleanup')
  const navigate = useStore((s) => s.navigate)
  return (
    <>
      <SessionRows regroup={regroup} />
      {cleanup && (
        <Button
          variant="ghost"
          size="sm"
          aria-current={current ? 'page' : undefined}
          className="mb-1 justify-start aria-[current=page]:bg-selection"
          onClick={() => navigate('sessions', { view: 'cleanup' })}
        >
          Clean up sessions
        </Button>
      )}
    </>
  )
}

function SessionRows({ regroup }: { regroup?: (groups: SidebarGroup[]) => SidebarGroup[] }) {
  const listed = useSidebarGroups()
  const owner = useOwnerFilter()
  const workspace = useStore((s) => s.activeWorkspace)
  const regrouped = withTurnEnded(regroup ? regroup(listed) : listed)
  // Finished rows the server has not been asked for keep the group, and with it the way to them.
  const unread = useOlderRuns(workspace, false).left > 0 && !regrouped.some((group) => group.key === 'finished')
  const groups = unread ? [...regrouped, { key: 'finished' as const, label: groupLabel.finished, runs: [], count: 0 }] : regrouped
  const ctx = useStateContext()
  const hydrated = useStore((s) => s.hydrated)
  const error = useStore((s) => (s.hydrated ? null : s.hydrationError))
  const dead = useStore((s) => s.streamDead)
  const [open, setOpen] = useState<Record<string, boolean>>({})
  const toggle = useCallback((key: string, defaultOpen = true) => {
    setOpen((current) => ({ ...current, [key]: !(current[key] ?? defaultOpen) }))
  }, [])
  const folds = { open, toggle }
  // Needs you ignores the owner filter, so it can be the only group left while the filter hides every other session.
  const filteredOut = hydrated && hiddenByOwner({ workspace, owner, ctx }) && groups.every((group) =>
    group.key === 'needs-you' && group.runs.every((tree) => [tree, ...tree.children].every((row) => (workspace !== '' && row.run.workspace_id !== workspace) || !ownedBy(ctx, row.run, owner))))
  const loading = useDelayed(!hydrated && error === null && groups.length === 0)
  const openRun = useStore((s) => (s.route.name === 'run' ? s.route.params.runId : undefined))
  const mobile = useIsMobile()
  const region = useRef<HTMLElement>(null)
  const roving = useRovingRows(region)
  const [moreBelow, setMoreBelow] = useState(false)
  const [menu, setMenu] = useState<RowMenu | null>(null)
  // A session someone else deletes takes its menu with it.
  const openID = useStore((s) => (menu?.at && s.runs[menu.runID] ? menu.runID : undefined))
  const rowMenu = useMemo(() => ({ openID, open: (runID: string, at: MenuPoint) => setMenu({ runID, at }) }), [openID])
  const measure = useCallback(() => {
    const el = region.current
    if (el) setMoreBelow(el.scrollHeight - el.scrollTop - el.clientHeight > 1)
  }, [])
  useEffect(() => {
    const el = region.current
    if (!el) return
    const observer = new ResizeObserver(measure)
    observer.observe(el)
    if (el.firstElementChild) observer.observe(el.firstElementChild)
    return () => observer.disconnect()
  }, [measure])

  return (
    <section
      ref={region}
      id="sidebar-runs"
      aria-label="Sessions"
      className={cn(
        '-mx-1 min-h-0 flex-1 overflow-y-auto px-1 pb-2.5 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden',
        // At 1x scale Chromium scrolls a list on the compositor only over an opaque fill, where its text stays sharp;
        // over a clear one it paints the list again on every frame of a scroll.
        !mobile && 'bg-chrome',
        moreBelow && '[mask-image:linear-gradient(to_bottom,black_calc(100%-2rem),transparent)]',
      )}
      onScroll={measure}
      onFocus={roving.onFocus}
      onKeyDown={roving.onKeyDown}
    >
      <RowMenuContext value={rowMenu}>
      <RunDetailsGroup className="relative">
        <SlidingIndicator activeKey={openRun} className="rounded-control bg-selection" />
        {groups.length === 0 && (
          error !== null ? (
            <p className="px-1.5 py-1 text-ui-sm text-muted">{dead ? error : 'Cannot reach the server. Retrying.'}</p>
          ) : loading ? (
            <LoadingRuns />
          ) : hydrated && !filteredOut && (
            <p className="px-1.5 py-1 text-ui-sm text-muted">No sessions yet.</p>
          )
        )}
        {groups.map((group, index) => <Group key={group.key} first={index === 0} group={group} folds={folds} />)}
        {filteredOut && <OwnerHiddenLine className="px-1.5 pt-2.5 pb-1" />}
      </RunDetailsGroup>
      </RowMenuContext>
      {menu && <RowMenuHost key={menu.runID} menu={menu} onClose={() => setMenu((current) => current && { ...current, at: null })} />}
    </section>
  )
}

const loadingWidths = ['w-3/5', 'w-3/4', 'w-1/2', 'w-2/3', 'w-1/2', 'w-3/5']

// The sidebar is chrome, which a default skeleton matches, so these draw one step up.
const bar = 'bg-hover-chrome after:via-raised'

function LoadingRuns() {
  return (
    <div role="status" aria-label="Loading sessions" className="flex flex-col gap-px">
      {loadingWidths.map((width, row) => (
        <div key={row} className="flex h-(--row-height) items-center gap-2 pr-1.5 pl-1">
          <Skeleton className={cn(bar, 'size-3.5 shrink-0 rounded-full')} />
          <Skeleton className={cn(bar, 'h-3', width)} />
          <Skeleton className={cn(bar, 'ml-auto h-3 w-6 shrink-0')} />
        </div>
      ))}
    </div>
  )
}

// --trunk is the x of the root's status mark centre and --wire the y of the child's. The defaults are a sidebar
// row's: its 4px padding plus half the 14px mark, and half the row's height.
export const connectors = cn(
  'relative pl-[calc(var(--trunk,--spacing(2.75))+--spacing(2.75))]',
  'before:absolute before:top-0 before:left-[calc(var(--trunk,--spacing(2.75))-0.5px)] before:h-[calc(var(--wire,50%)+0.5px)] before:w-[calc(--spacing(2.75)+0.5px)] before:border-b before:border-l before:border-icon-faint',
  'after:absolute after:top-[calc(var(--wire,50%)+0.5px)] after:bottom-0 after:left-[calc(var(--trunk,--spacing(2.75))-0.5px)] after:border-l after:border-icon-faint last:after:hidden',
)

// Turn ended and Finished: review sit above Working, so each shows a few rows and offers the rest.
const cappedRows = 3

const quietRow = 'h-6.5 w-full justify-start rounded-control-sm pr-1.5 pl-6.5 coarse:h-11 coarse:pr-1.5 coarse:pl-6.5 text-ui-sm text-icon-faint hover:not-aria-disabled:text-text hover:not-aria-disabled:no-underline'

function Group({ group, first, folds }: { group: ListGroup; first: boolean; folds: Folds }) {
  const listID = `sidebar-group-${group.key}`
  const expanded = folds.open[group.key] ?? true
  const toggled = group.key in folds.open
  const allKey = `all:${group.key}`
  const all = folds.open[allKey] ?? false
  // Finished counts the rows the server has not been asked for too.
  const older = useOlderRuns(useStore((s) => s.activeWorkspace), false)
  const count = group.key === 'finished' ? group.count + older.left : group.count
  const capped = group.key === 'review' || group.key === 'ended'
  // A session on screen stays listed past the cap, with the family it is in.
  const openIDs = useStore(useShallow((s) => group.runs
    .filter((tree) => [tree, ...tree.children, ...(tree.settled ?? [])].some((row) => onScreen(s, row.run.id)))
    .map((tree) => tree.run.id)))
  const few = capped ? group.runs.filter((tree, index) => index < cappedRows || openIDs.includes(tree.run.id)) : group.runs
  const extra = group.runs.length - few.length
  const runs = all ? group.runs : few
  const more = all ? 'Show less' : `${extra} more`
  return (
    <div className={cn(!first && 'mt-1.5')}>
      <h2>
        <Button
          variant="ghost"
          size="sm"
          aria-expanded={expanded}
          aria-controls={listID}
          onClick={() => folds.toggle(group.key)}
          className={cn(focusRingInset, 'group/head w-full justify-start gap-1 rounded-control-sm px-1.5 text-ui-sm font-normal text-icon-faint hover:not-aria-disabled:bg-transparent hover:not-aria-disabled:text-muted')}
        >
          <span className="truncate">{group.label}</span>
          <ChevronRight
            aria-hidden
            className={cn('size-3', chevronTurn, expanded && 'invisible rotate-90 group-hover/head:visible group-focus-visible/head:visible')}
          />
          <span className={cn('ml-auto pr-0.5 tabular-nums', group.key === 'needs-you' && 'font-medium text-state-needs-you')}>{count}</span>
        </Button>
      </h2>
      <ul id={listID} hidden={!expanded} className={cn('flex flex-col gap-px', toggled && 'animate-fade-in motion-reduce:animate-none')}>
        {expanded && group.key === 'needs-you' && <MergesRow />}
        {expanded && runs.map((tree) => <li key={tree.run.id}><RunFamily tree={tree} group={group.key} folds={folds} /></li>)}
        {expanded && group.key === 'needs-you' && <Mentions />}
        {expanded && extra > 0 && (
          <li>
            <Button variant="quiet" className={quietRow} aria-label={`${more}, ${group.label}`} aria-controls={listID} aria-expanded={all} onClick={() => folds.toggle(allKey, false)}>
              {more}
            </Button>
          </li>
        )}
        {expanded && group.key === 'finished' && older.left > 0 && (
          <li>
            <Button variant="quiet" className={quietRow} disabled={older.reading} onClick={older.more}>
              Show older ({older.left})
            </Button>
          </li>
        )}
      </ul>
    </div>
  )
}

function RunFamily({ tree, group, folds }: { tree: RunTree; group: ListGroup['key']; folds: Folds }) {
  const settled = tree.settled ?? []
  const unread = tree.childRuns?.unread ?? 0
  const foldable = tree.children.filter((child) => group !== 'needs-you' || !child.needsYou).length
  const { open, toggle } = folds
  const familyKey = `family:${tree.run.id}`
  const settledKey = `settled:${tree.run.id}`
  const expanded = open[familyKey] ?? true
  const settledShown = open[settledKey] ?? false
  const toggleFamily = useCallback(() => toggle(familyKey), [toggle, familyKey])
  const shown = expanded ? tree.children : tree.children.filter((child) => child.needsYou)
  const listed = expanded || foldable === 0
  const finished = listed ? settled : []
  // The finished subsessions the store has not read: opening the list reads their newest page.
  const older = listed ? unread : 0
  const parents = useMemo(() => [tree.run.id], [tree.run.id])
  const subsessions = useSubsessions(parents, older > 0 && settledShown)
  const openID = useStore((s) => settled.find((row) => onScreen(s, row.run.id))?.run.id)
  return (
    <>
      <RunRowItem tree={tree} subsessions={foldable} expanded={expanded} onToggle={toggleFamily} />
      {shown.length + finished.length + older > 0 && (
        <ul aria-label={`Sessions in ${runLabel(tree.run)}`} className="flex flex-col gap-px">
          {shown.map((child) => (
            <li key={child.run.id} className={connectors}>
              <RunRowItem tree={{ ...child, children: [] }} />
            </li>
          ))}
          {finished.length + older > 0 && (
            <li className={cn(connectors, 'flex h-6.5 items-center coarse:h-11')}>
              <Button variant="quiet" size="sm" className="ml-1 gap-1 text-ui-sm text-icon-faint hover:not-aria-disabled:no-underline" aria-expanded={settledShown} onClick={() => toggle(settledKey, false)}>
                <ChevronRight className={cn('size-3', chevronTurn, settledShown && 'rotate-90')} />
                {settledShown ? 'Hide finished' : `${finished.length + older} finished`}
              </Button>
            </li>
          )}
          {finished.filter((child) => settledShown || child.run.id === openID).map((child) => (
            <li key={child.run.id} className={connectors}>
              <RunRowItem tree={{ ...child, children: [] }} />
            </li>
          ))}
          {settledShown && older > 0 && (
            <li className={cn(connectors, 'flex h-6.5 items-center coarse:h-11')}>
              <Button variant="quiet" size="sm" className="ml-1 text-ui-sm text-icon-faint hover:not-aria-disabled:no-underline" disabled={subsessions.reading} onClick={() => subsessions.more(tree.run.id)}>
                Show older ({older})
              </Button>
            </li>
          )}
        </ul>
      )}
    </>
  )
}

function MergesRow() {
  const waiting = useAccountNeeds().merges.length
  if (waiting === 0) return null
  return (
    <li>
      <ListRow data-run-row="" leading={<StatusMark tone="needs-you" />} className={rowClass} onClick={() => reopen('sign-ins', null)}>
        {waiting === 1 ? 'A merge proposal' : `${waiting} merge proposals`} waiting for you
      </ListRow>
    </li>
  )
}

/** The messages that mention the viewer, in every workspace, under a head of their own. */
function Mentions() {
  const mentions = useMentions()
  if (mentions.length === 0) return null
  return (
    <li>
      <h3 className="flex h-6.5 items-center gap-2 pr-1.5 pl-1 text-ui-sm text-icon-faint">
        <AtSign aria-hidden className="size-3.5 shrink-0" />
        Mentions
      </h3>
      <ul aria-label="Mentions" className="flex flex-col gap-px">
        {mentions.map((mention) => <li key={mention.message_id}><MentionRow mention={mention} /></li>)}
      </ul>
    </li>
  )
}

function MentionRow({ mention }: { mention: AttentionMention }) {
  const name = useStore((s) => memberName(s, mention.from))
  const member = useStore((s) => resolveMember(s, mention.from).member)
  const label = useClockText((now) => `${name} mentioned you in ${mention.title} · ${timeAgo(mention.since, now)}`)
  const read = async () => {
    await markMentionsSeen([mention.message_id])
    const error = useAttention.getState().mentionErrors[mention.message_id]
    if (error) toast.error(error)
  }
  return (
    <ListRow
      data-run-row=""
      aria-label={label}
      title={mention.body}
      className={rowClass}
      leading={<Avatar name={name} member={member} className="size-3.5 bg-transparent" />}
      trailing={<RelativeTime at={mention.since} compact title={undefined} className="text-icon-faint group-focus-within/row:hidden group-hover/row:hidden" />}
      hoverAction={(
        <Button variant="ghost" size="icon-sm" tabIndex={-1} label="Mark as read" onClick={() => void read()}>
          <Check />
        </Button>
      )}
      onClick={() => openMention(mention)}
    >
      <span className="inline-block max-w-[45%] truncate align-top font-semibold text-unread">{name}</span>
      <span className="text-muted"> / {mention.title}</span>
    </ListRow>
  )
}

function RunRowItem({ tree, subsessions = 0, expanded, onToggle }: { tree: RunTree; subsessions?: number; expanded?: boolean; onToggle?: () => void }) {
  return (
    <RunRow
      runID={tree.run.id}
      state={tree.state}
      waiting={tree.needsYou !== undefined}
      reason={tree.reason}
      next={tree.next}
      cause={tree.cause}
      wait={tree.wait}
      since={tree.since}
      workspaceName={tree.workspaceName}
      counts={tree.childRuns ? `${childRunsText(tree.childRuns)} / ${childRunCounts(tree.childRuns)}` : ''}
      childCount={tree.childRuns && childRunCount(tree.childRuns)}
      subsessions={subsessions}
      expanded={expanded}
      onToggle={onToggle}
    />
  )
}

const RunRow = memo(function RunRow({ runID, ...shown }: {
  runID: string
  state: PresentationState
  waiting: boolean
  reason: string
  next?: string
  cause?: StateCause
  wait?: RunWait
  since: string
  workspaceName?: string
  counts: string
  childCount?: number
  subsessions: number
  expanded?: boolean
  onToggle?: () => void
}) {
  const run = useRun(runID)
  return run ? <RunRowButton run={run} {...shown} /> : null
})

const names = new Intl.ListFormat(undefined, { type: 'conjunction' })

const rowClass = 'hover:bg-hover-chrome [&>button]:pr-1.5 [&>button]:pl-1'

function RunRowButton({ run, state, waiting, reason, next, cause, wait, since, workspaceName, counts, childCount, subsessions, expanded, onToggle }: {
  run: RunRecord
  state: PresentationState
  waiting: boolean
  reason: string
  next?: string
  cause?: StateCause
  wait?: RunWait
  since: string
  workspaceName?: string
  counts: string
  childCount?: number
  subsessions: number
  expanded?: boolean
  onToggle?: () => void
}) {
  const navigate = useStore((s) => s.navigate)
  const mobile = useIsMobile()
  const self = useStore((s) => s.info?.member.id)
  const selected = useStore((s) => isRunRoute(s.route, run.id))
  const shown = useStore((s) => onScreen(s, run.id))
  const coarse = useMediaQuery(coarsePointer)
  const beside = !coarse && !mobile
  const dragFrom = useTileDrag()
  const lifted = useStore((s) => s.tileDrag?.runId === run.id && !s.tileDrag.tabId && !s.tileDrag.view)
  const title = runLabel(run)
  const unopened = run.finish_unopened === true && (state === 'ready' || groupOf({ state, cause, wait }) === 'finished')
  const active = state === 'working' || state === 'waiting-agents' || state === 'waiting-ci' || state === 'waiting-tools'
  const recedes = !waiting && !unopened && (!active || run.member_id !== self)
  const quiet = recedes && !selected && !lifted
  const members = useStore((s) => s.members)
  const mergedInto = useStore((s) => s.mergedInto)
  const people = useRunPeople(run)
  const exactTime = useId()
  const rowMenu = use(RowMenuContext)
  const menuOpen = rowMenu.openID === run.id
  const resumes = useRowResumes(run)
  const name = (id: string) => memberName({ members, mergedInto }, id)
  const controller = run.controller_member_id
  const watching = people.filter((id) => id !== controller).map((id) => (id === self ? 'you' : name(id)))
  const theirs = run.member_id !== self
  const placement = usePlacement(run)
  // The name carries the age and a wait's "checked" age, so it is read from the clock whole.
  const label = useClockText((now) => {
    const words = stateWords({ state, reason, cause, wait }, undefined, now)
    return [
      words.label,
      workspaceName,
      title,
      words.detail,
      run.warning,
      counts,
      placement && `on ${placement.name}${placement.state === 'lost' ? ', gone' : placement.state === 'unreachable' ? ', unreachable' : ''}`,
      unopened && 'Not opened yet',
      timeAgo(since, now),
      run.member_id === self ? 'your session' : `${name(run.member_id)}'s session`,
      controller
        ? controller === self ? 'you control' : `${name(controller)} controls`
        : controller === '' && people.length > 0 && !isTerminal(run.status) && 'nobody controls',
      watching.length > 0 && `${names.format(watching)} watching`,
    ].filter(Boolean).join(' · ')
  })
  const actions = resumes || waiting || beside
  const mark = <StatusMark tone={toneOf({ state, wait })} mark={markOf({ state, cause })} />
  // The row's quick actions take the meta's place under the pointer or the keyboard, and at rest on a coarse pointer.
  const meta = (
    <span
      className={cn(
        'flex items-center gap-1.75 text-ui-sm tabular-nums',
        // Faint text fails on the selection fill; a receding row's time recedes with its title.
        selected || shown ? 'text-muted' : quiet ? 'text-recede' : 'text-icon-faint',
        actions && 'group-focus-within/row:hidden group-hover/row:hidden',
        (resumes || waiting) && 'coarse:hidden',
      )}
    >
      {run.protected && <ProtectedMark />}
      {!mobile && <MachineLabel run={run} mark />}
      {childCount !== undefined && (
        <span className="flex items-center gap-0.5" title={counts}>
          <Network aria-hidden className="size-3" />
          {childCount}
        </span>
      )}
      {state === 'waiting' && reason === 'Waiting: ignored on this device' && <span>Ignored</span>}
      <RelativeTime at={since} compact title={undefined} />
      <AgentGlyph agent={run.harness} className="size-3.25" />
      {theirs && <Avatar name={name(run.member_id)} member={resolveMember({ members, mergedInto }, run.member_id).member} className="size-3.5 bg-transparent" />}
    </span>
  )
  return (
    <div
      data-indicator-key={run.id}
      onContextMenu={mobile ? undefined : (event) => {
        // Shift and a right-click keeps the browser's own menu; Shift+F10 is the keyboard's way to this one.
        if ((event.shiftKey && event.button === 2) || (event.nativeEvent as PointerEvent).pointerType === 'touch') return
        event.preventDefault()
        rowMenu.open(run.id, { x: event.clientX, y: event.clientY, returnTo: null })
      }}
    >
    <RunDetails run={run} state={state} waiting={waiting} reason={reason} next={next} cause={cause} wait={wait} since={since} counts={counts} people={people} label={label} held={rowMenu.openID !== undefined}>
      <ListRow
        data-run-row={run.id}
        aria-label={label}
        aria-describedby={exactTime}
        aria-current={selected ? 'page' : undefined}
        selected={shown && !selected}
        // The open session's fill is the list's one indicator, which glides from row to row.
        className={cn(rowClass, selected ? 'hover:bg-transparent' : shown && 'hover:bg-selection', menuOpen && !selected && !shown && 'bg-hover-chrome', subsessions > 0 && '[&>button]:pl-2')}
        onClick={() => navigate('run', { runId: run.id })}
        onPointerDown={beside ? dragFrom({ runId: run.id }) : undefined}
        onKeyDown={beside ? (event) => {
          if (event.key !== 'Enter' || !(event.metaKey || event.ctrlKey)) return
          event.preventDefault()
          openToSide(run.id)
        } : undefined}
        leading={subsessions > 0 ? undefined : mark}
        leadingAction={subsessions > 0 && (
          <span className="flex shrink-0 items-center pl-1">
            <Button
              variant="ghost"
              size="icon-sm"
              label={`${expanded ? 'Collapse' : 'Expand'} ${subsessions} subsession${subsessions === 1 ? '' : 's'}`}
              aria-expanded={expanded}
              onClick={(event) => {
                event.stopPropagation()
                onToggle?.()
              }}
              // The box stays 14px so the mark sits where other rows draw it; its chevron takes the mark's place under the pointer.
              // The mark's wrapper is a flex box: in a line box the mark would sit on the text's baseline, off the row's centre.
              className="group/fold size-3.5 rounded-chip after:-inset-1.5 hover:not-aria-disabled:bg-transparent coarse:size-3.5 coarse:after:-inset-3.75"
            >
              <span className="flex group-hover/fold:hidden group-focus-visible/fold:hidden">{mark}</span>
              <ChevronRight aria-hidden data-slot="chevron" className={cn('hidden size-3 text-text group-hover/fold:block group-focus-visible/fold:block', chevronTurn, expanded && 'rotate-90')} />
            </Button>
          </span>
        )}
        // A phone's quick action takes the meta's place, never the machine's.
        trailing={mobile ? <span className="flex items-center gap-1.75 text-muted"><MachineLabel run={run} className="max-w-44" />{meta}</span> : meta}
        hoverAction={actions && (
          <>
            {resumes && <ResumeAction run={run} />}
            {waiting && <AnswerButton run={run} resumes={resumes} labelled={coarse} />}
            {beside && (
              <Button variant="ghost" size="icon-sm" tabIndex={-1} label="Open to the side" hint={`Open to the side / ${formatKeys('$mod+Enter')}`} onClick={() => openToSide(run.id)}>
                <Columns2 />
              </Button>
            )}
          </>
        )}
      >
        {workspaceName && (
          <>
            <span className={cn('inline-block max-w-[45%] truncate align-top', quiet ? 'text-recede' : 'text-muted')}>{workspaceName}</span>
            <span className={quiet ? 'text-recede' : 'text-muted'}> / </span>
          </>
        )}
        <span className={cn(selected ? 'font-medium' : !recedes && 'font-semibold', quiet ? 'text-recede group-hover/row:text-text' : lifted ? 'text-muted' : !recedes && !selected && 'text-unread')}>{title}</span>
        <span id={exactTime} className="sr-only">{new Date(since).toLocaleString()}</span>
      </ListRow>
    </RunDetails>
    </div>
  )
}

function ResumeAction({ run }: { run: RunRecord }) {
  const { label, busy, act } = useRowResume(run)
  const stale = useStale()
  const released = !isTerminal(run.status) && run.sandbox?.released_at
  const since = useClockText((now) => (released ? clockTime(released, now) : ''))
  return (
    <Button variant="ghost" size="icon-sm" tabIndex={-1} label={label} hint={since ? `${label} / No sandbox since ${since}` : undefined} busy={busy} disabled={stale} onClick={act}>
      <Play />
    </Button>
  )
}

/** Touch shows no tooltip, so there the action is its word. */
function AnswerButton({ run, resumes, labelled }: { run: RunRecord; resumes: boolean; labelled: boolean }) {
  const navigate = useStore((s) => s.navigate)
  const ctx = useStateContext()
  const condition = needsYou(run, ctx)
  if (!condition) return null
  const action = condition.action(run)
  if (resumes && opensOnly(action)) return null
  const answer = () => {
    if (action.kind === 'reply') navigate('run', { runId: run.id, view: 'session', focus: 'composer' }, { remember: false })
    else {
      const route = needsYouRoute(run, ctx)
      navigate(route.name, route.params, { remember: false })
    }
  }
  return labelled ? (
    <Button variant="primary" size="sm" tabIndex={-1} className={cn('relative coarse:h-8', coarseTarget)} onClick={answer}>{action.label}</Button>
  ) : (
    <Button variant="ghost" size="icon-sm" tabIndex={-1} label={action.label} onClick={answer}>
      {action.kind === 'reply' ? <MessageSquare /> : <ArrowUpRight />}
    </Button>
  )
}
