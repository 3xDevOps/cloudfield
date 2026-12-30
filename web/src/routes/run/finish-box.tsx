import { NoticeActions, noticeFold, noticeShort, noticeShortIcon } from '@/components/ui/notice-actions'
import { Archive, ArchiveRestore, Download, Check, TriangleAlert } from '@/components/icons'
import { useCallback, useEffect, useId, useState, type ReactNode } from 'react'
import { useShallow } from 'zustand/react/shallow'
import { toast } from 'sonner'
import { byRisk, CloseWarningLines } from '@/components/close-warnings'
import { ChevronRight, Clock, Undo2 } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Code } from '@/components/ui/code'
import { RelativeTime } from '@/components/ui/relative-time'
import { WorkGroup } from '@/components/ui/timeline'
import { api } from '@/lib/api'
import { closeBusyText, closeChangedText, closeState, closeWarned, readCloseCheck } from '@/lib/close-check'
import { canResumeEnded, closeCommand, completable, endWaits, runCommands, useCommandRunner, type Command } from '@/lib/commands'
import { errorSentence } from '@/lib/format'
import { handOverFocus } from '@/lib/hooks'
import { awaitsCompletion, keptCheckout, memberName, outcomeHeld, waitsForSubsessions } from '@/lib/needs-you'
import { useCanResume } from '@/lib/resume'
import { plainReason } from '@/lib/reasons'
import { closedWork, finishedReason, notFinishedYet, runLabel, stateWords } from '@/lib/status'
import type { CloseWarning, CloseWarningKind, RunCloseCheck } from '@/lib/types'
import { cn } from '@/lib/utils'
import { ResumeButton } from '@/routes/board/card-action'
import { summarizePR, usePullRequest } from '@/routes/diff/publish-pr'
import { useLastInterruption } from '@/routes/run/session-pull-requests'
import { sameIdentity, useStore, type RootState } from '@/store'
import { unfinishedChildren } from '@/store/children'
import { useCapability, useRunPresentation, useSelf, useStale } from '@/store/hooks'
import { isTerminal, type RunRecord } from '@/store/runs'
import type { TimelinePayload } from '@/store/sessions'

// Mirrors archiveHolding in internal/sshd/close_check.go.
const archiveHolding = new Set<CloseWarningKind>(['subsessions', 'awaited'])

const quietLine = 'px-2 text-ui-sm text-muted'

