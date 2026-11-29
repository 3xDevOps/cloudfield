import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { toast } from 'sonner'
import { CloseWarningLines } from '@/components/close-warnings'
import { ChevronRight } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { RelativeTime } from '@/components/ui/relative-time'
import type { Tone } from '@/components/ui/status-dot'
import { api } from '@/lib/api'
import { closeChangedText, closeState, closeWarned, readCloseCheck } from '@/lib/close-check'
import { canReopenRun, closeCommand, completable, runCommands, useCommandRunner, type Command } from '@/lib/commands'
import { errorSentence } from '@/lib/format'
import { awaitsCompletion, memberName, outcomeHeld } from '@/lib/needs-you'
import { plainReason } from '@/lib/reasons'
import { finishedReason, runLabel } from '@/lib/status'
import type { CloseWarningKind, RunCloseCheck } from '@/lib/types'
import { cn } from '@/lib/utils'
import { summarizePR, usePullRequest } from '@/routes/diff/publish-pr'
import { useStore } from '@/store'
import { useCapability, useSelf, useStale } from '@/store/hooks'
import { isTerminal, type RunRecord } from '@/store/runs'
import type { TimelinePayload } from '@/store/sessions'

type Variant = 'a' | 'b' | 'c'

// PROTOTYPE: the design options are switched here for the screenshots only.
function variant(): Variant {
  const v = typeof window === 'undefined' ? null : window.localStorage.getItem('finish-variant')
  return v === 'b' || v === 'c' ? v : 'a'
}

// Mirrors archiveHolding in internal/sshd/close_check.go.
const archiveHolding = new Set<CloseWarningKind>(['subsessions', 'pull_request', 'awaited', 'cleanup_pending'])

/** What ends a finished session, where its owner reads the result: the facts first, then the one action they support. */
export function FinishBox({ run, className }: { run: RunRecord; className?: string }) {
  const paused = useStore((s) => s.pausedRuns[run.id])
  const predicting = useStore((s) => Boolean(s.predicting[run.id]))
  const members = useStore((s) => s.members)
  const mergedInto = useStore((s) => s.mergedInto)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const cap = useCapability()
  const self = useSelf()
  const stale = useStale()
  // The box shows with the session, so what the agent left is open.
  const commands = runCommands({ run: { ...run, finish_unopened: false }, paused, cap, members, self, steerOthers, predicting, stale })
  const find = (id: string) => commands.find((command) => command.id === id)
  const ended = isTerminal(run.status) && !awaitsCompletion(run)
  if (ended) {
    const archive = find('archive')
    const restore = find('restore')
    if (!archive && !restore) return null
    return <Ended run={run} archive={archive} restore={restore} stale={stale} className={className} />
  }
  if (outcomeHeld(run) || !completable(run)) return null
  if (run.member_id !== self.id) {
    if (variant() === 'c') return null
    return (
      <div className={className}>
        <p role="region" aria-label="Finish" className="px-2 text-ui-sm text-muted">
          The agent reports this task is finished. {memberName(run.member_id, { members, mergedInto })} owns this session and is asked to mark it complete.
        </p>
      </div>
    )
  }
  const complete = find('complete')
  if (!complete) return null
  return (
    <Review
      key={run.id}
      run={run}
      complete={complete}
      merged={find('close') ? closeCommand(run.id, 'merged') : undefined}
      notYet={find('not-yet')}
      later={find('review-later')}
      stale={stale}
      className={className}
    />
  )
}

/** The close check as the box shows it, read again whenever the session changes or the tab comes back. */
function useFinishCheck(run: RunRecord): { check: RunCloseCheck | undefined; asked: string; set: (check: RunCloseCheck) => void } {
  const asked = closeState(run)
  const [read, setRead] = useState<{ check: RunCloseCheck; asked: string }>()
  const [tick, setTick] = useState(0)
  useEffect(() => {
    const again = () => {
      if (document.visibilityState === 'visible') setTick((n) => n + 1)
    }
    document.addEventListener('visibilitychange', again)
    return () => document.removeEventListener('visibilitychange', again)
  }, [])
  useEffect(() => {
    let live = true
    void readCloseCheck(run.id).then((check) => {
      if (live) setRead({ check, asked })
    })
    return () => {
      live = false
    }
  }, [run.id, asked, tick])
  return { check: read?.asked === asked ? read.check : undefined, asked, set: (check) => setRead({ check, asked }) }
}

/** What a check says, to tell whether a newer read says the same. */
function said(check: RunCloseCheck): string {
  return JSON.stringify([check.merged_pull_request ?? null, check.error?.message ?? null, check.warnings.map((w) => [w.kind, w.subsession ?? '', w.url ?? '', w.run_ids ?? [], w.count ?? 0]).sort()])
}

