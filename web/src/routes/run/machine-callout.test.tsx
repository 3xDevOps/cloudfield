import { act, fireEvent, render, screen } from '@testing-library/react'
import { MachineLabel } from '@/components/machine-label'
import { ApiError, api } from '@/lib/api'
import type { Host, Run } from '@/lib/types'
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
    expect(screen.queryByRole('button', { name: 'Start again on the main server' })).toBeNull()
  })

  it('starts a lost session again on the main server, keeping the real error of a try that failed', async () => {
    const start = vi.spyOn(api, 'runStartElsewhere').mockRejectedValueOnce(new ApiError(503, 'no machine has room'))
    render(<MachineCallout run={on({ state: 'lost' }, { last_commit: '0123456789abcdef' })} />)
    expect(screen.getByText(/Nothing was saved from old-name/).textContent).toContain('(012345678)')
    await act(async () => fireEvent.click(screen.getByRole('button', { name: 'Start again on the main server' })))
    expect(screen.getByText('Start failed')).toBeDefined()
    expect(screen.getAllByText('no machine has room').length).toBeGreaterThan(0)
    start.mockResolvedValueOnce(run({ id: 'run_1', status: 'provisioning' }))
    await act(async () => fireEvent.click(screen.getByRole('button', { name: 'Start again on the main server' })))
    expect(useStore.getState().runs.run_1?.status).toBe('provisioning')
  })

  it('offers a member who may not steer the session no button', () => {
    useStore.setState({ info: { member: { id: 'mem_v', role: 'viewer' } } } as never)
    render(<MachineCallout run={on({ state: 'lost', saved_at: '2026-11-11T09:00:00Z' })} />)
    expect(screen.queryByRole('button', { name: 'Start again on the main server' })).toBeNull()
    expect(screen.getByText(/^Lost: later file changes/)).toBeDefined()
  })
})
