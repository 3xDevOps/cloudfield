import { useEffect } from 'react'
import type { Api } from '@/lib/api'
import { capability } from '@/lib/capability'
import type { Host, HostList, Run } from '@/lib/types'
import type { RootStore } from '@/store'
import type { RunRecord } from '@/store/runs'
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
  setMachines: (list: HostList) => void
}

export const createMachinesSlice: SliceCreator<MachinesSlice> = (set) => ({
  machines: [],
  mainServerName: '',
  machinesOff: '',
  machineMoves: 0,
  setMachines: (list) => set((s) => {
    const runs = withMachines(s.runs, list.hosts)
    return {
      machines: list.hosts,
      mainServerName: list.server_name ?? '',
      machinesOff: list.machines_off ?? '',
      ...(runs !== s.runs && { runs, machineMoves: s.machineMoves + 1 }),
    }
  }),
})

/** The server sends no event when a machine drops out or is removed, so each list read brings its sessions up to date. */
function withMachines(runs: Record<string, RunRecord>, machines: Host[]): Record<string, RunRecord> {
  let next = runs
  for (const run of Object.values(runs)) {
    const on = run.machine
    if (!on) continue
    const machine = machines.find((item) => item.id === on.id)
    const state = !machine ? 'lost' : machine.link === 'connected' ? 'connected' : 'unreachable'
    if (state === on.state) continue
    if (next === runs) next = { ...runs }
    next[run.id] = { ...run, machine: { ...on, state, since: state === 'lost' ? new Date().toISOString() : machine?.link_since } }
  }
  return next
}

/** How often the machines are read again while one is joined. */
const machinesEveryMs = 30_000

/** Reads the machines again while one is joined, the page is on screen and the server answers. */
export function useMachinesPoll(store: RootStore, client: Pick<Api, 'hostList'>): void {
  const on = store((s) => s.connection === 'live' && s.machines.length > 0)
  useEffect(() => {
    if (!on) return
    const timer = setInterval(() => {
      if (document.visibilityState === 'visible') void loadMachines(store, client).catch(() => {})
    }, machinesEveryMs)
    return () => clearInterval(timer)
  }, [on, store, client])
}

export async function loadMachines(store: RootStore, client: Pick<Api, 'hostList'>): Promise<void> {
  const viewer = store.getState().identityKey
  if (!capability(store.getState().capabilities).hasMethod('host.list')) return
  const list = await client.hostList()
  if (store.getState().identityKey === viewer) store.getState().setMachines(list)
}

const shortReasons: [RegExp, string][] = [
  [/disk is full/, 'Disk full'],
  [/free memory$/, 'Memory full'],
  [/sessions, its limit/, 'At limit'],
  [/not connected|link to the main server/, 'Not connected'],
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