function Review({ run, complete, merged, notYet, later, stale, className }: {
  run: RunRecord
  complete: Command
  merged?: Command
  notYet?: Command
  later?: Command
  stale: boolean
  className?: string
}) {
  const v = variant()
  const perform = useCommandRunner()
  const summary = useReportedSummary(run)
  const { check, asked, set } = useFinishCheck(run)
  const tracked = usePullRequest(run, false)
  const navigate = useStore((s) => s.navigate)
  const next = useNextToReview(run)
  const [reviewing, setReviewing] = useState(false)
  const [busy, setBusy] = useState(false)
  const [changed, setChanged] = useState(false)
  const [failure, setFailure] = useState<string>()
  const does = useId()
  const folded = run.review === 'later' && !reviewing

  // A merged pull request holds the work, so the close records that; unmerged work is then no warning.
  const asMerged = v !== 'c' && Boolean(check?.merged_pull_request) && merged !== undefined
  const outcome = asMerged ? 'merged' : 'completed'
  const shown = check && { ...check, warnings: check.warnings.filter((w) => !(asMerged && w.kind === 'unmerged_work')) }
  const warned = closeWarned(shown, outcome)
  const held = !shown || Boolean(shown.error) || shown.warnings.some((w) => archiveHolding.has(w.kind) && (outcome === 'completed' || w.kind !== 'pull_request'))
  const both = v === 'b' && !warned && !held
  const command = asMerged ? merged! : complete

  const press = useCallback(async () => {
    if (!check) return
    setBusy(true)
    setFailure(undefined)
    try {
      // The box may have stood for hours: the close goes ahead only on what a fresh read still says.
      const fresh = await readCloseCheck(run.id)
      if (closeState(useStore.getState().runs[run.id]) !== asked) {
        toast.info(closeChangedText)
        return
      }
      if (said(fresh) !== said(check)) {
        set(fresh)
        setChanged(true)
        return
      }
      setChanged(false)
      if (!both) {
        await perform({ ...command, closes: undefined })
        return
      }
      if (asMerged) await api.runClose(run.id, 'merged')
      else await api.runReview(run.id, 'complete')
      await api.runArchive(run.id, true)
      toast.success(asMerged ? 'Closed as merged and archived' : 'Marked complete and archived', {
        action: { label: 'Restore', onClick: () => void api.runArchive(run.id, false).catch((err: unknown) => toast.error(`Restore failed: ${errorSentence(err)}`)) },
      })
      if (next) navigate('run', { runId: next.id })
    } catch (err) {
      setFailure(errorSentence(err))
    } finally {
      setBusy(false)
    }
  }, [check, run.id, asked, set, both, command, perform, asMerged, next, navigate])

  if (v === 'c') return <Classic complete={complete} notYet={notYet} later={later} stale={stale} summary={summary} check={shown} folded={folded} onReview={setReviewing} className={className} />

  const fact = lead(shown, tracked.feedback ? { number: tracked.feedback.pull_request?.number, text: tracked.feedback.pull_request ? summarizePR(tracked.feedback.pull_request, tracked.feedback).text : undefined } : undefined)
  const label = !shown ? 'Checking…' : warned ? 'Close anyway' : both ? (asMerged ? 'Close as merged and archive' : 'Complete and archive') : asMerged ? 'Close as merged' : 'Mark complete'
  const reopen = canReopenRun({ ...run, status: 'completed', container_retained_until: 'kept' })
  const effect = `Commits its files to ${run.branch}, which stays, and closes the session${asMerged ? ' as merged' : ''}.${reopen ? ' Relaunch reopens it while its sandbox is kept.' : ''}${both ? ' Archiving hides it from the sidebar until you restore it.' : ''}`
  const primary = (
    <Button
      size="sm"
      variant="secondary"
      aria-describedby={does}
      disabled={!shown || busy || command.disabled}
      onClick={() => void press()}
    >
      {busy ? 'Closing…' : label}
    </Button>
  )

  if (folded) {
    return (
      <div className={className}>
        <div role="region" aria-label="Finish" className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 rounded-control border border-seam bg-chrome px-2 py-1">
          <span className="min-w-0 flex-1 text-ui-sm text-muted">Finished, kept for later · <span className="text-text">{fact.text}</span></span>
          <Button size="sm" variant="link" onClick={() => setReviewing(true)}>Review now</Button>
        </div>
      </div>
    )
  }
  return (
    <div className={className}>
      <section aria-label="Finish" className="flex flex-col gap-1.5 rounded-panel border border-seam bg-chrome px-3 py-2 text-ui">
        <p className="font-medium text-text">Finished · <span className={fact.strong}>{fact.text}</span></p>
        {summary && <Summary text={summary} />}
        {shown?.error && (
          <p role="alert" className="flex flex-wrap items-center gap-x-3 break-words text-ui-sm text-state-failed">
            {shown.error.message}
            <Button size="sm" variant="quiet" onClick={() => void readCloseCheck(run.id).then(set)}>Check again</Button>
          </p>
        )}
        {shown && !shown.error && shown.warnings.length > 0 && <CloseWarningLines check={shown} run={run} onLeave={() => {}} subsessionsLead="Still running, close with it:" />}
        {run.asleep_since && run.asleep_saved && <p className="text-ui-sm text-muted">Asleep: closing wakes it to commit its files, then ends its processes.</p>}
        {changed && <p role="status" className="text-ui-sm text-text">This changed since it was shown. Read it again, then close.</p>}
        {failure && <p role="alert" className="break-words text-ui-sm text-state-failed">Close failed: {failure}</p>}
        <p id={does} className="text-ui-sm text-muted">{effect}</p>
        <div className="flex flex-wrap items-center gap-2">
          {stale && <span className="self-center text-ui-sm text-muted">Reconnect to act</span>}
          {primary}
          {both && <Button size="sm" variant="secondary" disabled={busy || complete.disabled} onClick={() => void perform({ ...command, closes: undefined })}>{asMerged ? 'Close as merged' : 'Mark complete'}</Button>}
          {notYet && <Button size="sm" variant="secondary" disabled={busy || notYet.disabled} onClick={() => void perform(notYet)}>Not yet</Button>}
          <Button size="sm" variant="ghost" disabled={busy || later?.disabled} onClick={() => (later ? void perform(later) : setReviewing(false))}>Review later</Button>
        </div>
      </section>
    </div>
  )
}

