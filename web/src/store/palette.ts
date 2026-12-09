import type { Command } from '@/lib/commands'
import type { CloseOutcome, LinearLink, RunCloseCheck, WatchTarget } from '@/lib/types'
import { readClosedLaunchDrafts, saveClosedLaunchDrafts, saveLaunchDraft, type LaunchDraft } from '@/components/launch/draft'
import type { RootState } from '@/store'
import type { SliceCreator } from '@/store/slice'

/** Every form the shell hosts; sweep this list rather than keep a copy. */
export const paletteDialogs = ['launch', 'inject', 'forward', 'close', 'clear-done', 'release-finished', 'watch'] as const

export type PaletteDialog = (typeof paletteDialogs)[number]

/** A session that carries the person's answer to a question whose session ended: launching it settles `question`. */
export interface LaunchFollowUp {
  question: string
  workspace: string
}

/** A session a launch continues in its own agent: the launch starts from its work and closes it. */
export interface LaunchContinue {
  run: string
  workspace: string
  title: string
  /** The agent it runs, which the launch must not pick. */
  harness: string
}

export interface PaletteSlice {
  paletteOpen: boolean
  paletteDialog: PaletteDialog | null
  /** Only run-specific forms carry a run id. */
  paletteRunID: string | null
  paletteForwardTarget: string | null
  /** The pull request the Watch form is for; a run's comes from paletteRunID. */
  paletteWatchTarget: WatchTarget | null
  /** The task the launch form opens with: text shared to Aether. */
  paletteLaunchTask: string
  /** The Linear issue a launch from the Linear page links to; null for none. */
  paletteLaunchLinear: LinearLink | null
  /** The follow-up Needs you offers with paletteLaunchTask; null for none. */
  paletteLaunchFollowUp: LaunchFollowUp | null
  /** The session Continue in another agent offers with paletteLaunchTask; null for none. */
  paletteLaunchContinue: LaunchContinue | null
  launchDraft: LaunchDraft | null
  launchDraftError: string | null
  setLaunchDraft: (draft: LaunchDraft | null, persist?: boolean) => string | null
  /** Forms closed with X while they had a task, newest first; New session offers each until restored or discarded. */
  closedLaunchDrafts: LaunchDraft[]
  /** closedLaunchDrafts may hold drafts browser storage lacks: closed before it could hold them, or whose save failed. */
  closedLaunchDraftsUnsaved: boolean
  closeLaunchDraft: (draft: LaunchDraft) => string | null
  discardClosedLaunchDraft: (id: string) => string | null
  /** Counts restores, so the launch form remounts with the restored draft. */
  launchDraftRestores: number
  /** Opens closed draft `id` in the form; `replaced`, the form with a task it replaces, joins the closed drafts. */
  restoreClosedLaunchDraft: (id: string, replaced: LaunchDraft | null) => string | null
  /** Reads the closed drafts from browser storage, adding and storing the unsaved ones, once storage may hold them. */
  syncClosedLaunchDrafts: () => void
  clearLaunchDraftError: () => void
  /** A verb that closes a run with close warnings, held until the owner confirms. */
  closeConfirmation: { check: RunCloseCheck; asked: string; outcome: CloseOutcome; command: Command; description?: string } | null
  /** Runs whose close check is in flight, so a second press does not check again. */
  closeChecking: Record<string, true>
  togglePalette: (open?: boolean) => void
  openPaletteDialog: (dialog: PaletteDialog, runID?: string) => void
  openLaunchWithTask: (task: string, linear?: LinearLink, followUp?: LaunchFollowUp, continues?: LaunchContinue) => void
  openForwardDialog: (target: string) => void
  openWatchDialog: (target: WatchTarget) => void
  closePaletteDialog: () => void
  openCloseConfirmation: (confirmation: { check: RunCloseCheck; asked: string; outcome: CloseOutcome; command: Command; description?: string }) => void
  dismissCloseConfirmation: () => void
  setCloseChecking: (runID: string, checking: boolean) => void
}

/** Drafts stay in memory on an edge-linked page and until the gateway's link is confirmed. */
const storable = (state: RootState) =>
  state.capabilities !== null && !(state.capabilities.local?.includes('link.status') && !state.linkStatus) && !state.linkStatus?.edge_url

