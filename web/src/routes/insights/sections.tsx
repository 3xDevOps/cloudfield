import { useState, type ComponentProps, type ReactNode } from 'react'
import { ExternalLink, TriangleAlert } from '@/components/icons'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { CardControls, CardTitle } from '@/components/ui/card'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { FailureCallout } from '@/components/ui/failure-callout'
import { RelativeTime } from '@/components/ui/relative-time'
import { Skeleton } from '@/components/ui/skeleton'
import { StatTile, StatUnit } from '@/components/ui/stat-tile'
import { Tooltip } from '@/components/ui/tooltip'
import { WorkspaceIcon } from '@/components/ui/workspace-icon'
import { money } from '@/lib/format'
import { useDelayed } from '@/lib/hooks'
import type { InsightsResult, InsightsRun, InsightsSuccessCount } from '@/lib/types'
import { cn, focusRing } from '@/lib/utils'
import { useStore } from '@/store'
import { ActivityChart, Swatch } from '@/routes/insights/activity-chart'
import { agentLabel, compact, duration, outcome, percent, plural, sinceLabel, tokens, type SectionLoad } from '@/routes/insights/model'

export const card = 'flex min-w-0 flex-col gap-3 rounded-card border border-transparent bg-canvas p-4 shadow-card'

export function Section({ title, aside, children }: { title: string; aside?: ReactNode; children: ReactNode }) {
  return (
    <section aria-label={title} className="flex min-w-0 flex-col gap-3">
      <div className="flex min-h-7 min-w-0 flex-wrap items-center justify-between gap-x-4 gap-y-2">
        <h2 className="text-title text-text">{title}</h2>
        {aside}
      </div>
      {children}
    </section>
  )
}

export function Panel({
  title,
  note,
  aside,
  level = 'h2',
  className,
  children,
  ...props
}: Omit<ComponentProps<'section'>, 'title'> & { title: string; note?: ReactNode; aside?: ReactNode; level?: 'h2' | 'h3' }) {
  const Heading = level
  return (
    <section aria-label={title} className={cn(card, className)} {...props}>
      <div className="flex min-w-0 flex-wrap items-start justify-between gap-x-4 gap-y-2">
        <div className="flex min-w-0 flex-col">
          <Heading className="text-ui font-medium text-text">{title}</Heading>
          {note && <p className="text-ui-sm text-muted">{note}</p>}
        </div>
        {aside}
      </div>
      {children}
    </section>
  )
}

function fraction(count: InsightsSuccessCount, unit: string): string {
  return count.finished === 0 ? `No ${unit}s finished` : `${count.succeeded} of ${plural(count.finished, unit)} merged a pull request or were marked complete`
}

function figure(text: string) {
  const space = text.lastIndexOf(' ')
  return <>{text.slice(0, space)}<StatUnit>{text.slice(space + 1)}</StatUnit></>
}

const tileGrid = 'grid grid-cols-1 gap-4 @min-[30rem]/insights:grid-cols-2 @min-[48rem]/insights:grid-cols-3'

function Tiles({ result, agentNames }: { result: InsightsResult; agentNames: Record<string, string> }) {
  const { success, outcomes, cost } = result
  const rate = percent(success.runs.succeeded, success.runs.finished)
  const top = cost.by_agent[0]
  return (
    <div className={tileGrid}>
      <StatTile label="Sessions completed" value={figure(plural(outcomes.runs.done, 'session'))}>
        <span>
          <span className="text-text tabular-nums">{outcomes.runs.failed}</span> failed / <span className="text-text tabular-nums">{outcomes.runs.abandoned}</span> abandoned
        </span>
      </StatTile>
      <StatTile label="Success rate" value={rate === null ? '-' : `${rate}%`}>
        <span>{fraction(success.runs, 'session')}</span>
      </StatTile>
      <StatTile label="Total tokens used" value={figure(tokens(cost.total_tokens))}>
        {top && cost.total_tokens > 0 ? (
          <span className="flex min-w-0 items-start gap-1.5">
            <span className="flex h-lh shrink-0 items-center"><AgentGlyph agent={top.harness} className="size-3.25" /></span>
            <span>{agentNames[top.harness] ?? top.harness} used {percent(top.total_tokens, cost.total_tokens)}% of the {tokens(cost.total_tokens)}</span>
          </span>
        ) : (
          <span>{outcomes.runs.done + outcomes.runs.failed + outcomes.runs.abandoned > 0 ? 'No tokens reported' : 'No sessions ended'}</span>
        )}
        {cost.unmetered_runs > 0 && <span>{plural(cost.unmetered_runs, 'session')} did not report tokens</span>}
      </StatTile>
    </div>
  )
}

