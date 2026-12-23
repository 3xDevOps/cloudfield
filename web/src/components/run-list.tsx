import { type ComponentProps, useMemo, useState } from 'react'
import { ChevronRight, LayoutGrid } from '@/components/icons'
import { RunInputIndicator } from '@/components/run-input-indicator'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Avatar } from '@/components/ui/avatar'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { CardControls, CardTitle } from '@/components/ui/card'
import { EmptyState } from '@/components/ui/empty-state'
import { RelativeTime } from '@/components/ui/relative-time'
import { Skeleton } from '@/components/ui/skeleton'
import { StateBadge } from '@/components/ui/status-dot'
import { useClock } from '@/lib/clock'
import { useDelayed } from '@/lib/hooks'
import { branchLabel } from '@/lib/repos'
import { markOf, runLabel, stateTitle, stateWords, toneOf } from '@/lib/status'
import { chevronTurn, cn } from '@/lib/utils'
import { useStore } from '@/store'
import type { RunRow } from '@/store/selectors'
import { rootKey, runKey, runParents } from '@/routes/board/map-layout'
import { connectors } from '@/components/shell/sidebar-runs'
import { ResumeIfAllowed } from '@/routes/board/card-action'

/** Session, owner, status and changed; a table narrower than 48rem wraps each row, its cells on a line under the title. */
const columns = '@min-[48rem]:grid @min-[48rem]:grid-cols-[minmax(0,1fr)_144px_176px_96px] @min-[48rem]:items-center @min-[48rem]:gap-x-2.5'

function Table({ children, ...props }: ComponentProps<'div'>) {
  return (
    <div className="@container flex min-w-0 flex-col overflow-hidden rounded-card bg-canvas shadow-card" {...props}>
      <div aria-hidden className={cn(columns, 'hidden h-9 border-b border-seam pr-2.5 pl-3.5 text-ui-sm text-icon-faint')}>
        <span>Session</span>
        <span>Owner</span>
        <span>Status</span>
        <span className="text-right">Changed</span>
      </div>
      {children}
    </div>
  )
}

export function RunList({ runs, empty }: { runs: RunRow[]; empty: string }) {
  const hydrated = useStore((s) => s.hydrated)
  const error = useStore((s) => (s.hydrated ? null : s.hydrationError))
  const dead = useStore((s) => s.streamDead)
  const [expanded, setExpanded] = useState<Record<string, boolean>>({})
  const tree = useMemo(() => nestWorkers(runs), [runs])
  const open = (row: RunRow) => expanded[row.run.id] ?? true
  const shown = (row: RunRow, workers: RunRow[]) => open(row) ? workers : workers.filter((worker) => worker.needsYou)
  const unreachable = error !== null
  const loading = useDelayed(!hydrated && !unreachable && runs.length === 0)

  if (runs.length === 0) {
    if (unreachable) {
      // A dead token is not an unreachable server: nothing retries, only a fresh token helps.
      return (
        <Callout tone="failed" role="alert">
          <span className="break-words whitespace-pre-wrap">{dead ? error : 'Cannot reach the server. Retrying.'}</span>
        </Callout>
      )
    }
    if (loading) {
      return (
        <Table role="status" aria-label="Loading sessions">
          {[0, 1, 2].map((row) => (
            <div key={row} className="flex h-13.5 flex-col justify-center gap-2 pr-2.5 pl-3.5">
              <Skeleton className="h-2.5 w-3/5 rounded-full" />
              <Skeleton className="h-2.5 w-2/5 rounded-full" />
            </div>
          ))}
        </Table>
      )
    }
    return hydrated ? (
      <EmptyState framed icon={<LayoutGrid />} title={empty}>
        New sessions will appear here as soon as they are launched.
      </EmptyState>
    ) : null
  }

  return (
    <Table>
      <ul className="flex min-w-0 flex-col">
        {tree.map(({ row, workers }) => (
          <li key={row.run.id} className="border-t border-seam first:border-t-0">
            <Row
              row={row}
              parent={workers.length > 0}
              toggle={
                foldable(workers) > 0
                  ? {
                      count: foldable(workers),
                      expanded: open(row),
                      onToggle: () => setExpanded((prev) => ({ ...prev, [row.run.id]: !open(row) })),
                    }
                  : undefined
              }
            />
            {workers.length > 0 && (
              <ul
                id={workersID(row.run.id)}
                hidden={shown(row, workers).length === 0}
                aria-label={`Subsessions of ${runLabel(row.run)}`}
                className="[--trunk:--spacing(6.5)] [--wire:--spacing(4.5)] coarse:[--trunk:--spacing(9)]"
              >
                {shown(row, workers).map((worker) => (
                  <li key={worker.run.id} className={cn(connectors, 'pl-0')}>
                    <Row row={worker} nested />
                  </li>
                ))}
              </ul>
            )}
          </li>
        ))}
      </ul>
    </Table>
  )
}

