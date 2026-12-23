import { act, fireEvent, render, screen, within } from '@testing-library/react'
import type * as apiModule from '@/lib/api'
import { api, ApiError, codeMethodNotFound } from '@/lib/api'
import { container, contextFreshMs, contextPollMs, DoneNotes, FoldSection, Held, heldPollMs, LastInterruption, RunContext, SandboxSize, Status } from '@/routes/run/details'
import { useRecordedPullRequestReads } from '@/routes/run/session-pull-requests'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { applyEvent } from '@/store/sync'
import { alice, bob, roomMessage, run, workspace } from '@/test/fixtures'
import type { KnowledgeDelivery, KnowledgeDeliveryResult, RoomMessage, RunDisk, RunSandbox } from '@/lib/types'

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

it('folds a section to its title, count, action and what it pins, and stays folded for the next session', () => {
  useStore.setState({ detailsFolded: {} })
  const section = <FoldSection id="details-branches" title="Branch" count={3} inset={false} action={<button>Changes</button>} pinned={<p role="alert">not read</p>}>the body</FoldSection>
  const first = render(section)
  const title = () => screen.getByRole('button', { name: 'Branch 3' })
  expect(title().getAttribute('aria-expanded')).toBe('true')
  expect(screen.getByText('the body')).toBeTruthy()
  fireEvent.click(title())
  first.unmount()
  render(section)
  expect(title().getAttribute('aria-expanded')).toBe('false')
  expect(screen.queryByText('the body')).toBeNull()
  expect(within(screen.getByRole('region', { name: 'Branch' })).getByRole('heading').textContent).toBe('Branch 3')
  expect(screen.getByRole('button', { name: 'Changes' })).toBeTruthy()
  expect(screen.getByRole('alert').textContent).toBe('not read')
  fireEvent.click(title())
  expect(screen.getByText('the body')).toBeTruthy()
  expect(useStore.getState().detailsFolded).toEqual({})
})

it('scrolls a section a press opens into view, and not one a jump, the device or another tile opens', () => {
  useStore.setState({ detailsFolded: { 'details-branches': true } })
  const scroll = vi.mocked(Element.prototype.scrollIntoView)
  scroll.mockClear()
  const seen: (string | null)[] = []
  scroll.mockImplementation(function (this: Element) { seen.push(this.textContent) })
  const section = <FoldSection id="details-branches" title="Branch" inset={false}>the body</FoldSection>
  render(<>{section}{section}</>)
  const press = () => fireEvent.click(screen.getAllByRole('button', { name: 'Branch' })[1]!)
  act(() => useStore.getState().setDetailsFolded('details-branches', false))
  press()
  expect(scroll).not.toHaveBeenCalled()
  press()
  expect(scroll.mock.calls).toEqual([[{ block: 'nearest' }]])
  expect(scroll.mock.contexts).toEqual([screen.getAllByRole('region', { name: 'Branch' })[1]])
  expect(seen[0]).toContain('the body')
  scroll.mockReset()
})

it('shows private evidence on opening a listed session and replaces it when a recovered agent has no new status', async () => {
  const at = '2026-08-14T11:00:00Z'
  const last = { at, reason: 'Kernel panic', evidence: '<panic> not syncing', console_until: '2099-08-21T11:00:00Z' }
  const next = { at: '2026-08-15T11:00:00Z', reason: 'Agent killed by signal 9', evidence: 'Killed process 32 (agent)' }
  useStore.setState({ workspaces: { [workspace.id]: workspace }, runs: { [record.id]: record } })
  vi.mocked(api.runWithPullRequests)
    .mockResolvedValueOnce({ run: { ...record, last_interruption: last } })
    .mockResolvedValueOnce({ run: { ...record, last_interruption: next } })
  function Details() {
    useRecordedPullRequestReads(record)
    return <LastInterruption run={record} inset />
  }
  render(<Details />)
  expect(await screen.findByText(last.evidence)).toBeTruthy()
  expect(screen.getByText(/logs run_1 --console/)).toBeTruthy()
  await act(async () => {
    await applyEvent(useStore, {
      id: 'ev_signal', seq: useStore.getState().lastSeq + 1, time: next.at, workspace_id: workspace.id, run_id: record.id,
      actor_id: '', type: 'workspace.timeline', payload: { kind: 'note', message: `Session interrupted: ${next.reason}` },
    })
  })
  expect(await screen.findByText(next.reason)).toBeTruthy()
  expect(screen.getByText(next.evidence)).toBeTruthy()
  expect(screen.queryByText(last.evidence)).toBeNull()
  expect(screen.queryByText(/--console/)).toBeNull()
})

