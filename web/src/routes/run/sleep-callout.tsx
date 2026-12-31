import { noticeFold } from '@/components/ui/notice-actions'
import { ChevronRight, Hourglass, X, RotateCw, MessageSquarePlus, Play, TriangleAlert } from '@/components/icons'
import { useEffect, useId, useState } from 'react'
import { toast } from 'sonner'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Clock, Moon } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout, CalloutRow } from '@/components/ui/callout'
import { Code } from '@/components/ui/code'
import { Spinner } from '@/components/ui/spinner'
import { WorkGroup } from '@/components/ui/timeline'
import { api } from '@/lib/api'
import { useClock, useSecondClock } from '@/lib/clock'
import { canResumeEnded } from '@/lib/commands'
import { clockTime, errorSentence, formatDuration } from '@/lib/format'
import { agentNotRunning, isPaused, keptCheckout } from '@/lib/needs-you'
import { allowed } from '@/lib/permissions'
import type { RunParks } from '@/lib/types'
import { chevronTurn, cn, focusRingShown } from '@/lib/utils'
import { AgentCallout } from '@/routes/run/agent-callout'
import { sleepFold } from '@/routes/run/composer-fold'
import { noSandboxHint } from '@/routes/run/composer-state'
import { useResumeAction } from '@/routes/run/resume-action'
import { shelfItem, shelfList, toggleSessionBar } from '@/routes/run/session-bars'
import { typingWakes } from '@/routes/run/typing'
import { sameIdentity, useStore } from '@/store'
import { useCapability, useSandboxServer, useSelf } from '@/store/hooks'
import { useParks } from '@/store/parks'
import { isTerminal, type RunRecord } from '@/store/runs'

// The session's record carries no time a start or an end began, so the elapsed time counts from when this page first saw it.
const seen = new Map<string, { state: string; at: number }>()

useStore.subscribe((state, previous) => {
  if (state.runs === previous.runs) return
  for (const [runID, first] of seen) {
    if (state.runs[runID]?.sandbox?.state !== first.state) seen.delete(runID)
  }
})

/** When this page first saw the session's sandbox in its state, starting, ending or releasing. */
function useSeenSince(run: RunRecord): number {
  const state = run.sandbox!.state
  const [since] = useState(() => (seen.get(run.id)?.state === state ? seen.get(run.id)!.at : Date.now()))
  useEffect(() => {
    seen.set(run.id, { state, at: since })
  }, [run.id, state, since])
  return since
}

/** A sandbox being built for the session: the step it is at, and after 10 seconds how long it has taken. */
function StartingLine({ run }: { run: RunRecord }) {
  const took = useSecondClock(true) - useSeenSince(run)
  return (
    <Callout tone="paused" icon={false} className="min-h-0 rounded-control px-2 py-0">
      <p className="flex min-h-6 items-center gap-2 py-0.5 text-ui-sm text-muted coarse:min-h-11">
        <Spinner label="Starting the sandbox" />
        <span className="min-w-0 flex-1 break-words">
          {run.sandbox?.step || 'Starting sandbox'}…{took >= 10_000 && <> / <span className="tabular-nums">{formatDuration(took)}</span></>}
        </span>
      </p>
    </Callout>
  )
}

/**
 * The session's end saving its work and removing its sandbox, open or already ended, or the release of an open
 * session's sandbox: the step the server names, where the work goes, why it waits and when it tries again or else after
 * 10 seconds how long it has taken, and that Resume comes back once it is done. `resume`: no message box is on screen,
 * so a release gets Resume, plain beside the header's.
 */
