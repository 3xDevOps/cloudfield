import { useId } from 'react'
import { ChevronRight } from '@/components/icons'
import { Callout } from '@/components/ui/callout'
import { EmptyState } from '@/components/ui/empty-state'
import { Markdown } from '@/components/ui/markdown'
import { SectionLabel } from '@/components/ui/section-label'
import { Shimmer } from '@/components/ui/shimmer'
import { type Mark, StatusMark, type Tone } from '@/components/ui/status-dot'
import { AgentCard, duration, WorkGroup } from '@/components/ui/timeline'
import type { WorkflowAgent, WorkflowProgress } from '@/lib/session-types'
import { chevronTurn, cn } from '@/lib/utils'
import { usageFormat } from '@/routes/run/context-usage'
import { firstLine, RunningElapsed } from '@/routes/run/subagent-cards'
import { useStore } from '@/store'
import { workflowRowState, workflowTally, type WorkflowRowState } from '@/store/subagents'

const rowStates: Record<WorkflowRowState, { tone: Tone; mark?: Mark; word: string }> = {
  queued: { tone: 'neutral', mark: 'wait', word: 'Queued' },
  running: { tone: 'working', word: 'Running' },
  done: { tone: 'done', word: 'Done' },
  failed: { tone: 'failed', word: 'Failed' },
  skipped: { tone: 'neutral', word: 'Skipped' },
  stopped: { tone: 'paused', word: 'Stopped' },
  'not-started': { tone: 'neutral', word: 'Not started' },
}

const countOrder: WorkflowRowState[] = ['running', 'failed', 'queued', 'skipped', 'stopped', 'not-started']

const shareFill: Partial<Record<WorkflowRowState, string>> = { done: 'bg-accent', running: 'bg-state-working', failed: 'bg-state-failed' }

function useFold(runID: string, key: string, initial: boolean): [boolean, () => void] {
  const open = useStore((s) => s.expandedRows[runID]?.[key] ?? initial)
  return [open, () => useStore.getState().setSessionRow(runID, key, !open)]
}

function Fold({ runID, foldKey, summary, initial = false, children }: { runID: string; foldKey: string; summary: string; initial?: boolean; children: React.ReactNode }) {
  const [open, toggle] = useFold(runID, foldKey, initial)
  const bodyID = useId()
  return (
    <div className="flex flex-col gap-1">
      <WorkGroup summary={summary} expanded={open} controls={bodyID} onToggle={toggle} />
      <div id={bodyID} hidden={!open}>{open && children}</div>
    </div>
  )
}

function rowLine(row: WorkflowAgent, state: WorkflowRowState): React.ReactNode {
  switch (state) {
    case 'running':
      return <Shimmer text={[row.tool, row.tool_summary].filter(Boolean).join(': ') || 'Starting'} className="block w-fit max-w-full truncate" />
    case 'done':
      return row.cached ? 'Reused a cached result' : firstLine(row.result) ?? 'Finished'
    case 'failed':
      return <span className="text-state-failed">{row.error || 'Failed'}</span>
    default:
      return rowStates[state].word
  }
}

function AgentRow({ runID, foldKey, row, live }: { runID: string; foldKey: string; row: WorkflowAgent; live: boolean }) {
  const state = workflowRowState(row, live)
  const [open, toggle] = useFold(runID, foldKey, state === 'failed')
  const { tone, mark, word } = rowStates[state]
  const facts = [
    row.model,
    row.tool_calls && `${row.tool_calls} ${row.tool_calls === 1 ? 'tool call' : 'tool calls'}`,
    row.tokens && `${usageFormat.format(row.tokens)} tokens`,
  ].filter(Boolean).join(' / ')
  return (
    <li className="overflow-hidden rounded-control ring-1 ring-seam ring-inset">
      <AgentCard
        dot={<StatusMark tone={tone} mark={mark} />}
        label={row.label}
        type={[row.type, row.attempt && `attempt ${row.attempt}`].filter(Boolean).join(' / ') || undefined}
        accessibleName={`${row.label}${row.type ? `, ${row.type}` : ''}, ${word}`}
        current={false}
        expanded={open}
        onOpen={toggle}
        meta={(
          <>
            {state === 'running' && row.started_at ? <RunningElapsed startedAt={row.started_at} /> : duration(row.duration_ms)}
            <ChevronRight aria-hidden className={cn('size-3.5 text-icon-faint', chevronTurn, open && 'rotate-90')} />
          </>
        )}
        progress={open ? word : rowLine(row, state)}
      />
      {open && (
        <div className="flex flex-col gap-3 border-t border-seam px-3 py-2.5">
          {row.prompt && <div><SectionLabel>Prompt</SectionLabel><p className="break-words whitespace-pre-wrap">{row.prompt}</p></div>}
          {row.error
            ? <div><SectionLabel className="text-state-failed">Error</SectionLabel><p className="break-words whitespace-pre-wrap text-state-failed">{row.error}</p></div>
            : row.result && <div><SectionLabel>Result</SectionLabel><Markdown text={row.result} /></div>}
          {facts && <p className="text-muted tabular-nums">{facts}</p>}
        </div>
      )}
    </li>
  )
}

function doneOf(rows: WorkflowAgent[]): number {
  return rows.filter((row) => row.state === 'done').length
}

