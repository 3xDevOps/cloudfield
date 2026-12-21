import { useId, useLayoutEffect } from 'react'
import { ArrowUpRight, ChevronLeft, GitPullRequest } from '@/components/icons'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Avatar } from '@/components/ui/avatar'
import { Button } from '@/components/ui/button'
import { RelativeTime } from '@/components/ui/relative-time'
import { Skeleton } from '@/components/ui/skeleton'
import { StateBadge } from '@/components/ui/status-dot'
import { PrimaryElsewhere } from '@/components/workflow/git-data'
import { useIsMobile } from '@/lib/breakpoints'
import { runCommands, useCommandRunner } from '@/lib/commands'
import { useElementSize } from '@/lib/hooks'
import { resolveMember } from '@/lib/member-name'
import { extraRepoCount } from '@/lib/repos'
import { markOf, runLabel, stateName, toneOf } from '@/lib/status'
import { cn } from '@/lib/utils'
import { ChangesView } from '@/routes/diff'
import { openPublish, PublishHosts } from '@/routes/diff/publish-dialog'
import { useOpenPullRequest } from '@/routes/diff/publish-pr'
import { RunParamsContext, useRunAgent } from '@/routes/run/agent-context'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { FinishBox, useReportedSummary } from '@/routes/run/finish-box'
import { RunSession } from '@/routes/run/session-host'
import { useStore } from '@/store'
import { useCapability, useRunPresentation, useSelf, useStale } from '@/store/hooks'
import { isTerminal, type RunRecord } from '@/store/runs'

interface ResultProps {
  run: RunRecord
  /** Review's route params, which say the repository and file its Changes show. */
  params: Record<string, string>
  /** The session the list opens next. */
  next?: RunRecord
  onBack?: () => void
}

/** One finished session as Review shows it: what was asked, what the agent reported, its changes, then the decision. */
export function Result(props: ResultProps) {
  return (
    <RunSession run={props.run} views={['changes']}>
      <Document {...props} />
    </RunSession>
  )
}

