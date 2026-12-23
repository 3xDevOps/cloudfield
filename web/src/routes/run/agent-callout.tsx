import { noticeFold } from '@/components/ui/notice-actions'
import { MessageSquarePlus, Play, Terminal, TriangleAlert } from '@/components/icons'
import { useState } from 'react'
import { create } from 'zustand'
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
import { api } from '@/lib/api'
import { useClock } from '@/lib/clock'
import { clockTime, errorSentence } from '@/lib/format'
import { agentNotRunning, isPaused } from '@/lib/needs-you'
import { allowed } from '@/lib/permissions'
import type { Run } from '@/lib/types'
import { cn, focusRingShown } from '@/lib/utils'
import { useStore } from '@/store'
import { useSelf } from '@/store/hooks'
import { isTerminal, type RunRecord } from '@/store/runs'

type AgentStart = 'resume' | 'new'

interface Start {
  action?: AgentStart
  /** The record as the press found it: an answered call shows until the record changes from it. */
  before?: string
  answered?: boolean
  error?: string
  /** The start that error refused. */
  failed?: AgentStart
  /** A failure belongs to one sleep. */
  asleep?: string
}

// Not a root-store slice: the header's button and each callout show one start.
const useStarts = create<Record<string, Start>>(() => ({}))
// The header's Start a new conversation, which its dialog confirms.
const useAsked = create<{ runID?: string }>(() => ({}))

const calls: Record<AgentStart, (runID: string) => Promise<unknown>> = {
  resume: (runID) => api.runResume(runID),
  new: (runID) => api.runConversation(runID, 'new'),
}

function watched(run: RunRecord, paused: boolean): string {
  return JSON.stringify([run.status, run.conversation_error, run.conversation_resumable, run.asleep_since, paused])
}

function put(runID: string, start: Start | undefined) {
  const starts = { ...useStarts.getState() }
  if (start) starts[runID] = start
  else delete starts[runID]
  useStarts.setState(starts, true)
}

function settled(start: Start, run: RunRecord | undefined, paused: boolean): boolean {
  if (!run || !agentNotRunning(run)) return true
  if (start.error !== undefined) return run.asleep_since !== start.asleep
  return start.answered === true && watched(run, paused) !== start.before
}

/** Starts the agent of a Standard session whose terminal runs a shell; a press while one is under way does nothing. */
async function startAgent(runID: string, action: AgentStart): Promise<void> {
  const state = useStore.getState()
  const run = state.runs[runID]
  if (!run || useStarts.getState()[runID]?.action) return
  const before = watched(run, isPaused(run, state))
  put(runID, { action, before })
  try {
    await calls[action](runID)
    const now = useStore.getState()
    const answered = { action, before, answered: true }
    const current = now.runs[runID]
    put(runID, settled(answered, current, current !== undefined && isPaused(current, now)) ? undefined : answered)
  } catch (err) {
    put(runID, { error: errorSentence(err), failed: action, asleep: useStore.getState().runs[runID]?.asleep_since })
  }
}

useStore.subscribe((state, previous) => {
  if (state.identityKey !== previous.identityKey) {
    useStarts.setState({}, true)
    useAsked.setState({}, true)
    return
  }
  if (state.runs === previous.runs && state.pausedRuns === previous.pausedRuns) return
  for (const [runID, start] of Object.entries(useStarts.getState())) {
    const run = state.runs[runID]
    if (settled(start, run, run !== undefined && isPaused(run, state))) put(runID, undefined)
  }
})

export function useMaySteer(run: RunRecord): boolean {
  const self = useSelf(run.workspace_id)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  return allowed('steer', self, { owner: run.member_id, protected: run.protected, steerOthers })
}

/** An open session whose sandbox is gone, being released or still being built: nothing runs in it, and Resume is what starts one. */
export function noSandbox(run: Pick<Run, 'sandbox'>): boolean {
  return run.sandbox?.state === 'none' || run.sandbox?.state === 'releasing' || run.sandbox?.state === 'starting'
}

/**
 * The header's one filled action for a Standard session whose agent is not running: Resume where Cloudfield can bring the
 * conversation back or the session is paused, else New conversation, which a paused session's server refuses. A session
 * with no sandbox gets the header's Resume instead, whose new sandbox boots the agent or a shell.
 */
export function useAgentAction(run: RunRecord): { label: string; act: () => void; disabled: boolean } | null {
  const maySteer = useMaySteer(run)
  const paused = useStore((s) => isPaused(run, s))
  const busy = useStarts((starts) => starts[run.id]?.action !== undefined)
  if (!maySteer || !agentNotRunning(run) || isTerminal(run.status) || noSandbox(run)) return null
  return run.conversation_resumable || paused
    ? { label: 'Resume', act: () => void startAgent(run.id, 'resume'), disabled: busy }
    : { label: 'New conversation', act: () => useAsked.setState({ runID: run.id }, true), disabled: busy }
}

