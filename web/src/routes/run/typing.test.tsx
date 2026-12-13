import { act, fireEvent, render, screen } from '@testing-library/react'
import { api } from '@/lib/api'
import { TypingIndicator, useTypingSignal, useWakeOnTyping } from '@/routes/run/typing'
import { useStore } from '@/store'
import { applyEvent } from '@/store/sync'
import { typingThrottleMs, typingTtlMs } from '@/store/typing'
import { alice, bob, run, runRecords, serverInfo, vera } from '@/test/fixtures'

vi.mock('@/lib/api', async () => {
  const { fakeApi } = await import('@/test/fixtures')
  return { api: fakeApi(), API_BASE: '/api/v1', ApiError: Error }
})

const runID = 'run_1'

function Probe({ body }: { body: string }) {
  useTypingSignal(runID, body)
  return null
}

function seed(watching: string[] = [alice.id, bob.id]) {
  useStore.setState({
    info: { ...serverInfo, member: alice },
    members: { [alice.id]: alice, [bob.id]: bob, [vera.id]: vera },
    presence: watching.map((id) => ({ member_id: id, state: 'watching' as const, watching: [runID], last_seen: '2026-08-14T10:05:00Z' })),
    capabilities: { gateway: 'remote', methods: ['*'], ws: ['events', 'attach'] },
    typing: {},
  })
}

describe('TypingIndicator', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-08-14T10:05:00Z'))
    vi.mocked(api.presenceTyping).mockClear()
  })
  afterEach(() => vi.useRealTimers())

  it('names others who type, never the local member, and drops them after the expiry', () => {
    seed()
    render(<TypingIndicator runID={runID} />)
    expect(screen.getByRole('status').textContent).toBe('')
    act(() => {
      useStore.getState().noteTyping(runID, alice.id)
      useStore.getState().noteTyping(runID, bob.id)
    })
    expect(screen.getByRole('status').textContent).toBe('Bob is typing...')
    act(() => void vi.advanceTimersByTime(typingTtlMs + 100))
    expect(screen.getByRole('status').textContent).toBe('')
  })

  it('says several people past three typists', () => {
    seed()
    render(<TypingIndicator runID={runID} />)
    act(() => {
      for (const id of ['a', 'b', 'c', 'd']) useStore.getState().noteTyping(runID, id)
    })
    expect(screen.getByRole('status').textContent).toBe('Several people are typing...')
  })

  it('keeps its live region mounted and out of the layout until someone else types', () => {
    seed()
    render(<TypingIndicator runID={runID} />)
    const region = screen.getByRole('status')
    expect(region.className).toBe('sr-only')
    act(() => useStore.getState().noteTyping(runID, alice.id))
    expect(region.className).toBe('sr-only')
    act(() => useStore.getState().noteTyping(runID, bob.id))
    expect(screen.getByRole('status')).toBe(region)
    expect(region.className).toContain('h-4')
  })

  it('shows a typing event from the stream and clears it on the typist’s stop event', async () => {
    seed()
    render(<TypingIndicator runID={runID} />)
    const event = (payload: unknown) => ({ id: 'x', seq: 0, time: '', workspace_id: 'wsp_1', run_id: runID, actor_id: bob.id, type: 'run.typing', payload })
    await act(async () => void (await applyEvent(useStore, event({}))))
    expect(screen.getByRole('status').textContent).toBe('Bob is typing...')
    expect(useStore.getState().lastSeq).toBe(0)
    expect(useStore.getState().feed).toEqual([])
    await act(async () => void (await applyEvent(useStore, event({ stopped: true }))))
    expect(screen.getByRole('status').textContent).toBe('')
  })
})

describe('useTypingSignal', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-08-14T10:05:00Z'))
    vi.mocked(api.presenceTyping).mockClear()
  })
  afterEach(() => vi.useRealTimers())

  it('signals at most once per throttle window, then once to stop when the draft is cleared', () => {
    seed()
    const view = render(<Probe body="" />)
    view.rerender(<Probe body="h" />)
    view.rerender(<Probe body="he" />)
    expect(api.presenceTyping).toHaveBeenCalledTimes(1)
    expect(api.presenceTyping).toHaveBeenLastCalledWith(runID)
    act(() => void vi.advanceTimersByTime(typingThrottleMs))
    view.rerender(<Probe body="hel" />)
    expect(api.presenceTyping).toHaveBeenCalledTimes(2)
    view.rerender(<Probe body="" />)
    expect(api.presenceTyping).toHaveBeenLastCalledWith(runID, true)
    expect(api.presenceTyping).toHaveBeenCalledTimes(3)
  })

  it('stops on unmount after typing', () => {
    seed()
    const view = render(<Probe body="" />)
    view.rerender(<Probe body="h" />)
    view.unmount()
    expect(api.presenceTyping).toHaveBeenLastCalledWith(runID, true)
  })

  it('stays silent when nobody else watches', () => {
    seed([alice.id])
    const view = render(<Probe body="draft" />)
    view.rerender(<Probe body="draft!" />)
    view.unmount()
    expect(api.presenceTyping).not.toHaveBeenCalled()
  })

  it('keeps a restored draft silent until it changes', () => {
    seed()
    const view = render(<Probe body="draft" />)
    expect(api.presenceTyping).not.toHaveBeenCalled()
    view.rerender(<Probe body="draft!" />)
    expect(api.presenceTyping).toHaveBeenCalledTimes(1)
    expect(api.presenceTyping).toHaveBeenLastCalledWith(runID)
    view.unmount()
    expect(api.presenceTyping).toHaveBeenLastCalledWith(runID, true)
  })
})

