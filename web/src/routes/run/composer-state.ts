import { create } from 'zustand'
import { draftOf, moveMentions, sentMessage, type DraftMention } from '@/lib/mentions'
import { resumeBackgroundFeature, type RoomMention, type RoomMessage, type RunParks } from '@/lib/types'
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
  /** The people picked in `body`. */
  mentions: DraftMention[]
  images: ComposerImage[]
  /** Separate from the message body: never previewed to watchers or sent to the agent. */
  selectionQuestion?: { text: string; body: string; key?: string; busy?: boolean; error?: string }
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

const noDraft: ComposerDraft = { body: '', mentions: [], images: [] }

// Not a root-store slice: a write there made during an event drain would reach
// the textarea a frame late.
const useDrafts = create<Record<string, ComposerDraft>>(() => ({}))

export function composerDraft(runID: string): ComposerDraft {
  return useDrafts.getState()[runID] ?? noDraft
}

// Observe each text edit, including an edit and undo in the same React update.
export function watchComposerText(runID: string, changed: () => void) {
  return useDrafts.subscribe((next, previous) => {
    const a = previous[runID] ?? noDraft
    const b = next[runID] ?? noDraft
    if (a.body !== b.body) return changed()
    if (a.mentions === b.mentions) return
    if (a.mentions.length !== b.mentions.length || a.mentions.some((m, i) => {
      const other = b.mentions[i]!
      return m.member_id !== other.member_id || m.start !== other.start || m.length !== other.length
    })) changed()
  })
}

export function useComposerDraft(runID: string): ComposerDraft {
  return useDrafts((drafts) => drafts[runID] ?? noDraft)
}

/** Whether the box holds text, for a view outside it that must not render on each keystroke. */
export function useDraftTyped(runID: string): boolean {
  return useDrafts((drafts) => Boolean(drafts[runID]?.body.trim()))
}

/** Whether any session's box holds text or files, or has an upload or a request in flight. */
export function anyComposerDraft(): boolean {
  return Object.values(useDrafts.getState()).some((draft) => draft.body.trim() || draft.images.length || draft.busy || draft.uploading || draft.selectionQuestion?.body.trim())
}

export function useDraftError(runID: string): string | undefined {
  return useDrafts((drafts) => drafts[runID]?.error)
}

