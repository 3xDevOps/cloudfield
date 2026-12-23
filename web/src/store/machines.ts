import type { Api } from '@/lib/api'
import { capability } from '@/lib/capability'
import type { Host, HostList, Run } from '@/lib/types'
import type { RootStore } from '@/store'
import type { SliceCreator } from '@/store/slice'

export interface MachinesSlice {
  /** The joined machines as last read; empty on a server with none. */
  machines: Host[]
  /** What the server calls itself beside them. */
  mainServerName: string
  /** Why no session runs on them, or ''. */
  machinesOff: string
  setMachines: (list: HostList) => void
}

export const createMachinesSlice: SliceCreator<MachinesSlice> = (set) => ({
  machines: [],
  mainServerName: '',
  machinesOff: '',
  setMachines: (list) => set({ machines: list.hosts, mainServerName: list.server_name ?? '', machinesOff: list.machines_off ?? '' }),
})

export async function loadMachines(store: RootStore, client: Pick<Api, 'hostList'>): Promise<void> {
  const viewer = store.getState().identityKey
  if (!capability(store.getState().capabilities).hasMethod('host.list')) return store.getState().setMachines({ hosts: [] })
  const list = await client.hostList()
  if (store.getState().identityKey === viewer) store.getState().setMachines(list)
}

export interface Placement {
  name: string
  /** Absent on the main server, which answers whenever this page does. */
  state?: NonNullable<Run['machine']>['state']
  since?: string
}

/** Where a session is, on a server with a joined machine; undefined without one, and while a session waits for its place. */
export function placementOf(run: Pick<Run, 'machine' | 'status'>, machines: Host[], mainServerName: string): Placement | undefined {
  if (run.machine) {
    const { id, name, state, since } = run.machine
    return { name: machines.find((machine) => machine.id === id)?.name ?? name, state, since }
  }
  if (machines.length === 0 || run.status === 'queued') return undefined
  return { name: mainServerName }
}