function Document({ run, params, next, onBack }: ResultProps) {
  const session = useRunAgent()!
  const shown = useRunPresentation(run)
  const self = useStore((s) => s.info?.member.id)
  const owner = useStore((s) => resolveMember(s, run.member_id).member)
  const workspace = useStore((s) => s.workspaces[run.workspace_id]?.name)
  const navigate = useStore((s) => s.navigate)
  const report = useReportedSummary(run)
  const title = useId()
  const label = stateName(shown)
  const theirs = run.member_id !== self
  const phone = useIsMobile()
  const [dock, { height }] = useElementSize<HTMLDivElement>()
  // Toasts rise above the docked decision, whose buttons they would cover.
  useLayoutEffect(() => {
    const root = document.documentElement
    root.style.setProperty('--docked-bar-height', `${height}px`)
    return () => void root.style.removeProperty('--docked-bar-height')
  }, [height])

  return (
    <article aria-labelledby={title} className="flex min-h-0 min-w-0 flex-1 flex-col bg-canvas">
      {/* A phone scrolls the facts away, then the diff takes the whole height between the bars. */}
      <div className={cn('flex min-h-0 flex-1 flex-col', phone && '@container-size overflow-y-auto')}>
        <div className={cn('flex shrink-0 flex-col gap-3 border-b border-seam px-5 pt-3 pb-4 coarse:px-4', !phone && 'max-h-[45%] overflow-y-auto')}>
          <div className="flex min-h-7 items-center gap-2">
            {onBack && (
              <Button variant="ghost" size="sm" className="-ml-2" onClick={onBack}>
                <ChevronLeft />
                Review
              </Button>
            )}
            <StateBadge tone={toneOf(shown)} mark={markOf(shown)} still>{label}</StateBadge>
            <Button variant="ghost" size="sm" className="ml-auto" onClick={() => navigate('run', { runId: run.id })}>
              <ArrowUpRight />
              Open session
            </Button>
          </div>
          <div className="flex flex-col gap-1">
            <h2 id={title} className="line-clamp-2 text-page-title break-words text-text">{runLabel(run)}</h2>
            <p className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 text-ui-sm text-muted">
              <AgentGlyph agent={run.harness} colored className="size-3.5" />
              <span className="text-text">{session.agentName}</span>
              {theirs && (
                <>
                  <span aria-hidden>/</span>
                  <Avatar name={owner?.display_name ?? run.member_id} member={owner} />
                  <span className="truncate text-text">{owner?.display_name ?? run.member_id}</span>
                </>
              )}
              {workspace && <><span aria-hidden>/</span><span className="truncate">{workspace}</span></>}
              <span aria-hidden>/</span>
              <span className="whitespace-nowrap">finished <RelativeTime at={run.stateChangedAt} /></span>
            </p>
          </div>
          <section aria-label="Task" className="flex flex-col gap-1">
            <h3 className="text-ui-sm text-muted">Task</h3>
            <p className="text-ui break-words whitespace-pre-wrap text-text">{run.task}</p>
          </section>
          <section aria-label="What it did" className="flex flex-col gap-1">
            <h3 className="text-ui-sm text-muted">What it did</h3>
            {report.summary ? (
              <p className="text-ui break-words whitespace-pre-wrap text-text">{report.summary}</p>
            ) : report.error ? (
              <p role="alert" className="text-ui break-words text-state-failed">Could not read the agent’s report: {report.error}</p>
            ) : report.read ? (
              <p className="text-ui text-muted">The agent reported success without a summary.</p>
            ) : (
              <Skeleton aria-label="Reading the agent’s report" className="h-4.5 w-2/3" />
            )}
          </section>
        </div>
        <div className={phone ? 'h-[100cqh] shrink-0' : 'min-h-0 flex-1'}>
          <PrimaryElsewhere value>
            <RunParamsContext value={params}>
              <Changes run={run} agent={session.agent} agentName={session.agentName} />
            </RunParamsContext>
          </PrimaryElsewhere>
        </div>
      </div>
      <div ref={dock} className="shrink-0">
        <FinishBox
          run={run}
          actions={<MoreDecisions run={run} />}
          queue={{ next, open: (id) => navigate('review', { runId: id }) }}
          className="border-t border-seam bg-canvas px-3 py-2 pb-[calc(0.5rem+var(--keyboard-inset,0px))]"
        />
      </div>
    </article>
  )
}

/** The Changes view as a session shows it, its Publish dialog mounted with it so the decision's Open pull request reaches it. */
function Changes({ run, agent, agentName }: { run: RunRecord; agent: AgentTerminal; agentName: string }) {
  const caps = useCapability()
  const view = <ChangesView runID={run.id} agent={agent} agentName={agentName} />
  // A session with more repositories hosts one dialog per repository itself.
  if (extraRepoCount(run) > 0 || !caps.hasMethod('run.git.status')) return view
  return <PublishHosts repos={[{ run }]}>{view}</PublishHosts>
}

/** What else a person decides from here: open a pull request while none is open, or close the session with an outcome. */
function MoreDecisions({ run }: { run: RunRecord }) {
  const caps = useCapability()
  const self = useSelf(run.workspace_id)
  const members = useStore((s) => s.members)
  const paused = useStore((s) => s.pausedRuns[run.id])
  const predicting = useStore((s) => Boolean(s.predicting[run.id]))
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const stale = useStale()
  const open = useOpenPullRequest(run.id)
  const perform = useCommandRunner()
  const close = runCommands({ run, paused, cap: caps, members, self, steerOthers, predicting, stale }).find((command) => command.id === 'close')
  const publishes = !isTerminal(run.status) && !open && caps.hasMethod('run.git.status') && caps.hasMethod('run.pr.create')
  return (
    <>
      {publishes && <Button size="sm" variant="secondary" fold="pointer-fine:@min-[34rem]/finish:@max-[44rem]/finish:sr-only pointer-fine:@max-[31rem]/finish:sr-only" disabled={stale} onClick={() => openPublish(run.id)}><GitPullRequest aria-hidden />Open pull request</Button>}
      {close && <Button size="sm" variant="ghost" disabled={stale || close.disabled} onClick={() => void perform(close)}>Close…</Button>}
    </>
  )
}
