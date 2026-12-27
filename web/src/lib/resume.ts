import { useCallback } from 'react'
import { capability, type Capability } from '@/lib/capability'
import { canResumeEnded, runCommands, useCommandRunner, type Command } from '@/lib/commands'
import { agentNotRunning, refusedTurns } from '@/lib/needs-you'
import { ApiError } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import { allowed } from '@/lib/permissions'
import type { Run } from '@/lib/types'
import { sameIdentity, useStore } from '@/store'
import { useCapability, useSandboxServer, useSelf } from '@/store/hooks'
import { isTerminal, type RunRecord } from '@/store/runs'

/**
 * An open session Resume brings back: one whose sandbox is gone or being released, or a Standard one whose agent is not
 * running and whose conversation Cloudfield can reopen. One queued for its first sandbox also reports none, and the
 * server refuses it.
 */
export function canResumeOpen(run: Pick<Run, 'status' | 'mode' | 'sandbox' | 'conversation_error' | 'conversation_resumable'>): boolean {
  const state = run.sandbox?.state
  if (state === 'none' || state === 'releasing') return run.status !== 'queued'
  return state !== 'starting' && state !== 'ending' && agentNotRunning(run) && run.conversation_resumable === true
}

/**
 * What to show for a refused Resume the server kept to try again when an awake session is free: a wait, not a failure.
 * It is the server's reason without its directions for API callers; undefined for any other refusal.
 */
export function resumeWaitNotice(cause: unknown): string | undefined {
  if (!(cause instanceof ApiError) || cause.data?.resume_waits !== true) return undefined
  const reason = typeof cause.data.waiting === 'string' ? errorSentence(cause.data.waiting) : 'Waiting for a free session.'
  return `${reason} This session will resume automatically.`
}

/**
 * Where a Resume button shows. An open session that is only asleep gets none: using it wakes it, and neither does one
 * whose Resume already waits. Only a server with the `sandbox` feature reports an open session's sandbox;
 * canResumeEnded answers for any server.
 */
export function canResume(run: RunRecord, viewer: { maySteer: boolean; sandbox: boolean }, cap: Capability): boolean {
  if (!viewer.maySteer || run.resume_waiting) return false
  if (run.machine?.state === 'lost') return true
  return isTerminal(run.status) ? canResumeEnded(run, cap) : viewer.sandbox && canResumeOpen(run)
}

export function useCanResume(run: RunRecord): boolean {
  const self = useSelf(run.workspace_id)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const cap = useCapability()
  const sandbox = useSandboxServer()
  return canResume(run, { maySteer: allowed('steer', self, { owner: run.member_id, protected: run.protected, steerOthers }), sandbox }, cap)
}

/** Whether a session's row or card shows Resume: one whose model provider keeps refusing offers Open, since its ways out are on its page. */
export function useRowResumes(run: RunRecord): boolean {
  return useCanResume(run) && refusedTurns(run) === undefined
}

/** What Resume is named on a session: Retry after a failed start, Start again for one whose machine was removed. */
export function resumeLabel(run: RunRecord): 'Resume' | 'Retry' | 'Start again' {
  if (run.machine?.state === 'lost') return 'Start again'
  return !isTerminal(run.status) && run.sandbox?.state === 'none' && run.sandbox.error ? 'Retry' : 'Resume'
}

/**
 * Resumes a session through the commands More offers. A subsession whose parent ended asks first, in the shell's dialog,
 * whether its parent resumes too. `then` runs once the server took the resume; a refusal goes to `onFailed`, else a toast.
 */
export function useResumeRun(opts: { onFailed?: (text: string) => void } = {}): (run: RunRecord, then?: () => Promise<void>) => Promise<void> {
  const perform = useCommandRunner(opts)
  const inPlace = Boolean(opts.onFailed)
  return useCallback(async (run, then) => {
    const s = useStore.getState()
    const workspace = s.workspaces[run.workspace_id]
    const commands = runCommands({
      run,
      paused: s.pausedRuns[run.id],
      cap: capability(s.capabilities),
      members: s.members,
      self: { id: s.info?.member.id ?? null, role: workspace?.role ?? s.info?.member.role ?? null },
      steerOthers: workspace?.steer_others,
      predicting: Boolean(s.predicting[run.id]),
    })
    const find = (id: string) => commands.find((command) => command.id === id)
    const alone = find('resume-detached')
    const same = sameIdentity()
    const command = find('resume') ??
      (alone && (await new Promise<Command | undefined>((choose) => s.setResumeChoice({ alone, withParent: find('resume-with-parent'), choose }))))
    if (!command || !same()) return
    let resumed = false
    await perform({
      ...command,
      // The runner toasts a predicted verb's refusal, such as a paused session's, even with `onFailed`.
      predict: inPlace ? undefined : command.predict,
      failed: resumeLabel(run),
      perform: async (deps) => {
        await command.perform(deps)
        resumed = true
      },
    })
    if (resumed) await then?.()
  }, [perform, inPlace])
}
