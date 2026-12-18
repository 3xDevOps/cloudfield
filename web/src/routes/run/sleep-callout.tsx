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
import { Clock } from '@/components/icons'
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
import { focusRingShown } from '@/lib/utils'
import { AgentCallout } from '@/routes/run/agent-callout'
import { noSandboxHint } from '@/routes/run/composer-state'
import { useResumeAction } from '@/routes/run/resume-action'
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
    <Callout tone="paused" className="rounded-control border border-transparent px-2 py-0">
      <p className="flex min-h-6 items-center gap-2 py-0.5 text-ui-sm text-muted coarse:min-h-11">
        <Spinner label="Starting the sandbox" />
        <span className="min-w-0 flex-1 break-words">
          {run.sandbox?.step || 'Starting sandbox'}…{took >= 10_000 && <> · <span className="tabular-nums">{formatDuration(took)}</span></>}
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
    <Callout tone="paused" className="rounded-control border border-transparent px-2 py-0">
      <p className="flex min-h-6 items-center gap-2 py-0.5 text-ui-sm text-muted coarse:min-h-11">
        {releasing && waits ? <Clock aria-hidden className="size-4 shrink-0" /> : <Spinner label={releasing ? 'Freeing the sandbox' : 'Closing'} />}
        <span className="min-w-0 flex-1 break-words">
          {!releasing ? <>Closing… {step}{step === 'Saving work' && <> to {branch}</>}</>
            : step === 'Removing the sandbox' ? <>Freeing the sandbox: work saved to {branch}, removing the sandbox</>
              : <>Freeing the sandbox: {step.charAt(0).toLowerCase() + step.slice(1)}{step === 'Saving work' && <> to {branch}</>}</>}
          {waits ? (
            <>. The last try did not work: {error}. {releasing ? 'Next try' : 'Cloudfield tries again'} {next}.</>
          ) : (
            <>{took >= 10_000 && <> · <span className="tabular-nums">{formatDuration(took)}</span></>}.</>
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
    <Button size="sm" variant="secondary" disabled={busy} hint={`Ends the session again as ${before}, as it was before it was resumed`} onClick={() => void close()}>
      Close session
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
    <Callout tone="paused" className="rounded-control border border-transparent px-2 py-0">
      <div className="flex items-center gap-3">
        <div className="min-w-0 flex-1">
          <WorkGroup
            summary={<>No sandbox{released && <> since <time dateTime={released}>{clockTime(released, now)}</time></>}{typing && <> <span className="coarse:hidden">· type to start a new one</span></>}</>}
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

/** A sandbox Cloudfield removed at its disk limit: how far it grew, where the work went, and Resume, which only a person's press starts. */
function DiskLimitRow({ run, reached, opensUp }: { run: RunRecord; reached: string; opensUp: boolean }) {
  const { action } = useResumeAction(run)
  const kept = keptCheckout(run)
  return (
    <CalloutRow
      tone="needs-you"
      title="Sandbox removed at its disk limit"
      inline={reached}
      opensUp={opensUp}
      actions={!kept && action && (
        <Button size="sm" variant="secondary" disabled={action.disabled} hint="Starts a new sandbox on the session's branch" onClick={action.act}>
          {action.label}
        </Button>
      )}
    >
      <p className="break-words">The sandbox held {reached}.</p>
      <p className="mt-1 text-muted">
        Cloudfield saved the work{!run.publish_refusals?.length && <> to <Code>{run.branch}</Code></>} and removed the sandbox, with its /tmp, build cache and installed packages.
        The session stays open, and a message waits until a person resumes it.
        {!kept && (action ? ' Resume starts a new sandbox on the branch.' : ' A member who may steer the session can resume it.')}
      </p>
    </CalloutRow>
  )
}

/** The real error of a sandbox start that failed or was refused, Retry, and Close session when a resume reopened the session. */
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
      <Callout tone="paused" className="rounded-control border border-transparent px-2 py-0">
        <p className="flex min-h-6 items-center gap-2 py-0.5 text-ui-sm text-muted coarse:min-h-11">
          <Spinner label="Retrying" />
          <span className="min-w-0 flex-1 break-words">Retrying… Starting a new sandbox.</span>
        </p>
      </Callout>
    )
  }
  const before = run.sandbox?.ended_before
  return (
    <CalloutRow
      tone="failed"
      title={error ? 'Retry failed' : 'Sandbox did not start'}
      inline={error ?? failure}
      opensUp={opensUp}
      actions={maySteer && (
        <>
          <Button size="sm" variant="secondary" hint="Starts a new sandbox on the session's branch" onClick={() => void retry()}>
            Retry
          </Button>
          <CloseAsBefore run={run} />
        </>
      )}
    >
      {error && <p className="font-code break-words">{error}</p>}
      <p className="font-code break-words">{failure}</p>
      <p className="mt-1 text-muted">
        The session is open with no sandbox, so nothing runs in it, and a message sent now waits until one is up.
        {maySteer
          ? ` Retry starts a new sandbox on the session's branch.${before ? ` Close session ends it again as ${before}, as it was before it was resumed.` : ''}`
          : ' A member who may steer the session can retry.'}
      </p>
    </CalloutRow>
  )
}

