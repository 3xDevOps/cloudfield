import { closePopOuts } from '@/lib/pop-out'
import type { Api } from '@/lib/api'
import { refuseSnapshot } from '@/lib/snapshot-cache'
import type { LinkStatus } from '@/lib/types'
import { useStore } from '@/store'

/** `name` is what link.switch takes; `addr` is empty when the label already is the address; `edge` is the edge a link goes through. */
export type SavedServer = { name: string; label: string; addr: string; edge?: string; active: boolean }

/**
 * Every server this computer has linked to, once each and in a fixed order.
 * Linking with a name saves the server both as the top-level link and
 * under that name, so those two are one row under the name.
 */
export function savedServers(link: LinkStatus | null): SavedServer[] {
  const active = link?.active ?? ''
  const links = link?.links ?? []
  const top = link?.default?.addr
  const twin = top ? links.find((l) => l.addr === top && l.name === active) ?? links.find((l) => l.addr === top) : undefined
  return [
    ...(top && !twin ? [{ name: '', label: top, addr: '', edge: link?.default?.edge_url, active: active === '' }] : []),
    ...links.map((l) => ({
      name: l === twin && active === '' ? '' : l.name,
      label: l.name,
      addr: l.addr === l.name ? '' : l.addr,
      edge: l.edge_url,
      active: l.name === active || (l === twin && active === ''),
    })),
  ]
}

/**
 * The gateway dials the server it switches to, so this works while the
 * current one is down. The reload rehydrates against the new server, and
 * would be stopped by the leave warning over an unsaved file edit, leaving
 * a page of the old server on a gateway already moved to the new one.
 */
export async function switchServer(client: Api, name: string): Promise<void> {
  const drafts = Object.values(useStore.getState().drafts)
  if (drafts.some((draft) => draft.content !== draft.baseContent || draft.saving)) {
    throw new Error('Save or discard your unsaved file edits before switching servers.')
  }
  await client.localLinkSwitch(name)
  // The reload's pagehide would otherwise save this server's state for the next one to paint.
  closePopOuts()
  refuseSnapshot(useStore)
  window.location.reload()
}