it('names the wait for open subsessions once in the Status row, as the header does', () => {
  const lead = toRecord(run({ status: 'needs-attention', state: 'finished', reason: 'agent reported success', review: 'ready', open_subsessions: 2 }))
  const { container: row } = render(<Status run={lead} />)
  expect(row.textContent).toBe('Waiting for 2 subsessions')
})

it('says Working in the Status row without the command the agent runs', () => {
  const working = { ...toRecord(run({ status: 'running', state: 'working' })), toolActivity: { verb: 'Running', target: 'cd /srv/app && git checkout --theirs web', at: '2026-08-14T10:19:00Z' } }
  const { container: row } = render(<Status run={working} />)
  expect(row.textContent).toBe('Working')
})

describe('the Sandbox row', () => {
  it('names an open session whose sandbox is starting, did not start or is gone, and not as running', () => {
    const open = (sandbox: RunSandbox) => container(toRecord(run({ status: 'needs-attention', sandbox })))
    expect(open({ state: 'starting', step: 'Checking out the branch' })).toBe('Starting')
    expect(open({ state: 'none', error: 'setup script exited with code 1' })).toBe('Did not start')
    expect(open({ state: 'none' })).toBe('None')
    expect(open({ state: 'none', released_at: '2026-08-14T10:30:00Z' })).toBe('None')
    expect(open({ state: 'awake' })).toBe('Running')
    expect(container(toRecord(run({ status: 'abandoned', sandbox: { state: 'none' } })))).toBe('Removed')
  })

  it('names a sandbox its end is removing, open, asleep or ended, and an ended one as removed whatever its reason says', () => {
    expect(container(toRecord(run({ status: 'needs-attention', asleep_since: '2026-08-14T10:00:00Z', sandbox: { state: 'ending', step: 'Saving work' } })))).toBe('Closing')
    expect(container(toRecord(run({ status: 'completed', sandbox: { state: 'ending', step: 'Removing the sandbox' } })))).toBe('Closing')
    expect(container(toRecord(run({ status: 'needs-attention', asleep_since: '2026-08-14T10:00:00Z', sandbox: { state: 'releasing', step: 'Saving work' } })))).toBe('Freeing')
    const releasing = toRecord(run({ status: 'needs-attention', sandbox: { state: 'releasing', step: 'Saving work' } }))
    expect(container(releasing, { parked: [], incomplete: {} })).toBe('Checkout not parked yet')
    expect(container(releasing, { parked: [] })).toBe('Freeing')
    expect(container(toRecord(run({ status: 'abandoned', reason: 'closed; retained container', asleep_saved: true })))).toBe('Removed')
  })
})

