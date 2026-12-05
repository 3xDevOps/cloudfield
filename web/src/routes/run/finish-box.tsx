import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { CloseWarningLines } from '@/components/close-warnings'
import { ChevronRight } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { RelativeTime } from '@/components/ui/relative-time'
import { api } from '@/lib/api'
import { closeAcknowledges, closeChangedText, closeState, readCloseCheck } from '@/lib/close-check'
import { canReopenRun, closeCommand, completable, runCommands, useCommandRunner, type Command } from '@/lib/commands'
import { awaitsCompletion, memberName, outcomeHeld } from '@/lib/needs-you'
import { plainReason } from '@/lib/reasons'
import { finishedReason, notFinishedYet, runLabel } from '@/lib/status'
import type { CloseWarningKind, RunCloseCheck } from '@/lib/types'
import { cn } from '@/lib/utils'
import { summarizePR, usePullRequest } from '@/routes/diff/publish-pr'
import { sameIdentity, useStore, type RootState } from '@/store'
import { unfinishedChildren } from '@/store/children'
import { useCapability, useSelf, useStale } from '@/store/hooks'
import { isTerminal, type RunRecord } from '@/store/runs'
import type { TimelinePayload } from '@/store/sessions'

// Mirrors archiveHolding in internal/sshd/close_check.go.
const archiveHolding = new Set<CloseWarningKind>(['subsessions', 'pull_request', 'awaited', 'cleanup_pending'])

const quietLine = 'px-2 text-ui-sm text-muted'

/** Ends a finished session from its own page: what is true of its work, the one close that fits, then Archive. */
export function FinishBox({ run, className }: { run: RunRecord; className?: string }) {
  const paused = useStore((s) => s.pausedRuns[run.id])
  const predicting = useStore((s) => Boolean(s.predicting[run.id]))
  const members = useStore((s) => s.members)
  const mergedInto = useStore((s) => s.mergedInto)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const parent = useStore((s) => (run.parent_run_id ? s.runs[run.parent_run_id] : undefined))
  const navigate = useStore((s) => s.navigate)
  const cap = useCapability()
  const self = useSelf(run.workspace_id)
  const stale = useStale()
  // The box shows with the session, so what the agent left is open.
  const commands = runCommands({ run: { ...run, finish_unopened: false }, paused, cap, members, self, steerOthers, predicting, stale })
  const find = (id: string) => commands.find((command) => command.id === id)
  if (isTerminal(run.status) && !awaitsCompletion(run)) {
    const archive = find('archive')
    const restore = find('restore')
    // What an interrupted or failed session left is shown to any viewer, who may not archive it.
    if (!archive && !restore && !(endedBadly(run) && !run.archived_at)) return null
    return <Ended key={run.id} run={run} archive={archive} restore={restore} pull={find('pull')} stale={stale} className={className} />
  }
  const reported = (run.status === 'running' || run.status === 'needs-attention') && run.state === 'finished' && !notFinishedYet(run)
  if (outcomeHeld(run)) {
    if (!reported || !run.parent_run_id) return null
    return (
      <div className={className}>
        <p role="region" aria-label="Finish" className={quietLine}>
          This subsession reported to its parent and closes with it:{' '}
          <Button variant="link" className="h-auto p-0 text-ui-sm" onClick={() => navigate('run', { runId: run.parent_run_id! })}>{parent ? runLabel(parent) : run.parent_run_id}</Button>
        </p>
      </div>
    )
  }
  if (!completable(run)) return null
  const owner = memberName(run.member_id, { members, mergedInto })
  const own = run.member_id === self.id
  const complete = find('complete')
  if (!complete) {
    // A pending verb or a gateway without run.review hides the command; neither is a session the viewer may not close.
    if (own || predicting || !cap.hasMethod('run.review')) return null
    return (
      <div className={className}>
        <p role="region" aria-label="Finish" className={quietLine}>The agent reports this task is finished. {owner} owns this session and is asked to mark it complete.</p>
      </div>
    )
  }
  return (
    <Review
      key={run.id}
      run={run}
      owner={own ? undefined : owner}
      complete={complete}
      merged={find('close') ? { ...closeCommand(run.id, 'merged'), disabled: stale } : undefined}
      relaunches={cap.hasMethod('run.relaunch') && canReopenRun({ ...run, status: 'completed', container_retained_until: 'kept' })}
      notYet={find('not-yet')}
      later={find('review-later')}
      stale={stale}
      className={className}
    />
  )
}

