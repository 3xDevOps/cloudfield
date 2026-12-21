import { useContext, useEffect, useRef } from 'react'
import { ClipboardCheck } from '@/components/icons'
import { OwnerFilter } from '@/components/owner-filter'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Avatar } from '@/components/ui/avatar'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { CountBadge } from '@/components/ui/count-badge'
import { EmptyState } from '@/components/ui/empty-state'
import { Kbd } from '@/components/ui/kbd'
import { ListRow } from '@/components/ui/list-row'
import { RelativeTime } from '@/components/ui/relative-time'
import { Skeleton } from '@/components/ui/skeleton'
import { StatusMark } from '@/components/ui/status-dot'
import { ViewHeader } from '@/components/view-header'
import { useIsMobile } from '@/lib/breakpoints'
import { useDelayed } from '@/lib/hooks'
import { useKeybindings } from '@/lib/keybindings'
import { markOf, runLabel, stateName, toneOf } from '@/lib/status'
import { redirectRoute } from '@/lib/url-state'
import { cn } from '@/lib/utils'
import { agentDisplayNames, useAgentList } from '@/routes/agents/use-agents'
import { SessionChanges } from '@/routes/board/run-card'
import { summarizePR, usePullRequest } from '@/routes/diff/publish-pr'
import { registerRoute, type RouteProps } from '@/routes/registry'
import { useReviewQueue, useStillWorking } from '@/routes/review/queue'
import { Result } from '@/routes/review/result'
import { useStore } from '@/store'
import { CoveredRoute, ownerFilterOf } from '@/store/hooks'
import { ownedBy, type RunRow } from '@/store/selectors'

const rowButton = '[data-slot=list-row] > button'

/**
 * Finished sessions that wait for a person's decision, across every workspace: the list, and beside it the one open
 * with its result and the decision. A phone shows the list, then the open one as a screen of its own.
 */
function Review({ params }: RouteProps) {
  const mobile = useIsMobile()
  const { ready, later } = useReviewQueue()
  const listed = [...ready, ...later]
  // A decided session stays open after it leaves the list, unless the owner filter now hides it.
  const selected = useStore((s) => {
    const run = params.runId ? s.runs[params.runId] : undefined
    return run && ownedBy(s, run, ownerFilterOf(s)) ? run : undefined
  })
  const hydrated = useStore((s) => s.hydrated)
  const error = useStore((s) => (s.hydrated ? null : s.hydrationError))
  const dead = useStore((s) => s.streamDead)
  const navigate = useStore((s) => s.navigate)
  const list = useRef<HTMLDivElement>(null)
  const reading = !hydrated && listed.length === 0
  const loading = useDelayed(reading && error === null)
  const first = listed[0]?.run.id
  const at = listed.findIndex((row) => row.run.id === params.runId)
  const next = listed[at + 1]?.run

  // A window wide enough for both opens the newest at once; the address names it, so opening it counts as opening the result.
  // Under New session the address is New session's until the page shows again.
  const covered = useContext(CoveredRoute) !== null
  useEffect(() => {
    if (!mobile && !covered && !selected && first) redirectRoute(useStore, { name: 'review', params: { runId: first } })
  }, [mobile, covered, selected, first])

  const open = (runId: string) => navigate('review', { runId })
  const step = (by: number) => {
    const to = listed[Math.min(Math.max(at + by, 0), listed.length - 1)]
    if (!to) return
    open(to.run.id)
    list.current?.querySelector<HTMLElement>(`[data-run-id="${to.run.id}"] ${rowButton}`)?.focus()
  }
  useKeybindings('review', { 'review-next': () => step(1), 'review-previous': () => step(-1) })

  const head = <ViewHeader title="Review" actions={<OwnerFilter />} />
  if (error !== null && listed.length === 0 && !selected) {
    return (
      <div className="flex h-full min-w-0 flex-col">
        {head}
        <div className="px-4 pt-3">
          <Callout role="alert" tone="failed" title="Cannot reach the server">{dead ? error : 'Retrying.'}</Callout>
        </div>
      </div>
    )
  }
  if (hydrated && listed.length === 0 && !selected) {
    return (
      <div className="flex h-full min-w-0 flex-col">
        {head}
        <Nothing />
      </div>
    )
  }
  const queue = (
    <div ref={list} data-review-list className="flex min-h-0 flex-1 flex-col overflow-y-auto px-2 pt-1 pb-3">
      {reading ? loading && <Loading /> : (
        <>
          <Group label="To review" rows={ready} selected={params.runId} onOpen={open} empty="Nothing else to review" />
          {later.length > 0 && <Group label="Kept for later" rows={later} selected={params.runId} onOpen={open} />}
        </>
      )}
    </div>
  )
  if (mobile) {
    return (
      <div className="flex h-full min-w-0 flex-col">
        {selected ? <Result key={selected.id} run={selected} params={params} next={next} onBack={() => navigate('review')} /> : <>{head}{queue}</>}
      </div>
    )
  }
  return (
    <div className="flex h-full min-w-0 flex-col">
      {head}
      <div className="@container flex min-h-0 flex-1 border-t border-seam">
        <nav aria-label="Sessions to review" className="flex w-80 shrink-0 flex-col border-r border-seam @max-4xl:w-64">
          {queue}
          <Keys />
        </nav>
        {selected ? <Result key={selected.id} run={selected} params={params} next={next} /> : <div className="min-w-0 flex-1" />}
      </div>
    </div>
  )
}

