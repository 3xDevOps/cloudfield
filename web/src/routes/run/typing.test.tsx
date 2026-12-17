import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { api } from '@/lib/api'
import { TypingIndicator, useWakeOnTyping } from '@/routes/run/typing'
import { useStore } from '@/store'
import { applyEvent } from '@/store/sync'
import { typingActiveMs, typingTtlMs } from '@/store/typing'
import { alice, bob, run, runRecords, serverInfo, vera } from '@/test/fixtures'

vi.mock('@/lib/api', async () => {
  const { fakeApi } = await import('@/test/fixtures')
  return { api: fakeApi(), API_BASE: '/api/v1', ApiError: Error }
})

const runID = 'run_1'

function seed() {
  useStore.setState({
    info: { ...serverInfo, member: alice },
    members: { [alice.id]: alice, [bob.id]: bob, [vera.id]: vera },
    capabilities: { gateway: 'remote', methods: ['*'], ws: ['events', 'attach'] },
    typing: {},
  })
}

describe('TypingIndicator', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-08-14T10:05:00Z'))
    seed()
  })
  afterEach(() => vi.useRealTimers())

  const draft = (id: string, text: string) => act(() => useStore.getState().noteTyping(runID, id, Date.now(), text))

  it('announces names, not edits, and keeps a resting draft in place until it lapses', () => {
    render(<TypingIndicator runID={runID} />)
    const status = screen.getByRole('status')
    draft(alice.id, 'my own draft')
    expect(screen.queryByText('my own draft')).toBeNull()
    draft(bob.id, 'next prompt')
    expect(status.textContent).toBe('Bob is typing')
    const preview = screen.getByRole('button', { name: 'Bob’s draft' })
    expect(preview.textContent).toBe('next prompt')
    act(() => void vi.advanceTimersByTime(typingActiveMs + 10))
    expect(status.textContent).toBe('')
    expect(screen.getByText('next prompt')).toBeDefined()
    fireEvent.click(preview)
    draft(bob.id, 'next prompt, revised')
    expect(preview.getAttribute('aria-expanded')).toBe('true')
    expect(within(preview).getByText('next prompt, revised')).toBeDefined()
    fireEvent.click(preview)
    expect(preview.getAttribute('aria-expanded')).toBe('false')
    act(() => void vi.advanceTimersByTime(typingTtlMs + 10))
    expect(screen.queryByText('next prompt, revised')).toBeNull()
  })

  it('keeps three stable positions, updates the open overflow and lets me hide and restore a draft', () => {
    render(<TypingIndicator runID={runID} />)
    for (const id of [bob.id, vera.id, 'Dan', 'Erin', 'Finn']) {
      draft(id, `Draft from ${id}`)
      act(() => void vi.advanceTimersByTime(5))
    }
    expect(screen.getByRole('button', { name: 'Dan’s draft' })).toBeDefined()
    expect(screen.queryByText('Draft from Erin')).toBeNull()
    expect(screen.getByRole('button', { name: '2 more drafts' })).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Hide Bob’s draft' }))
    draft(bob.id, 'edited while hidden')
    expect(screen.queryByText('edited while hidden')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: '3 more drafts' }))
    const overflow = within(screen.getByRole('dialog', { name: 'More drafts' }))
    expect(overflow.getByText('edited while hidden')).toBeDefined()
    draft('Erin', 'a new line from Erin')
    expect(overflow.getByText('a new line from Erin')).toBeDefined()
    fireEvent.click(overflow.getByRole('button', { name: 'Show Bob’s draft in chat' }))
    expect(overflow.queryByText('edited while hidden')).toBeNull()
    expect(screen.getByText('edited while hidden')).toBeDefined()
    act(() => useStore.getState().clearTyping(runID, vera.id))
    expect(overflow.queryByText('a new line from Erin')).toBeNull()
    expect(screen.getByText('a new line from Erin')).toBeDefined()
    fireEvent.click(overflow.getByRole('button', { name: 'Show Finn’s draft in chat' }))
    expect(overflow.queryByText('Draft from Finn')).toBeNull()
    expect(screen.getByText('Draft from Finn')).toBeDefined()
    expect(overflow.getByText('a new line from Erin')).toBeDefined()
  })

  it('keeps a name-only signal from an older client out of the feed and clears it on stop', async () => {
    render(<TypingIndicator runID={runID} />)
    const event = (payload: unknown) => ({ id: 'x', seq: 0, time: '', workspace_id: 'wsp_1', run_id: runID, actor_id: bob.id, type: 'run.typing', payload })
    await act(async () => void (await applyEvent(useStore, event({}))))
    expect(screen.getByText('Bob is typing…')).toBeDefined()
    expect(useStore.getState().lastSeq).toBe(0)
    expect(useStore.getState().feed).toEqual([])
    await act(async () => void (await applyEvent(useStore, event({ stopped: true }))))
    expect(screen.queryByText('Bob is typing…')).toBeNull()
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