function EndingLine({ run, resumesAfter, resume = false }: { run: RunRecord; resumesAfter: boolean; resume?: boolean }) {
  const { error, retry_at: retryAt, state } = run.sandbox!
  const step = run.sandbox!.step || 'Saving work'
  const now = useSecondClock(true)
  const took = now - useSeenSince(run)
  const { action } = useResumeAction(run)
  const releasing = state === 'releasing'
  const waits = Boolean(error && retryAt)
  const branch = <Code className="inline-block max-w-full">{run.branch}</Code>
  const next = retryAt && Date.parse(retryAt) > now ? <>at <time dateTime={retryAt}>{clockTime(retryAt, now)}</time></> : 'soon'
  return (
    <Callout tone="paused" icon={false} className="min-h-0 rounded-control px-2 py-0">
      <p className="flex min-h-6 items-center gap-2 py-0.5 text-ui-sm text-muted coarse:min-h-11">
        {releasing && waits ? <Clock aria-hidden className="size-4 shrink-0" /> : <Spinner label={releasing ? 'Freeing the sandbox' : 'Closing'} />}
        <span className="min-w-0 flex-1 break-words">
          {!releasing ? <>Closing… {step}{step === 'Saving work' && <> to {branch}</>}</>
            : step === 'Removing the sandbox' ? <>Freeing the sandbox: work saved to {branch}, removing the sandbox</>
              : <>Freeing the sandbox: {step.charAt(0).toLowerCase() + step.slice(1)}{step === 'Saving work' && <> to {branch}</>}</>}
          {waits ? (
            <>. The last try did not work: {error}. {releasing ? 'Next try' : 'Cloudfield tries again'} {next}.</>
          ) : (
            <>{took >= 10_000 && <> / <span className="tabular-nums">{formatDuration(took)}</span></>}.</>
          )}
          {resumesAfter && ' Resume comes back when Cloudfield is done.'}
        </span>
        {resume && releasing && action && <Button size="sm" variant="secondary" disabled={action.disabled} onClick={action.act}>{action.label}</Button>}
      </p>
    </Callout>
  )
}

