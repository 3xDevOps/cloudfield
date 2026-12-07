import type { Api } from '@/lib/api'
import type { LinkStatus } from '@/lib/types'

/** `name` is what link.switch takes; `addr` is empty when the label already is the address. */
export type SavedServer = { name: string; label: string; addr: string; active: boolean }

/**
 * Every server this computer has linked to, once each. Linking with a name
 * saves the server both as the top-level link and under that name, so the
 * two are one row: the name is its label and the active one its switch target.
 */
export function savedServers(link: LinkStatus | null): SavedServer[] {
  const active = link?.active ?? ''
  const entries = [...(link?.default?.addr ? [link.default] : []), ...(link?.links ?? [])]
  const groups = new Map<string, typeof entries>()
  for (const entry of entries) {
    const target = entry.addr || `name:${entry.name}`
    groups.set(target, [...(groups.get(target) ?? []), entry])
  }
  return [...groups.values()].map((group) => {
    const named = group.find((entry) => entry.name)
    const kept = group.find((entry) => entry.name === active) ?? named ?? group[0]
    const label = named?.name ?? kept.addr
    return { name: kept.name, label, addr: label === kept.addr ? '' : kept.addr, active: kept.name === active }
  })
}

/** The gateway dials the server it switches to, so this works while the
 * current one is down. The reload rehydrates against the new server. */
export async function switchServer(client: Api, name: string): Promise<void> {
  await client.localLinkSwitch(name)
  window.location.reload()
}