/** Ends a finished session from its own page or Review: what is true of its work, the one close that fits, then Archive. */
export function FinishBox({ run, actions, queue, className }: {
  run: RunRecord
  /** More buttons after the decision's own, as Review adds. */
  actions?: ReactNode
  /** Review's list: the session it opens next, offered in place of the viewer's oldest, and how to open it there. */
  queue?: { next?: RunRecord; open: (id: string) => void }
  className?: string
}) {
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
  const canResume = useCanResume(run) && run.status !== 'merged' && !keptCheckout(run)
  // The sandbox line and the header show the end; an ended session's end that waits takes Resume, so its outcome stands meanwhile.
  if (run.sandbox?.state === 'ending' && !(isTerminal(run.status) && endWaits(run.sandbox))) return null
  // The box shows with the session, so what the agent left is open.
  const commands = runCommands({ run: { ...run, finish_unopened: false }, paused, cap, members, self, steerOthers, predicting, stale })
  const find = (id: string) => commands.find((command) => command.id === id)
  if (waitsForSubsessions(run) && !outcomeHeld(run)) return <WaitsForSubsessions run={run} close={find('close')} className={className} />
  if (isTerminal(run.status) && !awaitsCompletion(run) && !waitsForSubsessions(run)) {
    const archive = find('archive')
    const restore = find('restore')
    // What an interrupted or failed session left is shown to any viewer, who may not archive it.
    if (!canResume && !archive && !restore && !(endedBadly(run) && !run.archived_at)) return null
    return <Ended key={run.id} run={run} canResume={canResume} archive={archive} restore={restore} pull={find('pull')} stale={stale} queue={queue} className={className} />
  }
  const reported = (run.status === 'running' || run.status === 'needs-attention') && run.state === 'finished' && !notFinishedYet(run)
  if (outcomeHeld(run)) {
    if (!reported || !run.parent_run_id) return null
    return (
      <div className={className}>
        <p role="region" aria-label="Finish" className={quietLine}>
          This subsession reported to its parent and closes with it:{' '}
          <Button variant="link" className="text-ui-sm" onClick={() => navigate('run', { runId: run.parent_run_id! })}>{parent ? runLabel(parent) : run.parent_run_id}</Button>
        </p>
      </div>
    )
  }
  if (!completable(run)) return null
  const owner = memberName(run.member_id, { members, mergedInto })
  const own = run.member_id === self.id
  const complete = predicting ? undefined : find('complete')
  if (!complete) {
    // A pending verb or a gateway without run.review hides the command; neither is a session the viewer may not close.
    if (own || predicting || !cap.hasMethod('run.review')) return null
    return (
      <div className={className}>
        <p role="region" aria-label="Finish" className={quietLine}>Finished / {owner} owns this session and is asked to mark it complete.</p>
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
      resumes={canResumeEnded({ ...run, status: 'completed' }, cap)}
      canResume={canResume}
      notYet={find('not-yet')}
      later={find('review-later')}
      stale={stale}
      actions={actions}
      className={className}
    />
  )
}

/** A reported success that reads Finished: review only once its open subsessions end: each with its state, to open, and the close that ends them with it. */
function WaitsForSubsessions({ run, close, className }: { run: RunRecord; close?: Command; className?: string }) {
  const children = useStore(useShallow((s) => unfinishedChildren(s.runs, run)))
  const perform = useCommandRunner()
  const open = run.open_subsessions ?? 0
  return (
    <div className={className}>
      <section aria-label="Finish" className="flex min-w-0 flex-col gap-1 rounded-control border border-seam bg-chrome px-2 py-1 text-ui-sm text-muted coarse:pt-2.5 coarse:pb-3">
        <p><span className="font-medium text-text">Reported success</span> / {open === 1 ? '1 subsession still open' : `${open} subsessions still open`}{children.length > 0 ? ':' : '.'}</p>
        {children.length > 0 && (
          <ul className="flex flex-col">
            {children.map((child) => <OpenSubsession key={child.id} child={child} />)}
            {open > children.length && <li className="py-0.5">and {open - children.length} more</li>}
          </ul>
        )}
        <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">
          <p className="min-w-48 flex-1">
            End each from its page, or close this session with them. It reads Finished: review once the last one ends, without waking its agent.
          </p>
          {close && <Button size="sm" variant="secondary" disabled={close.disabled} onClick={() => void perform(close)}>{close.label}</Button>}
        </div>
      </section>
    </div>
  )
}

/** One open subsession: its title, to open it, and its state as its own row reads it. */
function OpenSubsession({ child }: { child: RunRecord }) {
  const navigate = useStore((s) => s.navigate)
  const words = stateWords(useRunPresentation(child))
  const state = [words.label, words.detail].filter(Boolean).join(' / ')
  return (
    <li className="flex min-w-0">
      <Button variant="link" className="min-w-0 shrink justify-start py-0.5 text-ui-sm font-normal coarse:min-h-11" title={`${runLabel(child)} / ${state}`} onClick={() => navigate('run', { runId: child.id })}>
        <span className="min-w-0 truncate"><bdi>{runLabel(child)}</bdi> / <span className="text-muted">{state}</span></span>
      </Button>
    </li>
  )
}

/**
 * The close check as the box shows it, read again when the session changes, when what the check
 * reads changes without a new status (a pull request, a subsession ending) and when the tab comes back.
 */
function useFinishCheck(run: RunRecord, outcome?: 'completed', on = true): { check: RunCloseCheck | undefined; asked: string; set: (check: RunCloseCheck) => void; again: () => void } {
  const asked = closeState(run)
  const moved = useStore((s) => `${s.prSeq[run.id] ?? 0}|${s.gitSeq[run.id] ?? 0}|${unfinishedChildren(s.runs, run).length}`)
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

function Review({ run, owner, complete, merged, resumes, canResume, notYet, later, stale, actions, className }: {
  run: RunRecord
  /** The owner's name when the viewer is someone else. */
  owner?: string
  complete: Command
  merged?: Command
  /** The viewer can resume it after the close. */
  resumes: boolean
  /** The viewer can resume it now. */
  canResume: boolean
  notYet?: Command
  later?: Command
  stale: boolean
  actions?: ReactNode
  className?: string
}) {
  const perform = useCommandRunner()
  const openCloseConfirmation = useStore((s) => s.openCloseConfirmation)
  const { summary } = useReportedSummary(run)
  const { check, asked, set, again } = useFinishCheck(run)
  const tracked = usePullRequest(run, false)
  const [reviewing, setReviewing] = useState(false)
  const [busy, setBusy] = useState(false)
  const [changed, setChanged] = useState(false)
  const [open, setOpen] = useState(false)
  const does = useId()
  const sleeps = useId()
  const panel = useId()

  const live = !isTerminal(run.status)
  // Merged work, with no pull request still open, makes the close a merged one;
  // the session's own unmerged work is then no warning, a subsession's still is.
  const settled = Boolean(check?.merged_pull_request) && !check?.warnings.some((w) => w.kind === 'pull_request' && !w.subsession)
  const mergedClose = live && settled ? merged : undefined
  const asMerged = mergedClose !== undefined
  const shown = check && { ...check, warnings: check.warnings.filter((w) => !(asMerged && w.kind === 'unmerged_work' && !w.subsession)) }
  const warned = closeWarned(shown, 'completed')
  // The row states the git facts, so the click acknowledges them; anything else is listed in CloseConfirmation first.
  const confirms = live && Boolean(shown && !shown.error && shown.warnings.some((w) => !w.subsession && w.kind !== 'pull_request' && w.kind !== 'unmerged_work'))
  const command = mergedClose ? { ...closeCommand(run.id, 'merged'), disabled: mergedClose.disabled } : complete
  const label = !live || !warned ? (asMerged ? 'Close as merged' : 'Mark complete') : 'Close anyway'
  const description = [
    !live ? 'The session has already ended; Mark complete records that its result is accepted.'
      : run.working_branch ? `${label} saves remaining changes to the Cloudfield backup and removes the sandbox, including ignored files. Nothing is pushed upstream.`
        : `${label} commits any uncommitted files to ${run.branch}, closes the session${asMerged ? ' as merged' : ''} and removes its sandbox with the files git ignores.`,
    live && !run.working_branch && (resumes ? 'The branch stays; Resume starts a new sandbox on it.' : 'The branch stays.'),
    owner && 'The close is recorded in your name.',
  ].filter(Boolean).join(' ')
  const asleep = live && run.asleep_since && run.asleep_saved ? 'Asleep: closing starts its sandbox again, without the agent, to commit its files.' : undefined

  const press = useCallback(async (button: HTMLElement) => {
    if (!check || !shown) return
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
        setOpen(true)
        return
      }
      setChanged(false)
      if (!confirms) await perform({ ...command, closes: undefined })
      else if (now.closeConfirmation) toast.info(closeBusyText)
      else {
        // Disabled while busy, the button has lost focus by now, so the confirmation is told where to return it.
        handOverFocus(button)
        openCloseConfirmation({ check: shown, asked, outcome: asMerged ? 'merged' : 'completed', command: { ...command, closes: undefined }, description })
      }
    } finally {
      setBusy(false)
    }
  }, [check, shown, confirms, asMerged, run.id, asked, set, command, perform, openCloseConfirmation, description])

  const pr = tracked.feedback?.pull_request
  const into = pr?.state === 'merged' ? pr.base_branch : run.base_branch
  const title = <><span data-notice-title className="font-medium text-text">{owner ? `${owner}’s session` : 'Finished'}</span> / {fact(shown, settled, run, into, pr && tracked.feedback ? { number: pr.number, text: summarizePR(pr, tracked.feedback).text } : undefined)}</>
  if (run.review === 'later' && !reviewing) {
    return (
      <div className={className}>
        <section aria-label="Finish" className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 rounded-control border border-seam bg-chrome px-2 py-1">
          <span className="min-w-0 flex-1 text-ui-sm text-muted">Kept for later / <span className="text-text">{title}</span></span>
          <Button size="sm" variant="link" onClick={() => setReviewing(true)}>Review now</Button>
          {actions}
        </section>
      </div>
    )
  }
  return (
    <div className={className}>
      <section aria-label="Finish" className={cn(finishBar, 'coarse:pt-2.5 coarse:pb-3')}>
        <div id={panel} hidden={!open} className={cn(panelLines, 'coarse:mb-2')}>
          {changed && <p role="status" className="text-text">This changed since it was shown. Read it again, then close.</p>}
          {shown && !shown.error && shown.warnings.length > 0 && (
            <CloseWarningLines check={shown} run={run} onLeave={() => {}} />
          )}
          <p id={does} hidden={!shown}>{description}</p>
          {asleep && <p id={sleeps}>{asleep}</p>}
          {summary && <p className="whitespace-pre-wrap">The agent’s report: {summary}</p>}
        </div>
        <div className={cn(finishRow, 'coarse:gap-y-1.5')}>
          <Check aria-hidden className="size-4 shrink-0 text-state-done" />
          <div className="min-w-0 flex-1">
            {/* On touch the row hugs its text and keeps a 44px target in ::after; the relative button group stays above that target. */}
            <WorkGroup wrap className="relative coarse:min-h-0 coarse:after:absolute coarse:after:inset-x-0 coarse:after:top-1/2 coarse:after:h-11 coarse:after:-translate-y-1/2" summary={<span className="block truncate">{title}</span>} expanded={open} controls={panel} opensUp onToggle={() => setOpen(!open)} />
          </div>
          <NoticeActions>
            {stale && <span className="text-ui-sm text-muted">Reconnect to act</span>}
            <Button fold={noticeFold} size="sm" variant={shown && !warned ? 'primary' : 'secondary'} aria-describedby={asleep ? `${does} ${sleeps}` : does} hint={shown ? [description, asleep].filter(Boolean).join(' ') : undefined} disabled={!shown || busy || command.disabled} onClick={(event) => void press(event.currentTarget)}>
              <Check aria-hidden className={noticeShortIcon} />{!shown ? 'Checking…' : busy ? 'Closing…' : confirms ? `${label}…` : label}
              {shown && !busy && <span aria-hidden data-short className={noticeShort}>{label === 'Mark complete' ? 'Complete' : 'Close'}{confirms && '…'}</span>}
            </Button>
            {canResume && <ResumeButton fold={noticeFold} run={run} disabled={busy} />}
            {notYet && <Button size="sm" variant="secondary" hint="Keep working and return to Chat" fold={noticeFold} disabled={busy || notYet.disabled} onClick={() => void perform(notYet)}><Undo2 aria-hidden />Not yet</Button>}
            {(later || run.review === 'later') && <Button size="sm" variant="ghost" hint="Keep the result for review without asking the agent to continue" fold={noticeFold} disabled={busy || later?.disabled} onClick={() => (later ? void perform(later) : setReviewing(false))}><Clock aria-hidden />Review later</Button>}
            {actions}
          </NoticeActions>
        </div>
        {shown?.error && (
          <p role="alert" className="flex flex-wrap items-center gap-x-3 break-words pl-5.5 text-ui-sm text-state-failed">
            {shown.error.message}
            <Button size="sm" variant="quiet" onClick={again}>Check again</Button>
          </p>
        )}
      </section>
    </div>
  )
}

