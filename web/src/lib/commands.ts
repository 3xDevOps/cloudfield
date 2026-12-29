// Run and board verbs as data: the palette and the action buttons render the same list.

import { useCallback } from 'react'
import { type ExternalToast, toast } from 'sonner'
import {
  Archive,
  ArchiveRestore,
  Cable,
  Check,
  CircleCheck,
  Download,
  Eye,
  Hourglass,
  FileText,
  GitMerge,
  House,
  Layers2,
  List,
  type LucideIcon,
  MessageSquarePlus,
  Monitor,
  Moon,
  PackageX,
  Pause,
  Play,
  Rocket,
  ServerOff,
  Shield,
  ShieldOff,
  Sparkles,
  Square,
  Sun,
  Trash2,
  Undo2,
  UserPlus,
} from '@/components/icons'
import { api, ApiError, codeInvalidState, codeNotFound, type Api } from '@/lib/api'
import { androidShell } from '@/lib/android-push'
import { copyText } from '@/lib/clipboard'
import { errorSentence, message } from '@/lib/format'
import { runLabel } from '@/lib/status'
import { awaitsCompletion, keptCheckout, outcomeHeld, waitsForSubsessions } from '@/lib/needs-you'
import { allowed } from '@/lib/permissions'
import { canResumeOpen, resumeWaitNotice } from '@/lib/resume'
import { exporting, exportSession } from '@/lib/session-export'
import { shellQuote } from '@/lib/shell'
import { discardFeature, releaseFeature, resumeBackgroundFeature, sandboxFeature, type CloseOutcome, type LinkStatus, type Member, type PullResult, type Run, type Workspace } from '@/lib/types'
import { dismissOnIdentityChange } from '@/components/failure'
import { closeBusyText, closeChangedText, closeState, closeWarned, readCloseCheck } from '@/lib/close-check'
import { archiveState } from '@/lib/idle-archive'
import { sameIdentity, useStore } from '@/store'
import type { Capability } from '@/lib/capability'
import { optimistic, optimisticDeadlineMs, refusedByServer, type Mutation, type Outcome } from '@/store/optimistic'
import type { PaletteDialog } from '@/store/palette'
import { assistantSwitchOn } from '@/store/assistant'
import { isTerminal, toRecord, type PredictionMarker, type RunRecord } from '@/store/runs'
import type { Theme } from '@/store/ui'

export interface CommandDeps {
  api: Api
  navigate: (name: string, params?: Record<string, string>) => void
  openDialog: (dialog: PaletteDialog, runID?: string) => void
  openForwardDialog: (target: string) => void
  setTheme: (theme: Theme) => void
  /** Keeps a pull's git output for the Changes view to show. */
  recordPull: (runID: string, result: PullResult) => void
  /** Removes a run after the server has deleted its durable record. */
  removeRun: (runID: string) => void
  onTemplates: () => void
}

export interface Command {
  id: string
  label: string
  Icon: LucideIcon
  /** Words the palette matches after the label: aliases, or a handoff target's id. */
  value?: string
  /** Success toast and failure-toast prefix; set only on gateway calls. */
  done?: string
  /** The failure-toast prefix where `done` would read wrong before "failed". */
  failed?: string
  /** A success toast naming something the call returned, such as a pull's branch, with any next step as its buttons. */
  report?: (result: unknown) => [string, ExternalToast?]
  disabled?: boolean
  /** Set on irreversible verbs; every surface confirms before running them. */
  /** `stopsChildren` marks a verb that also stops the run's unfinished child runs. */
  /** `danger`: the action loses something, so it draws in the failed colour; so does its menu item, except Free sandbox's. */
  confirm?: { title: string; body: string; action: string; stopsChildren?: boolean; danger?: true }
  /** The state the verb's success certainly sets; the runner shows it before the server answers. */
  predict?: () => Prediction
  /** The server answers only once the change is done, which can outlast the deadline, so the prediction waits for that answer. */
  slow?: boolean
  /** The close this verb makes: the runner reads `run.close_check` first and asks before a close with warnings. */
  closes?: { runID: string; outcome: CloseOutcome }
  perform: (deps: CommandDeps) => Promise<unknown> | void
}

export interface Prediction {
  runID: string
  record?: Partial<RunRecord>
  /** Paused lives in `pausedRuns`, not on the record. */
  paused?: boolean
  /** Delete takes the run off screen; see `deletingRuns`. */
  removed?: boolean
}

export interface RunCommandContext {
  run: RunRecord
  /**
   * Undefined when unknown (a legacy gateway sends no `paused`): offer neither
   * verb. See "Reason and paused on the wire" in docs/dashboard-frontend.md.
   */
  paused: boolean | undefined
  cap: Capability
  members: Record<string, Member>
  /** The caller, for the permission questions the server will ask again. */
  self: { id: string | null; role: Member['role'] | null }
  steerOthers?: string
  /** A predicted verb is pending on the run; the caller subscribes to it. */
  predicting?: boolean
  /** The run comes from a painted snapshot that a live load has not replaced yet. */
  stale?: boolean
}

/** Dialogs whose own submit changes the run, beside every gateway verb. */
const changingDialogs = new Set(['inject', 'close', 'discard'])

interface BoardCommandContext {
  cap: Capability
  /** Null before hydration. */
  self: { id: string | null; role: Member['role'] | null }
}

export interface RunActionCandidate {
  run: RunRecord
  /** For the steer_others policy the kill permission reads. */
  workspace?: Workspace
}