describe('useWakeOnTyping', () => {
  const asleep = (fields: Parameters<typeof run>[0] = {}) =>
    runRecords(run({ id: runID, status: 'needs-attention', asleep_since: '2026-11-11T09:00:00Z', ...fields }))[runID]!

  function Field({ record, maySteer = true }: { record: ReturnType<typeof asleep>; maySteer?: boolean }) {
    const wake = useWakeOnTyping(record, maySteer)
    return <input aria-label="Message" onChange={(event) => wake(event.target.value)} />
  }
  const type = (value: string) => fireEvent.change(screen.getByLabelText('Message'), { target: { value } })

  beforeEach(() => void vi.mocked(api.runWake).mockClear())

  it('wakes a sleeping session once, at the first keystroke', () => {
    render(<Field record={asleep()} />)
    expect(api.runWake).not.toHaveBeenCalled()
    type('h')
    type('he')
    expect(api.runWake).toHaveBeenCalledTimes(1)
    expect(api.runWake).toHaveBeenCalledWith(runID)
  })

  it('wakes the session again on its next sleep, and not while it wakes', () => {
    const view = render(<Field record={asleep()} />)
    type('h')
    view.rerender(<Field record={asleep({ asleep_since: '2026-11-11T10:00:00Z', waking: true })} />)
    type('he')
    expect(api.runWake).toHaveBeenCalledTimes(1)
    view.rerender(<Field record={asleep({ asleep_since: '2026-11-11T10:00:00Z' })} />)
    type('hel')
    expect(api.runWake).toHaveBeenCalledTimes(2)
  })

  it('starts the sandbox of an open session with none, once per release', () => {
    const released = (at: string) => asleep({ asleep_since: undefined, sandbox: { state: 'none', released_at: at } })
    const view = render(<Field record={released('2026-11-11T09:00:00Z')} />)
    type('h')
    type('he')
    expect(api.runWake).toHaveBeenCalledTimes(1)
    expect(api.runWake).toHaveBeenCalledWith(runID)
    view.rerender(<Field record={released('2026-11-12T09:00:00Z')} />)
    type('hel')
    expect(api.runWake).toHaveBeenCalledTimes(2)
  })

  it('asks for a new sandbox once while the session\'s sandbox is being released, and none for a paused session', () => {
    const releasing = (paused: boolean) => asleep({ asleep_since: undefined, paused, sandbox: { state: 'releasing', step: 'Saving work' } })
    const view = render(<Field record={releasing(true)} />)
    type('h')
    expect(api.runWake).not.toHaveBeenCalled()
    view.rerender(<Field record={releasing(false)} />)
    type('he')
    type('hel')
    expect(api.runWake).toHaveBeenCalledTimes(1)
    expect(api.runWake).toHaveBeenCalledWith(runID)
  })

  it.each([
    ['an awake session', asleep({ asleep_since: undefined }), true],
    ['a closed session', asleep({ status: 'merged' }), true],
    ['a member who cannot steer', asleep(), false],
    ['a Standard session whose agent is not running', asleep({ mode: 'tui', conversation_error: 'the agent exited with code 0' }), true],
    ['a paused session with no sandbox', asleep({ asleep_since: undefined, paused: true, sandbox: { state: 'none', released_at: '2026-11-11T09:00:00Z' } }), true],
    ['a session whose sandbox is starting', asleep({ asleep_since: undefined, sandbox: { state: 'starting', step: 'Starting sandbox' } }), true],
    ['a sleeping session whose end is saving its work', asleep({ sandbox: { state: 'ending', step: 'Saving work' } }), true],
    ['a session whose last start failed', asleep({ asleep_since: undefined, sandbox: { state: 'none', released_at: '2026-11-11T09:00:00Z', error: 'setup script exited with status 1' } }), true],
    ['an ended session with no sandbox', asleep({ asleep_since: undefined, status: 'merged', sandbox: { state: 'none', released_at: '2026-11-11T09:00:00Z' } }), true],
    ['a session removed at its disk limit', asleep({ asleep_since: undefined, sandbox: { state: 'none', released_at: '2026-11-11T09:00:00Z', error: '33.1 GB of 32.0 GB', released_for: 'disk' } }), true],
    ['a session whose sandbox is being removed at its disk limit', asleep({ asleep_since: undefined, sandbox: { state: 'releasing', step: 'Saving work', released_for: 'disk' } }), true],
  ])('leaves %s alone', (_, record, maySteer) => {
    render(<Field record={record} maySteer={maySteer} />)
    type('h')
    expect(api.runWake).not.toHaveBeenCalled()
  })
})