/** A phase's place in the step list: its number until it starts, then the mark of how it went. */
function PhaseMark({ rows, live, at }: { rows: WorkflowAgent[]; live: boolean; at: number }) {
  const states = rows.map((row) => workflowRowState(row, live))
  if (states.includes('running')) return <StatusMark tone="working" />
  if (states.includes('failed')) return <StatusMark tone="failed" />
  if (states.length > 0 && states.every((state) => state === 'done')) return <StatusMark tone="done" />
  return <span className="text-ui-xs text-icon-faint tabular-nums">{at + 1}</span>
}

function Stat({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-0.5">
      <dt className="truncate text-muted">{label}</dt>
      <dd className="text-prose font-medium text-text tabular-nums">{children}</dd>
    </div>
  )
}

export function WorkflowView({ runID, agentID, workflow, live, loading, script, report }: {
  runID: string
  agentID: string
  /** Absent for a workflow recorded before the server reported progress. */
  workflow: WorkflowProgress | undefined
  live: boolean
  /** Shown in place of the rows while a cut call is read whole. */
  loading?: React.ReactNode
  script?: React.ReactNode
  report?: React.ReactNode
}) {
  const rows = workflow?.agents ?? []
  const logs = workflow?.logs ?? []
  const phases = workflow?.phases ?? []
  const tally = workflowTally(rows, live)
  const tokens = rows.reduce((sum, row) => sum + (row.tokens ?? 0), 0)
  const done = doneOf(rows)
  const shares: [WorkflowRowState | 'rest', number][] = [['done', done], ['running', tally.running ?? 0], ['failed', tally.failed ?? 0]]
  shares.push(['rest', rows.length - shares.reduce((sum, [, count]) => sum + count, 0)])
  const old = !live && !loading && !workflow
  const list = (items: WorkflowAgent[]) => (
    <ul className="flex flex-col gap-1.5">
      {items.map((row) => <AgentRow key={row.index} runID={runID} foldKey={`wf:${agentID}:${row.index}`} row={row} live={live} />)}
    </ul>
  )
  const unphased = rows.filter((row) => !phases.some((phase) => phase.index === (row.phase ?? 0)))
  return (
    <div data-slot="workflow-view" className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 pb-4 text-ui-sm">
      {rows.length > 0 && (
        <div className="flex flex-col gap-2.5">
          <dl className="flex flex-wrap gap-x-6 gap-y-2">
            <Stat label="Agents done">{done} of {rows.length}</Stat>
            {countOrder.filter((state) => tally[state]).map((state) => <Stat key={state} label={rowStates[state].word}>{tally[state]}</Stat>)}
            {tokens > 0 && <Stat label="Tokens">{usageFormat.format(tokens)}</Stat>}
          </dl>
          <div aria-hidden className="flex h-1 gap-0.5">
            {shares.filter(([, count]) => count > 0).map(([state, count]) => (
              <span key={state} className={cn('rounded-full', state === 'rest' ? 'bg-text/(--tone-soft)' : shareFill[state])} style={{ flexGrow: count }} />
            ))}
          </div>
          <p className="text-muted">Workflow agents report status and a short result, not a transcript.</p>
          {workflow?.omitted ? <p className="text-muted">{workflow.omitted} more {workflow.omitted === 1 ? 'agent is' : 'agents are'} not shown or counted.</p> : null}
        </div>
      )}
      {loading}
      {old && <Callout tone="neutral">This workflow ran before Cloudfield recorded per-agent progress. Only its script is available.</Callout>}
      {rows.length === 0 && !loading && !old && (
        <EmptyState title={live ? 'Starting' : 'No agents'} className="py-8">
          {live ? 'Agents appear here as the script launches them.' : 'This workflow launched no agents.'}
        </EmptyState>
      )}
      {unphased.length > 0 && list(unphased)}
      {phases.length > 0 && (
        <ol className="flex flex-col">
          {phases.map((phase, at) => {
            const own = rows.filter((row) => (row.phase ?? 0) === phase.index)
            return (
              <li key={phase.index} className="grid grid-cols-[1.25rem_minmax(0,1fr)] gap-x-2.5">
                <span className="flex h-6 items-center justify-center"><PhaseMark rows={own} live={live} at={at} /></span>
                <h3 className="flex min-w-0 items-start gap-2 leading-6">
                  <span className="min-w-0 font-medium break-words text-text">{phase.title}</span>
                  {' '}
                  <span className="shrink-0 text-muted tabular-nums">{own.length > 0 ? `${doneOf(own)} of ${own.length} done` : live && 'Not started'}</span>
                </h3>
                <span aria-hidden className={cn('w-px justify-self-center bg-seam', at === phases.length - 1 && 'invisible')} />
                <div className="pt-1 pb-4">{own.length > 0 && list(own)}</div>
              </li>
            )
          })}
        </ol>
      )}
      {logs.length > 0 && (
        <Fold runID={runID} foldKey={`wf:${agentID}:log`} summary={`Log / last ${logs.length} ${logs.length === 1 ? 'line' : 'lines'}`}>
          <pre className="max-h-60 overflow-auto rounded-control bg-soft px-3 py-2 font-code text-ui-sm whitespace-pre text-text ring-1 ring-seam ring-inset">{logs.join('\n')}</pre>
        </Fold>
      )}
      {script && <Fold runID={runID} foldKey={`wf:${agentID}:script`} summary="Script" initial={old}>{script}</Fold>}
      {report}
    </div>
  )
}