export interface ClearDonePlan {
  eligible: RunRecord[]
  /** Runs whose status qualifies but this member may not kill. */
  notAllowed: number
}

const serves = (feature: string) => useStore.getState().info?.features?.includes(feature) === true

// Mirrors the server's steps of an end that waits: an earlier server's sandbox waiting its turn, and an end waiting for memory.
const waitSteps = new Set(['Waiting to save earlier work', 'Waiting for memory to save work'])

/** An end that waits to go on, for its turn, for memory or after a failed step, which a resume of the ended session takes over. */
export function endWaits(sandbox: Run['sandbox']): boolean {
  return sandbox?.state === 'ending' && (waitSteps.has(sandbox.step ?? '') || Boolean(sandbox.retry_at))
}

/**
 * Resume is offered on every ended session but one whose end still runs, and a Background one only where the server
 * reopens it as a Standard one; a server without the `sandbox` feature reopens only one whose sandbox it still keeps.
 */
export function canResumeEnded(run: Pick<Run, 'mode' | 'status' | 'sandbox' | 'container_retained_until' | 'cleanup_pending'>, cap: Capability): boolean {
  if (!(run.mode === 'tui' || run.mode === 'acp' || (run.mode === 'headless' && serves(resumeBackgroundFeature))) || !isTerminal(run.status)) return false
  if (run.sandbox?.state === 'ending' && !endWaits(run.sandbox)) return false
  return serves(sandboxFeature) ? cap.hasMethod('run.resume') : cap.hasMethod('run.relaunch') && Boolean(run.container_retained_until) && !run.cleanup_pending
}

/** A kept checkout stays in history unless someone archives the session individually. */
export function clearDonePlan(
  candidates: RunActionCandidate[],
  cap: Capability,
  self: { id: string | null; role: Member['role'] | null },
): ClearDonePlan {
  const plan: ClearDonePlan = { eligible: [], notAllowed: 0 }
  if (!cap.hasMethod('run.archive')) return plan
  for (const { run, workspace } of candidates) {
    if (run.archived_at || !isTerminal(run.status) || keptCheckout(run)) continue
    const target = { owner: run.member_id, protected: run.protected, steerOthers: workspace?.steer_others }
    if (!allowed('kill', self, target)) {
      plan.notAllowed++
      continue
    }
    plan.eligible.push(run)
  }
  return plan
}

// The bulk archive bounds gateway requests rather than opening one per run.
const bulkRunConcurrency = 6

/**
 * Each call's `run.archived` event moves the run in every dashboard, so only settled calls are counted here.
 * A live run in `closes` is closed with its outcome first, unless it changed since the member chose it
 * (`asked`, from archiveState); a skipped or failed close leaves it live and unarchived.
 */
export async function runClearDone(
  eligible: RunRecord[],
  deps: Pick<CommandDeps, 'api' | 'removeRun'>,
  closes: Map<string, { outcome: 'merged' | 'abandoned'; asked: string }> = new Map(),
): Promise<void> {
  // One slot per run, so the failures read back in Done order however the
  // calls settle.
  const errors = new Array<string | undefined>(eligible.length)
  let next = 0
  const worker = async () => {
    while (next < eligible.length) {
      const i = next++
      try {
        const run = eligible[i]
        const close = closes.get(run.id)
        const s = useStore.getState()
        const current = s.runs[run.id]
        // The dialog holds a snapshot. The server can keep a checkout since then or during the close itself.
        if (keptCheckout(current ?? run)) {
          errors[i] = `${runLabel(run)}: Checkout kept, so the session was not archived`
          continue
        }
        if (close) {
          // Deleted since it was chosen: nothing is left to close or archive.
          if (!current) continue
          if (archiveState(current, s.pausedRuns[current.id]) !== close.asked) {
            errors[i] = `${runLabel(run)}: ${closeChangedText}`
            continue
          }
          const closed = await deps.api.runClose(run.id, close.outcome)
          if (keptCheckout(closed)) {
            errors[i] = `${runLabel(run)}: Checkout kept, so the session was not archived`
            continue
          }
        }
        await deps.api.runArchive(run.id, true)
      } catch (err) {
        // The run was already deleted, so there is nothing left to archive.
        if (err instanceof ApiError && err.code === codeNotFound) {
          deps.removeRun(eligible[i].id)
        } else {
          errors[i] = `${runLabel(eligible[i])}: ${message(err)}`
        }
      }
    }
  }
  await Promise.all(
    Array.from({ length: Math.min(bulkRunConcurrency, eligible.length) }, worker),
  )
  const failures = errors.filter((error) => error !== undefined)
  const archived = eligible.length - failures.length
  if (failures.length > 0) {
    toast.error(`Archived ${archived}, ${failures.length} failed`, { description: failures.join('\n'), duration: Infinity })
  } else {
    toast.success(`Archived ${archived} ${archived === 1 ? 'session' : 'sessions'}`)
  }
}

/** The server refuses a handoff to a viewer, who cannot own a run. */
function handoffTargets(
  run: RunRecord,
  members: Record<string, Member>,
): Member[] {
  return Object.values(members).filter(
    (m) => m.id !== run.member_id && !m.pending && m.role !== 'viewer',
  )
}

