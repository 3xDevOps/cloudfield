import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MissingRun } from '@/components/missing-run'
import { WaitingLaunches } from '@/components/waiting-launch'
import { api, ApiError } from '@/lib/api'
import type { LaunchWaiting } from '@/lib/types'
import { useStore } from '@/store'
import { serverInfo } from '@/test/fixtures'

vi.mock('@/lib/api', async () => {
  const { fakeApi } = await import('@/test/fixtures')
  class ApiError extends Error {
    constructor(readonly status: number, message: string) {
      super(message)
    }
  }
  return { api: fakeApi(), API_BASE: '/api/v1', ApiError }
})

const refusal = 'scheduler: insufficient host memory headroom: 1 available bytes; reserve 2 bytes'
const waiting = (over: Partial<LaunchWaiting> = {}): LaunchWaiting => ({
  id: 'run-w', workspace_id: 'ws-1', harness: 'claude', task: 'add a health check', state: 'waiting', refusal,
  attempts: 3, passed: 1, created_at: new Date(Date.now() - 120_000).toISOString(), expires_at: '2026-11-28T22:00:00Z', ...over,
})

const holding = (...launches: LaunchWaiting[]) =>
  useStore.setState({ waitingLaunches: Object.fromEntries(launches.map((w) => [w.id, w])), ownLaunches: launches.map((w) => w.id) })

beforeEach(() => {
  vi.mocked(api.launchWaitingList).mockReset().mockResolvedValue([])
  vi.mocked(api.launchWaitingCancel).mockReset()
  vi.mocked(api.runGet).mockReset().mockRejectedValue(new ApiError(404, 'run.get: not found'))
  useStore.setState({ hydrated: true, hydrationError: null, streamDead: false, info: { ...serverInfo, features: ['launch-wait'] } })
  holding()
})

