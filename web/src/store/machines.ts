import { useEffect } from 'react'
import type { Api } from '@/lib/api'
import { capability } from '@/lib/capability'
import { message } from '@/lib/format'
import type { Host, HostList, Run } from '@/lib/types'
import type { RootStore } from '@/store'
import { isTerminal } from '@/store/runs'
import type { SliceCreator } from '@/store/slice'

export interface MachinesSlice {
  /** The joined machines as last read; empty on a server with none. */
  machines: Host[]
  /** What the server calls itself beside them. */
  mainServerName: string
  /** Why no session runs on them, or ''. */
  machinesOff: string
  /** Counts the reads that moved a session's machine, after which Needs you is read again. */
  machineMoves: number
  retryMachines: boolean
  setMachines: (list: HostList) => void
}

export const createMachinesSlice: SliceCreator<MachinesSlice> = (set) => ({
  machines: [],
  mainServerName: '',
  machinesOff: '',
  machineMoves: 0,
  retryMachines: false,
  setMachines: (list) => set({
    machines: list.hosts,
    mainServerName: list.server_name ?? '',
    machinesOff: list.machines_off ?? '',
    retryMachines: false,
  }),
})

const machinesEveryMs = 30_000
const snapshotBatchSize = 6
const reads = new WeakMap<RootStore, number>()

export function useMachinesPoll(store: RootStore, client: Pick<Api, 'hostList' | 'runGet'>): void {
  const live = store((s) => s.connection === 'live')
  useEffect(() => {
    if (!live) return
    const read = () => {
      if (document.visibilityState === 'visible') void loadMachines(store, client).catch(() => {})
    }
    const timer = setInterval(() => {
      const { machines, retryMachines, runs } = store.getState()
      if (machines.length || retryMachines || Object.values(runs).some((run) => run.machine && run.machine.state !== 'lost' && !isTerminal(run.status))) read()
    }, machinesEveryMs)
    const stop = store.subscribe((s, previous) => {
      if (s.runs === previous.runs) return
      if (Object.values(s.runs).some((run) => run.machine && run.machine.state !== 'lost' && !isTerminal(run.status)
        && previous.runs[run.id]?.machine?.id !== run.machine.id && !s.machines.some((host) => host.id === run.machine?.id))) read()
    })
    return () => {
      stop()
      clearInterval(timer)
    }
  }, [live, store, client])
}

export async function loadMachines(store: RootStore, client: Pick<Api, 'hostList'> & Partial<Pick<Api, 'runGet'>>, signal?: AbortSignal): Promise<Host[]> {
  const before = store.getState()
  if (!capability(before.capabilities).hasMethod('host.list')) return []
  const read = (reads.get(store) ?? 0) + 1
  reads.set(store, read)
  const current = () => !signal?.aborted && reads.get(store) === read && store.getState().identityKey === before.identityKey
  let list: HostList
  try {
    list = await client.hostList(signal)
  } catch (err) {
    if (current()) store.setState({ retryMachines: !message(err).includes('method not found') })
    throw err
  }
  if (!current()) return store.getState().machines
  before.setMachines(list)
  const get = client.runGet
  if (!get) return list.hosts
  const changes = Object.values(before.runs).filter((run) => {
    const on = run.machine
    if (!on || on.state === 'lost' || isTerminal(run.status)) return false
    const host = list.hosts.find((h) => h.id === on.id)
    if (!host) return true
    const connected = host.link === 'connected' && !host.session_link_down
    return connected !== (on.state === 'connected') || (!host.session_link_down && host.link_since !== on.since)
  })
  for (let i = 0; i < changes.length && current(); i += snapshotBatchSize) {
    let moved = false
    await Promise.allSettled(changes.slice(i, i + snapshotBatchSize).map(async (run) => {
      const fresh = await get(run.id)
      const state = store.getState()
      if (!current() || state.runs[run.id] !== run) return
      state.upsertRun(fresh)
      if (fresh.machine?.state !== run.machine?.state) moved = true
    }))
    if (moved && current()) store.setState((s) => ({ machineMoves: s.machineMoves + 1 }))
  }
  return store.getState().machines
}

const shortReasons: [RegExp, string][] = [
  [/disk is full/, 'Disk full'],
  [/free memory$/, 'Memory full'],
  [/sessions, its limit/, 'At limit'],
  [/not connected|link to the main machine/, 'Not connected'],
  [/another build/, 'Updating'],
  [/copying the image|not ended yet/, 'Getting ready'],
  [/checks? failed/, 'Check failed'],
  [/not reported/, 'No report'],
]

/** `takes_none` in two words, where its sentence has no room. */
export function takesNoneShort(sentence: string): string {
  const reason = sentence.replace(/\.$/, '')
  return shortReasons.find(([words]) => words.test(reason))?.[1] ?? 'Not now'
}

export interface Placement {
  name: string
  /** Absent on the main machine, which answers whenever this page does. */
  state?: NonNullable<Run['machine']>['state']
  since?: string
}

export function machineName({ id, name }: Pick<Host, 'id' | 'name'>, mainName: string): string {
  const label = name.trim().toLowerCase()
  return ['automatic', 'server', 'main machine', mainName.toLowerCase()].includes(label) ? `${name} (${id})` : name
}

/** Where a session is, on a server with a joined machine; undefined without one, and while a session waits for its place. */
export function placementOf(run: Pick<Run, 'machine' | 'status'>, machines: Host[], mainServerName: string): Placement | undefined {
  if (run.machine) {
    const { id, state, since } = run.machine
    const machine = machines.find((item) => item.id === id) ?? run.machine
    return { name: machineName(machine, mainServerName), state, since }
  }
  if (machines.length === 0 || run.status === 'queued') return undefined
  return { name: mainServerName }
}
