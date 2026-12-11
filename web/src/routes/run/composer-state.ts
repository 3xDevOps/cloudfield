import { create } from 'zustand'
import { isRetainedRun } from '@/lib/commands'
import { plainReason } from '@/lib/reasons'
import type { RoomMessage } from '@/lib/types'
import { modeLabel } from '@/routes/run/agent-name'
import { useStore } from '@/store'
import { isTerminal, pruneRuns, type RunRecord } from '@/store/runs'

export interface ComposerImage {
  id: number
  file: File
  path?: string
}

export interface ComposerDraft {
  body: string
  images: ComposerImage[]
  /** Sending the same prompt again reuses the key, so the server delivers it once. */
  idempotency?: { identity: string; key: string }
  /** The send or other request in flight, which the next composer to mount waits for too. */
  busy?: number
  /** Whether `busy` is a prompt send, the only request whose resend is deduped. */
  busyPrompt?: boolean
  uploading?: number
  error?: string
  uploadError?: string
}

const noDraft: ComposerDraft = { body: '', images: [] }

// Not a root-store slice: a write there made during an event drain would reach
// the textarea a frame late.
const useDrafts = create<Record<string, ComposerDraft>>(() => ({}))

export function composerDraft(runID: string): ComposerDraft {
  return useDrafts.getState()[runID] ?? noDraft
}

export function useComposerDraft(runID: string): ComposerDraft {
  return useDrafts((drafts) => drafts[runID] ?? noDraft)
}

/** Whether the box holds text, for a view outside it that must not render on each keystroke. */
export function useDraftTyped(runID: string): boolean {
  return useDrafts((drafts) => Boolean(drafts[runID]?.body.trim()))
}

export function useDraftError(runID: string): string | undefined {
  return useDrafts((drafts) => drafts[runID]?.error)
}

export function saveComposerDraft(runID: string, patch: Partial<ComposerDraft>): void {
  const draft = { ...composerDraft(runID), ...patch }
  const drafts = { ...useDrafts.getState(), [runID]: draft }
  if (!draft.body && draft.images.length === 0 && !draft.busy && !draft.uploading && !draft.error && !draft.uploadError) delete drafts[runID]
  useDrafts.setState(drafts, true)
}

let requests = 0

/**
 * A request outlives the composer that started it, so it marks the draft. It
 * writes only while its mark is there: a draft dropped meanwhile has a successor.
 */
export function beginDraftRequest(runID: string, kind: 'busy' | 'uploading', patch: Partial<ComposerDraft> = {}) {
  const request = ++requests
  saveComposerDraft(runID, { ...patch, [kind]: request })
  const current = () => composerDraft(runID)[kind] === request
  return {
    current,
    settle: (settled: Partial<ComposerDraft> = {}) => {
      if (current()) saveComposerDraft(runID, { ...settled, [kind]: undefined })
    },
  }
}

/** The key to send these contents under: the last attempt's while they are unchanged. */
export function draftSendKey(draft: ComposerDraft, text: string, attachments: string[]): NonNullable<ComposerDraft['idempotency']> {
  const identity = JSON.stringify([text, attachments])
  return { identity, key: draft.idempotency?.identity === identity ? draft.idempotency.key : crypto.randomUUID() }
}

/** What a delivered prompt leaves of its draft. */
export const sentDraft: Partial<ComposerDraft> = { body: '', images: [], idempotency: undefined, uploadError: undefined }

// Negative, so they never meet the ids the box gives the files it uploads.
let restored = 0

/** Puts a message taken back from the agent ahead of what the box holds; its files keep the paths they were uploaded to. */
export function restoreDraft(runID: string, message: Pick<RoomMessage, 'body' | 'attachments'>): void {
  const draft = composerDraft(runID)
  const files = (message.attachments ?? []).map((path) => ({ id: --restored, file: new File([], path.slice(path.lastIndexOf('/') + 1)), path }))
  saveComposerDraft(runID, { body: [message.body, draft.body].filter(Boolean).join('\n\n'), images: [...files, ...draft.images], idempotency: undefined })
}

useStore.subscribe((state, previous) => {
  if (state.identityKey !== previous.identityKey) useDrafts.setState({}, true)
  else if (state.runs !== previous.runs) useDrafts.setState(pruneRuns(useDrafts.getState(), (runID) => runID in state.runs), true)
})

