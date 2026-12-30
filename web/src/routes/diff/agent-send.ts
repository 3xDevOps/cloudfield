import { useRef } from 'react'
import { coarsePointer } from '@/lib/hooks'
import { allowed } from '@/lib/permissions'
import { useCanResume } from '@/lib/resume'
import { sendToAgent } from '@/lib/send-to-agent'
import type { RoomCause, RoomMessage } from '@/lib/types'
import { modeLabel } from '@/routes/run/agent-name'
import { useImplicitControl, type AgentTerminal } from '@/routes/run/agent-terminal'
import { composerBlock } from '@/routes/run/composer-state'
import { useStore } from '@/store'
import { useSelf } from '@/store/hooks'
import { isTerminal, type RunRecord } from '@/store/runs'

/** The Session composer's rules for a message another surface sends to the run's agent. */
export function useAgentSend(run: RunRecord, agent: AgentTerminal) {
  const self = useSelf(run.workspace_id)
  const canResume = useCanResume(run)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const control = useImplicitControl(run, agent)
  const held = useRef(agent.roomControl)
  held.current = agent.roomControl

  const maySteer = allowed('steer', self, { owner: run.member_id, protected: run.protected, steerOthers })
  // Only Chat's box resumes an ended session to send.
  const blocked = run.switching
    ? `Switching to ${modeLabel[run.switching] ?? run.switching}…`
    : isTerminal(run.status) && canResume
      ? 'This session has ended. Resume it to send this.'
      : run.acp && run.mode === 'headless'
        ? 'Background sessions take no input.'
        : composerBlock(run, maySteer, canResume)

  return {
    blocked,
    waits: control.waits,
    note: blocked ?? (!control.waits ? '' : 'Delivers in 45 s unless the controller decides sooner.'),
    /** Control that has not arrived within `implicitControlWindowMs` drops `act` unrun. */
    dispatch: (act: () => void) => (control.canAct ? control.withControl(act) : act()),
    post: (body: string): Promise<RoomMessage> => {
      const lease = held.current?.has_control && held.current.control_generation > 0
        ? { control_session_id: held.current.control_session_id, control_generation: held.current.control_generation }
        : undefined
      return sendToAgent(run, body, lease)
    },
  }
}

/**
 * Shows the session's Chat, where what was just sent is. `focus` has a panel expanded or lying over Chat give way, which
 * naming the view alone does not: Chat is already the main view behind it. A touch screen gets no keyboard it did not ask for.
 */
export function openChat(runID: string) {
  const touch = window.matchMedia?.(coarsePointer).matches
  useStore.getState().navigate('run', { runId: runID, view: 'session', focus: touch ? 'view' : 'composer' })
}

export function refusal(sent: RoomMessage): string {
  if (sent.state === 'uncertain') return 'Delivery uncertain: the message may have reached the agent. Check the chat before sending again.'
  return `Not sent: ${sent.failure?.message ?? sent.state}.`
}

/** `what` counts what the message carried, as in "2 comments". */
export function receipt(sent: RoomMessage, what: string, agentName: string): { text: string; tone?: 'done' | 'failed' } {
  switch (sent.state) {
    case 'queued':
      return { text: `${what} queued for ${agentName}. Delivers in 45 s unless the controller decides sooner.` }
    case 'not_sent':
      return { text: `${agentName} did not get your ${what}: ${sent.failure?.message ?? 'not sent'}. The text is in the chat.`, tone: 'failed' }
    case 'uncertain':
      return { text: `Your ${what} may not have reached ${agentName}. The text is in the chat.`, tone: 'failed' }
    case 'denied':
      return { text: `The controller declined your ${what}. The text is in the chat.`, tone: 'failed' }
    case 'cancelled':
      return { text: `Delivery of your ${what} was cancelled. The text is in the chat.`, tone: 'failed' }
    default: {
      // The server keeps a message's cause after it is delivered.
      const queued = sent.agent_delivery === 'queued'
      const held = queued && sent.cause ? heldUntil[sent.cause] : sent.awaits_conversation ? heldUntil.conversation_not_open : undefined
      return { text: `Sent ${what} to ${agentName}${held ? `, held until ${held}` : queued ? ', queued behind its current turn' : ''}.`, tone: 'done' }
    }
  }
}

const heldUntil: Record<RoomCause, string> = {
  sandbox: 'the session’s sandbox is up',
  agent_not_running: 'the agent runs again',
  conversation_not_open: 'a conversation opens',
}