/**
 * The close check as the box shows it, read again when the session changes, when what the check
 * reads changes without a new status (a pull request, a subsession ending, cleanup) and when the tab comes back.
 */
function useFinishCheck(run: RunRecord, outcome?: 'completed', on = true): { check: RunCloseCheck | undefined; asked: string; set: (check: RunCloseCheck) => void; again: () => void } {
  const asked = closeState(run)
  const moved = useStore((s) => `${s.prSeq[run.id] ?? 0}|${unfinishedChildren(s.runs, run).length}|${run.cleanup_pending ?? ''}|${run.cleanup_error ?? ''}`)
  const [read, setRead] = useState<{ check: RunCloseCheck; asked: string }>()
  const [tick, setTick] = useState(0)
  const again = useCallback(() => setTick((n) => n + 1), [])
  useEffect(() => {
    const back = () => {
      if (document.visibilityState === 'visible') again()
    }
    document.addEventListener('visibilitychange', back)
    return () => document.removeEventListener('visibilitychange', back)
  }, [again])
  useEffect(() => {
    if (!on) return
    let live = true
    void readCloseCheck(run.id, outcome).then((check) => {
      if (live) setRead({ check, asked })
    })
    return () => {
      live = false
    }
  }, [run.id, outcome, on, asked, moved, tick])
  return { check: read?.asked === asked ? read.check : undefined, asked, set: (check) => setRead({ check, asked }), again }
}

/** What a check says, to tell whether a newer read says the same; a pull request's detail carries the time it was read. */
function said(check: RunCloseCheck): string {
  return JSON.stringify([check.merged_pull_request ?? null, check.error?.message ?? null, check.warnings.map((w) => [w.kind, w.subsession ?? '', w.url ?? '', w.run_ids ?? [], w.count ?? 0, w.kind === 'pull_request' ? '' : w.detail]).sort()])
}