/** A text saved without its mentions keeps the draft's, moved with the edit, which ended at `caret`. */
export function saveComposerDraft(runID: string, patch: Partial<ComposerDraft>, caret?: number): void {
  const before = composerDraft(runID)
  const draft = { ...before, ...(patch.body !== undefined && { mentions: moveMentions(before.body, patch.body, before.mentions, caret) }), ...patch }
  const drafts = { ...useDrafts.getState(), [runID]: draft }
  if (!draft.body && draft.images.length === 0 && !draft.busy && !draft.uploading && !draft.error && !draft.uploadError && !draft.selectionQuestion) delete drafts[runID]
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
export function draftSendKey(draft: ComposerDraft, text: string, attachments: string[], mentions: RoomMention[] = []): NonNullable<ComposerDraft['idempotency']> {
  const identity = JSON.stringify([text, attachments, mentions])
  return { identity, key: draft.idempotency?.identity === identity ? draft.idempotency.key : crypto.randomUUID() }
}

/** What a delivered prompt leaves of its draft. */
export const sentDraft: Partial<ComposerDraft> = { body: '', images: [], idempotency: undefined, uploadError: undefined }

// Negative, so they never meet the ids the box gives the files it uploads.
let restored = 0

/** Puts a message taken back from the agent ahead of what the box holds; its files keep the paths they were uploaded to. */
export function restoreDraft(runID: string, message: Pick<RoomMessage, 'body' | 'mentions' | 'attachments' | 'idempotency_key'>): void {
  const draft = composerDraft(runID)
  // The box still holds the message while its send waits for the session to wake: it only lets go of that send.
  if (draft.idempotency && draft.idempotency.key === message.idempotency_key && sentMessage(draft.body, draft.mentions).body === message.body) return saveComposerDraft(runID, { busy: undefined, idempotency: undefined })
  const files = (message.attachments ?? []).map((path) => ({ id: --restored, file: new File([], path.slice(path.lastIndexOf('/') + 1)), path }))
  const taken = draftOf(message)
  const body = [taken.body, draft.body].filter(Boolean).join('\n\n')
  const shift = body.length - draft.body.length
  saveComposerDraft(runID, {
    body,
    mentions: [...taken.mentions, ...draft.mentions.map((mention) => ({ ...mention, start: mention.start + shift }))],
    images: [...files, ...draft.images],
    idempotency: undefined,
  })
}

useStore.subscribe((state, previous) => {
  if (state.identityKey !== previous.identityKey) useDrafts.setState({}, true)
  else if (state.runs !== previous.runs) useDrafts.setState(pruneRuns(useDrafts.getState(), (runID) => runID in state.runs), true)
})

export type Pill = 'send' | 'steer' | 'queue' | 'interrupt' | 'stop-waiting' | 'resume' | 'resume-send' | 'ask'

/**
 * `noSandbox`: a session whose sandbox is gone, with no start under way. `startFailed`: its last start failed, or it has
 * ended, and Retry or Resume sits outside the box, so an empty box shows its disabled Send.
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

export const fromParked = 'from the parked checkout'
export const fromReadable = 'from the images the server could read'
export const fromBranch = 'from the session\'s branch'

/**
 * Where Resume starts a session's new sandbox from when the server keeps a checkout parked for it, or undefined. Each
 * checkout comes back from an image the server could read, whatever other image of it the server could not, and a
 * checkout with no such image starts from the session's branch.
 */
export function parkedStart(parks?: RunParks): typeof fromParked | typeof fromReadable | typeof fromBranch | undefined {
  if (!parks?.parked.length) return undefined
  const readable = new Set(parks.parked.filter((p) => p.readable).map((p) => p.checkout))
  if (!readable.size) return fromBranch
  return parks.parked.every((p) => readable.has(p.checkout)) ? fromParked : fromReadable
}

/**
 * How an open session with no sandbox, or whose old one is being freed, gets a new one. `typing` starts one too.
 * `parks`: what the session's own member read of its parked checkouts, which a new sandbox starts from or waits on.
 */
export function noSandboxHint(run: RunRecord, typing: boolean, parks?: RunParks): string {
  if (parks?.incomplete) {
    return `The checkout is not parked yet. ${typing ? 'Start typing, or press Resume, to start a new sandbox once parking finishes.' : 'Resume starts a new sandbox once parking finishes.'}`
  }
  const gone = run.sandbox?.state === 'releasing' ? 'The old sandbox is being freed.' : 'The session has no sandbox.'
  const from = parkedStart(parks) ?? 'on its branch'
  return `${gone} ${typing ? `Start typing, or press Resume, to build a new one ${from}.` : `Resume starts a new one ${from}.`}`
}

/** The box's description for an ended session, whose send resumes it first. `parks` is as in `noSandboxHint`. */
export function endedHint(run: RunRecord, parks?: RunParks): string {
  if (run.container_retained_until) return 'This session has finished. Resume reopens it in its kept sandbox.'
  const where = parkedStart(parks) ?? (run.publish_refusals?.some((r) => r.kept) ? 'with the checkout Cloudfield kept' : 'on its branch')
  return `This session has finished. Resume starts a new sandbox ${where}${run.mode === 'headless' ? ' and reopens it as a Standard session' : ''}; running processes and installed packages do not come back.`
}

/** Why the box takes no message, or null. `canResume` is the viewer's Resume of the session: an ended one keeps its box. */
export function composerBlock(run: RunRecord, maySteer: boolean, canResume: boolean): string | null {
  if (run.sandbox?.state === 'ending' && !canResume) return 'The session is closing and takes no messages.'
  if (isTerminal(run.status)) {
    if (canResume) return null
    if (run.mode === 'headless' && !useStore.getState().info?.features?.includes(resumeBackgroundFeature)) return 'This session has finished. A Background session cannot resume; launch a new session on its branch.'
    if (!maySteer) return run.protected ? 'This session has finished. Only its owner or an admin can resume it.' : 'This session has finished. You can view it but not resume it.'
    return 'This session has finished.'
  }
  if (run.status === 'queued' || run.status === 'provisioning') return 'The agent is still starting.'
  if (!maySteer) return run.protected ? 'This session is protected: only its owner or an admin can message the agent.' : 'You can watch this session but not message the agent.'
  return null
}

interface EnhancedGate {
  reason: string
  interrupt?: boolean
  /** The session's machine was removed: Start again lifts the gate. */
  restart?: boolean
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
  if (run.machine?.state === 'lost') return { reason: `${run.machine.name} is gone. ${maySteer ? 'Start again to go on.' : 'A member who may steer the session can start it again.'}`, restart: maySteer }
  if (run.switching) return { reason: `Switching to ${modeLabel[run.switching] ?? run.switching}…` }
  if (run.mode === 'headless' && !isTerminal(run.status)) return { reason: 'Background sessions take no input.' }
  const base = composerBlock(run, maySteer, canResume)
  if (base) return { reason: base }
  if (refused) return { reason: refused }
  if (pending > 0 && hasLease) return { reason: 'Answer the request above to continue.', interrupt: true }
  return null
}
