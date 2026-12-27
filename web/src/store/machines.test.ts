import { act, renderHook } from '@testing-library/react'
import type { Host, HostList, Run } from '@/lib/types'
import { createRootStore } from '@/store'
import { loadMachines, placementOf, useMachinesPoll } from '@/store/machines'
import { fakeApi, run, runRecords, serverInfo } from '@/test/fixtures'

const host = { id: 'host-1', name: 'build-box', link: 'connected', mode: 'on' } as Host
const machine = { id: host.id, name: host.name, state: 'connected' } as const
const connected = run({ machine })
const paused = run({ state: 'disconnected', machine: { ...machine, state: 'unreachable', since: '2026-11-11T09:00:00Z' } })

function dashboard() {
  const store = createRootStore()
  store.setState({
    connection: 'live', hydrated: true, identityKey: serverInfo.member.id,
    info: { ...serverInfo, features: ['machines'] },
    capabilities: { gateway: 'remote', methods: ['*'], ws: [] },
  })
  const client = fakeApi()
  return { store, client, read: () => loadMachines(store, client), current: () => store.getState().runs[connected.id] }
}

it('checks the session when its worker connection drops but the heartbeat stays connected', async () => {
  const { store, client, read, current } = dashboard()
  const since = '2026-11-11T08:00:00Z'
  const online = { ...host, link_since: since }
  store.setState({ machines: [online], runs: runRecords(run({ machine: { ...machine, since } })) })
  vi.mocked(client.hostList).mockResolvedValue({ hosts: [{ ...online, session_link_down: true }] })
  vi.mocked(client.runGet).mockResolvedValue(paused)
  await read()
  expect(current().machine).toEqual(paused.machine)
  expect(current().state).toBe('disconnected')
})

it('keeps a session paused while only the heartbeat is connected, then restores its activity on recovery', async () => {
  const { store, client, read, current } = dashboard()
  store.setState({ machines: [host], runs: runRecords(paused) })
  vi.mocked(client.hostList).mockResolvedValue({ hosts: [host] })
  vi.mocked(client.runGet).mockResolvedValueOnce(paused).mockResolvedValueOnce(connected)
  await read()
  expect(current().machine).toEqual(paused.machine)
  const moves = store.getState().machineMoves
  await read()
  expect(current()).toMatchObject({ state: 'working', machine })
  expect(store.getState().machineMoves).toBeGreaterThan(moves)
})

it('reads the last save and removal time even when the last machine disappears or its former name is reused', async () => {
  const { store, client, read, current } = dashboard()
  store.setState({ machines: [host], runs: runRecords(connected) })
  const lost = run({ machine: {
    ...machine, name: 'renamed', state: 'lost', since: '2026-11-11T09:20:00Z',
    saved_at: '2026-11-11T09:19:00Z', save_error: 'disk full',
  } })
  vi.mocked(client.hostList).mockResolvedValue({ hosts: [] })
  vi.mocked(client.runGet).mockResolvedValue(lost)
  await read()
  expect(current().machine).toEqual(lost.machine)
  expect(placementOf(current(), [{ ...host, id: 'host-2' }], 'Main machine')?.name).toBe('renamed')
})

it('discards a late empty list from before a session appeared on a new machine', async () => {
  const { store, client, read, current } = dashboard()
  const first = Promise.withResolvers<HostList>()
  vi.mocked(client.hostList).mockReturnValueOnce(first.promise).mockResolvedValueOnce({ hosts: [host] })
  const pending = read()
  store.getState().upsertRun(connected)
  await read()
  first.resolve({ hosts: [] })
  await pending
  expect(store.getState().machines).toEqual([host])
  expect(current().machine).toEqual(machine)
})

it('does not overwrite a newer session snapshot with the answer to an earlier outage check', async () => {
  const { store, client, read, current } = dashboard()
  store.setState({ machines: [host], runs: runRecords(connected) })
  const first = Promise.withResolvers<Run>()
  vi.mocked(client.hostList).mockResolvedValue({ hosts: [{ ...host, link: 'unreachable' }] })
  vi.mocked(client.runGet).mockReturnValueOnce(first.promise)
  const pending = read()
  await Promise.resolve()
  expect(client.runGet).toHaveBeenCalledWith(connected.id)
  store.getState().upsertRun(run({ status: 'provisioning' }))
  first.resolve(paused)
  await pending
  expect(current().machine).toBeUndefined()
})

it('retries a failed read, rests after an empty list and checks again for a session on an unknown machine', async () => {
  vi.useFakeTimers()
  onTestFinished(() => { vi.useRealTimers() })
  const { store, client, read } = dashboard()
  vi.mocked(client.hostList).mockRejectedValueOnce(new Error('connection reset')).mockResolvedValueOnce({ hosts: [] })
  await read().catch(() => {})
  renderHook(() => useMachinesPoll(store, client))
  await act(async () => { await vi.advanceTimersByTimeAsync(120_000) })
  expect(client.hostList).toHaveBeenCalledTimes(2)
  vi.mocked(client.hostList).mockResolvedValue({ hosts: [host] })
  await act(async () => store.getState().upsertRun(connected))
  await act(async () => { await vi.advanceTimersByTimeAsync(30_000) })
  expect(store.getState().machines).toEqual([host])
})