function Review({ run, owner, complete, merged, relaunches, notYet, later, stale, className }: {
  run: RunRecord
  /** The owner's name when the viewer is someone else. */
  owner?: string
  complete: Command
  merged?: Command
  /** The viewer can relaunch it after the close. */
  relaunches: boolean
  notYet?: Command
  later?: Command
  stale: boolean
  className?: string
}) {
  const perform = useCommandRunner()
  const summary = useReportedSummary(run)
  const { check, asked, set, again } = useFinishCheck(run)
  const tracked = usePullRequest(run, false)
  const [reviewing, setReviewing] = useState(false)
  const [busy, setBusy] = useState(false)
  const [changed, setChanged] = useState(false)
  const does = useId()

  const live = !isTerminal(run.status)
  // A merged pull request that holds the work, with none still open, makes the close a merged one;
  // the session's own unmerged work is then no warning, a subsession's still is.
  const settled = Boolean(check?.merged_pull_request) && !check?.warnings.some((w) => w.kind === 'pull_request' && !w.subsession)
  const mergedClose = live && settled ? merged : undefined
  const asMerged = mergedClose !== undefined
  const shown = check && { ...check, warnings: check.warnings.filter((w) => !(asMerged && w.kind === 'unmerged_work' && !w.subsession)) }
  const warned = Boolean(shown && (shown.error || shown.warnings.length > 0))
  const command = mergedClose ? { ...closeCommand(run.id, 'merged', closeAcknowledges(shown)), disabled: mergedClose.disabled } : complete

  const press = useCallback(async () => {
    if (!check) return
    const same = sameIdentity()
    setBusy(true)
    try {
      // The box may have stood for hours: the close goes ahead only on what a fresh read still says.
      const fresh = await readCloseCheck(run.id)
      if (!same()) return
      const now = useStore.getState()
      if (closeState(now.runs[run.id]) !== asked || now.predicting[run.id]) {
        toast.info(closeChangedText)
        return
      }
      if (said(fresh) !== said(check)) {
        set(fresh)
        setChanged(true)
        return
      }
      setChanged(false)
      await perform({ ...command, closes: undefined })
    } finally {
      setBusy(false)
    }
  }, [check, run.id, asked, set, command, perform])

  const pr = tracked.feedback?.pull_request
  const fact = lead(shown, pr && tracked.feedback ? { number: pr.number, text: summarizePR(pr, tracked.feedback).text } : undefined)
  const label = !live || !warned ? (asMerged ? 'Close as merged' : 'Mark complete') : 'Close anyway'
  const title = <>{owner ? `${owner}’s session` : 'Finished'} · <span className={fact.strong}>{fact.text}</span></>
  if (run.review === 'later' && !reviewing) {
    return (
      <div className={className}>
        <section aria-label="Finish" className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 rounded-control border border-seam bg-chrome px-2 py-1">
          <span className="min-w-0 flex-1 text-ui-sm text-muted">Kept for later · <span className="text-text">{title}</span></span>
          <Button size="sm" variant="link" onClick={() => setReviewing(true)}>Review now</Button>
        </section>
      </div>
    )
  }
  return (
    <div className={className}>
      <section aria-label="Finish" className="flex flex-col gap-1.5 rounded-panel border border-seam bg-chrome px-3 py-2 text-ui">
        <p className="font-medium text-text">{title}</p>
        {summary && <Summary text={summary} />}
        {shown?.error && (
          <p role="alert" className="flex flex-wrap items-center gap-x-3 break-words text-ui-sm text-state-failed">
            {shown.error.message}
            <Button size="sm" variant="quiet" onClick={again}>Check again</Button>
          </p>
        )}
        {shown && !shown.error && shown.warnings.length > 0 && (
          <div className="max-h-40 overflow-y-auto">
            <CloseWarningLines check={shown} run={run} onLeave={() => {}} subsessionsLead={live ? 'Unfinished subsessions close with it:' : 'Unfinished subsessions:'} acknowledges={asMerged} />
          </div>
        )}
        {live && run.asleep_since && run.asleep_saved && <p className="text-ui-sm text-muted">Asleep: closing tries to wake it to commit its files; its processes end either way.</p>}
        {changed && <p role="status" className="text-ui-sm text-text">This changed since it was shown. Read it again, then close.</p>}
        <p id={does} hidden={!shown} className="text-ui-sm text-muted">
          {live
            ? <>{label} commits any uncommitted files to {run.branch} and closes the session{asMerged && ' as merged'}. {relaunches ? 'The branch stays; Relaunch can reopen it while its sandbox is kept.' : 'The branch stays.'}</>
            : 'The session has already ended; Mark complete records that its result is accepted.'}
          {owner && ' The close is recorded in your name.'}
        </p>
        <div className="flex flex-wrap items-center gap-2">
          {stale && <span className="self-center text-ui-sm text-muted">Reconnect to act</span>}
          <Button size="sm" variant="secondary" className={cn(shown && !warned && 'border-l-2 border-l-accent bg-accent-soft')} aria-describedby={does} disabled={!shown || busy || command.disabled} onClick={() => void press()}>
            {!shown ? 'Checking…' : busy ? 'Closing…' : label}
          </Button>
          {notYet && <Button size="sm" variant="secondary" disabled={busy || notYet.disabled} onClick={() => void perform(notYet)}>Not yet</Button>}
          {(later || run.review === 'later') && <Button size="sm" variant="ghost" disabled={busy || later?.disabled} onClick={() => (later ? void perform(later) : setReviewing(false))}>Review later</Button>}
        </div>
      </section>
    </div>
  )
}

