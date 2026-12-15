import { create } from 'zustand'
import { savedLine, setupApi, type SetupForm } from '@/lib/assistant-setup'
import { clockTime, errorSentence } from '@/lib/format'
import { useStore } from '@/store'

/**
 * The setup for one opening of the panel by the member signed in as `identity`. `armed` says this opening may offer
 * the setup at all; `visit` is the form it offers, kept for the whole opening so recording the first show does not
 * take it away. `first` is that recording and the read of what it committed: the screen shows only once both
 * succeeded, and a failed read is read again rather than recorded twice. `dismissed` hides the setup until
 * the panel next opens; `reviewing` shows the form from the card or after a conflict; `notice` is the line a save
 * leaves in the panel; `readError` is why the form did not load.
 */
type SetupState = {
  identity: string | null
  armed: boolean
  visit: SetupForm | null
  first: 'idle' | 'writing' | 'reading' | 'done' | 'failed'
  firstError: string | null
  dismissed: boolean
  reviewing: boolean
  notice: string | null
  readError: string | null
}

const fresh = { visit: null, first: 'idle' as const, firstError: null, dismissed: false, reviewing: false, notice: null, readError: null }

export const useSetupStore = create<SetupState>(() => ({ identity: null, armed: false, ...fresh }))

const finalOutcome = (form: SetupForm) => form.record?.outcome === 'answered' || form.record?.outcome === 'kept'

/**
 * Reads the form. The first read of an armed opening becomes its visit; `adopt` takes the versions a write of this
 * visit committed. A later read that shows answers saved elsewhere ends the visit with them.
 */
export function loadSetup(adopt = false): Promise<boolean> {
  const identity = useStore.getState().identityKey
  return setupApi.get().then(
    (form) => {
      if (useStore.getState().identityKey !== identity) return false
      if (useSetupStore.getState().identity !== identity) useSetupStore.setState({ identity, ...fresh })
      const { visit, armed, reviewing } = useSetupStore.getState()
      if (!visit) {
        useSetupStore.setState({ readError: null, visit: armed && form.offer !== 'none' ? form : null })
      } else if (adopt) {
        useSetupStore.setState({ readError: null, visit: { ...form, offer: visit.offer } })
      } else if (!reviewing && form.record && finalOutcome(form) && form.record.version > (visit.record?.version ?? 0)) {
        useSetupStore.setState({ readError: null, dismissed: true,
          notice: `Saved on your other device at ${clockTime(form.record.changed_at)}: ${savedLine(form, form.prefill)}` })
      } else {
        useSetupStore.setState({ readError: null })
      }
      return true
    },
    (err: unknown) => {
      if (useStore.getState().identityKey === identity) useSetupStore.setState({ readError: errorSentence(err) })
      return false
    },
  )
}

/** Reads what the first show committed; the screen appears once it is read. */
export function readFirstShow() {
  const identity = useStore.getState().identityKey
  useSetupStore.setState({ first: 'reading' })
  void loadSetup(true).then((ok) => {
    if (ok && useStore.getState().identityKey === identity) useSetupStore.setState({ first: 'done' })
  })
}

/** Records the first show of this visit, then reads the versions it committed. The screen waits for it. */
export function recordFirstShow() {
  const { visit } = useSetupStore.getState()
  if (!visit) return
  const identity = useStore.getState().identityKey
  useSetupStore.setState({ first: 'writing', firstError: null })
  setupApi.save(visit, visit.offer === 'card' ? 'card_shown' : 'shown').then(
    () => {
      if (useStore.getState().identityKey === identity) readFirstShow()
    },
    (err: unknown) => {
      if (useStore.getState().identityKey === identity) useSetupStore.setState({ first: 'failed', firstError: errorSentence(err) })
    },
  )
}

/** A conflict or a changed form keeps the screen open with the server's newer form, and `notice` above it when given. */
export function showSetupForm(form: SetupForm, notice?: string) {
  const { visit } = useSetupStore.getState()
  useSetupStore.setState({ reviewing: true, visit: { ...form, offer: visit?.offer ?? form.offer }, ...(notice !== undefined && { notice }) })
}

/** A new opening of the panel; `armed` is false when it was not a deliberate open with nothing else in the way. */
export function openSetupVisit(armed: boolean) {
  useSetupStore.setState({ armed, ...fresh })
}

/** Something else came first in this opening: the setup waits for the next one. */
export function disarmSetup() {
  useSetupStore.setState({ armed: false })
}

/** Ends the setup for this visit: a sent prompt goes to the conversation, with the default in place. */
export function dismissSetup() {
  useSetupStore.setState({ dismissed: true, reviewing: false })
}

/** Ends the setup for this visit with the line a save leaves. */
export function finishSetup(notice: string) {
  useSetupStore.setState({ dismissed: true, reviewing: false, notice })
}