export const createPaletteSlice: SliceCreator<PaletteSlice> = (set, get) => {
  // Another tab may have changed the stored list, so every change starts from it.
  const readClosed = () => {
    const state = get()
    if (!state.identityKey || !storable(state)) return { drafts: state.closedLaunchDrafts, error: null }
    const stored = readClosedLaunchDrafts(state.identityKey)
    const ids = new Set(stored.drafts.map((kept) => kept.id))
    const unsaved = state.closedLaunchDraftsUnsaved ? state.closedLaunchDrafts.filter((kept) => !ids.has(kept.id)) : []
    return { drafts: [...unsaved, ...stored.drafts], error: stored.error }
  }
  const setClosed = (closedLaunchDrafts: LaunchDraft[]) => {
    const state = get()
    const error = saveClosedLaunchDrafts(state.identityKey, closedLaunchDrafts, storable(state))
    set({ closedLaunchDrafts, closedLaunchDraftsUnsaved: !state.identityKey || !storable(state) || error !== null })
    return error
  }
  return {
  paletteOpen: false,
  paletteDialog: null,
  paletteRunID: null,
  paletteForwardTarget: null,
  paletteWatchTarget: null,
  paletteLaunchTask: '',
  paletteLaunchLinear: null,
  paletteLaunchFollowUp: null,
  paletteLaunchContinue: null,
  launchDraft: null,
  launchDraftError: null,
  setLaunchDraft: (launchDraft, persist = true) => {
    const state = get()
    const error = saveLaunchDraft(state.identityKey, launchDraft, persist && storable(state))
    set({
      launchDraft,
      launchDraftError: error ? `Could not save launch draft: ${error}` : persist ? null : state.launchDraftError,
    })
    return error
  },
  closedLaunchDrafts: [],
  closedLaunchDraftsUnsaved: false,
  closeLaunchDraft: (draft) => {
    const closed = { ...draft, closedAt: new Date().toISOString() }
    return setClosed([closed, ...readClosed().drafts.filter((kept) => kept.id !== draft.id)])
  },
  discardClosedLaunchDraft: (id) => setClosed(readClosed().drafts.filter((kept) => kept.id !== id)),
  launchDraftRestores: 0,
  restoreClosedLaunchDraft: (id, replaced) => {
    const state = get()
    const { drafts } = readClosed()
    const picked = drafts.find((kept) => kept.id === id)
    if (!picked) return setClosed(drafts)
    const { closedAt: _, ...rest } = picked
    const restored = { ...rest, reopened: true as const }
    const others = drafts.filter((kept) => kept.id !== id)
    const closedError = setClosed(replaced ? [{ ...replaced, closedAt: new Date().toISOString() }, ...others] : others)
    const openError = state.setLaunchDraft(restored, !state.launchDraftError)
    set((s) => ({ launchDraftRestores: s.launchDraftRestores + 1 }))
    return closedError ?? openError
  },
  syncClosedLaunchDrafts: () => {
    const state = get()
    if (!state.identityKey || !storable(state)) return
    const { drafts, error } = readClosed()
    if (state.closedLaunchDraftsUnsaved) setClosed(drafts)
    else set({ closedLaunchDrafts: drafts })
    if (error && !get().launchDraftError) set({ launchDraftError: error })
  },
  clearLaunchDraftError: () => set({ launchDraftError: null }),
  closeConfirmation: null,
  closeChecking: {},
  togglePalette: (open) => set((s) => ({ paletteOpen: open ?? !s.paletteOpen })),
  openPaletteDialog: (dialog, runID) =>
    set({
      paletteOpen: false,
      paletteDialog: dialog,
      paletteRunID: runID ?? null,
      paletteForwardTarget: null,
      paletteWatchTarget: null,
      paletteLaunchTask: '',
      paletteLaunchLinear: null,
      paletteLaunchFollowUp: null,
      paletteLaunchContinue: null,
    }),
  openLaunchWithTask: (task, linear, followUp, continues) =>
    set({
      paletteOpen: false,
      paletteDialog: 'launch',
      paletteRunID: null,
      paletteForwardTarget: null,
      paletteWatchTarget: null,
      paletteLaunchTask: task,
      paletteLaunchLinear: linear ?? null,
      paletteLaunchFollowUp: followUp ?? null,
      paletteLaunchContinue: continues ?? null,
    }),
  openForwardDialog: (target) =>
    set({
      paletteOpen: false,
      paletteDialog: 'forward',
      paletteRunID: null,
      paletteForwardTarget: target,
      paletteWatchTarget: null,
    }),
  openWatchDialog: (target) =>
    set({
      paletteOpen: false,
      paletteDialog: 'watch',
      paletteRunID: null,
      paletteForwardTarget: null,
      paletteWatchTarget: target,
    }),
  closePaletteDialog: () =>
    set({
      paletteDialog: null,
      paletteRunID: null,
      paletteForwardTarget: null,
      paletteWatchTarget: null,
      paletteLaunchTask: '',
      paletteLaunchLinear: null,
      paletteLaunchFollowUp: null,
      paletteLaunchContinue: null,
    }),
  // A later check's answer never replaces the confirmation on screen, whose
  // Close anyway would then run another session's close.
  openCloseConfirmation: (confirmation) => set((s) => (s.closeConfirmation ? {} : { paletteOpen: false, closeConfirmation: confirmation })),
  dismissCloseConfirmation: () => set({ closeConfirmation: null }),
  setCloseChecking: (runID, checking) =>
    set((s) => {
      const closeChecking = { ...s.closeChecking }
      if (checking) closeChecking[runID] = true
      else delete closeChecking[runID]
      return { closeChecking }
    }),
  }
}