describe('a launch waiting for room', () => {
  it('lists the awake sessions under a launch that waits at the limit, with Sleep now where the member may pause', async () => {
    const full = {
      awake: 2, limit: 2,
      holding: [
        { run_id: 'run-a', title: 'fix the login page', owner: 'Alice', working: false, may_pause: true },
        { run_id: 'run-b', title: 'update the changelog', owner: 'Cy', working: true, may_pause: true },
      ],
      others: [{ owner: 'Bob', count: 1 }],
    }
    useStore.setState({ info: { ...serverInfo, features: ['launch-wait', 'awake-settings'] }, capabilities: { gateway: 'remote', methods: ['server.awake'], ws: [] } })
    vi.mocked(api.serverAwake).mockResolvedValue(full)
    vi.mocked(api.runPause).mockClear()
    holding(waiting({ refusal: 'Waiting for a free session. 2 of 2 awake.' }))
    render(<MissingRun runId="run-w" />)

    const list = await screen.findByRole('list', { name: 'Awake sessions' })
    expect(list.textContent).toContain('fix the login page')
    expect(list.textContent).toContain('Idle· Alice')
    expect(list.textContent).toContain('Working· Cy')
    expect(list.textContent).toContain('1 session of Bob')
    expect(screen.getByText('Awake now on this server ·').parentElement?.textContent).toBe('Awake now on this server · 2 of 2')

    // A session at work is asked about first, and left alone on Keep it working.
    fireEvent.click(screen.getByRole('button', { name: 'Sleep now…' }))
    const ask = await screen.findByRole('alertdialog', { name: 'Put a working session to sleep?' })
    expect(ask.textContent).toContain('“update the changelog” of Cy is working.')
    fireEvent.click(screen.getByRole('button', { name: 'Keep it working' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(api.runPause).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Sleep now…' }))
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Sleep now' }))
    await waitFor(() => expect(api.runPause).toHaveBeenCalledWith('run-b'))
    vi.mocked(api.runPause).mockClear()
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())

    vi.mocked(api.serverAwake).mockResolvedValue({ awake: 1, limit: 2, holding: [], others: full.others })
    fireEvent.click(screen.getByRole('button', { name: 'Sleep now' }))
    await waitFor(() => expect(api.runPause).toHaveBeenCalledWith('run-a'))
    await waitFor(() => expect(screen.queryByRole('list', { name: 'Awake sessions' })).toBeNull())
  })

  it('shows the waiting launch on its session ID, with the server\u2019s refusal verbatim and Cancel', async () => {
    holding(waiting())
    vi.mocked(api.launchWaitingCancel).mockResolvedValue(waiting({ state: 'cancelled', refusal: 'cancelled by mem-alice' }))
    render(<MissingRun runId="run-w" />)

    expect(screen.getByRole('heading', { name: 'Waiting for room on the server' })).toBeDefined()
    expect(screen.getByText(refusal)).toBeDefined()
    expect(screen.getByText('add a health check')).toBeDefined()
    expect(screen.getByText(/No session exists yet\./)).toBeDefined()
    expect(screen.getByText(/tried 3 times since\./)).toBeDefined()
    expect(screen.getByText(/1 other launch started while it waited\./)).toBeDefined()
    expect(screen.queryByText('This session is not on the server. It may have been deleted.')).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: 'Cancel launch' }))
    await waitFor(() => expect(api.launchWaitingCancel).toHaveBeenCalledWith('run-w'))
    expect(await screen.findByRole('heading', { name: 'Launch cancelled' })).toBeDefined()
    expect(screen.getByRole('alert').textContent).toBe('cancelled by mem-alice')
    expect(screen.queryByRole('button', { name: 'Cancel launch' })).toBeNull()
  })

  it('asks the server after an ID the store does not hold, and says why a launch that gave up did not start', async () => {
    vi.mocked(api.launchWaitingList).mockResolvedValue([waiting({ state: 'expired', refusal: `no room within 24 hours; the last refusal: ${refusal}` })])
    render(<MissingRun runId="run-w" />)
    expect(await screen.findByRole('heading', { name: 'Launch gave up waiting' })).toBeDefined()
    expect(api.launchWaitingList).toHaveBeenCalledWith('run-w', expect.anything())
    expect(screen.getByRole('alert').textContent).toContain(refusal)
    expect(screen.getByText(/No session was started\./)).toBeDefined()
  })

  it('keeps "Session not found" for an ID that is no waiting launch, and on a server that keeps none', async () => {
    vi.mocked(api.launchWaitingList).mockRejectedValue(new ApiError(404, 'launch.waiting.list: no waiting launch run-x'))
    const view = render(<MissingRun runId="run-x" />)
    expect(await screen.findByText('This session is not on the server. It may have been deleted.')).toBeDefined()
    view.unmount()

    vi.mocked(api.launchWaitingList).mockClear()
    useStore.setState({ info: serverInfo })
    render(<MissingRun runId="run-x" />)
    expect(await screen.findByText('This session is not on the server. It may have been deleted.')).toBeDefined()
    expect(api.launchWaitingList).not.toHaveBeenCalled()
  })

  it('shows "Session not found" for a launch that started and whose session was deleted since', async () => {
    vi.mocked(api.launchWaitingList).mockResolvedValue([waiting({ state: 'started', refusal: '' })])
    vi.mocked(api.runGet).mockRejectedValue(new ApiError(404, 'run.get: not found'))
    render(<MissingRun runId="run-w" />)
    expect(await screen.findByText('This session is not on the server. It may have been deleted.')).toBeDefined()
    expect(api.runGet).toHaveBeenCalledTimes(2)
    expect(useStore.getState().waitingLaunches['run-w']).toBeUndefined()
  })

  it('shows a launch the store comes to hold over an earlier failed session read', async () => {
    vi.mocked(api.runGet).mockRejectedValue(new ApiError(503, 'run.get: the server is restarting'))
    render(<MissingRun runId="run-w" />)
    expect((await screen.findByRole('alert')).textContent).toContain('the server is restarting')

    act(() => holding(waiting()))
    expect(screen.getByRole('heading', { name: 'Waiting for room on the server' })).toBeDefined()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('shows the error of a read that is no answer, not "Session not found"', async () => {
    vi.mocked(api.launchWaitingList).mockRejectedValue(new ApiError(503, 'launch.waiting.list: the server is restarting'))
    render(<MissingRun runId="run-w" />)
    expect((await screen.findByRole('alert')).textContent).toContain('the server is restarting')
    expect(screen.queryByText('This session is not on the server. It may have been deleted.')).toBeNull()
  })

  it('lists the member\u2019s launches above the sessions, a waiting one with its refusal and Cancel, and opens one', async () => {
    const refused = waiting({ id: 'run-r', task: 'refused one', state: 'refused', refusal: 'run.launch: role viewer may not launch' })
    vi.mocked(api.launchWaitingList).mockResolvedValue([waiting(), refused])
    vi.mocked(api.launchWaitingCancel).mockResolvedValue(waiting({ state: 'cancelled' }))
    render(<WaitingLaunches />)

    const list = await screen.findByRole('list', { name: 'Launches waiting for room' })
    expect(list.textContent).toContain(refusal)
    expect(list.textContent).toContain('run.launch: role viewer may not launch')
    expect(screen.getAllByRole('button', { name: 'Cancel launch' })).toHaveLength(1)

    fireEvent.click(screen.getByText('add a health check'))
    expect(useStore.getState().route).toMatchObject({ name: 'run', params: { runId: 'run-w' } })
    fireEvent.click(screen.getByRole('button', { name: 'Cancel launch' }))
    await waitFor(() => expect(api.launchWaitingCancel).toHaveBeenCalledWith('run-w'))
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Cancel launch' })).toBeNull())
  })

  it('draws nothing when nothing waits', async () => {
    const { container } = render(<WaitingLaunches />)
    await waitFor(() => expect(api.launchWaitingList).toHaveBeenCalled())
    expect(container.firstChild).toBeNull()
  })
})