/** Workers and child runs at any depth list under their root, in the order given. */
function nestWorkers(runs: RunRow[]): { row: RunRow; workers: RunRow[] }[] {
  const parents = runParents(runs)
  const nodes = new Map(runs.map((row) => [runKey(row), { row, workers: [] as RunRow[] }]))
  const top = new Set<{ row: RunRow; workers: RunRow[] }>()
  for (const row of runs) {
    const key = runKey(row)
    const root = nodes.get(rootKey(key, parents))!
    if (root.row !== row) root.workers.push(row)
    top.add(root)
  }
  return [...top]
}

const foldable = (workers: RunRow[]) => workers.filter((worker) => !worker.needsYou).length

const workersID = (runID: string) => `workers-${runID}`

function Row({
  row: { run, state, reason, next, cause, wait, since, owner },
  parent,
  toggle,
  nested,
}: {
  row: RunRow
  parent?: boolean
  nested?: boolean
  toggle?: { count: number; expanded: boolean; onToggle: () => void }
}) {
  const navigate = useStore((s) => s.navigate)
  const now = useClock()
  const words = stateWords({ state, reason, cause, wait }, undefined, now)
  const branch = branchLabel(run)
  const title = stateTitle({ state, reason, next, cause, wait }, since, now)
  const ownerName = owner?.display_name ?? run.member_id
  return (
    <div
      // The state, detail and time sit above the title's overlay for their tooltips and still open the session.
      onClick={(event) => {
        if (!(event.target as Element).closest('button, [data-run-navigation-exempt]')) navigate('run', { runId: run.id })
      }}
      className={cn(
        columns,
        'relative flex min-w-0 flex-col gap-1.5 py-2 pr-2.5 pl-3.5 transition-colors hover:bg-hover motion-reduce:transition-none @min-[48rem]:min-h-13.5',
        // The tree lines stay in the indent, outside the row's hover fill.
        nested && 'ml-[calc(var(--trunk)+--spacing(2.75))] pl-1.5',
      )}
    >
      <div className="flex min-w-0 items-center gap-2">
        {toggle ? (
          <CardControls>
            <Button
              variant="ghost"
              size="icon-sm"
              label={`${toggle.expanded ? 'Hide' : 'Show'} ${toggle.count} subsession${toggle.count === 1 ? '' : 's'}`}
              aria-expanded={toggle.expanded}
              aria-controls={workersID(run.id)}
              onClick={toggle.onToggle}
            >
              <ChevronRight className={cn(chevronTurn, toggle.expanded && 'rotate-90')} />
            </Button>
          </CardControls>
        ) : parent && <span aria-hidden className="size-6 shrink-0 coarse:size-11" />}
        <div className="flex min-w-0 flex-1 flex-col gap-0.5">
          <CardTitle onOpen={() => navigate('run', { runId: run.id })} className="leading-5 after:rounded-none">
            {runLabel(run)}
          </CardTitle>
          <span className="flex min-w-0 items-center gap-2 text-ui-sm text-icon-faint">
            <span className="flex shrink-0 items-center gap-1.5">
              <AgentGlyph agent={run.harness} className="size-3.25 text-muted" />
              {run.model ? `${run.harness} / ${run.model}` : run.harness}
            </span>{' '}
            {/* Above the title's overlay, so the branch can be selected and copied. */}
            <CardControls className={cn('block shrink truncate', branch && 'font-code select-text')} title={branch || undefined} data-run-navigation-exempt={branch ? '' : undefined}>
              {branch || 'No branch assigned'}
            </CardControls>
          </span>
          {words.detail && <CardControls className="block w-fit max-w-full text-ui-sm break-words text-muted" title={title}>{words.detail}</CardControls>}
          {words.still && <CardControls className="block w-fit max-w-full text-ui-sm break-words text-muted" title={title}>{words.still}</CardControls>}
        </div>
        <CardControls className="empty:hidden">
          <ResumeIfAllowed run={run} />
        </CardControls>
      </div>
      {/* Stacked, the facts share the line under the title; in the table each is a column of its own. */}
      <div className="flex min-w-0 items-center gap-3 @min-[48rem]:contents">
        <span className="flex min-w-0 items-center gap-1.5 text-ui-sm text-muted">
          <Avatar name={ownerName} member={owner} size="header" />
          <span aria-hidden className="truncate">{ownerName}</span>
        </span>
        <CardControls className="shrink-0 justify-self-start">
          <StateBadge tone={toneOf({ state, wait })} mark={markOf({ state, cause })} title={title}>{words.label}</StateBadge>
          <RunInputIndicator run={run} />
        </CardControls>
        <CardControls className="ml-auto shrink-0 justify-self-end @min-[48rem]:ml-0">
          <RelativeTime compact at={since} aria-label={new Date(since).toLocaleString()} className="text-ui-sm whitespace-nowrap text-muted tabular-nums" />
        </CardControls>
      </div>
    </div>
  )
}
