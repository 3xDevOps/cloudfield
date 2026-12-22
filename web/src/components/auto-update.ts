import type { Api } from '@/lib/api'
import { capability } from '@/lib/capability'
import { inModal } from '@/lib/keys'
import { anyLaunchImages } from '@/components/launch/launch-images'
import { useWordDrafts } from '@/components/focus/decision'
import { heldWork } from '@/lib/unsent'
import { randomID } from '@/lib/utils'
import { anyReview } from '@/routes/diff/review'
import { anyComposerDraft } from '@/routes/run/composer-state'
import { useStore } from '@/store'
import { unsavedFiles } from '@/store/files'
import { applyClientUpdate, checkClient, followHeldUpdate, gatedBy, type RestartHold } from '@/store/updates'

/** Whether a restart now would lose something typed, attached or on its way. */
export function unsentWork(): boolean {
  const s = useStore.getState()
  return unsavedFiles(s) || anyComposerDraft() ||
    s.assistantDraft.trim() !== '' || s.assistantAttachments.length > 0 || s.assistantSending ||
    Object.values(useWordDrafts.getState()).some((draft) => draft.text.trim() !== '') ||
    Object.values(s.noteDrafts).some((text) => text?.trim()) || Object.values(s.failedNotes).some((notes) => notes?.length) ||
    Boolean(s.launchDraft?.task.trim()) || anyLaunchImages() || anyReview() || heldWork() ||
    inModal(document.body)
}

// In the same turn as the refusal, before React renders it: the gate would unmount the box that holds the text.
useStore.subscribe((s, previous) => {
  if (!gatedBy(s, s.update) || gatedBy(previous, previous.update)) return
  if (capability(s.capabilities).hasLocal('update.apply') && unsentWork()) useStore.setState({ updateBehindShell: true })
})

const tabKey = 'aether.tab'

/** This tab's name in the gateway's hold; it survives a reload. */
function tab(): string {
  const saved = sessionStorage.getItem(tabKey) ?? randomID('tab')
  sessionStorage.setItem(tabKey, saved)
  return saved
}

export const restartHold = (): RestartHold => ({ tab: tab(), unsent: unsentWork })

/**
 * Picks up the update the gateway holds, or starts one when it says no question is needed; otherwise the gate asks.
 */
export async function autoUpdate(client: Api): Promise<void> {
  const apply = () => useStore.getState().clientApply.name
  try {
    const known = useStore.getState().update
    const status = known?.client_update_required ? known : await checkClient(useStore, client)
    if (status.held_update && apply() !== 'applying' && apply() !== 'done') await followHeldUpdate(useStore, client, status.held_update, restartHold())
    else if (status.auto_apply && apply() === 'idle') await applyClientUpdate(useStore, client, { ...restartHold(), auto: true })
    // The gate's own Update now takes over from here, once it can show without unmounting work.
    while (useStore.getState().updateBehindShell && !useStore.getState().gatewayRestarting && apply() !== 'idle' && unsentWork()) {
      await new Promise((resolve) => setTimeout(resolve, 1000))
    }
  } catch {
    // The failed check is on the store; the gate's button checks again.
  }
  if (!useStore.getState().gatewayRestarting) useStore.setState({ updateBehindShell: false })
}