/**
 * An idle session whose container Aether stopped or whose VM it paused in memory or saved, and Resume, which wakes it;
 * or one whose sandbox is starting, did not start, or is being removed by its end or a release; or an awake one whose
 * agent did not restore its conversation, and the two ways to open one; or a Standard one whose terminal runs a shell,
 * awake, asleep or paused, and the ways to start its agent again. `noComposer`: no message box is on screen, so a
 * session with no sandbox gets its own row with Resume.
 */
export function SleepCallout({ run, opensUp = false, noComposer = false }: { run: RunRecord; opensUp?: boolean; noComposer?: boolean }) {
  const now = useClock()
  const self = useSelf(run.workspace_id)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const paused = useStore((s) => isPaused(run, s))
  const maySteer = allowed('steer', self, { owner: run.member_id, protected: run.protected, steerOthers })
  const cap = useCapability()
  // canResumeEnded reads the server's features outside React.
  useSandboxServer()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const [open, setOpen] = useState(false)
  const aboutID = useId()
  const parks = useParks(run)
  const since = run.asleep_since
  // A failure belongs to one sleep; the next one starts clean.
  useEffect(() => setError(undefined), [since])
  // The parked checkout banner says where an unfinished park stands, and this line would call it under way.
  if (run.sandbox?.state === 'releasing') return parks?.incomplete ? null : <EndingLine run={run} resumesAfter={false} resume={noComposer} />
  if (run.sandbox?.state === 'ending') {
    return <EndingLine run={run} resumesAfter={maySteer && !canResumeEnded(run, cap) && canResumeEnded({ mode: run.mode, status: 'abandoned' }, cap)} />
  }
  // A closed session reopens through Resume, which the header and the finish box offer.
  if (isTerminal(run.status)) return null
  if (run.sandbox?.state === 'starting') return <StartingLine run={run} />
  if (run.sandbox?.state === 'none') {
    if (run.sandbox.released_for === 'disk') return <DiskLimitRow run={run} reached={run.sandbox.error!} opensUp={opensUp} />
    if (run.sandbox.error) return <StartFailed run={run} failure={run.sandbox.error} maySteer={maySteer} opensUp={opensUp} />
    // Beside a message box the box offers Resume and says why.
    return noComposer && !keptCheckout(run) ? <NoSandbox run={run} parks={parks} typing={maySteer && typingWakes(run, paused, true) !== undefined} /> : null
  }
  const waking = run.waking === true || busy
  const failure = error ?? run.wake_error
  const shellOnly = agentNotRunning(run)
  const wake = async () => {
    setBusy(true)
    setError(undefined)
    try {
      // run.resume would also start an agent that is not running; run.wake leaves it stopped in the shell.
      await (shellOnly ? api.runWake(run.id) : api.runResume(run.id))
    } catch (err) {
      setError(errorSentence(err))
    } finally {
      setBusy(false)
    }
  }
  // A wake under way or failed keeps its own row.
  if (shellOnly && !(since && (waking || failure !== undefined))) {
    return <AgentCallout run={run} maySteer={maySteer} paused={paused} opensUp={opensUp} onWake={() => void wake()} />
  }
  // A paused session's Resume restores the conversation itself.
  if (!since) return run.conversation_error && !paused ? <ConversationCallout run={run} error={run.conversation_error} maySteer={maySteer} opensUp={opensUp} /> : null
  const failed = failure !== undefined && !waking
  const saved = run.asleep_saved === true
  const inMemory = run.asleep_in_memory === true
  const at = <time dateTime={since}>{clockTime(since, now)}</time>
  const kept = ' Its processes, terminals, files and conversation come back where they were; connections to outside the session may not.'
  const about = (inMemory
    ? 'Cloudfield kept the idle session in memory, so it wakes at once. If it sleeps much longer or the server needs the memory, Cloudfield saves it to disk.' + kept
    : saved
      ? 'Cloudfield saved the idle session to disk.' + kept
      : 'Cloudfield stopped the idle container. The conversation, files and checkout are kept; running processes are not.')
    // A message to an agent that is not running waits without a wake.
    + (maySteer ? `${shellOnly ? ' Open the shell' : ' Send a message or press Resume'} to ${inMemory ? 'wake' : saved ? 'restore' : 'start'} it.` : '')
  const wakeButton = maySteer && (
    <Button
      size="sm"
      variant="secondary"
      hint={shellOnly ? 'Wakes the session to its shell' : inMemory ? 'Wakes the session from memory' : saved ? 'Restores the saved session' : 'Starts the container and restores the conversation'}
      onClick={() => void wake()}
    >
      {shellOnly ? 'Open the shell' : 'Resume'}
    </Button>
  )
  if (failed) {
    return (
      <CalloutRow tone="failed" title="Wake failed" inline={failure.replace(/^wake the session: /, '')} actions={maySteer && <>{wakeButton}<CloseAsBefore run={run} /></>} opensUp={opensUp}>
        <p>{failure}</p>
        <p className="mt-1 text-muted">
          Asleep since {at}. {about}
          {maySteer && run.sandbox?.ended_before && ` Close session ends it again as ${run.sandbox.ended_before}, as it was before it was resumed.`}
        </p>
      </CalloutRow>
    )
  }
  return (
    <Callout tone="paused" className="rounded-control border border-transparent px-2 py-0">
      {waking ? (
        <p className="flex min-h-6 items-center gap-2 py-0.5 text-ui-sm text-muted coarse:min-h-11">
          <Spinner label="Waking" />
          <span className="min-w-0 flex-1 break-words">Waking… {inMemory ? 'Bringing the session back from memory.' : saved ? 'Restoring the saved session.' : shellOnly && !run.conversation_resumable ? 'Starting the container.' : 'Starting the container and restoring the agent’s conversation.'}</span>
        </p>
      ) : (
        <>
          {opensUp && <p id={aboutID} hidden={!open} className="pt-1 pl-5.5 text-ui-sm text-muted">{about}</p>}
          <div className="flex items-center gap-3">
            <div className="min-w-0 flex-1">
              <WorkGroup
                summary={<>Asleep since {at}{!saved && ' · processes stopped'}</>}
                expanded={open}
                controls={aboutID}
                wrap
                opensUp={opensUp}
                onToggle={() => setOpen(!open)}
              />
            </div>
            {wakeButton}
          </div>
          {!opensUp && <p id={aboutID} hidden={!open} className="pb-1 pl-5.5 text-ui-sm text-muted">{about}</p>}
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
      <Callout tone="paused" className="rounded-control border border-transparent px-2 py-0">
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
      <CalloutRow
        tone="failed"
        title={failed ? failedTitle[failed] : 'Conversation not restored'}
        inline={failure.replace(/^(?:open the agent conversation: )?(?:restore conversation \S+: )?/, '')}
        opensUp={opensUp}
        actions={maySteer && (
          <>
            <Button size="sm" variant="secondary" hint="Asks the agent to restore this session's conversation again" onClick={() => void act('retry')}>
              Retry
            </Button>
            <Button size="sm" variant="secondary" hint="Starts another conversation in this sandbox in place of this one" onClick={() => setConfirm(true)}>
              Start a new conversation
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
      <AlertDialog open={confirm} onOpenChange={setConfirm}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Start a new conversation?</AlertDialogTitle>
            <AlertDialogDescription>
              The agent starts over in this sandbox with a brief of what the session did. It does not see the earlier conversation, and that one cannot be restored after this. Your files and this timeline stay.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel className={focusRingShown}>Cancel</AlertDialogCancel>
            <AlertDialogAction onClick={() => void act('new')}>Start a new conversation</AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  )
}
