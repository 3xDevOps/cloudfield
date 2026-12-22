import type { Api } from '@/lib/api'
import { capability } from '@/lib/capability'
import { inModal } from '@/lib/keys'
import { useWordDrafts } from '@/components/focus/decision'
import { anyComposerDraft } from '@/routes/run/composer-state'
import { useStore } from '@/store'
import { unsavedFiles } from '@/store/files'
import { applyClientUpdate, checkClient, gatedBy } from '@/store/updates'

/** Whether a restart now would lose something typed, attached or on its way. */
export function unsentWork(): boolean {
  const s = useStore.getState()
  return unsavedFiles(s) || anyComposerDraft() ||
    s.assistantDraft.trim() !== '' || s.assistantAttachments.length > 0 || s.assistantSending ||
    Object.values(useWordDrafts.getState()).some((draft) => draft.text.trim() !== '') ||
    Boolean(s.launchDraft?.task.trim()) ||
    inModal(document.body)
}

// In the same turn as the refusal, before React renders it: the gate would unmount the box that holds the text.
useStore.subscribe((s, previous) => {
  if (!gatedBy(s, s.update) || gatedBy(previous, previous.update)) return
  if (capability(s.capabilities).hasLocal('update.apply') && unsentWork()) useStore.setState({ updateBehindShell: true })
})

/** Updates a client the server refuses, when the gateway says no question is needed; otherwise the gate asks. */
export async function autoUpdate(client: Api): Promise<void> {
  try {
    const known = useStore.getState().update
    const status = known?.client_update_required ? known : await checkClient(useStore, client)
    if (status.auto_apply && useStore.getState().clientApply.name === 'idle') {
      await applyClientUpdate(useStore, client, { auto: true, unsent: unsentWork })
      const waits = () => {
        const s = useStore.getState()
        return s.updateBehindShell && !s.gatewayRestarting && s.clientApply.name !== 'idle' && unsentWork()
      }
      while (waits()) await new Promise((resolve) => setTimeout(resolve, 1000))
    }
  } catch {
    // The failed check is on the store; the gate's button checks again.
  }
  if (!useStore.getState().gatewayRestarting) useStore.setState({ updateBehindShell: false })
}
