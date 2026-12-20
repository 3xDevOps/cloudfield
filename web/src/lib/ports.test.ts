import { afterEach, describe, expect, it, vi } from 'vitest'
import { forwardCommand, openOnThisComputer, portAddress, runOnly, watchForwards } from '@/lib/ports'
import type { DevPort } from '@/lib/types'
import { createRootStore } from '@/store'
import { bob, fakeApi, run, runRecords, serverInfo } from '@/test/fixtures'

const everywhere: DevPort = { port: 8000, address: '0.0.0.0', process: 'python3.12' }
const loopback: DevPort = { port: 5173, address: '::1', process: 'node' }

afterEach(() => vi.restoreAllMocks())

describe('automatic website forwards', () => {
  it('registers only live, awake sessions owned by this member, once per connection and again after waking', () => {
    const store = createRootStore()
    const client = fakeApi()
    const stop = watchForwards(store, client)
    store.setState({
      info: serverInfo, hydrated: true, staleSince: 123,
      capabilities: { gateway: 'local', methods: ['*'], local: ['forward.watch'], ws: ['events'] },
      runs: runRecords(
        run(), run({ id: 'other', member_id: bob.id }), run({ id: 'ended', status: 'completed' }),
        run({ id: 'paused', paused: true }), run({ id: 'sleeping', asleep_since: serverInfo.time }),
        run({ id: 'waking', waking: true }), run({ id: 'released', sandbox: { state: 'none' } }),
      ),
    })
    store.getState().setConnection('live')
    expect(client.localForwardWatch).not.toHaveBeenCalled()
    store.setState({ staleSince: null })
    store.getState().patchRun('run_1', { state: 'answered' })
    expect(client.localForwardWatch).toHaveBeenCalledExactlyOnceWith('run_1')
    store.getState().patchRun('sleeping', { asleep_since: undefined, waking: true })
    expect(client.localForwardWatch).toHaveBeenCalledTimes(1)
    store.getState().patchRun('sleeping', { waking: false, sandbox: { state: 'awake' } })
    expect(client.localForwardWatch).toHaveBeenLastCalledWith('sleeping')
    store.getState().setConnection('offline')
    store.getState().patchRun('run_1', { status: 'completed' })
    store.getState().setConnection('live')
    expect(vi.mocked(client.localForwardWatch).mock.calls).toEqual([['run_1'], ['sleeping'], ['sleeping']])
    stop()
  })
})

describe('a run port', () => {
  it('is addressed as localhost unless it is bound to one other address', () => {
    expect(portAddress(everywhere)).toBe('localhost:8000')
    expect(portAddress({ port: 3000, address: '::' })).toBe('localhost:3000')
    expect(portAddress(loopback)).toBe('localhost:5173')
    expect(portAddress({ port: 4000, address: '127.0.0.2' })).toBe('127.0.0.2:4000')
    expect(portAddress({ port: 9000, address: '172.17.0.6' })).toBe('172.17.0.6:9000')
    expect(portAddress({ port: 9000, address: 'fd00::6' })).toBe('[fd00::6]:9000')
  })

  it('is the run’s alone when bound to loopback', () => {
    expect(runOnly(loopback)).toBe(true)
    expect(runOnly({ port: 1455, address: '127.0.0.1' })).toBe(true)
    expect(runOnly(everywhere)).toBe(false)
  })

  it('names the command that forwards it', () => {
    expect(forwardCommand('run-abc', 8000)).toBe('cloudfield forward run-abc 8000')
  })

})

describe('opening a run port on this computer', () => {
  const tab = () => ({ opener: {} as unknown, close: vi.fn(), location: { replace: vi.fn() } })

  it('forwards the port and loads it in the tab opened by the click', async () => {
    const opened = tab()
    const open = vi.spyOn(window, 'open').mockReturnValue(opened as unknown as Window)
    const client = fakeApi({ devPortList: vi.fn(async () => ({ ports: [everywhere] })) })

    await expect(openOnThisComputer(client, 'run-abc', 8000)).resolves.toBe('http://localhost:8000')

    expect(open).toHaveBeenCalledExactlyOnceWith('about:blank', '_blank')
    expect(opened.opener).toBeNull()
    expect(client.localForwardStart).toHaveBeenCalledWith('run:run-abc', 8000)
    expect(opened.location.replace).toHaveBeenCalledWith('http://localhost:8000')
  })

  it('opens the address afterwards where the first tab was refused', async () => {
    const open = vi.spyOn(window, 'open').mockReturnValue(null)
    const client = fakeApi({ devPortList: vi.fn(async () => ({ ports: [everywhere] })) })

    await openOnThisComputer(client, 'run-abc', 8000)

    expect(open).toHaveBeenLastCalledWith('http://localhost:8000', '_blank', 'noopener,noreferrer')
  })

  it('closes the tab and forwards nothing for a port that stopped listening', async () => {
    const opened = tab()
    vi.spyOn(window, 'open').mockReturnValue(opened as unknown as Window)
    const client = fakeApi()

    await expect(openOnThisComputer(client, 'run-abc', 8000)).rejects.toThrow('Nothing in the session is listening on port 8000.')

    expect(client.localForwardStart).not.toHaveBeenCalled()
    expect(opened.close).toHaveBeenCalled()
  })

  it('forwards nothing for a port only the run can reach, and says which address it is bound to', async () => {
    vi.spyOn(window, 'open').mockReturnValue(null)
    const client = fakeApi({ devPortList: vi.fn(async () => ({ ports: [loopback] })) })

    await expect(openOnThisComputer(client, 'run-abc', 5173)).rejects.toThrow('Port 5173 is bound to ::1 inside the session, so only the session can reach it. Start the server on 0.0.0.0 to open it on this computer.')

    expect(client.localForwardStart).not.toHaveBeenCalled()
  })

  it('closes the tab and keeps the gateway’s refusal', async () => {
    const opened = tab()
    vi.spyOn(window, 'open').mockReturnValue(opened as unknown as Window)
    const client = fakeApi({
      devPortList: vi.fn(async () => ({ ports: [everywhere] })),
      localForwardStart: vi.fn(async () => { throw new Error('localops: listen on 127.0.0.1:8000: bind: address already in use') }),
    })

    await expect(openOnThisComputer(client, 'run-abc', 8000)).rejects.toThrow('localops: listen on 127.0.0.1:8000: bind: address already in use')

    expect(opened.close).toHaveBeenCalled()
    expect(opened.location.replace).not.toHaveBeenCalled()
  })
})
