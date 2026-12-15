import { create } from 'zustand'
import { setupApi, type SetupForm } from '@/lib/assistant-setup'
import { useStore } from '@/store'

/**
 * The last setup form read for the member signed in as `identity`. It is read again on window focus, so a save on another
 * device closes the screen here. A failed read leaves the panel as it is without the setup. `dismissed` hides the form until the panel next opens; `reviewing` shows it from the card;
 * `notice` is the line a save leaves in the panel.
 */
type SetupState = {
  identity: string | null
  form: SetupForm | null
  dismissed: boolean
  reviewing: boolean
  notice: string | null
}

export const useSetupStore = create<SetupState>(() => ({ identity: null, form: null, dismissed: false, reviewing: false, notice: null }))

export function loadSetup(): Promise<void> {
  const identity = useStore.getState().identityKey
  return setupApi.get().then(
    (form) => {
      if (useStore.getState().identityKey !== identity) return
      useSetupStore.setState({ identity, form })
    },
    () => {},
  )
}

export function showSetupForm(form: SetupForm) {
  useSetupStore.setState({ form })
}

/** A new deliberate open of the panel: the form may show again. */
export function openSetupVisit() {
  useSetupStore.setState({ dismissed: false, reviewing: false, notice: null })
}

/** Ends the setup for this visit with the line a save leaves. */
export function finishSetup(notice: string) {
  useSetupStore.setState({ dismissed: true, reviewing: false, notice })
  void loadSetup()
}
