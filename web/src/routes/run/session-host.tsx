import { useEffect, useRef } from 'react'
import type * as React from 'react'
import { toast } from 'sonner'
import { api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import { isPoppedOut, poppedView, usePopOuts } from '@/lib/pop-out'
import { agentDisplayNames, useAgentList } from '@/routes/agents/use-agents'
import { RunAgentContext } from '@/routes/run/agent-context'
import { useAgentTerminal } from '@/routes/run/agent-terminal'
import { useSendLaunchImages } from '@/routes/run/launch-images'
import { controlMoving } from '@/routes/run/control-moving'
import { askedInline, useTakeoverParty } from '@/routes/run/multiplayer-controls'
import { useRunRoom } from '@/routes/run/room'
import { useRecordedPullRequestReads } from '@/routes/run/session-pull-requests'
import { useRunShells } from '@/routes/run/shells'
import { TypingSignal } from '@/routes/run/typing-signal'
import { defaultView, type RunView } from '@/routes/run/views'
import { TakeoverDialog } from '@/routes/terminal/takeover-dialog'
import { useStore } from '@/store'
import type { RunRecord } from '@/store/runs'

/**
 * What a session holds once, however many frames show it: the agent terminal's
 * attach, the room, the shells, the takeover prompt and the images picked at
 * launch. `views` are the views its frames show now.
 */
export function RunSession({ run, views, children }: { run: RunRecord; views: RunView[]; children: React.ReactNode }) {
  // A listed session carries only the start of a long task; an open one shows all of it.
  useEffect(() => {
    if (run.task_bytes !== undefined) api.runGet(run.id).then(useStore.getState().upsertRun, (err: unknown) => toast.error(errorSentence(err)))
  }, [run.id, run.task_bytes])
  useRecordedPullRequestReads(run)
  useSendLaunchImages(run)
  // Latched: a session that has shown its default view keeps asking for write control from any other view.
  const surfaceShown = useRef(false)
  surfaceShown.current ||= views.includes(defaultView(run))
  // A terminal in a window of its own is typed in there, so this one asks for control no more.
  const away = usePopOuts((windows) => isPoppedOut(windows, run.id, defaultView(run)))
  const agent = useAgentTerminal(run, surfaceShown.current && !away)
  // Control moves with the terminal, also when it was taken by hand, and comes back only if the window still held it.
  const { localControl, session } = agent
  useEffect(() => {
    if (poppedView) {
      if (localControl) controlMoving.add(run.id)
      else controlMoving.delete(run.id)
    } else if (away && localControl) {
      controlMoving.add(run.id)
      session.releaseControl()
    } else if (!away && controlMoving.delete(run.id)) session.takeControl()
  }, [away, localControl])
  const { agents } = useAgentList()
  const agentName = agentDisplayNames(agents)[run.harness] ?? run.harness
  const agentEntry = agents?.find((entry) => entry.name === run.harness)
  const shells = useRunShells(run.id, views.includes('terminal'))
  const room = useRunRoom(run, agent.roomControl)
  const { asker, asked } = useTakeoverParty(agent)

  return (
    <RunAgentContext value={{ agent, agentName, agentEntry, room, shells }}>
      <TypingSignal key={run.id} runID={run.id} />
      {children}
      {/* Once per phase, not every second. */}
      <span role="status" aria-live="polite" aria-atomic="true" className="sr-only">
        {asker ? `${asker} asks for control.`
          : !asked ? ''
            : agent.takeover.interaction.phase === 'holding' ? `Asking ${askedInline(asked)} for control. Press Escape to cancel.`
              : `${asked} has 7 seconds to answer. With no answer, control moves to you.`}
      </span>
      <TakeoverDialog
        open={Boolean(agent.takeover.review)}
        requesterName={asker ?? ''}
        seconds={agent.takeover.interaction.seconds}
        pending={agent.takeover.decisionPending}
        error={agent.session.takeoverError}
        onDecide={agent.takeover.decide}
      />
    </RunAgentContext>
  )
}