const panelLines = 'flex max-h-[min(40dvh,20rem)] flex-col gap-1.5 overflow-y-auto pt-1 pl-6 text-ui-sm text-muted'

/**
 * The bar is a container: under 34rem its line and its actions stack, every bar alike, rather than wrap by length.
 * Beside the line, Open pull request and Review later drop their words first; stacked, the actions have the bar's
 * width and drop them again only when it is narrower still. A touch screen shows no tooltip to name an icon, so there
 * the bar always stacks and its actions keep their words, flowing onto a second line where they must.
 */
const finishBar = '@container/finish flex min-w-0 flex-col gap-1 rounded-control border border-seam bg-chrome px-2 py-1'
const finishRow = 'flex min-w-0 items-center gap-x-2 gap-y-1'

/** What the check says of the session's own work, as the row states it. */
function fact(check: RunCloseCheck | undefined, settled: boolean, run: RunRecord, into: string | undefined, pr?: { number: number; text: string }) {
  if (!check) return <span className="text-muted">checking what closing affects…</span>
  if (check.error) return <span className="text-muted">could not check what closing affects</span>
  const rest = phrases(check.warnings.filter((w) => !w.subsession), run, pr)
  if (!settled) return <span className="text-text">{rest.length > 0 ? rest : 'ready for review'}</span>
  return <><span className="text-state-done">{into ? `merged into ${into}` : 'work merged'}</span>{rest.length > 0 && <span className="text-text"> / {rest}</span>}</>
}

