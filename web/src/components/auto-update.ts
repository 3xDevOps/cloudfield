import { ApiError, type Api } from '@/lib/api'
import { capability } from '@/lib/capability'
import { message } from '@/lib/format'
import { inModal } from '@/lib/keys'
import { anyLaunchImages } from '@/components/launch/launch-images'
import { useWordDrafts } from '@/components/focus/decision'
import { heldWork } from '@/lib/unsent'
import type { UpdateStatus } from '@/lib/types'
import { randomID } from '@/lib/utils'
import { anyReview } from '@/routes/diff/review'
import { anyComposerDraft } from '@/routes/run/composer-state'
import { useStore } from '@/store'
import { unsavedFiles } from '@/store/files'
import { applyClientUpdate, checkClient, followHeldUpdate, gatedBy, gatewayGone, installTarget, type RestartHold } from '@/store/updates'

/** Whether a restart now would lose something typed, attached or on its way. */
export function unsentWork(): boolean {
  const s = useStore.getState()
  return unsavedFiles(s) || anyComposerDraft() ||
    s.assistantDraft.trim() !== '' || s.assistantAttachments.length > 0 || s.assistantSending ||
    Object.values(useWordDrafts.getState()).some((draft) => draft.text.trim() !== '') ||
    Object.values(s.noteDrafts).some((draft) => draft?.body.trim()) || Object.values(s.failedNotes).some((notes) => notes?.length) ||
    Boolean(s.launchDraft?.task.trim()) || anyLaunchImages() || anyReview() || heldWork() ||
    inModal(document.body)
}

// The Android app asks before it updates while this page is open (MainActivity.kt).
Object.assign(window, { cloudfieldUnsent: unsentWork })

// In the same turn as the refusal, before React renders it: the gate would unmount the box that holds the text.
useStore.subscribe((s, previous) => {
  if (!gatedBy(s, s.update) || gatedBy(previous, previous.update)) return
  if (capability(s.capabilities).hasLocal('update.apply') && unsentWork()) useStore.setState({ updateBehindShell: true })
})

const tabKey = 'cloudfield.tab'

/** This tab's name in the gateway's hold; it survives a reload. */
function tab(): string {
  const saved = sessionStorage.getItem(tabKey) ?? randomID('tab')
  sessionStorage.setItem(tabKey, saved)
  return saved
}

/**
 * The page's one decision whether an update restarts now. Only a finished update of this tab, with nothing to lose,
 * does; in any doubt it waits, and Restart now stays with the person.
 */
export function safeToRestart(): boolean {
  const { clientApply, clientBuild } = useStore.getState()
  if (clientApply.name !== 'done' || !clientApply.result.restarting) return false
  if (clientApply.result.rebuilding && clientBuild?.phase !== 'done') return false
  if (clientApply.result.held_by && clientApply.result.held_by !== tab()) return false
  return !useStore.getState().othersUnsent && !unsentWork()
}

// Grows across a reload too, which keeps the tab's name.
let reports = 0

/** Tells the gateway while this page has unsent work, so no other page's update restarts it. */
export function reportUnsent(client: Api): () => void {
  let said = false
  // When to say so again: at the next look, until the gateway answered with its own pace.
  let due = 0
  const say = (unsent: boolean) => {
    said = unsent
    due = 0
    reports = Math.max(reports + 1, Date.now())
    client.localUpdateUnsent(tab(), unsent, reports).then((answer) => {
      due = Date.now() + (answer.renew_ms ?? 0)
    }, () => {})
  }
  const look = () => {
    const unsent = unsentWork()
    if (unsent ? !said || Date.now() >= due : said) say(unsent)
  }
  const leave = () => said && say(false)
  look()
  const timer = setInterval(look, 1000)
  window.addEventListener('pagehide', leave)
  return () => {
    clearInterval(timer)
    window.removeEventListener('pagehide', leave)
    leave()
  }
}

export const restartHold = (): RestartHold => ({ tab: tab(), safe: safeToRestart })

const apply = () => useStore.getState().clientApply.name

/** The gate would unmount unsent work, so the shell stays while there is any. */
const keepsShell = () => useStore.getState().updateBehindShell && !useStore.getState().gatewayRestarting && unsentWork()

/** Follows an install another page or gateway runs until it ends. One poll that fails is not the end of it. */
async function otherInstall(client: Api, status: UpdateStatus): Promise<UpdateStatus> {
  useStore.setState({ clientApply: { name: 'applying' }, autoUpdating: true })
  try {
    for (let missed = false; status.installing;) {
      await new Promise((resolve) => setTimeout(resolve, 1000))
      const next = await checkClient(useStore, client).catch((err: unknown) => {
        if (missed) throw err
        return null
      })
      if (!missed && (!next || next.server_error)) missed = true
      else if (next) [status, missed] = [next, false]
    }
    return status
  } finally {
    useStore.setState({ clientApply: { name: 'idle' } })
  }
}

async function attempt(client: Api): Promise<void> {
  // Why there is no update yet, on the shell that stays.
  const fail = (detail: string) => {
    const s = useStore.getState()
    if (s.updateBehindShell && apply() === 'idle') useStore.setState({ clientApply: { name: 'failed', detail, version: installTarget(s.update, true) } })
  }
  try {
    const known = useStore.getState().update
    let status = known?.client_update_required || known?.held_update ? known : await checkClient(useStore, client)
    if (status.auto_apply && apply() === 'idle') {
      // Refused because another page's call came first: follow that one, even while no check shows it yet.
      if (await applyClientUpdate(useStore, client, { ...restartHold(), auto: true })) {
        useStore.setState({ update: { ...(useStore.getState().update ?? status), auto_apply: false, installing: true } })
      }
      if (apply() !== 'idle' && apply() !== 'failed') return
      // The offer can be gone, or the call refused, because another install came first: that is no failure.
      if (apply() === 'failed') status = await checkClient(useStore, client)
      else status = useStore.getState().update ?? status
      if (apply() === 'failed' && !status.installing && !status.installed && !status.held_update) return
      useStore.setState({ clientApply: { name: 'idle' } })
      if (status.auto_apply) return await attempt(client)
    }
    if (status.installing && apply() === 'idle') {
      status = await otherInstall(client, status)
      if (status.auto_apply) return await attempt(client)
    }
    if (status.held_update && apply() !== 'applying' && apply() !== 'done') await followHeldUpdate(useStore, client, status.held_update, restartHold())
    else if (status.installed && apply() === 'idle') {
      useStore.setState({ clientApply: { name: 'done', result: { updated: [], version: status.installed, restarting: false, rebuilding: false } } })
    } else if (status.server_error || status.auto_blocked) fail(status.server_error || status.auto_blocked || '')
  } catch (err) {
    if (err instanceof ApiError) fail(message(err))
    else gatewayGone(useStore)
  }
}

/**
 * Picks up the update the gateway holds, or starts one when it says no question is needed; otherwise the gate asks,
 * once it can show without unmounting work.
 */
export async function autoUpdate(client: Api): Promise<void> {
  do {
    await attempt(client)
    if (apply() === 'idle') break
    while (keepsShell() && apply() !== 'idle') await new Promise((resolve) => setTimeout(resolve, 1000))
    // A later check that names another release clears a failure, which is worth another look.
  } while (keepsShell())
  if (!useStore.getState().gatewayRestarting) useStore.setState({ updateBehindShell: false })
}