function ConfirmNewConversation({ open, resumable, onOpenChange, onConfirm }: { open: boolean; resumable: boolean; onOpenChange: (open: boolean) => void; onConfirm: () => void }) {
  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>Start a new conversation?</AlertDialogTitle>
          <AlertDialogDescription>
            This ends the shell in the agent's terminal, with any jobs it runs, and starts the agent on a new conversation. The
            agent is not told what the earlier one did. Your files stay.
            {resumable && " The session's timeline keeps the earlier conversation's id, which the agent's own resume command can open from a shell."}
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

/** The confirmation the header's Start a new conversation opens; the tile that carries the session's controls renders it. */
export function HeaderNewConversation({ run }: { run: RunRecord }) {
  const open = useAsked((asked) => asked.runID === run.id)
  return (
    <ConfirmNewConversation
      open={open}
      resumable={run.conversation_resumable === true}
      onOpenChange={(next) => useAsked.setState(next ? { runID: run.id } : {}, true)}
      onConfirm={() => void startAgent(run.id, 'new')}
    />
  )
}

const busyWords: Record<AgentStart, string> = {
  resume: 'Resuming…',
  new: 'Starting a new conversation…',
}

const failedTitle: Record<AgentStart, string> = {
  resume: 'Resume failed',
  new: 'New conversation failed',
}

/**
 * A Standard session whose terminal runs a login shell, not the agent: why, and the ways to start the agent again. Resume
 * shows where Cloudfield can bring the recorded conversation back, and also stands in for the un-pause while paused, where
 * the server refuses a new conversation until the session resumes.
 */
export function AgentCallout({ run, maySteer, paused, opensUp, terminal, onWake }: { run: RunRecord; maySteer: boolean; paused: boolean; opensUp: boolean; terminal: boolean; onWake: () => void }) {
  const now = useClock()
  const occupied = useStore((s) => terminal && s.terminals[run.id]?.connection === 'live' && s.terminals[run.id]?.foregroundProgram)
  const { action, error, failed } = useStarts((starts) => starts[run.id]) ?? {}
  const [confirm, setConfirm] = useState(false)
  if (action) {
    return (
      <Callout tone="paused" icon={false} className="min-h-0 rounded-control px-2 py-0">
        <p className="flex min-h-6 items-center gap-2 py-0.5 text-ui-sm text-muted coarse:min-h-11">
          <Spinner label={busyWords[action].slice(0, -1)} />
          <span className="min-w-0 flex-1 break-words">{busyWords[action]}{action === 'resume' && run.asleep_since && ' Waking the session, then starting the agent'}</span>
        </p>
      </Callout>
    )
  }
  // Keep explicit starts and refusals visible. Chat still explains why messages wait.
  if (occupied && !paused && !run.asleep_since && !failed && !confirm) return null
  const why = run.conversation_error ?? ''
  const since = run.asleep_since
  const resumable = run.conversation_resumable === true
  const resume = maySteer && (paused || resumable)
  const wake = maySteer && !paused && Boolean(since)
  const fresh = maySteer && !paused
  const at = since && <time dateTime={since}>{clockTime(since, now)}</time>
  const ends = 'Resume and Start a new conversation end this shell and any jobs it runs in the background. '
  // A wake that boots the sandbox from its disk starts the agent where the conversation can come back.
  const woken = resumable ? 'a session that has to start from its disk runs the agent on its recorded conversation' : 'the agent stays stopped'
  const choices = paused
    ? resumable
      ? `${ends}Resume resumes the session and starts the agent on the conversation it records.`
      : 'Resume only resumes the session, and this shell and its jobs keep running. Start a new conversation then starts the agent, which ends this shell and any jobs it runs in the background.'
    : `${ends}${resumable ? `Resume ${since ? 'wakes the session and ' : ''}starts the agent on the conversation it records. ` : ''}${since ? `Open the shell wakes the session to its shell; ${woken}. ` : ''}Start a new conversation starts the agent on a new one.`
  return (
    <>
      <CalloutRow mark={<TriangleAlert />}
        tone={maySteer ? 'needs-you' : 'paused'}
        title={failed ? failedTitle[failed] : 'Agent not running'}
        inline={<>{error?.replace(/^invalid session state transition: /, '') ?? why}{at && <> / asleep since {at}</>}</>}
        opensUp={opensUp}
        actions={(resume || wake || fresh) && (
          <>
            {resume && (
              <Button
                fold={noticeFold}
                size="sm"
                variant="secondary"
                hint={paused && !resumable ? 'Resumes the session'
                  : `${paused ? 'Resumes the session and starts the agent on its recorded conversation' : since ? 'Wakes the session and starts the agent on its recorded conversation' : 'Starts the agent on the conversation this session records'}; ends the shell`}
                onClick={() => void startAgent(run.id, 'resume')}
              >
                <Play aria-hidden />Resume
              </Button>
            )}
            {wake && <Button fold={noticeFold} size="sm" variant="secondary" hint={`Wakes the session to its shell; ${woken}`} onClick={onWake}><Terminal aria-hidden />Open the shell</Button>}
            {fresh && (
              <Button fold={noticeFold} size="sm" variant="secondary" hint={since ? 'Wakes the session and starts the agent on a new conversation' : 'Starts the agent on a new conversation in place of the shell'} onClick={() => setConfirm(true)}>
                <MessageSquarePlus aria-hidden />Start a new conversation
              </Button>
            )}
          </>
        )}
      >
        {error && <p className="break-words">{error}</p>}
        <p className={cn('break-words', error && 'mt-1')}>{why}</p>
        <p className="mt-1 text-muted">
          {at && <>Asleep since {at}. </>}
          The agent's terminal runs a login shell in /workspace, so a message sent now waits until the agent starts. An agent
          you start by hand in that shell gets no status and no messages from Cloudfield.
          {!resumable && ' If the agent recorded a conversation, its own resume command in the shell can open it.'}
          {maySteer
            ? ` ${choices}`
            : ' A member who may steer the session can start the agent again.'}
        </p>
      </CalloutRow>
      <ConfirmNewConversation open={confirm} resumable={resumable} onOpenChange={setConfirm} onConfirm={() => void startAgent(run.id, 'new')} />
    </>
  )
}