/** One short phrase per kind of warning, most pressing first, joined with " / ", so a row names every one. */
function phrases(warnings: CloseWarning[], run: RunRecord, pr?: { number: number; text: string }): ReactNode[] {
  const base = run.base_branch
  const count = (n: number, one: string, many: string) => (n === 1 ? `1 ${one}` : `${n} ${many}`)
  return [...warnings].sort(byRisk).filter((w, i, all) => all.findIndex((o) => o.kind === w.kind) === i).map((w): ReactNode => {
    switch (w.kind) {
      case 'pull_request': {
        const open = warnings.filter((o) => o.kind === 'pull_request').length
        return open > 1 ? `${open} PRs open` : !w.number ? 'PR open' : `PR #${w.number} open${pr && pr.number === w.number ? ` / ${pr.text}` : ''}`
      }
      case 'unmerged_work':
        if (w.unconfirmed) return 'merge not confirmed'
        if (run.working_branch) return run.working_branch === 'HEAD' ? 'detached HEAD' : `on ${run.working_branch}`
        return <span key="unmerged" className="text-muted">{base ? `commits not merged into ${base}` : 'commits not merged'}</span>
      case 'messages':
        return w.count ? count(w.count, 'unread or recent message from another session', 'unread or recent messages from other sessions') : 'unread or recent messages from other sessions'
      case 'awaited':
        return 'other sessions wait on it'
      case 'subsessions':
        return w.count ? count(w.count, 'open subsession', 'open subsessions') : 'ended subsessions with open work'
      case 'protected':
        return 'protected'
    }
  }).flatMap((phrase, i) => (i > 0 ? [' / ', phrase] : [phrase]))
}