export function handoffCommands({ run, members, self, stale }: RunCommandContext): Command[] {
  if (!allowed('handoff', self, { owner: run.member_id })) return []
  return handoffTargets(run, members).map((m) => ({
    id: `handoff:${m.id}`,
    label: `Hand off to ${m.display_name}`,
    Icon: UserPlus,
    value: `transfer reassign ${m.id}`,
    done: `Handed off to ${m.display_name}`,
    disabled: stale,
    perform: (d: CommandDeps) => d.api.runHandoff(run.id, m.id),
  }))
}

const stuckStates = new Set(['needs-you', 'waiting', 'waiting-agents', 'waiting-ci', 'waiting-tools'])

/** What a failed or stuck run asks the assistant; a run doing fine asks nothing. */
export function assistantAsk(run: RunRecord): { label: string; draft: string } | null {
  if (run.status === 'failed') return { label: 'Ask the assistant to fix this session', draft: 'Fix this' }
  const live = run.status === 'running' || run.status === 'needs-attention'
  if (live && (run.status === 'needs-attention' || stuckStates.has(run.state ?? ''))) return { label: 'Ask the assistant why this is stuck', draft: 'Why is this stuck?' }
  return null
}

/** In display order, handoffs last; a surface with its own handoff menu calls `handoffCommands`. */
export function runCommands(ctx: RunCommandContext): Command[] {
  const { run, paused, cap, self, steerOthers } = ctx
  const id = run.id
  const finished = isTerminal(run.status)
  const target = { owner: run.member_id, protected: run.protected, steerOthers }
  // The same questions internal/permissions asks, so no verb is offered that the server would deny.
  const maySteer = allowed('steer', self, target)
  const mayKill = allowed('kill', self, target)
  const mayProtect = allowed('protect', self, target)
  const list: Command[] = []

  // Only the wait ends: a press that lands after the session resumed pauses nothing.
  if (maySteer && run.resume_waiting) {
    list.push({
      id: 'stop-waiting',
      label: 'Stop waiting',
      Icon: Square,
      value: 'cancel resume queue free session',
      done: 'Stopped waiting',
      failed: 'Stop waiting',
      perform: (d) => d.api.runStopWaiting(id),
    })
  }
  if (run.machine?.state === 'lost') {
    // Nothing else can reopen it: its sandbox was on that machine.
    if (maySteer && !ctx.predicting) {
      list.push({
        id: 'resume',
        label: 'Start again on the main machine',
        Icon: Play,
        value: 'resume relaunch reopen restart continue machine',
        done: 'Started on the main machine',
        failed: 'Start again',
        perform: async (d) => useStore.getState().upsertRun(await d.api.runStartElsewhere(id)),
      })
    }
  // A delete pending on the run may yet remove it.
  } else if (maySteer && !run.resume_waiting && !ctx.predicting && canResumeEnded(run, cap)) {
    // The server refuses to reopen a subsession whose parent ended unless the person chose how.
    const held = serves(sandboxFeature) && outcomeHeld(run)
    // The store holds every open parent the viewer can reach, so a missing one has ended or was deleted.
    const parent = held ? useStore.getState().runs[run.parent_run_id!] : undefined
    if (held && (!parent || isTerminal(parent.status))) {
      const withParent = parent && canResumeEnded(parent, cap) && allowed('steer', self, { owner: parent.member_id, protected: parent.protected, steerOthers })
      if (withParent) {
        list.push({
          id: 'resume-with-parent',
          label: 'Resume with its parent',
          Icon: Play,
          value: 'relaunch reopen restart continue',
          done: 'Resumed',
          failed: 'Resume',
          perform: async (d) => {
            await d.api.runResume(parent.id)
            await d.api.runResume(id)
          },
        })
      }
      list.push({
        id: 'resume-detached',
        label: 'Resume on its own…',
        Icon: Play,
        value: 'relaunch reopen restart continue detach',
        done: 'Resumed',
        failed: 'Resume',
        confirm: {
          title: 'Resume this subsession on its own?',
          body: [
            withParent ? `Resume with its parent: resumes ${runLabel(parent)} first; this session keeps reporting to it.`
              : parent ? `Its parent session, ${runLabel(parent)}, has ended.` : `Its parent session, ${run.parent_run_id}, was not found.`,
            'Resume on its own: this session stops reporting to any parent. This cannot be undone.',
          ].join('\n'),
          action: 'Resume on its own',
        },
        perform: (d) => d.api.runResume(id, { detach: true }),
      })
    } else {
      list.push({
        id: 'resume',
        label: 'Resume session',
        Icon: Play,
        value: 'relaunch reopen restart continue',
        done: 'Resumed',
        failed: 'Resume',
        perform: (d) => (serves(sandboxFeature) ? d.api.runResume(id) : d.api.runRelaunch(id)),
      })
    }
  }

  if (!finished && maySteer) {
    if (run.machine?.state !== 'lost' && !run.resume_waiting && (paused === true || canResumeOpen(run))) {
      list.push({
        id: 'resume',
        label: 'Resume session',
        Icon: Play,
      value: 'continue unpause',
        done: 'Resumed',
        failed: 'Resume',
        predict: paused ? () => ({ runID: id, paused: false }) : undefined,
        perform: (d) => d.api.runResume(id),
      })
    }
    if (paused === false && !run.asleep_since) {
      list.push({
        id: 'pause',
        label: 'Pause session',
        Icon: Pause,
      value: 'hold suspend',
        done: 'Paused',
        predict: () => ({ runID: id, paused: true }),
        perform: (d) => d.api.runPause(id),
      })
    }
    list.push({
      id: 'inject',
      label: 'Send a message to the agent…',
      Icon: MessageSquarePlus,
      value: 'chat steer prompt',
      perform: (d) => d.openDialog('inject', id),
    })
    if (cap.hasLocal('forward.start')) {
      list.push({
        id: 'forward',
        label: 'Forward a port…',
        Icon: Cable,
      value: 'tunnel expose localhost preview',
        perform: (d) => d.openForwardDialog(`run:${id}`),
      })
    }
  }

  // Anyone who can see a run may watch it; the watch only notifies its owner.
  if (!finished && cap.hasMethod('watch.create')) {
    list.push({
      id: 'watch',
      label: 'Watch…',
      Icon: Eye,
      value: 'notify follow alert subscribe',
      perform: (d) => d.openDialog('watch', id),
    })
  }

  if (cap.hasMethod('run.review') && mayKill && completable(run)) {
    const live = !finished
    // Mark complete is a close, so it waits until a member has opened what the agent left.
    if (run.finish_unopened) {
      list.push({
        id: 'review',
        label: 'Review the result',
        Icon: Eye,
        value: 'finished open complete',
        perform: (d) => d.navigate('run', { runId: id, view: 'session' }),
      })
    } else {
      list.push({
        id: 'complete',
        label: 'Mark complete',
        Icon: Check,
        value: 'done accept',
        done: 'Marked complete',
        closes: { runID: id, outcome: 'completed' },
        perform: (d) => d.api.runReview(id, 'complete'),
      })
    }
    if (live && awaitsCompletion(run)) {
      list.push({
        id: 'not-yet',
        label: 'Not yet: the work is not finished',
        Icon: Undo2,
        value: 'continue unfinished',
        done: 'Marked not finished',
        // The status too, so a refusal because someone closed the session meanwhile shows its error.
        predict: () => ({ runID: id, record: { review: '', status: run.status } }),
        perform: async (d) => {
          const same = sameIdentity()
          await d.api.runReview(id, 'not-yet')
          if (same()) d.navigate('run', { runId: id, view: 'session', focus: 'composer' })
        },
      })
    }
    if (run.review === 'ready') {
      list.push({
        id: 'review-later',
        label: 'Review later',
        Icon: Hourglass,
        value: 'snooze defer',
        done: 'Review put off',
        predict: () => ({ runID: id, record: { review: 'later' } }),
        perform: (d) => d.api.runReview(id, 'later'),
      })
    }
  }

  // A Background session's sandbox is never released.
  if (!finished && run.mode !== 'headless' && mayKill && cap.hasMethod('run.release') && serves(releaseFeature) && (run.sandbox?.state === 'awake' || run.sandbox?.state === 'asleep')) {
    list.push({
      id: 'release',
      label: 'Free sandbox…',
      Icon: ServerOff,
      value: 'release remove idle disk',
      done: 'Freeing the sandbox',
      failed: 'Free sandbox',
      confirm: {
        title: 'Free this session\'s sandbox?',
        body: `Cloudfield commits this session's work to ${run.branch}, then removes its sandbox. Lost: running processes, installed packages and files git ignores. ` +
          'The session stays open; a message or Resume starts a new sandbox on that branch.',
        action: 'Free sandbox',
        danger: true,
      },
      perform: (d) => d.api.runRelease(id),
    })
  }

  // Close works from any state that holds a record: a live run is stopped first.
  if (run.status !== 'queued' && mayKill) {
    list.push({
      id: 'close',
      label: 'Close session…',
      Icon: CircleCheck,
      value: 'delete remove end finish',
      perform: (d) => d.openDialog('close', id),
    })
  }

  if (!finished && run.status !== 'needs-attention' && mayKill) {
    list.push({
      id: 'kill',
      label: 'Kill session',
      Icon: Square,
      value: 'stop',
      done: 'Killed',
      confirm: {
        title: 'Kill this session?',
        body: 'The agent stops now and the session ends as Closed without merging. Unlike Close, it does not ask for an outcome or show what closing affects. ' +
          `Its work is committed to ${run.branch}, then its sandbox is removed with the files git ignores and the processes in it. ` +
          (canResumeEnded({ mode: run.mode, status: 'abandoned' }, cap) ? 'Resume starts a new sandbox on that branch.' : 'The session cannot be resumed.'),
        action: 'Kill session',
        stopsChildren: true,
        danger: true,
      },
      perform: (d) => d.api.runKill(id),
    })
  }

  if (mayKill) {
    list.push({
      id: 'delete',
      label: 'Delete session',
      Icon: Trash2,
      done: 'Deleted',
      confirm: {
        title: 'Delete this session?',
        body: 'The session, transcript, and coordination records will be removed from Cloudfield.',
        action: 'Delete session',
        stopsChildren: true,
        danger: true,
      },
      // Over another verb's pending prediction it waits for the server instead.
      predict: ctx.predicting ? undefined : () => ({ runID: id, removed: true }),
      // A live run is stopped and its evidence purged before the server answers.
      slow: true,
      perform: (d) =>
        d.api.runDelete(id).catch((err: unknown) => {
          // A Retry after a lost answer finds the run already deleted.
          if (!(err instanceof ApiError && err.code === codeNotFound)) throw err
        }).then(() => {
          d.removeRun(id)
        }),
    })
  }

  // The server keeps a checkout only while the session has no sandbox; its dialog lists what each kept branch holds.
  if (cap.hasMethod('run.discard') && serves(discardFeature) && mayKill && run.publish_refusals?.some((refusal) => refusal.kept)) {
    list.push({
      id: 'discard',
      label: 'Discard kept checkout…',
      Icon: PackageX,
      value: 'delete remove unpublished work',
      perform: (d) => d.openDialog('discard', id),
    })
  }

  if (cap.hasMethod('run.archive') && mayKill && isTerminal(run.status)) {
    if (run.archived_at) {
      list.push({
        id: 'restore',
        label: 'Restore session',
        Icon: ArchiveRestore,
      value: 'unarchive',
        done: 'Restored',
        predict: () => ({ runID: id, record: { archived_at: undefined } }),
        perform: (d) => d.api.runArchive(id, false),
      })
    } else if (!awaitsCompletion(run) && !waitsForSubsessions(run)) {
      list.push({
        id: 'archive',
        label: 'Archive session',
        Icon: Archive,
      value: 'hide',
        done: 'Archived',
        predict: () => ({ runID: id, record: { archived_at: new Date().toISOString() } }),
        perform: (d) => d.api.runArchive(id, true),
      })
    }
  }

  if (cap.hasMethod('run.protect') && mayProtect) {
    list.push({
      id: 'protect',
      label: run.protected ? 'Unprotect session' : 'Protect session',
      Icon: run.protected ? ShieldOff : Shield,
      done: run.protected ? 'Unprotected' : 'Protected',
      predict: () => ({ runID: id, record: { protected: !run.protected } }),
      perform: (d) => d.api.runProtect(id, !run.protected),
    })
  }
  if (cap.hasLocal('pull')) {
    list.push({
      id: 'pull',
      label: 'Pull branch',
      Icon: Download,
      value: 'fetch git',
      disabled: !run.last_commit,
      done: 'Pulled branch',
      report: (result) => {
        const pull = result as PullResult
        if (pull.current) return [`Pulled ${pull.branch}, the branch you are on`]
        const command = `git switch ${shellQuote(pull.branch)}`
        return [`Pulled ${pull.branch}`, {
          duration: 10_000,
          action: cap.hasLocal('pull.switch') ? { label: 'Switch to it', onClick: () => void switchToPull(id, pull) } : undefined,
          cancel: { label: 'Copy command', onClick: () => void copyText(command, null) },
        }]
      },
      perform: (d) =>
        d.api.localPull(id).then((result) => {
          d.recordPull(id, result)
          return result
        }),
    })
  }

  // The Android app's WebView has no download handler, so a saved file would go nowhere.
  if (cap.hasMethod('run.get') && cap.hasMethod(run.acp ? 'run.acp.history' : 'terminal.history') && !androidShell()) {
    list.push({
      id: 'export',
      label: 'Export session',
      Icon: FileText,
      value: 'download save transcript conversation history',
      disabled: exporting.has(id),
      done: 'Export',
      report: (name) => [`Exported ${name as string}`],
      perform: (d) => {
        const busy = toast.loading(`Exporting ${id}…`)
        return exportSession(d.api, id, useStore.getState().workspaces[run.workspace_id]?.name).finally(() => toast.dismiss(busy))
      },
    })
  }

  const ask = assistantAsk(run)
  if (ask && cap.hasMethod('assistant.status') && canLaunch({ cap, role: self.role }) && assistantSwitchOn(useStore.getState())) {
    list.push({
      id: 'ask-assistant',
      label: ask.label,
      Icon: Sparkles,
      value: 'assistant fix stuck why',
      perform: () => useStore.getState().askAssistant({ draft: ask.draft, attachments: [{ kind: 'run', workspace_id: run.workspace_id, run_id: id, label: id }] }),
    })
  }

  // A verb offered from a pending prediction's state could re-read the run and erase that prediction.
  const offered = ctx.predicting ? list.filter((command) => !command.predict) : list
  // A painted snapshot may be minutes old: Mark complete could close work the agent started since.
  if (!ctx.stale) return offered
  return offered.map((command) => (command.done || changingDialogs.has(command.id) ? { ...command, disabled: true } : command))
}

