import { act, render, screen } from '@testing-library/react'
import type * as apiModule from '@/lib/api'
import { api, ApiError, codeMethodNotFound } from '@/lib/api'
import { DoneNotes, Held, heldPollMs } from '@/routes/run/details'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { roomMessage, run } from '@/test/fixtures'
import type { RoomMessage } from '@/lib/types'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

const record = toRecord(run())

function seed(messages: RoomMessage[]) {
  useStore.setState({ roomMessages: { [record.id]: messages } })
}

describe('done history', () => {
  it('sorts by when a note was completed, newest first, not when it was posted', () => {
    seed([
      roomMessage({
        id: 'old-note', kind: 'comment', resolution: 'done', body: 'old note, just completed',
        created_at: '2026-08-14T08:00:00Z', resolved_at: '2026-08-14T12:00:00Z',
      }),
      roomMessage({
        id: 'new-note', kind: 'comment', resolution: 'done', body: 'new note, completed earlier',
        created_at: '2026-08-14T11:00:00Z', resolved_at: '2026-08-14T10:00:00Z',
      }),
    ])
    render(<DoneNotes run={record} inset={false} />)
    const bodies = screen.getAllByText(/completed/)
    expect(bodies.map((el) => el.textContent)).toEqual(['old note, just completed', 'new note, completed earlier'])
  })
})

describe('what held the session back', () => {
  const busy = "This session's VM waited for CPU in 38% of the last minute: the machine is busy."
  const frozen = "This session's VM has been frozen for 12 min: the server was running out of memory. It carries on by itself once memory is free again."
  const running = toRecord(run({ status: 'running' }))

  beforeEach(() => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['*'], ws: ['events'] } })
    vi.mocked(api.runHeld).mockReset()
  })

  afterEach(() => {
    vi.useRealTimers()
    useStore.setState(useStore.getInitialState(), true)
  })

  const mount = async (record = running) => {
    const view = render(<dl><Held run={record} /></dl>)
    await act(async () => {})
    return view
  }

  it('shows the server\'s lines as it words them', async () => {
    vi.mocked(api.runHeld).mockResolvedValue({ lines: [busy, frozen] })
    await mount()
    expect(api.runHeld).toHaveBeenCalledWith(running.id, expect.any(AbortSignal))
    expect(screen.getByText('Held back')).toBeDefined()
    expect(screen.getByText(busy)).toBeDefined()
    expect(screen.getByText(frozen)).toBeDefined()
  })

  it('has no row when the server has nothing to say', async () => {
    vi.mocked(api.runHeld).mockResolvedValue({ lines: [] })
    await mount()
    expect(api.runHeld).toHaveBeenCalled()
    expect(screen.queryByText('Held back')).toBeNull()
  })

  it('does not ask a server that does not offer run.held', async () => {
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['run.get'], ws: ['events'] } })
    vi.mocked(api.runHeld).mockResolvedValue({ lines: [busy] })
    await mount()
    expect(api.runHeld).not.toHaveBeenCalled()
    expect(screen.queryByText('Held back')).toBeNull()
  })

  it('does not ask for a finished session', async () => {
    vi.mocked(api.runHeld).mockResolvedValue({ lines: [busy] })
    await mount(toRecord(run({ status: 'completed' })))
    expect(api.runHeld).not.toHaveBeenCalled()
  })

  it('reads again every 10 s while open, and stops once closed', async () => {
    vi.mocked(api.runHeld).mockResolvedValueOnce({ lines: [] }).mockResolvedValue({ lines: [busy] })
    const view = await mount()
    expect(screen.queryByText(busy)).toBeNull()
    await act(async () => vi.advanceTimersByTime(heldPollMs))
    expect(api.runHeld).toHaveBeenCalledTimes(2)
    expect(screen.getByText(busy)).toBeDefined()
    view.unmount()
    await act(async () => vi.advanceTimersByTime(heldPollMs * 3))
    expect(api.runHeld).toHaveBeenCalledTimes(2)
  })

  it('keeps the last lines beside the error of a failed read', async () => {
    vi.mocked(api.runHeld).mockResolvedValueOnce({ lines: [busy] }).mockRejectedValue(new ApiError(503, 'run.held: connection refused', -32004))
    const view = await mount()
    await act(async () => vi.advanceTimersByTime(heldPollMs))
    expect(screen.getByText(busy)).toBeDefined()
    expect(screen.getByText('Could not refresh: run.held: connection refused')).toBeDefined()
    expect(view.container.querySelector('dt svg')).not.toBeNull()
  })

  it('names the call in an error that does not, such as a timeout', async () => {
    vi.mocked(api.runHeld).mockRejectedValue(Object.assign(new Error('signal timed out'), { name: 'TimeoutError' }))
    await mount()
    expect(screen.getByText('run.held: signal timed out')).toBeDefined()
  })

  it('still reads where AbortSignal.any is missing', async () => {
    const any = Object.getOwnPropertyDescriptor(AbortSignal, 'any')!
    Object.defineProperty(AbortSignal, 'any', { value: undefined, configurable: true })
    vi.mocked(api.runHeld).mockResolvedValue({ lines: [busy] })
    try {
      await mount()
      expect(screen.getByText(busy)).toBeDefined()
    } finally {
      Object.defineProperty(AbortSignal, 'any', any)
    }
  })

  it('takes method not found from an older server as not offered, and stops asking', async () => {
    vi.mocked(api.runHeld).mockRejectedValue(new ApiError(400, 'run.held: method not found', codeMethodNotFound))
    await mount()
    await act(async () => vi.advanceTimersByTime(heldPollMs * 3))
    expect(api.runHeld).toHaveBeenCalledTimes(1)
    expect(screen.queryByText('Held back')).toBeNull()
    expect(screen.queryByText(/method not found/)).toBeNull()
  })

  it('cancels a read still in flight when Details closes', async () => {
    let signal: AbortSignal | undefined
    vi.mocked(api.runHeld).mockImplementation((_, given) => {
      signal = given
      return new Promise(() => {})
    })
    const view = await mount()
    expect(signal?.aborted).toBe(false)
    view.unmount()
    expect(signal?.aborted).toBe(true)
  })

  it('drops what it read once the session finishes, so a reopened session never shows the old lines', async () => {
    vi.mocked(api.runHeld).mockResolvedValueOnce({ lines: [busy] })
    const view = await mount()
    expect(screen.getByText(busy)).toBeDefined()
    view.rerender(<dl><Held run={toRecord(run({ status: 'completed' }))} /></dl>)
    expect(screen.queryByText(busy)).toBeNull()
    vi.mocked(api.runHeld).mockImplementation(() => new Promise(() => {}))
    view.rerender(<dl><Held run={running} /></dl>)
    await act(async () => {})
    expect(api.runHeld).toHaveBeenCalledTimes(2)
    expect(screen.queryByText(busy)).toBeNull()
  })

  it('shows the real error when the call fails', async () => {
    vi.mocked(api.runHeld).mockRejectedValue(new ApiError(503, 'run.held: the server was not started with a scheduler', -32004))
    const view = await mount()
    expect(screen.getByText('Held back')).toBeDefined()
    expect(screen.getByText('run.held: the server was not started with a scheduler')).toBeDefined()
    expect(view.container.querySelector('dt svg')).toBeNull()
  })
})