function lead(check: RunCloseCheck | undefined, pr: { number?: number; text?: string } | undefined): { tone: Tone; text: ReactNode; strong: string } {
  if (!check) return { tone: 'review', text: 'checking what closing affects…', strong: 'text-muted' }
  if (check.error) return { tone: 'failed', text: 'could not check what closing affects', strong: 'text-state-failed' }
  const own = check.warnings.filter((w) => !w.subsession)
  const open = own.filter((w) => w.kind === 'pull_request')
  if (open.length > 0) {
    const checks = open.length === 1 && pr?.number === open[0].number && pr?.text ? ` · ${pr.text}` : ''
    return { tone: 'review', text: open.length === 1 ? `pull request #${open[0].number} is open, not merged${checks}` : `${open.length} pull requests are open, not merged`, strong: 'text-text' }
  }
  if (check.merged_pull_request) return { tone: 'done', text: pr?.number ? `pull request #${pr.number} merged` : 'pull request merged', strong: 'text-state-done' }
  if (own.some((w) => w.kind === 'unmerged_work')) return { tone: 'review', text: 'commits not in a merged pull request', strong: 'text-text' }
  if (own.some((w) => w.kind === 'subsessions')) return { tone: 'review', text: 'subsessions still running', strong: 'text-text' }
  return { tone: 'review', text: 'no open pull request or unmerged commits', strong: 'text-text' }
}

/** Today's callout, with the facts as a line under it and the warnings in the existing dialog. */
function Classic({ complete, notYet, later, stale, summary, check, folded, onReview, className }: {
  complete: Command
  notYet?: Command
  later?: Command
  stale: boolean
  summary?: string
  check?: RunCloseCheck
  folded: boolean
  onReview: (reviewing: boolean) => void
  className?: string
}) {
  const perform = useCommandRunner()
  const closes = useId()
  const fact = lead(check, undefined)
  if (folded) {
    return (
      <div className={className}>
        <div role="region" aria-label="Finish" className="flex items-center gap-1 text-ui-sm text-muted">
          <span>Finished, kept for later ·</span>
          <Button size="sm" variant="link" onClick={() => onReview(true)}>Review now</Button>
        </div>
      </div>
    )
  }
  return (
    <div className={className}>
      <Callout
        tone="review"
        className="border border-seam"
        role="region"
        aria-label="Finish"
        title={<span className="text-text">Your agent reports this task is finished. <span className="whitespace-nowrap">Mark complete?</span></span>}
        actions={
          <>
            {stale && <span className="self-center text-ui-sm text-muted">Reconnect to act</span>}
            <span className="flex items-center gap-2">
              <Button size="sm" variant="secondary" aria-describedby={closes} disabled={complete.disabled} onClick={() => void perform(complete)}>Mark complete</Button>
              <span id={closes} className="text-ui-sm text-muted">Closes the session.</span>
            </span>
            {notYet && <Button size="sm" variant="secondary" disabled={notYet.disabled} onClick={() => void perform(notYet)}>Not yet</Button>}
            <Button size="sm" variant="ghost" disabled={later?.disabled} onClick={() => (later ? void perform(later) : onReview(false))}>Review later</Button>
          </>
        }
      >
        {summary && <Summary text={summary} />}
        <p className="text-ui-sm text-muted">Before you close: <span className={fact.strong}>{fact.text}</span>.</p>
      </Callout>
    </div>
  )
}