/** Checks out a pulled run branch in the linked repository; a refusal, such as uncommitted changes, is shown as the gateway words it. */
export async function switchToPull(runID: string, pull: PullResult): Promise<void> {
  try {
    await api.localPullSwitch(runID)
    useStore.getState().recordPull(runID, { ...pull, current: true })
    toast.success(`Now on ${pull.branch}`)
  } catch (err) {
    toast.error(errorSentence(err))
  }
}

/** The Close dialog's choice; the server answers a repeat of a landed close as success, and shows the end's progress in the session's sandbox state. */
export function closeCommand(runID: string, outcome: 'merged' | 'abandoned'): Command {
  return {
    id: `close-${outcome}`,
    label: outcome === 'merged' ? 'Merged' : 'Abandoned',
    Icon: outcome === 'merged' ? GitMerge : Archive,
    done: `Closed as ${outcome}`,
    perform: (d) => d.api.runClose(runID, outcome),
  }
}

/** A run whose agent reported success and that its owner has not marked complete. A subsession finishes by reporting to its parent agent, so it has none of this. */
export function completable(run: RunRecord): boolean {
  if (outcomeHeld(run)) return false
  return awaitsCompletion(run) || ((run.status === 'running' || run.status === 'needs-attention') && run.state === 'finished' && run.review === undefined && !run.review_changed_at)
}

