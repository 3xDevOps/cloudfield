import { act, fireEvent, render, screen, within } from '@testing-library/react'
import type * as apiModule from '@/lib/api'
import { api, ApiError, codeMethodNotFound } from '@/lib/api'
import { DoneNotes, Held, heldPollMs, RunContext } from '@/routes/run/details'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { alice, bob, roomMessage, run } from '@/test/fixtures'
import type { KnowledgeDelivery, RoomMessage } from '@/lib/types'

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

describe('what the session was given', () => {
  const running = toRecord(run({ status: 'running' }))
  const delivery = (over: Partial<KnowledgeDelivery> = {}): KnowledgeDelivery => ({
    seq: 2,
    event: 'launch',
    channel: 'system prompt',
    given_to: alice.id,
    created_at: '2026-08-14T10:02:00Z',
    text: '<cloudfield-context>the pack</cloudfield-context>',
    lines: [
      { id: 'kn-rule1', version: 3, block: 'authority', shown: 'full', why: 'always on for this workspace', kind: 'rule',
        title: 'Run make lint before every push.', approved_by: 'Alice', author: 'Bob', author_session: 'run-x', harness: 'claude' },
      { id: 'kn-rule2', version: 1, block: 'authority', shown: 'indexed', why: 'always on for this workspace', kind: 'rule',
        title: 'Keep pull requests under 400 lines.', held_back: 'over budget: named by id', approved_by: 'Alice' },
      { id: 'note-pin', version: 1, block: 'reference', shown: 'title', why: 'pinned note', kind: 'knowledge', title: 'Use bun in web/.', author: 'Bob' },
    ],
    overflow: 1,
    ...over,
  })

  beforeEach(() => {
    vi.mocked(api.knowledgeDelivery).mockReset()
    useStore.setState({ members: { [alice.id]: alice, [bob.id]: bob } })
  })

  afterEach(() => useStore.setState(useStore.getInitialState(), true))

  const mount = async (record = running) => {
    const view = render(<RunContext run={record} inset={false} />)
    await act(async () => {})
    return view
  }

  it('shows nothing while the workspace\'s knowledge switch is off', async () => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: false })
    const view = await mount()
    expect(api.knowledgeDelivery).toHaveBeenCalledWith(running.id)
    expect(view.container.textContent).toBe('')
  })

  it('shows nothing where the server or gateway does not serve the method', async () => {
    vi.mocked(api.knowledgeDelivery).mockRejectedValue(new ApiError(404, 'method not found: knowledge.delivery', codeMethodNotFound))
    const view = await mount()
    expect(view.container.textContent).toBe('')
  })

  it('says a starting session has no pack yet, and a running one without a pack got the old brief', async () => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true })
    const view = await mount(toRecord(run({ status: 'provisioning' })))
    expect(screen.getByText('No context pack yet: the session is still starting.')).toBeDefined()
    view.rerender(<RunContext run={running} inset={false} />)
    await act(async () => {})
    expect(api.knowledgeDelivery).toHaveBeenCalledTimes(2)
    expect(screen.getByText(/^This session got the team memory brief, not a context pack\./)).toBeDefined()
  })

  it('lists each item by block with why and where it came from, and what was held back', async () => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery({ unreadable: 2 }) })
    await mount()
    expect(screen.getByRole('region', { name: 'Context' })).toBeDefined()
    expect(screen.getByText(/^v2 · given at launch/)).toBeDefined()
    expect(screen.getByText('system prompt')).toBeDefined()
    expect(screen.getByText('1 authority item over budget: named by id or counted, not given in full.')).toBeDefined()
    expect(screen.getAllByRole('heading', { level: 3 }).map((h) => h.textContent)).toEqual(['Authority', 'Reference', 'Held back'])
    expect(screen.getByText('always on for this workspace · approved by Alice · from session run-x (claude)')).toBeDefined()
    expect(screen.getByText('pinned note · written by Bob')).toBeDefined()
    expect(screen.getByText('over budget: named by id')).toBeDefined()
    expect(screen.getByText('2 lines you cannot read: removed since, or outside the workspaces you reach.')).toBeDefined()
    expect(screen.queryByText('Given to')).toBeNull()
  })

  it('shows the pack text on request', async () => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery() })
    await mount()
    expect(screen.queryByText('<cloudfield-context>the pack</cloudfield-context>')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Show the pack text' }))
    expect(screen.getByText('<cloudfield-context>the pack</cloudfield-context>')).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Hide the pack text' }))
    expect(screen.queryByText('<cloudfield-context>the pack</cloudfield-context>')).toBeNull()
  })

  it('names who a handed-off session\'s pack was given to, and who may read its text', async () => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery({ text: undefined, text_withheld: true }) })
    await mount(toRecord(run({ status: 'running', member_id: bob.id })))
    expect(screen.getByText('Given to')).toBeDefined()
    expect(screen.getByText('before the handoff')).toBeDefined()
    const readers = screen.getByText(/The pack's text is shown to/)
    expect(within(readers).getByText('Alice')).toBeDefined()
    expect(readers.textContent).toMatch(/ and workspace admins\.$/)
    expect(screen.queryByRole('button', { name: 'Show the pack text' })).toBeNull()
  })

  it('says a purge deleted the text', async () => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery({ text: undefined, purged: true }) })
    await mount()
    expect(screen.getByText('The pack\'s text was deleted when a note or rule it held was removed.')).toBeDefined()
  })

  it('shows the real error, and reads again on Retry', async () => {
    vi.mocked(api.knowledgeDelivery)
      .mockRejectedValueOnce(new ApiError(503, 'knowledge.delivery: store: read context delivery 4: database is locked', -32603))
      .mockResolvedValue({ switched_on: true, delivery: delivery() })
    await mount()
    expect(screen.getByRole('alert').textContent).toContain('knowledge.delivery: store: read context delivery 4: database is locked')
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await act(async () => {})
    expect(screen.queryByRole('alert')).toBeNull()
    expect(screen.getByText(/^v2 · given at launch/)).toBeDefined()
  })
})