const endedBadly = (run: RunRecord) => run.status === 'failed' || run.status === 'interrupted'

/** A session that has ended: what it ended as, Resume, and the step that takes it out of the lists. */
function Ended({ run, canResume, archive, restore, pull, stale, queue, className }: { run: RunRecord; canResume: boolean; archive?: Command; restore?: Command; pull?: Command; stale: boolean; queue?: { next?: RunRecord; open: (id: string) => void }; className?: string }) {
  const perform = useCommandRunner()
  const navigate = useStore((s) => s.navigate)
  const oldest = useNextToReview(run)
  const next = queue ? queue.next : oldest
  // Only a completed session's archive is refused over the work it still holds.
  const completed = run.status === 'completed' && !run.archived_at
  const failed = endedBadly(run) && !run.archived_at
  const last = useLastInterruption(run.id)
  const separateReason = last && !run.reason?.includes(last.reason)
  const { check, again } = useFinishCheck(run, completed ? 'completed' : undefined, (completed && Boolean(archive)) || failed)
  const [expanded, setExpanded] = useState(false)
  const panel = useId()
  const holds = completed && check ? { ...check, warnings: check.warnings.filter((w) => archiveHolding.has(w.kind)) } : undefined
  const held = holds !== undefined && !holds.error && holds.warnings.some((w) => !w.subsession)
  const work = failed && check && !check.error ? { ...check, warnings: check.warnings.filter((w) => !w.subsession && (w.kind === 'pull_request' || w.kind === 'unmerged_work')) } : undefined
  // A pull request warning names no repository, so the session's own branch must have moved too: one of another repository alone leaves nothing here to pull.
  const ownWork = Boolean(work?.warnings.some((w) => w.kind === 'unmerged_work' || (w.kind === 'pull_request' && run.last_commit && run.last_commit !== run.base_commit)))
  const what = run.archived_at ? 'Archived' : failed ? (run.status === 'failed' ? 'Failed' : 'Interrupted') : finishedReason(run)
  const onBranch = closedWork(run)
  const open = queue?.open ?? ((id: string) => navigate('run', { runId: id }))
  const shelve = async (command: Command) => {
    await perform(command)
    const s = useStore.getState()
    // A refused archive is put back, and the person may have moved on meanwhile.
    if (!s.runs[run.id]?.archived_at || s.route.name !== 'run' || s.route.params.runId !== run.id) return
    const then = nextToReview(s, run.id)
    if (then) open(then.id)
    else navigate('board')
  }
  const line = (
    <>
      <span data-notice-title className={failed ? 'text-state-failed' : 'text-text'}>{what}</span> <RelativeTime at={run.archived_at ?? (run.review === 'accepted' ? run.review_changed_at : undefined) ?? run.finished_at ?? run.stateChangedAt} />
      {failed && run.reason && <span className="break-words"> / {plainReason(run.reason)}</span>}
      {onBranch && <span className="break-words"> / {run.working_branch ? 'Cloudfield backup' : 'Work is on'} <Code>{run.branch}</Code> at <Code>{run.last_commit!.slice(0, 8)}</Code>.</span>}
      {run.archived_at && ' / hidden from the sidebar and lists'}
    </>
  )
  const blocked = archive && held ? holds : undefined
  const listed = blocked ?? (work && work.warnings.length > 0 ? work : undefined)
  return (
    <div className={className}>
      <section aria-label="Finish" className={finishBar}>
        {listed && (
          <div id={panel} hidden={!expanded} className={panelLines}>
            {blocked && <p>The server refuses to archive it while:</p>}
            <CloseWarningLines check={listed} run={run} onLeave={() => {}} closed />
          </div>
        )}
        <div className={finishRow}>
          {failed ? <TriangleAlert aria-hidden className="size-4 shrink-0 text-state-failed" /> : <Check aria-hidden className="size-4 shrink-0 text-state-done" />}
          {listed ? (
            <div className="min-w-0 flex-1">
              <WorkGroup
                wrap
                summary={<span className="block truncate">{line} / {blocked && 'archive blocked: '}{phrases(listed.warnings.filter((w) => !w.subsession), run)}</span>}
                expanded={expanded}
                controls={panel}
                opensUp
                onToggle={() => setExpanded(!expanded)}
              />
            </div>
          ) : (
            <p className="min-w-0 flex-1 truncate text-ui-sm text-muted">{line}</p>
          )}
          <NoticeActions>
            {stale && <span className="text-ui-sm text-muted">Reconnect to act</span>}
            {canResume && <ResumeButton fold={noticeFold} run={run} />}
            {pull && ownWork && <Button fold={noticeFold} size="sm" variant="secondary" disabled={pull.disabled} hint="Fetches the session branch into the linked repository, to continue from it." onClick={() => void perform(pull)}><Download aria-hidden />Pull branch</Button>}
            {restore && <Button fold={noticeFold} size="sm" variant="secondary" disabled={restore.disabled} onClick={() => void perform(restore)}><ArchiveRestore aria-hidden />Restore</Button>}
            {archive && !held && (
              <Button fold={noticeFold} size="sm" variant="secondary" disabled={archive.disabled || (completed && !holds)} hint="Hides it from the sidebar and lists. Restore brings it back." onClick={() => void shelve(archive)}>
                <Archive aria-hidden />Archive
              </Button>
            )}
            {blocked && <Button size="sm" variant="link" onClick={again}>Check again</Button>}
          </NoticeActions>
        </div>
        {failed && last && (last.evidence || separateReason) && (
          <div className="max-h-24 overflow-y-auto text-ui-sm text-muted [overflow-wrap:anywhere]">
            {separateReason && <p>Last interruption <RelativeTime at={last.at} /> / {last.reason}</p>}
            {last.evidence && <p className="font-code whitespace-pre-wrap">{last.evidence}</p>}
          </div>
        )}
        {archive && holds?.error && (
          <p role="alert" className="flex flex-wrap items-center gap-x-3 break-words text-ui-sm text-state-failed">
            Could not check what holds it from the archive: {holds.error.message}
            <Button size="sm" variant="quiet" onClick={again}>Check again</Button>
          </p>
        )}
        {failed && check?.error && (
          <p role="alert" className="flex flex-wrap items-center gap-x-3 break-words text-ui-sm text-state-failed">
            Could not check its pull requests and commits: {check.error.message}
            <Button size="sm" variant="quiet" onClick={again}>Check again</Button>
          </p>
        )}
        {next && (
          <Button size="sm" variant="link" className={cn('max-w-full self-start', listed && 'pl-5.5 coarse:pl-5.5')} onClick={() => open(next.id)}>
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

/** The summary of the run's latest success report, which the server records on the workspace timeline, or why it could not be read. */
export function useReportedSummary(run: RunRecord): { summary?: string; error?: string; read: boolean } {
  const [answer, setAnswer] = useState<{ id: string; summary?: string; error?: string }>()
  useEffect(() => {
    let live = true
    api
      .workspaceTimeline({ workspace_id: run.workspace_id, run_id: run.id, types: ['workspace.timeline'], newest: true })
      .then((page) => {
        const reports = page.events.map((e) => (e.payload ?? {}) as TimelinePayload).filter((p) => p.kind === 'report' && p.outcome === 'success')
        if (live) setAnswer({ id: run.id, summary: reports.at(-1)?.summary })
      })
      .catch((err: unknown) => {
        if (live) setAnswer({ id: run.id, error: errorSentence(err) })
      })
    return () => {
      live = false
    }
  }, [run.workspace_id, run.id, run.review_changed_at])
  const shown = answer?.id === run.id ? answer : undefined
  return { summary: shown?.summary, error: shown?.error, read: shown !== undefined }
}