/** The local gateway advertises every method regardless of caller, so the role is checked too. */
export function canLaunch({
  cap,
  role,
}: {
  cap: Capability
  role: Member['role'] | null
}): boolean {
  return cap.hasMethod('run.launch') && allowed('launch', { id: null, role })
}

const unlinkedReason = 'Link this computer to a server first'

/** An unlinked gateway serves only onboarding, so nothing can launch yet. */
export function launchBlocked(linkStatus: Pick<LinkStatus, 'server_configured'> | null): string | undefined {
  return linkStatus?.server_configured === false ? unlinkedReason : undefined
}

export function boardCommands(ctx: BoardCommandContext): Command[] {
  const role = ctx.self.role
  const list: Command[] = [
    {
      id: 'board',
      label: 'Open Home',
      value: 'board',
      Icon: House,
      perform: (d) => d.navigate('board'),
    },
    {
      id: 'overview',
      label: 'Open all workspaces',
      Icon: List,
      perform: (d) => d.navigate('overview'),
    },
  ]
  if (ctx.cap.hasMethod('run.overlaps')) {
    list.push({
      id: 'overlaps',
      label: 'Show overlaps',
      Icon: Layers2,
      value: 'shared files conflicts collisions same file',
      perform: () => {
        const s = useStore.getState()
        s.openOverlaps(s.activeWorkspace)
      },
    })
  }
  if (ctx.cap.hasMethod('connector.list')) {
    list.push({
      id: 'connectors',
      label: 'Connect an MCP client',
      Icon: Cable,
      value: 'remote connectors chatgpt claude code',
      perform: (d) => d.navigate('settings', { section: 'connectors' }),
    })
  }
  if (ctx.cap.hasMethod('assistant.status') && canLaunch({ cap: ctx.cap, role }) && assistantSwitchOn(useStore.getState())) {
    list.push({
      id: 'assistant',
      label: 'Ask Cloudfield',
      Icon: Sparkles,
      value: 'assistant question help chat',
      perform: () => useStore.getState().setAssistantOpen(true),
    }, {
      id: 'assistant-page',
      label: 'Ask about this page',
      Icon: Sparkles,
      value: 'assistant context',
      perform: () => useStore.getState().askAssistant({ draft: '', page: true }),
    })
  }
  if (canLaunch({ cap: ctx.cap, role })) {
    list.push({
      id: 'launch',
      label: 'New session…',
      Icon: Rocket,
      value: 'launch start create',
      perform: () => useStore.getState().openLaunch(),
    })
  }
  if (ctx.cap.hasMethod('template.launch') && allowed('launch', { id: null, role })) {
    list.push({
      id: 'template',
      label: 'Launch from a template…',
      Icon: FileText,
      perform: (d) => d.onTemplates(),
    })
  }
  // The confirmation computes which runs qualify when it opens.
  if (ctx.cap.hasMethod('run.archive')) {
    list.push({
      id: 'clear-done',
      label: 'Archive finished sessions…',
      Icon: Archive,
      value: 'clear cleanup',
      perform: (d) => d.openDialog('clear-done'),
    })
  }
  list.push(
    {
      id: 'theme-dark',
      label: 'Use dark theme',
      Icon: Moon,
      value: 'appearance mode',
      perform: (d) => d.setTheme('dark'),
    },
    {
      id: 'theme-light',
      label: 'Use light theme',
      Icon: Sun,
      value: 'appearance mode',
      perform: (d) => d.setTheme('light'),
    },
    {
      id: 'theme-system',
      label: 'Use system theme',
      Icon: Monitor,
      value: 'appearance mode',
      perform: (d) => d.setTheme('system'),
    },
  )
  return list
}