function Group({ label, rows, selected, onOpen, empty }: { label: string; rows: RunRow[]; selected?: string; onOpen: (runId: string) => void; empty?: string }) {
  const names = agentDisplayNames(useAgentList().agents)
  return (
    <section aria-label={label} className="flex flex-col">
      <h2 className="flex h-8 shrink-0 items-center gap-2 px-2 text-ui-sm text-muted">
        {label}
        {rows.length > 0 && <CountBadge>{rows.length}</CountBadge>}
      </h2>
      {rows.length === 0 ? (
        empty && <p className="px-2 pb-2 text-ui-sm text-icon-faint">{empty}</p>
      ) : (
        <ul className="flex flex-col gap-px" onKeyDown={moveFocus}>
          {rows.map((row) => <Row key={row.run.id} row={row} agentName={names[row.run.harness]} selected={row.run.id === selected} onOpen={onOpen} />)}
        </ul>
      )}
    </section>
  )
}

/** Up and Down move between the rows of every group, Home and End to the ends; Enter opens the one in focus. */
function moveFocus(event: React.KeyboardEvent<HTMLElement>) {
  const rows = [...(event.currentTarget.closest('[data-review-list]')?.querySelectorAll<HTMLElement>(rowButton) ?? [])]
  const index = rows.indexOf(event.target as HTMLElement)
  if (index === -1) return
  const next = event.key === 'ArrowDown' ? index + 1 : event.key === 'ArrowUp' ? index - 1 : event.key === 'Home' ? 0 : event.key === 'End' ? rows.length - 1 : null
  if (next === null || !rows[next]) return
  event.preventDefault()
  rows[next].focus()
}

