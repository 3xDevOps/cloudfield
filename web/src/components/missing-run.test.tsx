import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MissingRun } from '@/components/missing-run'
import { api, ApiError } from '@/lib/api'
import { useStore } from '@/store'
import { run } from '@/test/fixtures'

const gone = 'This session is not on the server. It may have been deleted.'

describe('missing run', () => {
  it('shows nothing at all until the load has run past the delay', () => {
    vi.useFakeTimers()
    try {
      useStore.setState({ hydrated: false, hydrationError: null, streamDead: false })
      render(<MissingRun />)

      expect(screen.queryByRole('status')).toBeNull()
      expect(document.querySelectorAll('[data-slot="skeleton"]')).toHaveLength(0)
      expect(screen.queryByText(gone)).toBeNull()

      // useDelayed flips at 200ms, which is what keeps the skeleton from
      // flashing on a load that was never slow.
      act(() => vi.advanceTimersByTime(200))

      expect(screen.getByRole('status', { name: 'Loading the session' })).toBeDefined()
      expect(screen.queryByText(gone)).toBeNull()
      expect(screen.queryByRole('button', { name: 'Back to board' })).toBeNull()
    } finally {
      vi.useRealTimers()
    }
  })

  it('reports an unreachable server instead of claiming the run is gone', () => {
    useStore.setState({
      hydrated: false,
      hydrationError: 'server unreachable: connection refused',
      streamDead: false,
    })
    render(<MissingRun />)

    expect(screen.getByText('Cannot reach the server. Retrying.')).toBeDefined()
    expect(screen.queryByText(gone)).toBeNull()
    expect(document.querySelectorAll('[data-slot="skeleton"]')).toHaveLength(0)
  })

  it('says what the error recorded when nothing is retrying', () => {
    useStore.setState({
      hydrated: false,
      hydrationError: 'invite token rejected',
      streamDead: true,
    })
    render(<MissingRun />)

    expect(screen.getByText('invite token rejected')).toBeDefined()
    expect(screen.queryByText('Cannot reach the server. Retrying.')).toBeNull()
  })

  it('says the run is gone and takes the reader back to the board', () => {
    useStore.setState({
      hydrated: true,
      hydrationError: null,
      streamDead: false,
      route: { name: 'run', params: { runId: 'run_1' } },
    })
    render(<MissingRun />)

    expect(screen.getByText(gone)).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Back to board' }))

    expect(useStore.getState().route.name).toBe('board')
  })

  // The store holds the open sessions and the newest finished ones, so an older one is not missing until the server says so.
  it('reads a session the store does not hold before calling it gone', async () => {
    useStore.setState({ hydrated: true, hydrationError: null, streamDead: false, runs: {} })
    const old = run({ id: 'run_old', status: 'merged' })
    const runGet = vi.spyOn(api, 'runGet').mockResolvedValueOnce(old).mockRejectedValueOnce(new ApiError(404, 'session not found'))
    const first = render(<MissingRun runId="run_old" />)

    expect(screen.queryByText(gone)).toBeNull()
    await waitFor(() => expect(useStore.getState().runs.run_old?.status).toBe('merged'))
    first.unmount()

    render(<MissingRun runId="run_deleted" />)
    expect(await screen.findByText(gone)).toBeDefined()
    expect(runGet).toHaveBeenLastCalledWith('run_deleted')
  })

  it('shows why the read of an unheld session failed', async () => {
    useStore.setState({ hydrated: true, hydrationError: null, streamDead: false, runs: {} })
    vi.spyOn(api, 'runGet').mockRejectedValueOnce(new ApiError(500, 'store: get session: disk I/O error'))
    render(<MissingRun runId="run_old" />)

    expect(await screen.findByText(/disk I\/O error/)).toBeDefined()
    expect(screen.queryByText(gone)).toBeNull()
  })
})