function lead(check: RunCloseCheck | undefined, pr: { number: number; text: string } | undefined): { text: string; strong: string } {
  if (!check) return { text: 'checking what closing affects…', strong: 'text-muted' }
  if (check.error) return { text: 'could not check what closing affects', strong: 'text-muted' }
  const own = check.warnings.filter((w) => !w.subsession)
  const open = own.filter((w) => w.kind === 'pull_request')
  if (open.length > 1) return { text: `${open.length} pull requests open`, strong: 'text-text' }
  if (open.length === 1) {
    const checks = pr && pr.number === open[0].number ? ` · ${pr.text}` : ''
    return { text: `pull request #${open[0].number} open${checks}`, strong: 'text-text' }
  }
  if (check.merged_pull_request) return { text: 'pull request merged', strong: 'text-state-done' }
  if (own.some((w) => w.kind === 'unmerged_work')) return { text: 'commits not in a merged pull request', strong: 'text-text' }
  if (own.some((w) => w.kind === 'subsessions')) return { text: 'unfinished subsessions', strong: 'text-text' }
  return { text: 'no open pull request or unmerged commits', strong: 'text-text' }
}

const endedBadly = (run: RunRecord) => run.status === 'failed' || run.status === 'interrupted'

/** A session that has ended: what it ended as, and the step that takes it out of the lists. */
function Ended({ run, archive, restore, pull, stale, className }: { run: RunRecord; archive?: Command; restore?: Command; pull?: Command; stale: boolean; className?: string }) {
  const perform = useCommandRunner()
  const navigate = useStore((s) => s.navigate)
  const next = useNextToReview(run)
  // Only a completed session's archive is refused over the work it still holds.
  const completed = run.status === 'completed' && !run.archived_at
  const failed = endedBadly(run) && !run.archived_at
  const { check, again } = useFinishCheck(run, completed ? 'completed' : undefined, completed || failed)
  const holds = completed && check ? { ...check, warnings: check.warnings.filter((w) => archiveHolding.has(w.kind)) } : undefined
  const held = holds !== undefined && !holds.error && holds.warnings.some((w) => !w.subsession)
  const work = failed && check && !check.error ? { ...check, warnings: check.warnings.filter((w) => !w.subsession && (w.kind === 'pull_request' || w.kind === 'unmerged_work')) } : undefined
  // A pull request warning names no repository, so the session's own branch must have moved too: one of another repository alone leaves nothing here to pull.
  const ownWork = Boolean(work?.warnings.some((w) => w.kind === 'unmerged_work' || (w.kind === 'pull_request' && run.last_commit && run.last_commit !== run.base_commit)))
  const what = run.archived_at ? 'Archived' : failed ? (run.status === 'failed' ? 'Failed' : 'Interrupted') : finishedReason(run)
  const open = (id: string) => navigate('run', { runId: id })
  const shelve = async (command: Command) => {
    await perform(command)
    const s = useStore.getState()
    // A refused archive is put back, and the person may have moved on meanwhile.
    if (!s.runs[run.id]?.archived_at || s.route.name !== 'run' || s.route.params.runId !== run.id) return
    const then = nextToReview(s, run.id)
    if (then) open(then.id)
    else navigate('board')
  }
  return (
    <div className={className}>
      <section aria-label="Finish" className="flex min-w-0 flex-col gap-1 rounded-control border border-seam bg-chrome px-2 py-1">
        <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">
          <p className="min-w-48 flex-1 text-ui-sm text-muted">
            <span className={failed ? 'text-state-failed' : 'text-text'}>{what}</span> <RelativeTime at={run.archived_at ?? (run.review === 'accepted' ? run.review_changed_at : undefined) ?? run.finished_at ?? run.stateChangedAt} />
            {failed && run.reason && <span className="break-words"> · {plainReason(run.reason)}</span>}
            {run.archived_at && ' · hidden from the sidebar and lists'}
          </p>
          {stale && <span className="text-ui-sm text-muted">Reconnect to act</span>}
          <div className="flex items-center gap-2 empty:hidden">
            {pull && ownWork && <Button size="sm" variant="secondary" disabled={pull.disabled} hint="Fetches the session branch into the linked repository, to continue from it." onClick={() => void perform(pull)}>Pull branch</Button>}
            {restore && <Button size="sm" variant="secondary" disabled={restore.disabled} onClick={() => void perform(restore)}>Restore</Button>}
            {archive && !held && (
              <Button size="sm" variant="secondary" disabled={archive.disabled || (completed && !holds)} hint="Hides it from the sidebar and lists. Restore brings it back." onClick={() => void shelve(archive)}>
                Archive
              </Button>
            )}
          </div>
        </div>
        {archive && holds?.error && (
          <p role="alert" className="flex flex-wrap items-center gap-x-3 break-words text-ui-sm text-state-failed">
            Could not check what holds it from the archive: {holds.error.message}
            <Button size="sm" variant="quiet" onClick={again}>Check again</Button>
          </p>
        )}
        {archive && held && holds && (
          <div className="text-ui-sm text-muted">
            <p className="flex flex-wrap items-center gap-x-3">The server refuses to archive it while: <Button size="sm" variant="quiet" onClick={again}>Check again</Button></p>
            <div className="max-h-40 overflow-y-auto">
              <CloseWarningLines check={holds} run={run} onLeave={() => {}} subsessionsLead="Unfinished subsessions:" />
            </div>
          </div>
        )}
        {failed && check?.error && (
          <p role="alert" className="flex flex-wrap items-center gap-x-3 break-words text-ui-sm text-state-failed">
            Could not check its pull requests and commits: {check.error.message}
            <Button size="sm" variant="quiet" onClick={again}>Check again</Button>
          </p>
        )}
        {work && work.warnings.length > 0 && (
          <div className="max-h-40 overflow-y-auto text-ui-sm text-muted">
            <CloseWarningLines check={work} run={run} onLeave={() => {}} />
          </div>
        )}
        {next && (
          <Button size="sm" variant="link" className="max-w-full self-start" onClick={() => open(next.id)}>
            <span className="truncate">Next to review: {runLabel(next)}</span>
            <ChevronRight aria-hidden />
          </Button>
        )}
      </section>
    </div>
  )
}