function Row({ row, agentName, selected, onOpen }: { row: RunRow; agentName?: string; selected: boolean; onOpen: (runId: string) => void }) {
  const { run } = row
  const self = useStore((s) => s.info?.member.id)
  const workspace = useStore((s) => s.workspaces[run.workspace_id]?.name)
  const tracked = usePullRequest(run, false)
  const pr = tracked.feedback?.pull_request
  const checks = pr && tracked.feedback ? summarizePR(pr, tracked.feedback) : undefined
  const owner = run.member_id === self ? undefined : row.owner
  const facts = [workspace, owner?.display_name].filter(Boolean)
  return (
    <li data-run-id={run.id} className="contents">
      <ListRow selected={selected} className="h-13 coarse:h-15" onClick={() => onOpen(run.id)}>
        <span className="flex min-w-0 items-start gap-2">
          <span className="flex h-5 shrink-0 items-center">
            <StatusMark tone={toneOf(row)} mark={markOf(row)} label={stateName(row)} still />
          </span>
          <span className="flex min-w-0 flex-1 flex-col gap-0.5">
            <span className={cn('truncate leading-5', selected && 'font-medium')}>{runLabel(run)}</span>
            <span className="flex h-4.5 min-w-0 items-center gap-1.5 text-ui-sm text-muted">
              <AgentGlyph agent={run.harness} className="size-3.25 text-muted" />
              <span className="sr-only">{agentName ?? run.harness}</span>
              {owner && <Avatar name={owner.display_name} member={owner} />}
              <span className="flex min-w-0">
                {facts.length > 0 && <span className="truncate">{facts.join(' / ')}</span>}
                <span className="shrink-0 whitespace-pre tabular-nums">{facts.length > 0 && ' / '}<RelativeTime compact at={run.stateChangedAt} /></span>
              </span>
            </span>
          </span>
          <span className="flex shrink-0 flex-col items-end gap-0.5 text-ui-sm text-muted">
            <span className="flex h-5 items-center gap-1.5">
              {checks && (
                <>
                  <StatusMark tone={checks.tone} label={checks.text} still />
                  <span className="max-w-24 truncate">{checks.short ?? checks.text}</span>
                </>
              )}
            </span>
            <SessionChanges runId={run.id} className="h-4.5 items-center" />
          </span>
        </span>
      </ListRow>
    </li>
  )
}

function Loading() {
  return (
    <div aria-busy className="flex flex-col gap-px px-2 pt-9">
      <Skeleton className="h-13" />
      <Skeleton className="h-13" />
      <Skeleton className="h-13" />
    </div>
  )
}

/** The keys the list answers, while single-key shortcuts are on and a mouse is in use. */
function Keys() {
  const on = useStore((s) => s.singleKeyShortcuts)
  if (!on) return null
  return (
    <p className="flex h-10 shrink-0 items-center gap-1.5 border-t border-seam px-4 text-ui-sm text-muted coarse:hidden">
      <Kbd>J</Kbd>
      <Kbd>K</Kbd>
      next and previous
    </p>
  )
}

/** Nothing waits for a decision: say how sessions arrive, and which are still on their way. */
function Nothing() {
  const working = useStillWorking()
  const navigate = useStore((s) => s.navigate)
  const workspaces = useStore((s) => s.workspaces)
  return (
    <div className="min-h-0 flex-1 overflow-y-auto pb-6 [scrollbar-gutter:stable_both-edges]">
      <div className="mx-auto flex w-full max-w-200 flex-col gap-3 px-4 sm:px-6">
        <EmptyState
          icon={<ClipboardCheck />}
          title="Nothing to review"
          action={<Button variant="secondary" size="sm" onClick={() => navigate('board')}>Open Home</Button>}
        >
          Finished sessions wait here for your decision.
        </EmptyState>
        {working.length > 0 && (
          <section aria-labelledby="review-still-working">
            <h2 id="review-still-working" className="flex h-8 items-center gap-2 px-0.5 text-ui-sm text-muted">
              Still working
              <CountBadge>{working.length}</CountBadge>
            </h2>
            <ul className="rounded-card p-1 shadow-card">
              {working.map((row) => (
                <li key={row.run.id}>
                  <ListRow
                    leading={<StatusMark tone={toneOf(row)} mark={markOf(row)} label={stateName(row)} />}
                    trailing={<RelativeTime compact at={row.run.stateChangedAt} />}
                    onClick={() => navigate('run', { runId: row.run.id })}
                  >
                    <bdi>{runLabel(row.run)}</bdi>
                    <span className="text-muted"> / <bdi>{workspaces[row.run.workspace_id]?.name ?? row.run.workspace_id}</bdi></span>
                  </ListRow>
                </li>
              ))}
            </ul>
          </section>
        )}
      </div>
    </div>
  )
}

registerRoute('review', Review)