export function StatsSection({
  title,
  load,
  onRetry,
  team,
  agentNames,
}: {
  title: string
  load: SectionLoad
  onRetry: () => void
  team: boolean
  agentNames: Record<string, string>
}) {
  const skeleton = useDelayed(load.kind === 'loading')
  return (
    <Section title={title}>
      {load.kind === 'loading' && skeleton && (
        <div aria-hidden className="flex flex-col gap-4">
          <div className={tileGrid}>
            {[0, 1, 2].map((i) => <Skeleton key={i} className="h-25.5 rounded-card" />)}
          </div>
          <Skeleton className="h-80 rounded-card" />
        </div>
      )}
      {load.kind === 'unsupported' && <Callout tone="neutral" role="status">This server does not report insights. Update the server to see them.</Callout>}
      {load.kind === 'failed' && <FailureCallout error={load.message} onRetry={onRetry} />}
      {load.kind === 'ready' && (
        <>
          <Tiles result={load.result} agentNames={agentNames} />
          <ActivityChart result={load.result} team={team} />
        </>
      )}
    </Section>
  )
}

const prWords: Record<string, string> = { open: 'Open', merged: 'Merged', closed: 'Closed' }

function PullRequest({ run, error }: { run: InsightsRun; error?: string }) {
  const number = /\/pull\/(\d+)/.exec(run.pr_url)?.[1]
  const link = (
    <a
      href={run.pr_url}
      target="_blank"
      rel="noreferrer"
      aria-label={`${number ? `PR #${number}` : 'Pull request'}${run.pr_state ? ` (${run.pr_state})` : ''}`}
      className={cn(focusRing, 'inline-flex min-w-0 items-center gap-1 rounded-chip text-accent underline-offset-3 hover:underline')}
    >
      {error && <TriangleAlert aria-hidden className="size-3.25 shrink-0 text-state-warning" />}
      <span className="truncate">{number ? `#${number}` : 'Pull request'}</span>
      {run.pr_state && <span className="text-muted">{prWords[run.pr_state] ?? run.pr_state}</span>}
      <ExternalLink aria-hidden className="size-3.25 shrink-0" />
    </a>
  )
  return error ? <Tooltip content={`Could not refresh this pull request: ${error}`}>{link}</Tooltip> : link
}

/** A two-line row while the card is narrow; once wide, a row of the table's columns, each as wide as its longest value. */
const finishedRow = cn(
  'grid min-w-0 items-center gap-x-2.5 gap-y-1 @max-[56rem]/insights:grid-cols-[minmax(0,1fr)_auto] @max-[56rem]/insights:[grid-template-areas:"title_ended"_"meta_meta"]',
  '@min-[56rem]/insights:col-span-full @min-[56rem]/insights:grid-cols-subgrid',
)

function Sep() {
  return <span aria-hidden className="text-icon-faint @min-[56rem]/insights:hidden">/</span>
}

function FinishedRow({ run, workspace, agent, prError }: { run: InsightsRun; workspace: string; agent: string; prError?: string }) {
  const navigate = useStore((s) => s.navigate)
  const { label, tone } = outcome(run)
  return (
    <li className={cn(finishedRow, 'relative min-h-11 rounded-control px-2.5 py-2 transition-colors hover:bg-hover motion-reduce:transition-none')}>
      <div className="min-w-0 @max-[56rem]/insights:[grid-area:title] @min-[56rem]/insights:[grid-area:1/1]">
        <CardTitle onOpen={() => navigate('run', { runId: run.run_id })} className="after:rounded-control">
          {run.title || 'Untitled session'}
        </CardTitle>
      </div>
      <div className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-1 text-ui-sm text-muted @max-[56rem]/insights:[grid-area:meta] @min-[56rem]/insights:contents">
        <span className="@min-[56rem]/insights:[grid-area:1/2]"><Badge tone={tone}>{label}</Badge></span>
        <span className="flex min-w-0 items-center gap-1.5 @min-[56rem]/insights:[grid-area:1/3]">
          <AgentGlyph agent={run.harness} className="size-3.25" />
          <span className="truncate">{agent}</span>
        </span>
        <Sep />
        <span className="truncate @min-[56rem]/insights:[grid-area:1/4]">{workspace}</span>
        <Sep />
        <span className="tabular-nums @min-[56rem]/insights:[grid-area:1/5] @min-[56rem]/insights:text-right">{duration(run.duration_seconds)}</span>
        {run.pr_url && (
          <>
            <Sep />
            <CardControls className="@min-[56rem]/insights:[grid-area:1/7]"><PullRequest run={run} error={prError} /></CardControls>
          </>
        )}
      </div>
      <RelativeTime at={run.finished_at} className="text-right text-ui-sm whitespace-nowrap tabular-nums text-muted @max-[56rem]/insights:[grid-area:ended] @min-[56rem]/insights:[grid-area:1/6]" />
    </li>
  )
}

export function FinishedList({
  runs,
  workspaceOf,
  agentNames,
  prErrors,
}: {
  runs: InsightsRun[]
  workspaceOf: (id: string) => string
  agentNames: Record<string, string>
  prErrors: Record<string, string>
}) {
  const [all, setAll] = useState(false)
  const shown = all ? runs : runs.slice(0, 10)
  return (
    <Panel title="Finished work" note={runs.length >= 50 ? 'The 50 most recent sessions that ended in the last 7 days.' : undefined}>
      {runs.length === 0 && <p className="text-ui text-muted">No sessions ended in the last 7 days.</p>}
      {runs.length > 0 && (
        <div className="-mx-2.5 flex min-w-0 flex-col @min-[56rem]/insights:grid @min-[56rem]/insights:grid-cols-[minmax(12rem,1fr)_repeat(6,auto)] @min-[56rem]/insights:gap-x-2.5">
          <div aria-hidden className={cn(finishedRow, 'hidden h-9 border-b border-seam px-2.5 text-ui-sm text-icon-faint @min-[56rem]/insights:grid')}>
            <span>Session</span>
            <span>Outcome</span>
            <span>Agent</span>
            <span>Workspace</span>
            <span className="text-right">Took</span>
            <span className="text-right">Ended</span>
            <span>Pull request</span>
          </div>
          <ul className="flex min-w-0 flex-col pt-1 @min-[56rem]/insights:col-span-full @min-[56rem]/insights:grid @min-[56rem]/insights:grid-cols-subgrid">
            {shown.map((run) => (
              <FinishedRow key={run.run_id} run={run} workspace={workspaceOf(run.workspace_id)} agent={agentLabel(run.harness, run.model, agentNames)} prError={prErrors[run.run_id]} />
            ))}
          </ul>
        </div>
      )}
      {shown.length < runs.length && (
        <Button variant="quiet" className="self-start" onClick={() => setAll(true)}>Show all {runs.length}</Button>
      )}
    </Panel>
  )
}

interface BreakdownRow {
  key: string
  name: ReactNode
  icon: ReactNode
  launched: number
  finished: number
  failed: number
}

const breakdownGrid = 'grid min-w-0 grid-cols-[minmax(0,1fr)_3.5rem_3.5rem_3rem] items-center gap-x-3'
const rest = 'bg-icon-faint/40'

function Bars({ title, rows }: { title: string; rows: BreakdownRow[] }) {
  const max = Math.max(1, ...rows.map((r) => Math.max(r.launched, r.finished + r.failed)))
  return (
    // The key's band closes the panel: the panel's room over the title's letters matches the band's around the key.
    <Panel title={title} className="justify-between pt-2.75">
      {rows.length === 0 ? <p className="text-ui text-muted">Nothing launched.</p> : (
        <div className="flex min-w-0 flex-1 flex-col">
          <div aria-hidden className={cn(breakdownGrid, 'h-7 text-right text-ui-sm text-icon-faint')}>
            <span />
            <span>Launched</span>
            <span>Finished</span>
            <span>Failed</span>
          </div>
          <ul className="flex min-w-0 flex-col">
            {rows.map((row) => {
              const others = Math.max(0, row.launched - row.finished - row.failed)
              const parts: [number, string, string][] = [[row.finished, 'bg-state-done', 'finished'], [row.failed, 'bg-state-failed', 'failed'], [others, rest, 'others']]
              return (
                <li key={row.key} className={cn(breakdownGrid, 'min-h-12 py-1.5 text-ui-sm tabular-nums')}>
                  <span className="flex min-w-0 flex-col gap-1.5">
                    <span className="flex min-w-0 items-center gap-2 text-ui text-text">
                      {row.icon}
                      <span className="truncate">{row.name}</span>
                    </span>
                    <span aria-hidden className="flex h-1.5 overflow-hidden rounded-full">
                      {parts.filter(([n]) => n > 0).map(([n, fill, key]) => (
                        <span key={key} className={cn('h-full border-r-2 border-canvas last:border-r-0', fill)} style={{ width: `${(n / max) * 100}%` }} />
                      ))}
                    </span>
                  </span>
                  <span className="text-right text-text">{row.launched}<span className="sr-only"> launched</span></span>
                  <span className="text-right text-text">{row.finished}<span className="sr-only"> finished</span></span>
                  <span className={cn('text-right', row.failed > 0 ? 'text-state-failed' : 'text-muted')}>{row.failed}<span className="sr-only"> failed</span></span>
                </li>
              )
            })}
          </ul>
        </div>
      )}
      <ul aria-label="Key" className="-mx-4 -mb-4 flex flex-wrap gap-x-4 gap-y-1 border-t border-seam px-4 py-3 text-ui-sm text-muted">
        <li className="flex items-center gap-1.5"><Swatch fill="bg-state-done" />Finished</li>
        <li className="flex items-center gap-1.5"><Swatch fill="bg-state-failed" />Failed</li>
        <li className="flex items-center gap-1.5"><Swatch fill={rest} />Still running or stopped</li>
      </ul>
    </Panel>
  )
}

export function Breakdown({ result, agentNames }: { result: InsightsResult; agentNames: Record<string, string> }) {
  const workspaces = useStore((s) => s.workspaces)
  return (
    <div className="grid min-w-0 grid-cols-1 gap-4 @min-[48rem]/insights:grid-cols-2">
      <Bars
        title="By workspace"
        rows={result.by_workspace.map((w) => ({ ...w, key: w.workspace_id, icon: <WorkspaceIcon workspace={{ id: w.workspace_id, name: w.name, icon: workspaces[w.workspace_id]?.icon }} /> }))}
      />
      <Bars
        title="By agent"
        rows={result.by_agent.map((a) => ({
          ...a,
          key: `${a.harness}/${a.model}`,
          icon: <AgentGlyph agent={a.harness} className="size-3.25" />,
          name: <>{agentNames[a.harness] ?? a.harness} <span className="text-icon-faint">/</span> {a.model || 'default model'}</>,
        }))}
      />
    </div>
  )
}

function Figure({ label, value, swatch }: { label: string; value: string; swatch: string }) {
  return (
    <div className="flex min-w-0 flex-col gap-0.5">
      <dt className="text-ui-sm text-muted">{label}</dt>
      <dd className="flex items-center gap-2 text-prose font-medium tabular-nums text-text">
        <Swatch fill={swatch} />
        {value}
      </dd>
    </div>
  )
}

export function Time({ result }: { result: InsightsResult }) {
  const d = result.durations
  const since = result.coverage.state_times_since
  return (
    <Panel title="Time">
      {d.runs_measured === 0 ? (
        <p className="text-ui text-muted">No sessions ended in this period, so there is nothing to measure.</p>
      ) : (
        <>
          <dl className="grid grid-cols-[repeat(auto-fill,minmax(10.5rem,1fr))] gap-x-6 gap-y-4">
            <Figure label="Median session" value={duration(d.median_run_seconds)} swatch="bg-icon-faint" />
            <Figure label="Slowest 10% take over" value={duration(d.p90_run_seconds)} swatch="bg-icon-faint" />
            {d.state_runs_measured > 0 && (
              <>
                <Figure label="Agent working, median" value={duration(d.median_working_seconds)} swatch="bg-state-working" />
                <Figure label="Waiting on you, median" value={duration(d.median_waiting_seconds)} swatch="bg-state-needs-you" />
                <Figure label="Your response time, median" value={duration(d.median_response_seconds)} swatch="bg-state-needs-you" />
              </>
            )}
          </dl>
          <p className="max-w-145 text-ui-sm text-muted">
            Session time is from start to end for {plural(d.runs_measured, 'session')} that ended in this period.
            {d.state_runs_measured < d.runs_measured && (since
              ? ` Working and waiting time is measured for ${d.state_runs_measured} of ${d.runs_measured} sessions; Cloudfield records this from ${sinceLabel(since)} on.`
              : ' Working and waiting time is not recorded yet; Cloudfield measures it for sessions from now on.')}
          </p>
        </>
      )}
    </Panel>
  )
}

export function Usage({ result }: { result: InsightsResult }) {
  const navigate = useStore((s) => s.navigate)
  const { cost } = result
  const runs = cost.metered_runs + cost.unmetered_runs
  const amount = cost.unmetered_runs > 0 ? `at least ${money.format(cost.cost_usd)}` : money.format(cost.cost_usd)
  return (
    <Collapsible className={cn(card, 'gap-0 py-2.5')}>
      <div className="flex min-w-0 flex-wrap items-center gap-x-4 gap-y-1">
        <CollapsibleTrigger className="w-auto font-medium text-text">Usage</CollapsibleTrigger>
        {cost.metered_runs > 0 && (
          <p className="ml-auto text-ui-sm text-muted tabular-nums">
            <span className="font-medium text-text">{amount}</span> / {compact.format(cost.input_tokens)} in, {compact.format(cost.output_tokens)} out
          </p>
        )}
      </div>
      <CollapsibleContent>
        <div className="flex min-w-0 flex-col gap-2 pt-2 pb-1.5 pl-5">
          {runs === 0 ? (
            <p className="text-ui text-muted">No sessions ended in this period.</p>
          ) : cost.metered_runs === 0 ? (
            <p className="text-ui text-muted">No cost reported for {plural(runs, 'session')} (headless Claude reports cost; other agents do not).</p>
          ) : (
            <>
              <p className="text-ui">
                <span className="font-medium tabular-nums">{amount}</span>
                <span className="text-muted"> metered for {cost.metered_runs} of {plural(runs, 'session')} (headless Claude reports cost; other agents do not)</span>
              </p>
              <p className="text-ui-sm tabular-nums text-muted">
                {plural(cost.input_tokens, 'input token')} / {plural(cost.output_tokens, 'output token')}
              </p>
            </>
          )}
          <p className="text-ui-sm text-muted">
            Cost is reported, not enforced: nothing here stops a session.{' '}
            <Button variant="quiet" size="sm" onClick={() => navigate('settings', { section: 'usage' })}>Subscription quota is in Settings &gt; Usage</Button>
          </p>
        </div>
      </CollapsibleContent>
    </Collapsible>
  )
}
