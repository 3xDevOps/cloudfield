import { act, fireEvent, render, screen } from '@testing-library/react'
import { MachineLabel } from '@/components/machine-label'
import { ApiError, api } from '@/lib/api'
import type { Host, Run } from '@/lib/types'
import { needsYou, type StateContext } from '@/lib/needs-you'
import { composerDraft, enhancedBlock } from '@/routes/run/composer-state'
import { MachineCallout } from '@/routes/run/machine-callout'
import { useStore } from '@/store'
import { run, runRecords } from '@/test/fixtures'

beforeEach(() => {
  useStore.setState({ info: { member: { id: 'mem_admin', role: 'admin' } }, machines: [], mainServerName: '' } as never)
})

afterEach(() => {
  vi.restoreAllMocks()
})

const on = (machine?: Partial<NonNullable<Run['machine']>>, fields: Parameters<typeof run>[0] = {}) =>
  runRecords(run({ id: 'run_1', status: 'running', ...(machine && { machine: { id: 'host-1', name: 'old-name', state: 'connected', ...machine } }), ...fields })).run_1!

const joined = () => useStore.setState({ machines: [{ id: 'host-1', name: 'big-1' } as Host], mainServerName: 'Main server' })

describe('MachineLabel', () => {
  it('names every session\u2019s place once a machine has joined, and nothing before', () => {
    const { container, rerender } = render(<MachineLabel run={on()} />)
    expect(container.textContent).toBe('')
    act(joined)
    rerender(<MachineLabel run={on()} />)
    expect(screen.getByTitle('Machine: Main server')).toBeDefined()
    // The name is the one people gave the machine since.
    rerender(<MachineLabel run={on({})} />)
    expect(screen.getByTitle('Machine: big-1')).toBeDefined()
    // A session that waits for its place is nowhere yet.
    rerender(<MachineLabel run={on(undefined, { status: 'queued' })} />)
    expect(container.textContent).toBe('')
  })
})

describe('MachineCallout', () => {
  it('shows nothing while the machine answers', () => {
    const { container } = render(<MachineCallout run={on({})} />)
    expect(container.textContent).toBe('')
  })

  it('says an unreachable machine\u2019s session is paused and offers no new start', () => {
    joined()
    render(<MachineCallout run={on({ state: 'unreachable', since: '2026-11-11T09:00:00Z', save_error: 'the disk is full' })} />)
    expect(screen.getByText(/big-1 is unreachable since/)).toBeDefined()
    expect(screen.getByText('Not saved to the main server yet.')).toBeDefined()
    expect(screen.getByText('the disk is full')).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Start again' })).toBeNull()
  })

  it('starts a lost session again on the main server, keeping the real error of a try that failed', async () => {
    const lost = on({ state: 'lost' }, { last_commit: '0123456789abcdef' })
    useStore.setState({ runs: { run_1: lost } })
    const start = vi.spyOn(api, 'runStartElsewhere').mockRejectedValueOnce(new ApiError(503, 'the main server has no room'))
    render(<MachineCallout run={lost} noComposer />)
    expect(screen.getByText(/Nothing was saved from old-name\./).textContent).toMatch(/^Starts again on the main server from the last commit there \(012345678\)/)
    await act(async () => fireEvent.click(screen.getByRole('button', { name: 'Start again' })))
    expect(start).toHaveBeenCalledWith('run_1')
    expect(composerDraft('run_1').error).toContain('the main server has no room')
    start.mockResolvedValueOnce(run({ id: 'run_1', status: 'provisioning' }))
    await act(async () => fireEvent.click(screen.getByRole('button', { name: 'Start again' })))
    expect(useStore.getState().runs.run_1?.status).toBe('provisioning')
    expect(useStore.getState().runs.run_1?.machine).toBeUndefined()
  })

  it('offers a member who may not steer the session no button', () => {
    useStore.setState({ info: { member: { id: 'mem_v', role: 'viewer' } } } as never)
    render(<MachineCallout run={on({ state: 'lost', saved_at: '2026-11-11T09:00:00Z' })} noComposer />)
    expect(screen.queryByRole('button', { name: 'Start again' })).toBeNull()
    expect(screen.getByText(/^Lost: later file changes, files Git ignores such as \.env/)).toBeDefined()
  })

  it('leaves Start again to the message box where one is on screen', () => {
    render(<MachineCallout run={on({ state: 'lost' })} />)
    expect(screen.queryByRole('button', { name: 'Start again' })).toBeNull()
    const gate = (maySteer: boolean) => enhancedBlock({ run: on({ state: 'lost' }), maySteer, canResume: maySteer, refused: undefined, pending: 1, hasLease: true })
    expect(gate(true)).toEqual({ reason: 'old-name is gone. Start again to go on.', restart: true })
    expect(gate(false)?.restart).toBe(false)
  })
})

describe('a session on a joined machine', () => {
  const ctx = { viewerID: 'mem_1', viewerRole: 'collaborator', members: {}, mergedInto: {}, runs: {}, workspaces: {}, roomMessages: {}, roomStatus: {}, pausedRuns: { run_1: true }, startingRuns: {}, now: 0 } as StateContext
  const mine = { member_id: 'mem_1', state: 'disconnected' as const, status: 'running' as const }

  it('waits in Needs you for its owner once the machine is removed, and not while it is only out of reach', () => {
    const lost = needsYou(on({ state: 'lost' }, mine), ctx)
    expect(lost?.id).toBe('machine-gone')
    expect(lost?.reason(on({ state: 'lost' }, mine), ctx)).toBe('old-name is gone. Start again to go on from the last save.')
    expect(needsYou(on({ state: 'lost' }, mine), { ...ctx, viewerID: 'mem_2' })).toBeUndefined()
    expect(needsYou(on({ state: 'unreachable' }, mine), { ...ctx, pausedRuns: {} })).toBeUndefined()
  })

  it('follows each read of the machines, since the server sends no event for one', () => {
    useStore.setState({ runs: { run_1: on({}) } })
    const read = (hosts: Partial<Host>[]) => act(() => useStore.getState().setMachines({ hosts: hosts as Host[] }))
    const state = () => useStore.getState().runs.run_1?.machine?.state
    read([{ id: 'host-1', name: 'big-1', link: 'unreachable', link_since: '2026-11-11T09:00:00Z' }])
    expect(state()).toBe('unreachable')
    read([{ id: 'host-1', name: 'big-1', link: 'connected' }])
    expect(state()).toBe('connected')
    const moves = useStore.getState().machineMoves
    read([{ id: 'host-1', name: 'big-1', link: 'connected' }])
    expect(useStore.getState().machineMoves).toBe(moves)
    read([])
    expect(state()).toBe('lost')
    expect(useStore.getState().machineMoves).toBe(moves + 1)
  })
})