/** Instants the client predicts with its own clock; a server record matches by presence. */
const instants = new Set(['archived_at'])
/** The wire omits a field at its zero value (`omitempty`), so a re-read lacks a false or empty field. */
const omitZero = (value: unknown) => value || undefined

function holds({ runID, record, paused, removed }: Prediction): boolean {
  const s = useStore.getState()
  const run = s.runs[runID]
  return (
    (!record || (run !== undefined && Object.entries(record).every(([key, value]) => run[key as keyof RunRecord] === value))) &&
    (paused === undefined || s.pausedRuns[runID] === paused) &&
    (removed === undefined || removed === !run)
  )
}

function show({ runID, record, paused, removed }: Prediction) {
  const s = useStore.getState()
  if (record) s.patchRun(runID, record)
  if (paused !== undefined) s.setPaused(runID, paused)
  if (removed !== undefined) s.setDeleting(runID, removed)
}

/** Puts back each predicted value still on screen; a value anything else wrote stays. */
function unshow({ runID, record, paused, removed }: Prediction, before: Prediction) {
  const s = useStore.getState()
  const run = s.runs[runID]
  show({
    runID,
    record: record && run && Object.fromEntries(
      Object.keys(record)
        .filter((key) => run[key as keyof RunRecord] === record[key as keyof RunRecord])
        .map((key) => [key, before.record?.[key as keyof RunRecord]]),
    ),
    paused: paused !== undefined && s.pausedRuns[runID] === paused ? before.paused : undefined,
    removed: removed && s.deletingRuns[runID] ? before.removed : undefined,
  })
}

/**
 * Shows a `run.get` answer and says whether it shows the predicted state. A run
 * changed since the read was sent keeps its newer fields: the read only replaces
 * the predicted values still on screen.
 */
