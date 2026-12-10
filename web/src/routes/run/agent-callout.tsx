import { create } from 'zustand'
import { Button } from '@/components/ui/button'
import { Callout, CalloutRow } from '@/components/ui/callout'
import { Spinner } from '@/components/ui/spinner'
import { api } from '@/lib/api'
import { useClock } from '@/lib/clock'
import { clockTime, errorSentence } from '@/lib/format'
import { agentNotRunning, isPaused } from '@/lib/needs-you'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import type { RunRecord } from '@/store/runs'

export type AgentStart = 'resume' | 'new' | 'wake'

interface Start {
  /** The call under way, or one whose answer the session's record does not show yet. */
  action?: AgentStart
  error?: string
}

// Not a root-store slice: the header's Resume and the rows in Chat and above the terminal show one start.
const useStarts = create<Record<string, Start>>(() => ({}))

const calls: Record<AgentStart, (runID: string) => Promise<unknown>> = {
  resume: (runID) => api.runResume(runID),
  new: (runID) => api.runConversation(runID, 'new'),
  wake: (runID) => api.runWake(runID),
}

function put(runID: string, start: Start | undefined) {
  const starts = { ...useStarts.getState() }
  if (start) starts[runID] = start
  else delete starts[runID]
  useStarts.setState(starts, true)
}

/** Starts the agent of a Standard session whose terminal runs a shell, or wakes it; a press while one is under way does nothing. */
export async function startAgent(runID: string, action: AgentStart): Promise<void> {
  if (useStarts.getState()[runID]?.action) return
  put(runID, { action })
  try {
    await calls[action](runID)
  } catch (err) {
    const run = useStore.getState().runs[runID]
    put(runID, run && agentNotRunning(run) ? { error: errorSentence(err) } : undefined)
  }
}

export function useAgentStart(runID: string): Start {
  return useStarts((starts) => starts[runID]) ?? {}
}

// A start that succeeded shows in the session's record: the agent runs, or the session resumed or woke. The busy line
// lasts until then; the last failure lasts until the agent runs or the next press.
useStore.subscribe((state, previous) => {
  if (state.identityKey !== previous.identityKey) {
    useStarts.setState({}, true)
    return
  }
  if (state.runs === previous.runs && state.pausedRuns === previous.pausedRuns) return
  for (const [runID, start] of Object.entries(useStarts.getState())) {
    const run = state.runs[runID]
    const before = previous.runs[runID]
    if (!run || !agentNotRunning(run)) put(runID, undefined)
    else if (start.action && (!before || run.status !== before.status || run.conversation_error !== before.conversation_error ||
      run.conversation_resumable !== before.conversation_resumable || isPaused(run, state) !== isPaused(before, previous) ||
      (start.action === 'wake' && run.asleep_since !== before.asleep_since))) put(runID, undefined)
  }
})

const busyWords: Record<AgentStart, string> = {
  resume: 'Resuming…',
  new: 'Starting a new conversation…',
  wake: 'Waking…',
}

/**
 * A Standard session whose terminal runs a login shell, not the agent: why, and the ways to start the agent again. Resume
 * shows where Cloudfield can bring the recorded conversation back, and while asleep stands in for Wake; a paused session's
 * Resume above the composer is the composer's own, and Start a new conversation waits until it resumes.
 */
export function AgentCallout({ run, maySteer, paused, opensUp }: { run: RunRecord; maySteer: boolean; paused: boolean; opensUp: boolean }) {
  const now = useClock()
  const { action, error } = useAgentStart(run.id)
  if (action) {
    return (
      <Callout tone="paused" className="rounded-control border border-transparent px-2 py-0">
        <p className="flex min-h-6 items-center gap-2 py-0.5 text-ui-sm text-muted coarse:min-h-11">
          <Spinner label={busyWords[action].slice(0, -1)} />
          <span className="min-w-0 flex-1 break-words">{busyWords[action]}</span>
        </p>
      </Callout>
    )
  }
  const why = run.conversation_error ?? ''
  const since = run.asleep_since
  const resumable = run.conversation_resumable === true
  const resume = maySteer && (paused ? !opensUp : resumable)
  const wake = maySteer && !paused && Boolean(since) && !resumable
  const fresh = maySteer && !paused
  const choices = paused
    ? resumable ? 'Resume resumes the session and starts the agent on the conversation it records.' : 'Resume resumes the session; Start a new conversation then starts the agent.'
    : `${resumable ? 'Resume starts the agent on the conversation this session records, and ' : ''}Start a new conversation starts it on a new one.`
  return (
    <CalloutRow
      tone="needs-you"
      title="Agent not running"
      inline={error ?? why}
      opensUp={opensUp}
      actions={(resume || wake || fresh) && (
        <>
          {resume && (
            <Button
              size="sm"
              variant="secondary"
              hint={paused ? (resumable ? 'Resumes the session and starts the agent on its recorded conversation' : 'Resumes the session')
                : since ? 'Wakes the session and starts the agent on its recorded conversation' : 'Starts the agent on the conversation this session records'}
              onClick={() => void startAgent(run.id, 'resume')}
            >
              Resume
            </Button>
          )}
          {wake && <Button size="sm" variant="secondary" hint="Wakes the session; its terminal still runs a shell" onClick={() => void startAgent(run.id, 'wake')}>Wake</Button>}
          {fresh && (
            <Button size="sm" variant="secondary" hint={since ? 'Wakes the session and starts the agent on a new conversation' : 'Starts the agent on a new conversation in place of the shell'} onClick={() => void startAgent(run.id, 'new')}>
              Start a new conversation
            </Button>
          )}
        </>
      )}
    >
      {error && <p className="font-code break-words">{error}</p>}
      <p className={cn('font-code break-words', error && 'mt-1')}>{why}</p>
      <p className="mt-1 text-muted">
        {since && <>Asleep since <time dateTime={since}>{clockTime(since, now)}</time>. </>}
        The agent's terminal runs a login shell in /workspace, so a message sent now waits until the agent starts. Cloudfield follows only the agent it started: one you start by hand in the shell gets no status and no messages.
        {maySteer ? ` ${choices}` : ' A member who may steer the session can start the agent again.'}
      </p>
    </CalloutRow>
  )
}