/** Close session on a session a resume reopened and whose sandbox did not start: the server ends it again as it had ended. */
function CloseAsBefore({ run }: { run: RunRecord }) {
  const [busy, setBusy] = useState(false)
  const before = run.sandbox?.ended_before
  if (!before) return null
  const close = async () => {
    const same = sameIdentity()
    setBusy(true)
    try {
      const closed = await api.runClose(run.id, 'abandoned')
      if (same()) useStore.getState().upsertRun(closed)
    } catch (err) {
      toast.error(`Close failed: ${errorSentence(err)}`)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Button fold={noticeFold} size="sm" variant="secondary" disabled={busy} hint={`Ends the session again as ${before}, as it was before it was resumed`} onClick={() => void close()}>
      <X aria-hidden />Close session
    </Button>
  )
}

/**
 * An open session with no sandbox where no message box is on screen, the Terminal view: since when, that a key typed in
 * the terminal starts one where it does, and Resume, plain beside the header's.
 */
function NoSandbox({ run, typing, parks }: { run: RunRecord; typing: boolean; parks?: RunParks }) {
  const now = useClock()
  const { action } = useResumeAction(run)
  const [open, setOpen] = useState(false)
  const aboutID = useId()
  const released = run.sandbox?.released_at
  return (
    <Callout tone="paused" icon={false} className="min-h-0 rounded-control px-2 py-0">
      <div className="flex items-center gap-3">
        <div className="min-w-0 flex-1">
          <WorkGroup
            summary={<>No sandbox{released && <> since <time dateTime={released}>{clockTime(released, now)}</time></>}{typing && <> <span className="coarse:hidden">/ type to start a new one</span></>}</>}
            expanded={open}
            controls={aboutID}
            wrap
            onToggle={() => setOpen(!open)}
          />
        </div>
        {action && <Button size="sm" variant="secondary" disabled={action.disabled} onClick={action.act}>{action.label}</Button>}
      </div>
      <p id={aboutID} hidden={!open} className="pb-1 pl-5.5 text-ui-sm text-muted">{noSandboxHint(run, false, parks)}</p>
    </Callout>
  )
}

/** The real error of a sandbox start that failed, was refused or waits for room, Retry, and Close session when a resume reopened the session. */
function StartFailed({ run, failure, maySteer, opensUp }: { run: RunRecord; failure: string; maySteer: boolean; opensUp: boolean }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  // A start that fails within one frame never shows as starting, so any newer sandbox record ends the wait.
  useEffect(() => setBusy(false), [run.sandbox])
  const retry = async () => {
    setBusy(true)
    setError(undefined)
    try {
      await api.runResume(run.id)
    } catch (err) {
      setError(errorSentence(err))
      setBusy(false)
    }
  }
  // The start this press asked for replaces the row once the session's record says it began.
  if (busy) {
    return (
      <Callout tone="paused" icon={false} className="min-h-0 rounded-control px-2 py-0">
        <p className="flex min-h-6 items-center gap-2 py-0.5 text-ui-sm text-muted coarse:min-h-11">
          <Spinner label="Retrying" />
          <span className="min-w-0 flex-1 break-words">Retrying… Starting a new sandbox.</span>
        </p>
      </Callout>
    )
  }
  const before = run.sandbox?.ended_before
  const waits = !error && run.sandbox?.waits_for_room
  return (
    <CalloutRow mark={waits ? <Hourglass /> : <TriangleAlert />}
      tone={waits ? 'waiting' : 'failed'}
      title={error ? 'Retry failed' : waits ? 'Waiting for room' : 'Sandbox did not start'}
      inline={error ?? failure}
      opensUp={opensUp}
      actions={maySteer && (
        <>
          <Button fold={noticeFold} size="sm" variant="secondary" hint={waits ? 'Tries to start the sandbox now' : "Starts a new sandbox on the session's branch"} onClick={() => void retry()}>
            <RotateCw aria-hidden />Retry
          </Button>
          <CloseAsBefore run={run} />
        </>
      )}
    >
      {error && <p className="font-code break-words">{error}</p>}
      <p className="font-code break-words">{failure}</p>
      <p className="mt-1 text-muted">
        {run.sandbox?.waits_for_room
          ? 'The sandbox starts by itself once the server has room. Until then nothing runs in this session, and a message you send waits.'
          : 'The session is open with no sandbox, so nothing runs in it, and a message sent now waits until one is up.'}
        {maySteer
          ? `${run.sandbox?.waits_for_room ? ' Retry tries now.' : " Retry starts a new sandbox on the session's branch."}${before ? ` Close session ends it again as ${before}, as it was before it was resumed.` : ''}`
          : ' A member who may steer the session can retry.'}
      </p>
    </CalloutRow>
  )
}

export interface Wake {
  busy: boolean
  error?: string
  act: () => Promise<void>
}

/** The wake this page asked for. Chat's shelf starts it and its notice shows how it failed, so both read one. */
export function useWake(run: RunRecord): Wake {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  // A failure belongs to one sleep; the next one starts clean.
  useEffect(() => setError(undefined), [run.asleep_since])
  const act = async () => {
    setBusy(true)
    setError(undefined)
    try {
      // run.resume would also start an agent that is not running; run.wake leaves it stopped in the shell.
      await (agentNotRunning(run) ? api.runWake(run.id) : api.runResume(run.id))
    } catch (err) {
      setError(errorSentence(err))
    } finally {
      setBusy(false)
    }
  }
  return { busy, error, act }
}

function useMaySteer(run: RunRecord) {
  const self = useSelf(run.workspace_id)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  return allowed('steer', self, { owner: run.member_id, protected: run.protected, steerOthers })
}

export function sleepShape(run: RunRecord, wake: Wake) {
  const waking = run.waking === true || wake.busy
  const failure = wake.error ?? run.wake_error
  const settled = !isTerminal(run.status) && !['releasing', 'ending', 'starting', 'none'].includes(run.sandbox?.state ?? '')
  return {
    waking,
    failure,
    // A sleep with nothing wrong. A stopped agent has its own row, unless its wake is under way.
    quiet: settled && run.asleep_since !== undefined && (waking || (failure === undefined && !agentNotRunning(run))),
  }
}

/** What the sleep kept and what wakes it. */
function sleepAbout(run: RunRecord, maySteer: boolean) {
  const inMemory = run.asleep_in_memory === true
  const saved = run.asleep_saved === true
  const kept = ' Its processes, terminals, files and conversation come back where they were; connections to outside the session may not.'
  return (inMemory
    ? 'Cloudfield kept the idle session in memory, so it wakes at once. If it sleeps much longer or the server needs the memory, Cloudfield saves it to disk.' + kept
    : saved
      ? 'Cloudfield saved the idle session to disk.' + kept
      : 'Cloudfield stopped the idle container. The conversation, files and checkout are kept; running processes are not.')
    // A message to an agent that is not running waits without a wake.
    + (maySteer ? `${agentNotRunning(run) ? ' Open the shell' : ' Send a message or press Resume'} to ${inMemory ? 'wake' : saved ? 'restore' : 'start'} it.` : '')
}

function wakeHint(run: RunRecord) {
  if (agentNotRunning(run)) return 'Wakes the session to its shell'
  if (run.asleep_in_memory) return 'Wakes the session from memory'
  return run.asleep_saved ? 'Restores the saved session' : 'Starts the container and restores the conversation'
}

function wakingDetail(run: RunRecord) {
  if (run.asleep_in_memory) return 'Bringing the session back from memory.'
  if (run.asleep_saved) return 'Restoring the saved session.'
  return agentNotRunning(run) && !run.conversation_resumable ? 'Starting the container.' : 'Starting the container and restoring the agent’s conversation.'
}

const sleepBar = 'sleep-bar'

/** In the shelf over Chat's box, at its trailing end: since when the session sleeps, which opens what the sleep kept, and Resume; or the wake under way. */
export function SleepBar({ run, wake }: { run: RunRecord; wake: Wake }) {
  const now = useClock()
  const maySteer = useMaySteer(run)
  const open = useStore((s) => s.expandedRows[run.id]?.[sleepBar] === true)
  const aboutID = useId()
  const { waking, quiet } = sleepShape(run, wake)
  const asleep = quiet && !waking
  useEffect(() => {
    if (asleep) return () => useStore.getState().setSessionRow(run.id, sleepBar, false)
  }, [asleep, run.id])
  if (!quiet) return null
  if (waking) {
    return (
      <p data-slot="sleep-bar" className="col-start-4 col-end-6 row-start-2 flex h-6.5 min-w-0 items-center gap-1.5 justify-self-end px-2 text-ui-sm text-muted coarse:h-11">
        <Spinner label="Waking" />
        <span className="min-w-0 truncate">Waking…<span className={sleepFold.detail}> {wakingDetail(run)}</span></span>
      </p>
    )
  }
  const at = clockTime(run.asleep_since!, now)
  const stopped = run.asleep_saved ? '' : ', processes stopped'
  return (
    <section aria-label="Sleep" data-slot="sleep-bar" className="contents">
      <p id={aboutID} hidden={!open} className={cn(shelfList, 'pt-1.5 pr-2 pb-2 pl-8 text-ui-sm text-muted coarse:pl-9')}>{sleepAbout(run, maySteer)}</p>
      <Button
        variant="ghost"
        size="card"
        aria-label={`Asleep since ${at}${stopped}`}
        aria-expanded={open}
        aria-controls={aboutID}
        className={cn(shelfItem, 'col-start-4 max-w-full justify-self-end')}
        onClick={() => toggleSessionBar(run.id, sleepBar, !open)}
      >
        <Moon aria-hidden className="text-icon-faint" />
        <span className={cn('min-w-0 truncate', sleepFold.word)}>
          Asleep<span className={sleepFold.time}> since <time dateTime={run.asleep_since}>{at}</time></span><span className={sleepFold.detail}>{stopped}</span>
        </span>
        <ChevronRight aria-hidden className={cn('size-3 text-icon-faint', sleepFold.word, chevronTurn, open && '-rotate-90')} />
      </Button>
      {maySteer && (
        <Button variant="ghost" size="card" hint={wakeHint(run)} className={cn(shelfItem, 'col-start-5 font-medium text-text')} onClick={() => void wake.act()}>
          <Play aria-hidden />Resume
        </Button>
      )}
    </section>
  )
}

/**
 * What the session's sandbox needs said: one that is starting, did not start, or is being removed by its end or a
 * release; a wake that failed; an awake session whose agent did not restore its conversation, and the two ways to open
 * one; or a Standard one whose terminal runs a shell, awake, asleep or paused, and the ways to start its agent again.
 * `noComposer`: no message box is on screen, so a session with no sandbox gets its own row with Resume.
 */
export function SleepNotice({ run, wake, opensUp = false, noComposer = false }: { run: RunRecord; wake: Wake; opensUp?: boolean; noComposer?: boolean }) {
  const now = useClock()
  const paused = useStore((s) => isPaused(run, s))
  const maySteer = useMaySteer(run)
  const cap = useCapability()
  // canResumeEnded reads the server's features outside React.
  useSandboxServer()
  const parks = useParks(run)
  const since = run.asleep_since
  // The parked checkout banner says where an unfinished park stands, and this line would call it under way.
  if (run.sandbox?.state === 'releasing') return parks?.incomplete ? null : <EndingLine run={run} resumesAfter={false} resume={noComposer} />
  if (run.sandbox?.state === 'ending') {
    return <EndingLine run={run} resumesAfter={maySteer && !canResumeEnded(run, cap) && canResumeEnded({ mode: run.mode, status: 'abandoned' }, cap)} />
  }
  // A closed session reopens through Resume, which the header and the finish box offer.
  if (isTerminal(run.status)) return null
  if (run.sandbox?.state === 'starting') return <StartingLine run={run} />
  if (run.sandbox?.state === 'none') {
    if (run.sandbox.error) return <StartFailed run={run} failure={run.sandbox.error} maySteer={maySteer} opensUp={opensUp} />
    // Beside a message box the box offers Resume and says why.
    return noComposer && !keptCheckout(run) ? <NoSandbox run={run} parks={parks} typing={maySteer && typingWakes(run, paused, true) !== undefined} /> : null
  }
  const { waking, failure, quiet } = sleepShape(run, wake)
  if (quiet) return null
  // A wake under way or failed keeps its own row.
  const shellOnly = agentNotRunning(run)
  if (shellOnly && !(since && failure !== undefined && !waking)) {
    return <AgentCallout run={run} maySteer={maySteer} paused={paused} opensUp={opensUp} terminal={noComposer} onWake={() => void wake.act()} />
  }
  // A paused session's Resume restores the conversation itself.
  if (!since) return run.conversation_error && !paused ? <ConversationCallout run={run} error={run.conversation_error} maySteer={maySteer} opensUp={opensUp} /> : null
  return (
    <CalloutRow
      mark={<TriangleAlert />}
      tone="failed"
      title="Wake failed"
      inline={failure!.replace(/^wake the session: /, '')}
      actions={maySteer && (
        <>
          <Button fold={noticeFold} size="sm" variant="secondary" hint={wakeHint(run)} onClick={() => void wake.act()}>
            <Play aria-hidden />{shellOnly ? 'Open the shell' : 'Resume'}
          </Button>
          <CloseAsBefore run={run} />
        </>
      )}
      opensUp={opensUp}
    >
      <p>{failure}</p>
      <p className="mt-1 text-muted">
        Asleep since <time dateTime={since}>{clockTime(since, now)}</time>. {sleepAbout(run, maySteer)}
        {maySteer && run.sandbox?.ended_before && ` Close session ends it again as ${run.sandbox.ended_before}, as it was before it was resumed.`}
      </p>
    </CalloutRow>
  )
}

/** Above a terminal, which has no shelf: the notice, or the sleep as a line of its own with Resume. */
export function SleepCallout({ run, noComposer = false }: { run: RunRecord; noComposer?: boolean }) {
  const now = useClock()
  const maySteer = useMaySteer(run)
  const wake = useWake(run)
  const [open, setOpen] = useState(false)
  const aboutID = useId()
  const { waking, quiet } = sleepShape(run, wake)
  if (!quiet) return <SleepNotice run={run} wake={wake} noComposer={noComposer} />
  return (
    <Callout tone="paused" icon={false} className="min-h-0 rounded-control px-2 py-0">
      {waking ? (
        <p className="flex min-h-6 items-center gap-2 py-0.5 text-ui-sm text-muted coarse:min-h-11">
          <Spinner label="Waking" />
          <span className="min-w-0 flex-1 break-words">Waking… {wakingDetail(run)}</span>
        </p>
      ) : (
        <>
          <div className="flex items-center gap-3">
            <div className="min-w-0 flex-1">
              <WorkGroup
                summary={<><Moon aria-hidden className="mr-2 inline size-4" />Asleep since <time dateTime={run.asleep_since}>{clockTime(run.asleep_since!, now)}</time>{!run.asleep_saved && ', processes stopped'}</>}
                expanded={open}
                controls={aboutID}
                wrap
                onToggle={() => setOpen(!open)}
              />
            </div>
            {maySteer && <Button size="sm" variant="secondary" hint={wakeHint(run)} onClick={() => void wake.act()}><Play aria-hidden />Resume</Button>}
          </div>
          <p id={aboutID} hidden={!open} className="pb-1 pl-5.5 text-ui-sm text-muted">{sleepAbout(run, maySteer)}</p>
        </>
      )}
    </Callout>
  )
}

type ConversationAction = 'retry' | 'new'

const opening: Record<ConversationAction, string> = {
  retry: 'Retrying… Asking the agent to restore the conversation.',
  new: 'Starting a new conversation…',
}

const failedTitle: Record<ConversationAction, string> = {
  retry: 'Retry failed',
  new: 'New conversation failed',
}

/** Asks before an Enhanced session's conversation is replaced: the earlier one cannot be restored after it. */
export function ConfirmNewConversation({ open, onOpenChange, onConfirm }: { open: boolean; onOpenChange: (open: boolean) => void; onConfirm: () => void }) {
  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>Start a new conversation?</AlertDialogTitle>
          <AlertDialogDescription>
            The agent starts over in this sandbox with a brief of what the session did. It does not see the earlier conversation, and that one cannot be restored after this. Your files and this timeline stay.
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel className={focusRingShown}>Cancel</AlertDialogCancel>
          <AlertDialogAction onClick={onConfirm}>Start a new conversation</AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}

/** The agent's error for the conversation it did not restore, Retry, and Start a new conversation once the person confirms it. */
function ConversationCallout({ run, error: lost, maySteer, opensUp }: { run: RunRecord; error: string; maySteer: boolean; opensUp: boolean }) {
  const [busy, setBusy] = useState<ConversationAction>()
  const [error, setError] = useState<string>()
  const [failed, setFailed] = useState<ConversationAction>()
  const [confirm, setConfirm] = useState(false)
  // A newer failure replaces what the last click showed; an open conversation unmounts this.
  // The title keeps the click that failed: the server's record of that failure can land after the refusal.
  useEffect(() => {
    setBusy(undefined)
    setError(undefined)
  }, [lost])
  const act = async (action: ConversationAction) => {
    setBusy(action)
    setError(undefined)
    setFailed(undefined)
    try {
      await api.runConversation(run.id, action)
    } catch (err) {
      setError(errorSentence(err))
      setFailed(action)
      setBusy(undefined)
    }
  }
  if (busy) {
    return (
      <Callout tone="paused" icon={false} className="min-h-0 rounded-control px-2 py-0">
        <p className="flex min-h-6 items-center gap-2 py-0.5 text-ui-sm text-muted coarse:min-h-11">
          <Spinner label={busy === 'retry' ? 'Retrying' : 'Starting'} />
          <span className="min-w-0 flex-1 break-words">{opening[busy]}</span>
        </p>
      </Callout>
    )
  }
  const failure = error ?? lost
  return (
    <>
      <CalloutRow mark={<TriangleAlert />}
        tone="failed"
        title={failed ? failedTitle[failed] : 'Conversation not restored'}
        inline={failure.replace(/^(?:open the agent conversation: )?(?:restore conversation \S+: )?/, '')}
        opensUp={opensUp}
        actions={maySteer && (
          <>
            <Button fold={noticeFold} size="sm" variant="secondary" hint="Asks the agent to restore this session's conversation again" onClick={() => void act('retry')}>
              <RotateCw aria-hidden />Retry
            </Button>
            <Button fold={noticeFold} size="sm" variant="secondary" hint="Starts another conversation in this sandbox in place of this one" onClick={() => setConfirm(true)}>
              <MessageSquarePlus aria-hidden />Start a new conversation
            </Button>
          </>
        )}
      >
        <p className="font-code break-words">{failure}</p>
        <p className="mt-1 text-muted">
          The agent did not reopen this session's conversation, so none is open. The sandbox and its files are as they were, and a message sent now waits until a conversation opens.
          {maySteer
            ? ' Retry asks the agent to restore it again. Start a new conversation starts another in this sandbox with a brief of what the session did.'
            : ' A member who may steer the session can retry or start a new conversation.'}
        </p>
      </CalloutRow>
      <ConfirmNewConversation open={confirm} onOpenChange={setConfirm} onConfirm={() => void act('new')} />
    </>
  )
}