/** The viewer's next session whose reported success awaits them, oldest first. */
function nextToReview(s: RootState, except: string): RunRecord | undefined {
  const self = s.info?.member.id ?? null
  let next: RunRecord | undefined
  for (const other of Object.values(s.runs)) {
    if (other.id === except || other.member_id !== self || other.archived_at || outcomeHeld(other) || !awaitsCompletion(other) || s.pausedRuns[other.id]) continue
    if (!next || other.stateChangedAt < next.stateChangedAt) next = other
  }
  return next
}

function useNextToReview(run: RunRecord): RunRecord | undefined {
  return useStore((s) => nextToReview(s, run.id))
}

/** One line until opened; opened, it scrolls within a bound so the actions stay on screen. */
function Summary({ text }: { text: string }) {
  const ref = useRef<HTMLParagraphElement>(null)
  const [expanded, setExpanded] = useState(false)
  const [clipped, setClipped] = useState(false)
  useLayoutEffect(() => {
    const p = ref.current
    if (!p || expanded) return
    const measure = () => setClipped(p.scrollHeight > p.clientHeight)
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(p)
    return () => observer.disconnect()
  }, [text, expanded])
  return (
    <div className="flex min-w-0 items-start gap-2">
      <p ref={ref} className={cn('min-w-0 flex-1 text-ui-sm whitespace-pre-wrap text-muted', expanded ? 'max-h-[30vh] overflow-y-auto' : 'line-clamp-1')}>{text}</p>
      {(clipped || expanded) && <Button variant="link" size="sm" className="shrink-0" onClick={() => setExpanded((open) => !open)}>{expanded ? 'Show less' : 'Show more'}</Button>}
    </div>
  )
}

/** The summary of the run's latest success report, which the server records on the workspace timeline. */
function useReportedSummary(run: RunRecord): string | undefined {
  const [summary, setSummary] = useState<string>()
  useEffect(() => {
    let live = true
    api
      .workspaceTimeline({ workspace_id: run.workspace_id, run_id: run.id, types: ['workspace.timeline'], newest: true })
      .then((page) => {
        const reports = page.events.map((e) => (e.payload ?? {}) as TimelinePayload).filter((p) => p.kind === 'report' && p.outcome === 'success')
        if (live) setSummary(reports.at(-1)?.summary)
      })
      .catch(() => {})
    return () => {
      live = false
    }
  }, [run.workspace_id, run.id, run.review_changed_at])
  return summary
}
