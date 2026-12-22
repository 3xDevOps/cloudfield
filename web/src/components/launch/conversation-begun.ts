import { useStore, type RootState } from '@/store'
import { isTerminal } from '@/store/runs'
import { subscribeSession } from '@/store/session-stream'

/**
 * Whether the session has something to show: its task taken, its agent up with no task to take, or that it did not
 * start. An `away` wait can join a stream opened before the agent's start began, so "not starting" tells it nothing; a
 * start that fails sets the session's status too.
 */
function begun(s: RootState, runID: string, away: boolean): boolean {
  const run = s.runs[runID]
  const session = s.acpSessions[runID]
  if (!run || isTerminal(run.status) || run.status === 'needs-attention' || session?.stream === 'refused') return true
  if (!away && session?.stream === 'live' && !session.live && !session.starting) return true
  // The stream replays only the newest items, so a session long at work can come without its first message.
  if (session?.more || session?.truncatedBefore) return true
  return run.task ? Boolean(session?.turns.some((turn) => turn.items.some((item) => item.message?.role === 'user'))) : session?.live === true
}

async function until(met: (s: RootState) => boolean): Promise<void> {
  if (met(useStore.getState())) return
  await new Promise<void>((resolve) => {
    const stop = useStore.subscribe((s) => {
      if (!met(s)) return
      stop()
      resolve()
    })
  })
}

/**
 * Waits, while New session is open, for the conversation of the Enhanced session it launched to begin: the server
 * answers a launch before the agent has started, and a session opened then is empty until it has. Leaving the page ends
 * the wait, unless `away`. The session's stream stays open until the returned call, so its page finds the conversation
 * loaded.
 */
export async function conversationBegun(runID: string, away = false): Promise<() => void> {
  // A launch the server keeps for room has no session to read until it starts.
  if (away) await until((s) => runID in s.runs)
  const release = subscribeSession(useStore, runID, false)
  await until((s) => (!away && s.route.name !== 'launch') || begun(s, runID, away))
  return release
}