function applyRead(prediction: Prediction, run: Run, unchanged: boolean): boolean {
  const s = useStore.getState()
  if (prediction.removed) {
    // The server still holds the run; a removal that landed meanwhile is newer than the read.
    if (s.deletingRuns[run.id]) {
      s.setDeleting(run.id, false)
      s.upsertRun(run)
    }
    return false
  }
  const read = toRecord(run, s.runs[run.id])
  const server: Prediction = {
    runID: run.id,
    record: prediction.record && Object.fromEntries(Object.keys(prediction.record).map((key) => [key, read[key as keyof RunRecord]])),
    paused: run.paused,
  }
  if (unchanged) {
    s.upsertRun(run)
    if (run.paused !== undefined) s.setPaused(run.id, run.paused)
  } else unshow(prediction, server)
  const same = (key: string, value: unknown) => {
    const held = server.record?.[key as keyof RunRecord]
    return instants.has(key) ? Boolean(held) === Boolean(value) : omitZero(held) === omitZero(value)
  }
  return (
    (!prediction.record || Object.entries(prediction.record).every(([key, value]) => same(key, value))) &&
    (prediction.paused === undefined || (run.paused ?? prediction.paused) === prediction.paused)
  )
}

/** Whether the run's record and pause state are still those at this call; a `run.get` sent here is older than any change since. */
function unchangedSince(runID: string): () => boolean {
  const { runs, pausedRuns } = useStore.getState()
  const record = runs[runID]
  const paused = pausedRuns[runID]
  return () => {
    const s = useStore.getState()
    return s.runs[runID] === record && s.pausedRuns[runID] === paused
  }
}

function readRun(client: Api, runID: string): Promise<Run> {
  let timer: ReturnType<typeof setTimeout> | undefined
  return Promise.race([
    client.runGet(runID),
    new Promise<never>((_, reject) => (timer = setTimeout(reject, optimisticDeadlineMs))),
  ]).finally(() => clearTimeout(timer))
}

/** One press of a predicted verb, across its retries. */
interface Press {
  /** Set by any attempt's success, so no attempt reverts it or reports it failed afterwards. */
  confirmed: boolean
  /** The timeout toast a late success dismisses. */
  toast?: string | number
  /** From `sameIdentity()` at the press: once false, nothing of the press runs or shows. */
  same: () => boolean
}

/** `quiet`: nothing is left to report, or a late refusal reports itself. */
type Landing = 'shown' | 'quiet' | 'lost'

interface Attempt {
  outcome: Promise<Outcome<unknown>>
  landed: Promise<Landing>
  /** A slow verb's failure with no answer after the deadline. */
  lostError: () => string | undefined
}

/**
 * An invalid-state refusal can follow a call that already landed, and a slow
 * verb's server can publish a status before a later step fails, so both
 * re-read the run instead of putting back the press-time values.
 */
function predicted(
  prediction: Prediction,
  send: () => Promise<unknown>,
  client: Api,
  press: Press,
  slow?: boolean,
): Mutation<unknown> & { landed: Promise<Landing>; lostError: () => string | undefined } {
  const { runID } = prediction
  let before = prediction
  let reverted = false
  let refused = false
  let lost = false
  let lostError: string | undefined
  let land = (_: Landing) => {}
  const landed = new Promise<Landing>((resolve) => (land = resolve))
  const marker: PredictionMarker = {}
  const finish = () => useStore.getState().setPredicting(runID, marker, false)
  const putBack = () => {
    if (press.confirmed || !press.same()) return
    unshow(prediction, before)
    reverted = true
  }
  // A not-found read confirms the delete, whether this press or another client made it.
  const deleted = (cause: unknown) => {
    if (!prediction.removed || !(cause instanceof ApiError && cause.code === codeNotFound) || press.confirmed || !press.same()) return false
    useStore.getState().removeRun(runID)
    press.confirmed = true
    return true
  }
  const revert = () => {
    if (!press.same()) {
      finish()
      return land('quiet')
    }
    if (refused) return
    if (slow && !lost) {
      marker.waiting = true
      useStore.getState().setPredicting(runID, marker, true)
      return
    }
    const unchanged = unchangedSince(runID)
    void readRun(client, runID)
      .then((run) => {
        if (press.confirmed || !press.same()) return
        if (applyRead(prediction, run, unchanged())) press.confirmed = true
        else reverted = true
      }, (cause: unknown) => {
        if (!deleted(cause)) putBack()
      })
      .finally(() => {
        finish()
        land(press.confirmed ? 'shown' : 'lost')
      })
  }
  return {
    landed,
    lostError: () => lostError,
    apply: () => {
      const s = useStore.getState()
      const run = s.runs[runID]
      before = {
        runID,
        record: prediction.record && run && Object.fromEntries(Object.keys(prediction.record).map((key) => [key, run[key as keyof RunRecord]])),
        paused: prediction.paused === undefined ? undefined : s.pausedRuns[runID],
        removed: prediction.removed === undefined ? undefined : !run,
      }
      show(prediction)
      s.setPredicting(runID, marker, true)
    },
    send: () =>
      send().catch(async (cause: unknown) => {
        if (!refusedByServer(cause)) {
          lost = true
          if (marker.waiting) {
            lostError = errorSentence(cause)
            revert()
          }
          throw cause
        }
        refused = true
        const unchanged = unchangedSince(runID)
        const invalidState = cause instanceof ApiError && cause.code === codeInvalidState
        let run: Run | undefined
        if (invalidState || slow) {
          try {
            run = await readRun(client, runID)
          } catch (readCause) {
            if (deleted(readCause)) return
          }
        }
        if (run && !press.confirmed && press.same()) {
          if (applyRead(prediction, run, unchanged()) && invalidState) return
        } else putBack()
        finish()
        land('quiet')
        throw cause
      }),
    confirm: () => {
      if (!press.same()) {
        finish()
        return land('quiet')
      }
      press.confirmed = true
      finish()
      if (reverted && holds(before)) show(prediction)
      land(marker.waiting ? 'quiet' : 'shown')
    },
    revert,
  }
}