describe('the Sandbox size row', () => {
  const gib = 1024 ** 3
  const measured = { measured_at: new Date(Date.now() - 60_000).toISOString(), parts: { root: 2 * gib, data: 9 * gib, cache: 4 * gib, memory: gib, checkouts: gib / 2 } }
  const row = (disk: RunDisk) => render(<dl><SandboxSize disk={disk} /></dl>).container.querySelector('dd')!
  const size = (disk: RunDisk) => row(disk).textContent
  const lines = (disk: RunDisk) => [...row(disk).children].map((line) => line.textContent)

  it('gives the size against its limit to a tenth, then each counted part on its own line largest first, then the parts that do not count, then when it was measured', () => {
    expect(lines({ ...measured, bytes: 16 * gib, limit_bytes: 32 * gib }))
      .toEqual(['16.0 GB of its 32.0 GB limit', 'data disk with /tmp 9.0 GB', 'build cache 4.0 GB', 'root disk 2.0 GB', 'checkouts 0.5 GB', 'saved memory 1.0 GB not counted', 'measured 1 minute ago'])
    expect([...row({ ...measured, bytes: 16 * gib }).querySelectorAll('.whitespace-nowrap')].map((size) => size.textContent)).toEqual(['9.0 GB', '4.0 GB', '2.0 GB', '0.5 GB', 'saved memory 1.0 GB'])
    expect(row({ ...measured, bytes: 16 * gib }).querySelector('.text-muted')?.textContent).toBe('not counted')
    expect(size({ ...measured, bytes: 16 * gib })).not.toContain('limit')
  })

  it('draws the size in the needs-you colour with a warning icon from 80 percent of the limit, and in the failed colour with an alert icon at its bound', () => {
    const headline = (bytes: number, bound?: number) => row({ ...measured, bytes, limit_bytes: 32 * gib, bound_bytes: bound }).firstElementChild!
    expect(headline(25.6 * gib).className).toContain('text-state-warning')
    expect(headline(25.6 * gib).querySelector('svg')).not.toBeNull()
    expect(headline(25.5 * gib).className).not.toContain('text-state-warning')
    expect(headline(25.5 * gib).querySelector('svg')).toBeNull()
    expect(headline(32 * gib, 32 * gib).className).toContain('text-state-failed')
    expect(headline(32 * gib, 32 * gib).className).not.toContain('text-state-warning')
    expect(headline(32 * gib).className).toContain('text-state-warning')
  })

  it('says at its bound, right under the size, that writes fail and the session keeps running, short of it that they will, and with an allowance that it may keep its size', () => {
    const full = 'Writes fail with "No space left on device" until files are deleted. The session keeps running.'
    const ahead = 'At the limit, writes fail until files are deleted.'
    const allowed = 'Started over its limit and may keep that size: writes fail once it grows.'
    const limits = { limit_bytes: 32 * gib, bound_bytes: 32 * gib }
    expect(lines({ ...measured, ...limits, bytes: 32 * gib })[1]).toBe(full)
    expect(row({ ...measured, ...limits, bytes: 32 * gib }).children[1].className).not.toContain('text-muted')
    expect(row({ ...measured, ...limits, bytes: 32 * gib }).querySelector('.whitespace-nowrap')?.textContent).toBe('"No space left on device"')
    expect(lines({ ...measured, ...limits, bytes: 31.9 * gib })[1]).toBe(ahead)
    expect(row({ ...measured, ...limits, bytes: 31.9 * gib }).children[1].className).toContain('text-muted')
    expect(size({ ...measured, ...limits, bytes: 25.5 * gib })).not.toContain(ahead)
    const allowance = { limit_bytes: 32 * gib, allowance_bytes: 34.6 * gib, bound_bytes: 34.6 * gib + 64 * 1024 ** 2 }
    expect(lines({ ...measured, ...allowance, bytes: 34.6 * gib })[1]).toBe(allowed)
    expect(lines({ ...measured, ...allowance, bytes: allowance.bound_bytes })[1]).toBe(full)
    expect(size({ ...measured, ...allowance, bytes: allowance.bound_bytes })).not.toContain(allowed)
    // Where writes do not fail, a container's or an older guest's, nothing says they do.
    expect(size({ ...measured, limit_bytes: 32 * gib, bytes: 40 * gib })).not.toContain('writes fail')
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
  const now = () => new Date().toISOString()
  const running = toRecord(run({ status: 'running', created_at: now(), started_at: now() }))
  const packText = '<cloudfield-context>the pack</cloudfield-context>'
  const delivery = (over: Partial<KnowledgeDelivery> = {}): KnowledgeDelivery => ({
    seq: 2,
    event: 'launch',
    channel: 'system prompt',
    file_state: 'written',
    state: 'given',
    created_at: '2026-08-14T10:02:00Z',
    lines: [
      { id: 'kn-rule1', version: 3, block: 'authority', shown: 'full', why: 'always on for this workspace', kind: 'rule',
        title: 'Run make lint before every push.', approved_by: 'Alice', author: 'Bob', author_session: 'run-x', harness: 'claude', model: 'claude-opus-4-5' },
      { id: 'kn-rule2', version: 1, block: 'authority', shown: 'indexed', why: 'always on for this workspace', kind: 'rule',
        title: 'Keep pull requests under 400 lines.', held_back: 'id only', approved_by: 'Alice' },
      { id: 'note-pin', version: 1, block: 'reference', shown: 'title', why: 'pinned note', kind: 'knowledge', title: 'Use bun in web/.', author: 'Bob' },
    ],
    overflow: 1,
    ...over,
  })
  const outcome = () => {
    const row = screen.getByText('Given', { selector: 'dt' }).nextElementSibling!
    return `${row.querySelector('[data-slot="status-mark"]')?.getAttribute('data-tone')} ${row.textContent}`
  }
  const deferred = <T,>() => {
    let resolve!: (v: T) => void
    const promise = new Promise<T>((r) => { resolve = r })
    return { promise, resolve }
  }

  beforeEach(() => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    vi.mocked(api.knowledgeDelivery).mockReset()
    useStore.setState({ members: { [alice.id]: alice, [bob.id]: bob } })
  })

  afterEach(() => {
    vi.useRealTimers()
    useStore.setState(useStore.getInitialState(), true)
  })

  const mount = async (record = running) => {
    const view = render(<RunContext run={record} inset={false} />)
    await act(async () => {})
    return view
  }

  it('shows nothing while the workspace\'s knowledge switch is off', async () => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: false })
    const view = await mount()
    expect(api.knowledgeDelivery).toHaveBeenCalledWith(running.id, false)
    expect(view.container.textContent).toBe('')
  })

  it('shows nothing where the server or gateway does not serve the method', async () => {
    vi.mocked(api.knowledgeDelivery).mockRejectedValue(new ApiError(404, 'method not found: knowledge.delivery', codeMethodNotFound))
    const view = await mount()
    expect(view.container.textContent).toBe('')
  })

  it('says plainly that no pack is recorded, without claiming the session got the brief', async () => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true })
    const view = await mount(toRecord(run({ status: 'provisioning' })))
    expect(screen.getByText('No context pack yet: the session is still starting.')).toBeDefined()
    view.rerender(<RunContext run={toRecord(run({ status: 'running' }))} inset={false} />)
    await act(async () => {})
    expect(screen.getByText('No context pack is recorded for this session.')).toBeDefined()
    expect(screen.queryByText(/^This session got the team memory brief/)).toBeNull()
    expect(screen.getByText(/get the team memory brief, a short list of pinned notes, instead/)).toBeDefined()
  })

  it('shows an Enhanced pack recorded after the session started running, without reopening Details', async () => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValueOnce({ switched_on: true }).mockResolvedValue({ switched_on: true, delivery: delivery() })
    await mount()
    expect(screen.getByText('No context pack is recorded for this session.')).toBeDefined()
    await act(async () => vi.advanceTimersByTime(contextPollMs))
    expect(screen.getByText(/^v2 \/ built at launch,/)).toBeDefined()
    expect(outcome()).toBe('done given')
    await act(async () => vi.advanceTimersByTime(contextPollMs * 3))
    expect(api.knowledgeDelivery).toHaveBeenCalledTimes(2)
  })

  it('keeps reading for a session that waited in the queue longer than the poll window before it started', async () => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValueOnce({ switched_on: true }).mockResolvedValue({ switched_on: true, delivery: delivery() })
    await mount(toRecord(run({ status: 'running', created_at: new Date(Date.now() - 2 * contextFreshMs).toISOString(), started_at: now() })))
    await act(async () => vi.advanceTimersByTime(contextPollMs))
    expect(screen.getByText(/^v2 \/ built at launch,/)).toBeDefined()
    expect(outcome()).toBe('done given')
  })

  it('stops reading again once the session is past its first minutes', async () => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true })
    const long = new Date(Date.now() - contextFreshMs - 1000).toISOString()
    await mount(toRecord(run({ status: 'running', created_at: long, started_at: long })))
    await act(async () => vi.advanceTimersByTime(contextPollMs * 3))
    expect(api.knowledgeDelivery).toHaveBeenCalledTimes(1)
  })

  it('lists each item by block with why, version and where it came from, and what was not given in full', async () => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery({ unreadable: 2 }) })
    await mount()
    expect(screen.getByRole('region', { name: 'Context' })).toBeDefined()
    expect(screen.getByText('Version', { selector: 'dt' }).nextElementSibling!.textContent).toMatch(/^v2 \/ built at launch, .* agoGoes up when the pack's contents change\.$/)
    expect(outcome()).toBe('done given')
    expect(screen.getByText('system prompt')).toBeDefined()
    expect(screen.getByText(/^1 authority item did not fit/).textContent).toBe('1 authority item did not fit the pack\'s size limit. The pack named only its id: kn-rule2.')
    expect(screen.getAllByRole('heading', { level: 3 }).map((h) => h.textContent)).toEqual(['Authority 1', 'Reference 1', 'Not given in full 1'])
    expect(screen.getByText('v3 / always on for this workspace / approved by Alice / from session run-x (claude, claude-opus-4-5)')).toBeDefined()
    expect(screen.getByText('v1 / pinned note / written by Bob')).toBeDefined()
    expect(screen.getByText('id only', { exact: false }).textContent).toBe('kn-rule2 / id only')
    expect(screen.getByText('2 lines you cannot read: removed since, or from a workspace you cannot reach.')).toBeDefined()
  })

  it('says only what the server counted as never named, not what the reader cannot see', async () => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery({ overflow: 2, unreadable: 1 }) })
    await mount()
    expect(screen.queryByText(/only counted/)).toBeNull()
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery({ overflow: 3, counted_only: 2 }) })
    await act(async () => useStore.getState().noteMemoryChange(running.workspace_id))
    expect(screen.getByText(/^3 authority items did not fit/).textContent).toMatch(/kn-rule2\. 2 were only counted\.$/)
  })

  it('says the pack is empty only when no line was left unread', async () => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery({ lines: [], overflow: 0, unreadable: 1 }) })
    await mount()
    expect(screen.queryByText('The pack names nothing you can read.')).toBeNull()
    expect(screen.getByText(/^1 line you cannot read/)).toBeDefined()
  })

  it('reads the pack text from the server on request, with a Copy button', async () => {
    vi.mocked(api.knowledgeDelivery).mockImplementation(async (_, text) => ({ switched_on: true, delivery: delivery(text ? { text: packText } : {}) }))
    await mount()
    expect(screen.queryByText(packText)).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Show the pack text' }))
    await act(async () => {})
    expect(api.knowledgeDelivery).toHaveBeenLastCalledWith(running.id, true)
    expect(screen.getByText(packText)).toBeDefined()
    expect(screen.getByRole('button', { name: 'Copy the pack text' })).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Hide the pack text' }))
    expect(screen.queryByText(packText)).toBeNull()
  })

  it('never reveals text cached before a purge, and reads again on a team memory change', async () => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery() })
    await mount()
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery({ purged: true, lines: [], unreadable: 3 }) })
    fireEvent.click(screen.getByRole('button', { name: 'Show the pack text' }))
    await act(async () => {})
    expect(screen.queryByText(packText)).toBeNull()
    expect(screen.getByText('The pack\'s text was deleted when a note or rule it held was removed.')).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Show the pack text' })).toBeNull()

    vi.mocked(api.knowledgeDelivery).mockClear()
    await act(async () => useStore.getState().noteMemoryChange(running.workspace_id))
    expect(api.knowledgeDelivery).toHaveBeenCalledWith(running.id, false)
  })

  it('drops a text reply that lands after a purge was read', async () => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery() })
    await mount()
    const late = deferred<KnowledgeDeliveryResult>()
    vi.mocked(api.knowledgeDelivery).mockReturnValueOnce(late.promise)
    fireEvent.click(screen.getByRole('button', { name: 'Show the pack text' }))
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery({ purged: true }) })
    await act(async () => useStore.getState().noteMemoryChange(running.workspace_id))
    expect(screen.getByText('The pack\'s text was deleted when a note or rule it held was removed.')).toBeDefined()
    await act(async () => late.resolve({ switched_on: true, delivery: delivery({ text: packText }) }))
    expect(screen.queryByText(packText)).toBeNull()
    expect(screen.queryByRole('button', { name: 'Copy the pack text' })).toBeNull()
    expect(screen.getByText('The pack\'s text was deleted when a note or rule it held was removed.')).toBeDefined()
  })

  it('shows a newer pack the click found, with its own version and lines, never its text under the old ones', async () => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery() })
    await mount()
    const newer = delivery({ seq: 3, text: packText, lines: [{ id: 'kn-rule9', version: 1, block: 'authority', shown: 'full', why: 'always on for this workspace', kind: 'rule', title: 'Squash every merge.' }], overflow: 0 })
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: newer })
    fireEvent.click(screen.getByRole('button', { name: 'Show the pack text' }))
    await act(async () => {})
    expect(screen.getByText(/^v3 \/ built at launch,/)).toBeDefined()
    expect(outcome()).toBe('done given')
    expect(screen.getByText('Squash every merge.')).toBeDefined()
    expect(screen.queryByText('Run make lint before every push.')).toBeNull()
    expect(screen.getByText(packText)).toBeDefined()

    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: false })
    fireEvent.click(screen.getByRole('button', { name: 'Hide the pack text' }))
    fireEvent.click(screen.getByRole('button', { name: 'Show the pack text' }))
    await act(async () => {})
    expect(screen.queryByRole('region', { name: 'Context' })).toBeNull()
  })

  it('reads again when any session is deleted or the reader\'s access changes, applying the reply whole', async () => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery() })
    await mount()
    vi.mocked(api.knowledgeDelivery).mockClear().mockResolvedValue({ switched_on: true, delivery: delivery({ lines: [], unreadable: 1 }) })
    await act(async () => useStore.getState().noteReachChange())
    expect(api.knowledgeDelivery).toHaveBeenCalledWith(running.id, false)
    expect(screen.queryByText('Run make lint before every push.')).toBeNull()
    expect(screen.getByText(/^1 line you cannot read/)).toBeDefined()
  })

  it('keeps the open pack text and the section through an unrelated re-read', async () => {
    vi.mocked(api.knowledgeDelivery).mockImplementation(async (_, text) => ({ switched_on: true, delivery: delivery(text ? { text: packText } : {}) }))
    await mount()
    fireEvent.click(screen.getByRole('button', { name: 'Show the pack text' }))
    await act(async () => {})
    const pending = deferred<KnowledgeDeliveryResult>()
    vi.mocked(api.knowledgeDelivery).mockClear().mockReturnValueOnce(pending.promise)
    await act(async () => useStore.getState().noteReachChange())
    expect(api.knowledgeDelivery).toHaveBeenCalledWith(running.id, true)
    expect(screen.getByRole('region', { name: 'Context' })).toBeDefined()
    expect(screen.getByText(packText)).toBeDefined()
    await act(async () => pending.resolve({ switched_on: true, delivery: delivery({ text: packText }) }))
    expect(screen.getByText(packText)).toBeDefined()
  })

  it('removes the open pack text when a re-read finds the pack purged', async () => {
    vi.mocked(api.knowledgeDelivery).mockImplementation(async (_, text) => ({ switched_on: true, delivery: delivery(text ? { text: packText } : {}) }))
    await mount()
    fireEvent.click(screen.getByRole('button', { name: 'Show the pack text' }))
    await act(async () => {})
    vi.mocked(api.knowledgeDelivery).mockImplementation(async () => ({ switched_on: true, delivery: delivery({ purged: true }) }))
    await act(async () => useStore.getState().noteMemoryChange(running.workspace_id))
    expect(screen.queryByText(packText)).toBeNull()
    expect(screen.getByText('The pack\'s text was deleted when a note or rule it held was removed.')).toBeDefined()
  })

  it('does not read again on a title change once the pack was given', async () => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery() })
    const view = await mount()
    vi.mocked(api.knowledgeDelivery).mockClear()
    view.rerender(<RunContext run={{ ...running, title: 'Working on the release notes' }} inset={false} />)
    await act(async () => {})
    expect(api.knowledgeDelivery).not.toHaveBeenCalled()
  })

  it('says a first-message pack waits for that message, and reads again when that message titles the session', async () => {
    const taskless = toRecord(run({ status: 'running', task: '', title: '', acp: true, created_at: now(), started_at: now() }))
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery({ seq: 1, channel: 'first message', state: 'first_message' }) })
    const view = await mount(taskless)
    expect(screen.getByText(/^v1 \/ built at launch,/)).toBeDefined()
    expect(outcome()).toBe('working waiting for the session\'s first message')
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery({ seq: 1, channel: 'first message', state: 'given' }) })
    view.rerender(<RunContext run={{ ...taskless, title: 'fix the build' }} inset={false} />)
    await act(async () => {})
    expect(screen.getByText(/^v1 \/ built at launch,/)).toBeDefined()
    expect(outcome()).toBe('done given')
  })

  it.each([
    ['a status change, as a pause makes', { status: 'needs-attention' as const }],
    ['a switch to Standard', { acp: false }],
  ])('reads again on %s while the pack waits for the first message, and says why it was not given', async (_, over) => {
    const taskless = toRecord(run({ status: 'running', task: '', title: '', acp: true, created_at: now(), started_at: now() }))
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery({ seq: 1, channel: 'first message', state: 'first_message' }) })
    const view = await mount(taskless)
    const reason = 'the session paused before its first message'
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery({ seq: 1, channel: 'first message', state: 'not_given', state_reason: reason }) })
    view.rerender(<RunContext run={{ ...taskless, ...over }} inset={false} />)
    await act(async () => {})
    expect(screen.getByText(/^v1 \/ built at launch,/)).toBeDefined()
    expect(outcome()).toBe(`neutral not given: ${reason}`)
  })

  it('says an open that reached no agent sent it nothing', async () => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery({ event: 'open', state: 'not_reached' }) })
    await mount()
    expect(screen.getByText(/^v2 \/ built when the session reopened,/)).toBeDefined()
    expect(outcome()).toBe('neutral not given: this open sent the running agent nothing')
  })

  it('says an open\'s pack was given in the system prompt of the conversation it opened', async () => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery({ event: 'open' }) })
    await mount()
    expect(screen.getByText(/^v2 \/ built when the session reopened,/)).toBeDefined()
    expect(outcome()).toBe('done given')
  })

  it('reads again when an open records its pack, replacing the shown launch and its open text whole', async () => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: { ...delivery(), text: '<cloudfield-context>the launch pack</cloudfield-context>' } })
    await mount()
    fireEvent.click(screen.getByRole('button', { name: 'Show the pack text' }))
    await act(async () => {})
    expect(screen.getByText('<cloudfield-context>the launch pack</cloudfield-context>')).toBeDefined()
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: { ...delivery({ seq: 3, event: 'open' }), text: '<cloudfield-context>the open pack</cloudfield-context>' } })
    await act(async () => useStore.getState().noteKnowledgeChange(running.workspace_id))
    expect(screen.getByText(/^v3 \/ built when the session reopened,/)).toBeDefined()
    expect(outcome()).toBe('done given')
    expect(screen.getByText('<cloudfield-context>the open pack</cloudfield-context>')).toBeDefined()
    expect(screen.queryByText(/the launch pack/)).toBeNull()
  })

  it('reads again when the workspace\'s knowledge switch changes, and hides the section once it is off', async () => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery() })
    const view = await mount()
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: false })
    await act(async () => useStore.getState().noteKnowledgeChange(running.workspace_id))
    expect(view.container.textContent).toBe('')
  })

  it('says given only once the route carried the pack', async () => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery({ file_state: 'pending', state: 'not_written' }) })
    await mount()
    expect(screen.getByText(/^v2 \/ built at launch,/)).toBeDefined()
    expect(outcome()).toBe('working not yet given: the agent is still starting')
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('shows a pack whose write failed as failed in its Given row, with the recorded error', async () => {
    const writeErr = 'write the session\'s instructions: no space left on device'
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery({ file_state: 'failed', state: 'failed', file_error: writeErr }) })
    await mount()
    expect(screen.getByText(/^v2 \/ built at launch,/)).toBeDefined()
    expect(outcome()).toBe(`failed not given: ${writeErr}`)
    expect(screen.getByRole('alert').textContent).toBe(`not given: ${writeErr}`)
  })

  it.each([
    ['made_for_another', 'The session changed hands, so only the member this pack was made for can read its text. Workspace admins can too when it holds no member\'s own rules, pins or decisions.'],
    ['handed_off', 'The session changed hands, so only workspace admins can read this pack\'s text, when it holds no member\'s own rules, pins or decisions.'],
    ['not_owner', 'Only the session\'s owner can read this pack\'s text. Workspace admins can too when it holds no member\'s own rules, pins or decisions.'],
    ['unreadable', 'The text is withheld because it names something you cannot read.'],
  ])('says why the text is withheld: %s', async (reason, words) => {
    vi.mocked(api.knowledgeDelivery).mockResolvedValue({ switched_on: true, delivery: delivery({ text_withheld: reason }) })
    await mount()
    expect(screen.getByText(words)).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Show the pack text' })).toBeNull()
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
    expect(screen.getByText(/^v2 \/ built at launch,/)).toBeDefined()
    expect(outcome()).toBe('done given')
  })

  it('keeps a failed read in sight while folded, with its Retry, and a failed read of the open text', async () => {
    useStore.setState({ detailsFolded: { 'details-context': true } })
    vi.mocked(api.knowledgeDelivery).mockRejectedValueOnce(new ApiError(503, 'database is locked', -32603))
      .mockResolvedValue({ switched_on: true, delivery: delivery({ text: packText }) })
    await mount()
    expect(screen.getByRole('alert').textContent).toContain('database is locked')
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await act(async () => {})
    expect(screen.queryByRole('alert')).toBeNull()
    expect(screen.queryByText('Given')).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: 'Context' }))
    fireEvent.click(screen.getByRole('button', { name: 'Show the pack text' }))
    await act(async () => {})
    expect(screen.getByText(packText)).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Context' }))
    vi.mocked(api.knowledgeDelivery).mockRejectedValue(new ApiError(503, 'disk I/O error', -32603))
    await act(async () => useStore.getState().noteReachChange())
    expect(screen.getByRole('alert').textContent).toBe('disk I/O error')
  })
})
