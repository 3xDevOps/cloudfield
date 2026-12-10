import { useEffect, useId, useState } from 'react'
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
import { Button } from '@/components/ui/button'
import { Callout, CalloutRow } from '@/components/ui/callout'
import { Spinner } from '@/components/ui/spinner'
import { WorkGroup } from '@/components/ui/timeline'
import { api } from '@/lib/api'
import { useClock } from '@/lib/clock'
import { clockTime, errorSentence } from '@/lib/format'
import { agentNotRunning, isPaused } from '@/lib/needs-you'
import { allowed } from '@/lib/permissions'
import { focusRingShown } from '@/lib/utils'
import { AgentCallout } from '@/routes/run/agent-callout'
import { useStore } from '@/store'
import { useSelf } from '@/store/hooks'
import { isTerminal, type RunRecord } from '@/store/runs'

/**
 * An idle session whose container Aether stopped or whose VM it paused in memory or saved, and the wake that brings it back;
 * or an awake one whose agent did not restore its conversation, and the two ways to open one; or a Standard one whose
 * terminal runs a shell, awake, asleep or paused, and the ways to start its agent again.
 */
export function SleepCallout({ run, opensUp = false }: { run: RunRecord; opensUp?: boolean }) {
  const now = useClock()
  const self = useSelf(run.workspace_id)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const paused = useStore((s) => isPaused(run, s))
  const maySteer = allowed('steer', self, { owner: run.member_id, protected: run.protected, steerOthers })
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const [open, setOpen] = useState(false)
  const aboutID = useId()
  const since = run.asleep_since
  // A failure belongs to one sleep; the next one starts clean.
  useEffect(() => setError(undefined), [since])
  // A closed session reopens through Relaunch, which its composer offers.
  if (isTerminal(run.status)) return null
  const waking = run.waking === true || busy
  const failure = error ?? run.wake_error
  const wake = async () => {
    setBusy(true)
    setError(undefined)
    try {
      await api.runWake(run.id)
    } catch (err) {
      setError(errorSentence(err))
    } finally {
      setBusy(false)
    }
  }
  // A wake under way or failed keeps its own row.
  if (agentNotRunning(run) && !(since && (waking || failure !== undefined))) {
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
    + (maySteer ? `${agentNotRunning(run) ? ' Press Wake' : ' Send a message or press Wake'} to ${inMemory ? 'wake' : saved ? 'restore' : 'start'} it.` : '')
  const wakeButton = (variant: 'link' | 'secondary') => maySteer && (
    <Button size="sm" variant={variant} hint={inMemory ? 'Wakes the session from memory' : saved ? 'Restores the saved session' : 'Starts the container and restores the conversation'} onClick={() => void wake()}>
      Wake
    </Button>
  )
  if (failed) {
    return (
      <CalloutRow tone="failed" title="Wake failed" inline={failure.replace(/^wake the session: /, '')} actions={wakeButton('secondary')} opensUp={opensUp}>
        <p>{failure}</p>
        <p className="mt-1 text-muted">Asleep since {at}. {about}</p>
      </CalloutRow>
    )
  }
  return (
    <Callout tone="paused" className="rounded-control border border-transparent px-2 py-0">
      {waking ? (
        <p className="flex min-h-6 items-center gap-2 py-0.5 text-ui-sm text-muted coarse:min-h-11">
          <Spinner label="Waking" />
          <span className="min-w-0 flex-1 break-words">Waking… {inMemory ? 'Bringing the session back from memory.' : saved ? 'Restoring the saved session.' : agentNotRunning(run) && !run.conversation_resumable ? 'Starting the container.' : 'Starting the container and restoring the agent’s conversation.'}</span>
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
            {wakeButton('link')}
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