async function settle(done: string, failed: string, runID: string, attempt: () => Attempt, press: Press): Promise<void> {
  const { outcome: pending, landed, lostError } = attempt()
  const outcome = await pending
  if (!press.same()) return
  if (outcome.ok) {
    toast.success(done)
    return
  }
  if (!outcome.unanswered) {
    const waits = resumeWaitNotice(outcome.cause)
    if (waits) toast.info(waits)
    else toast.error(`${failed} failed: ${outcome.error}`)
    return
  }
  const landing = await landed
  if (!press.same()) return
  if (landing === 'shown') {
    toast.success(done)
    return
  }
  const id = landing === 'lost'
    ? toast.error(`${failed} failed: ${lostError() ?? outcome.error}`, {
      duration: Infinity,
      action: {
        label: 'Retry',
        onClick: (event) => {
          if (!press.same()) return
          if (!useStore.getState().predicting[runID]) return void settle(done, failed, runID, attempt, press)
          event.preventDefault()
          toast.error(`${failed} not retried: another action on this session is still waiting for the server.`)
        },
      },
    })
    : undefined
  if (id !== undefined) dismissOnIdentityChange(id, press.same)
  press.toast = id
  void outcome.refusedWith?.then((cause) => {
    if (press.confirmed || !press.same()) return
    const waits = resumeWaitNotice(cause)
    // A Resume the server kept is no failure and has nothing to retry, however late it answers.
    if (waits) toast.info(waits, { id, action: undefined, duration: undefined })
    else toast.error(`${failed} failed: ${errorSentence(cause)}`, { id, action: undefined, duration: undefined })
  })
}

/** Gateway verbs toast their past-tense name or the server's refusal verbatim; dialog openers report nothing. */
/** `onFailed` shows a refusal in place of its toast; a predicted verb's failure still toasts, with its Retry. */
export function useCommandRunner(
  opts: { onDone?: () => void; onTemplates?: () => void; onFailed?: (text: string) => void } = {},
): (command: Command) => Promise<void> {
  const navigate = useStore((s) => s.navigate)
  const openDialog = useStore((s) => s.openPaletteDialog)
  const openForwardDialog = useStore((s) => s.openForwardDialog)
  const openCloseConfirmation = useStore((s) => s.openCloseConfirmation)
  const setCloseChecking = useStore((s) => s.setCloseChecking)
  const recordPull = useStore((s) => s.recordPull)
  const removeRun = useStore((s) => s.removeRun)
  const setTheme = useStore((s) => s.setTheme)
  const { onDone, onTemplates, onFailed } = opts

  return useCallback(
    async (command: Command) => {
      onDone?.()
      if (command.closes) {
        const { runID, outcome } = command.closes
        if (useStore.getState().closeChecking[runID]) return
        const same = sameIdentity()
        const asked = closeState(useStore.getState().runs[runID])
        setCloseChecking(runID, true)
        const check = await readCloseCheck(runID, outcome).finally(() => setCloseChecking(runID, false))
        if (!same()) return
        if (closeState(useStore.getState().runs[runID]) !== asked) {
          toast.info(closeChangedText)
          return
        }
        if (closeWarned(check, outcome)) {
          if (useStore.getState().closeConfirmation) {
            toast.info(closeBusyText)
            return
          }
          openCloseConfirmation({ check, asked, outcome, command: { ...command, closes: undefined } })
          return
        }
      }
      const deps: CommandDeps = {
        api,
        navigate,
        openDialog,
        openForwardDialog,
        recordPull,
        removeRun,
        setTheme,
        onTemplates: onTemplates ?? (() => {}),
      }
      const done = command.done
      const failed = command.failed ?? done
      if (command.predict && done) {
        const press: Press = { confirmed: false, same: sameIdentity() }
        const prediction = command.predict()
        const attempt = (): Attempt => {
          const mutation = predicted(prediction, async () => command.perform(deps), api, press, command.slow)
          const confirm: typeof mutation.confirm = (result) => {
            mutation.confirm(result)
            if (press.toast !== undefined) toast.dismiss(press.toast)
          }
          return { outcome: optimistic({ ...mutation, confirm }), landed: mutation.landed, lostError: mutation.lostError }
        }
        await settle(done, failed ?? done, prediction.runID, attempt, press)
        return
      }
      const result = command.perform(deps)
      if (!done) return
      try {
        const value = await result
        const [text, options] = command.report?.(value) ?? [done]
        toast.success(text, options)
      } catch (err) {
        const waits = resumeWaitNotice(err)
        if (waits) {
          toast.info(waits)
          return
        }
        const text = `${failed} failed: ${errorSentence(err)}`
        if (onFailed) onFailed(text)
        else toast.error(text)
      }
    },
    [
      navigate,
      onDone,
      onFailed,
      onTemplates,
      openCloseConfirmation,
      setCloseChecking,
      openDialog,
      openForwardDialog,
      recordPull,
      removeRun,
      setTheme,
    ],
  )
}