export type Pill = 'send' | 'steer' | 'queue' | 'interrupt' | 'stop-waiting' | 'resume' | 'resume-send' | 'ask'

/**
 * `noSandbox`: an open session whose sandbox is gone, with no start under way. `startFailed`: its last start failed, and
 * the row above the box offers Retry, so an empty box shows its disabled Send.
 */
export function pillFor({ paused, noSandbox, startFailed, turnRunning, backgroundWait, steering, queueHeld, empty }: {
  paused: boolean
  noSandbox: boolean
  startFailed: boolean
  turnRunning: boolean
  backgroundWait: boolean
  steering: boolean
  queueHeld: boolean
  empty: boolean
}): Pill {
  if (noSandbox && !empty) return 'resume-send'
  if (noSandbox) return startFailed ? 'send' : 'resume'
  if (paused) return 'resume'
  if (!turnRunning) return backgroundWait && empty ? 'stop-waiting' : 'send'
  if (empty) return 'interrupt'
  return queueHeld || !steering ? 'queue' : 'steer'
}

export const startingHint = 'The agent is starting. A message you send now is delivered when it is ready.'

export const pillHint: Record<Pill, string> = {
  send: 'Starts a turn.',
  steer: 'Added to the current turn.',
  queue: 'Queued, runs after this turn.',
  interrupt: 'Stops the agent’s turn and cancels its open requests.',
  'stop-waiting': 'Stops waiting for background work. Tasks already started keep running and can start a new turn.',
  resume: 'The session is paused. Resume it to continue.',
  'resume-send': 'Starts a new sandbox for the session, then sends. The agent gets the message once the sandbox is up.',
  ask: 'Asks a side question. The agent keeps working, and the question stays out of its conversation.',
}

export const noSandboxHint = 'The session has no sandbox. Resume starts a new one on its branch.'

export const typingStartsHint = 'The session has no sandbox. Start typing, or press Resume, to build a new one on its branch.'

const releasedReason = /^retained container (?:expired|unavailable|reclaimed for disk space)$/

export function composerBlock(run: RunRecord, maySteer: boolean, canResume: boolean): string | null {
  if (isTerminal(run.status)) {
    if (canResume) {
      // A server without the sandbox block reopens only a session that kept its sandbox.
      const gone = run.sandbox ? run.sandbox.state === 'none' : !isRetainedRun(run)
      return gone
        ? 'This session has finished. Resume starts a new sandbox on its branch; running processes and installed packages do not come back.'
        : 'This session has finished. Resume reopens it in its kept sandbox.'
    }
    if (run.mode === 'headless') return 'This session has finished. A Background session cannot resume; launch a new session on its branch.'
    if (!maySteer) return run.protected ? 'This session has finished. Only its owner or an admin can resume it.' : 'This session has finished. You can view it but not resume it.'
    return releasedReason.test(run.reason ?? '') ? `This session has finished. ${plainReason(run.reason!)}.` : 'This session has finished.'
  }
  if (run.status === 'queued' || run.status === 'provisioning') return 'The agent is still starting.'
  if (!maySteer) return run.protected ? 'This session is protected: only its owner or an admin can message the agent.' : 'You can watch this session but not message the agent.'
  return null
}

interface EnhancedGate {
  reason: string
  interrupt?: boolean
}

/** The gates that hold whatever the stream is doing: the caller keeps the box through a reconnect. */
export function enhancedBlock({ run, maySteer, canResume, refused, pending, hasLease }: {
  run: RunRecord
  maySteer: boolean
  canResume: boolean
  refused: string | undefined
  pending: number
  hasLease: boolean
}): EnhancedGate | null {
  if (run.switching) return { reason: `Switching to ${modeLabel[run.switching] ?? run.switching}…` }
  if (run.mode === 'headless') return { reason: 'Background sessions take no input.' }
  const base = composerBlock(run, maySteer, canResume)
  if (base) return { reason: base }
  if (refused) return { reason: refused }
  if (pending > 0 && hasLease) return { reason: 'Answer the request above to continue.', interrupt: true }
  return null
}