/** A session that has ended: what it ended as, and the step that takes it out of the lists. */
function Ended({ run, archive, restore, stale, className }: { run: RunRecord; archive?: Command; restore?: Command; stale: boolean; className?: string }) {
  const v = variant()
  const perform = useCommandRunner()
  const navigate = useStore((s) => s.navigate)
  const next = useNextToReview(run)
  const [holds, setHolds] = useState<RunCloseCheck>()
  const asked = closeState(run)
  const completed = run.status === 'completed' && !run.archived_at
  useEffect(() => {
    setHolds(undefined)
    if (!completed) return
    let live = true
    void readCloseCheck(run.id, 'completed').then((check) => {
      if (live) setHolds({ ...check, warnings: check.warnings.filter((w) => archiveHolding.has(w.kind)) })
    })
    return () => {
      live = false
    }
  }, [run.id, asked, completed])
  const held = completed && holds !== undefined && (Boolean(holds.error) || holds.warnings.some((w) => !w.subsession))
  const failed = (run.status === 'failed' || run.status === 'interrupted') && !run.archived_at
  const what = run.archived_at ? 'Archived' : failed ? (run.status === 'failed' ? 'Failed' : 'Interrupted') : finishedReason(run)
  const at = run.archived_at ?? run.finished_at ?? run.stateChangedAt
  return (
    <div className={className}>
      <section aria-label="Finish" className={cn('flex min-w-0 flex-col gap-1 rounded-control border border-seam bg-chrome px-2 py-1', v === 'c' && 'border-transparent bg-transparent px-0')}>
        <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">
          <p className="min-w-48 flex-1 text-ui-sm text-muted">
            <span className={failed ? 'text-state-failed' : 'text-text'}>{what}</span> <RelativeTime at={at} />
            {failed && run.reason && <span className="break-words"> · {plainReason(run.reason)}</span>}
          </p>
          {stale && <span className="text-ui-sm text-muted">Reconnect to act</span>}
          {restore && <Button size="sm" variant="secondary" disabled={restore.disabled} onClick={() => void perform(restore)}>Restore</Button>}
          {archive && !held && <Button size="sm" variant="secondary" disabled={archive.disabled || (completed && !holds)} hint="Hides it from the sidebar and lists. Restore brings it back." onClick={() => void perform(archive)}>Archive</Button>}
        </div>
        {held && holds && (
          <div className="text-ui-sm text-muted">
            <p>It cannot be archived yet:</p>
            <CloseWarningLines check={holds} run={run} onLeave={() => {}} />
          </div>
        )}
        {v !== 'c' && next && (
          <Button size="sm" variant="link" className="max-w-full self-start" onClick={() => navigate('run', { runId: next.id })}>
            <span className="truncate">Next to review: {runLabel(next)}</span>
            <ChevronRight aria-hidden />
          </Button>
        )}
      </section>
    </div>
  )
}

/** The viewer's next session whose reported success awaits them, oldest first. */
function useNextToReview(run: RunRecord): RunRecord | undefined {
  const self = useStore((s) => s.info?.member.id ?? null)
  return useStore((s) => {
    let next: RunRecord | undefined
    for (const other of Object.values(s.runs)) {
      if (other.id === run.id || other.member_id !== self || other.archived_at || outcomeHeld(other) || !awaitsCompletion(other) || s.pausedRuns[other.id]) continue
      if (!next || other.stateChangedAt < next.stateChangedAt) next = other
    }
    return next
  })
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
    <>
      <p ref={ref} className={cn('text-ui-sm whitespace-pre-wrap text-muted', expanded ? 'max-h-[30vh] overflow-y-auto' : 'line-clamp-1')}>{text}</p>
      {(clipped || expanded) && <Button variant="link" size="sm" onClick={() => setExpanded((open) => !open)}>{expanded ? 'Show less' : 'Show more'}</Button>}
    </>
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
