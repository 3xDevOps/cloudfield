import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type * as apiModule from '@/lib/api'
import { api, ApiError } from '@/lib/api'
import { clockTime } from '@/lib/format'
import type { SessionHistory } from '@/lib/session-types'
import type { RoomPostResult, Run } from '@/lib/types'
import { lookupRoute } from '@/routes/registry'
import '@/routes/run'
import { saveComposerDraft } from '@/routes/run/composer-state'
import type { TakeoverState } from '@/routes/terminal/attach'
import { useStore } from '@/store'
import { agentMailVia } from '@/store/collaboration'
import { diffSnapshot } from '@/store/diff'
import { optimisticDeadlineMs } from '@/store/optimistic'
import { subscribeSession } from '@/store/session-stream'
import { applyEvent } from '@/store/sync'
import { item, resetItems, ScriptedSession, say, state, tool } from '@/test/acp-stream'
import { alice, bob, fakeApi, roomMessage, run, serverInfo, workspace } from '@/test/fixtures'
import { pickOption } from '@/test/select'
import { StubSocket } from '@/test/stub-socket'

// The server's reason for a message protection kept from the agent (store.ProtectedFailure).
const protectedReason = 'the session was protected before this message reached the agent; it takes no new messages until it is unprotected'

const eventRenders = vi.hoisted(() => new Map<string, number>())

vi.mock('@/components/ui/timeline', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/components/ui/timeline')>()
  return {
    ...actual,
    EventRow: (props: Parameters<typeof actual.EventRow>[0]) => {
      const text = typeof props.children === 'string' ? props.children : ''
      eventRenders.set(text, (eventRenders.get(text) ?? 0) + 1)
      return actual.EventRow(props)
    },
  }
})

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

function open(over: Partial<Run> = {}) {
  const View = lookupRoute('run')!
  useStore.getState().upsertRun(run({ mode: 'acp', acp: true, ...over }))
  const params = { runId: 'run_1', view: 'session' }
  useStore.setState({ route: { name: 'run', params } })
  return render(<View params={params} />)
}

async function cleanupSessionView() {
  cleanup()
  // Unmount closes the stream in a batch. Let its async scope end before
  // resetting the store, so the reset flushes and cancels its held frame/timer.
  await Promise.resolve()
  useStore.setState(useStore.getInitialState(), true)
}

function acpSocket(runID = 'run_1'): ScriptedSession {
  const socket = StubSocket.opened.filter((s) => s.url.includes(`/ws/acp/${runID}`)).at(-1)
  if (!socket) throw new Error(`no /ws/acp socket opened for ${runID}`)
  return new ScriptedSession(socket)
}

function receiveTakeover(session: ScriptedSession, phase: TakeoverState['phase'], over: Partial<TakeoverState> = {}) {
  const takeover: TakeoverState = {
    id: 'takeover-request',
    requester_member_id: bob.id,
    requester_session_id: 'other-session',
    holder_session_id: String(session.header().control_session_id),
    holder_generation: 4,
    phase,
    hold_started_at: '2026-10-08T12:00:00Z',
    hold_deadline: '2026-10-08T12:00:03Z',
    decision_deadline: '2026-10-08T12:00:10Z',
    server_now: phase === 'holding' ? '2026-10-08T12:00:00Z' : '2026-10-08T12:00:03Z',
    ...over,
  }
  session.send({ type: 'takeover', ok: true, takeover })
}

const occupiedRoom = {
  workspace_id: workspace.id, run_id: 'run_1', protected: false, watchers: [alice.id], queued_steers: 0,
  controller: { member_id: bob.id, connected: true, acquired_at: '2026-10-08T11:00:00Z' },
}

const permission = {
  id: 'req_1',
  kind: 'permission' as const,
  title: 'rm -rf build',
  tool_call_id: 'x1',
  status: 'pending' as const,
  options: [
    { id: 'always', name: 'Always Allow', kind: 'allow_always' },
    { id: 'allow', name: 'Allow', kind: 'allow_once' },
    { id: 'reject', name: 'Reject', kind: 'reject_once' },
  ],
}

/** jsdom lays nothing out; the virtualizer learns sizes only from ResizeObserver. */
class SizedObserver {
  static viewport = 4000
  constructor(private readonly callback: ResizeObserverCallback) {}
  observe(target: Element) {
    const height = (target as HTMLElement).style.overflowY ? SizedObserver.viewport : 24
    const box = [{ blockSize: height, inlineSize: 736 }]
    this.callback([{ target, contentRect: { height, width: 736 }, borderBoxSize: box, contentBoxSize: box } as unknown as ResizeObserverEntry], this as unknown as ResizeObserver)
  }
  unobserve() {}
  disconnect() {}
}

const offsetParent = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetParent')!
beforeAll(() => {
  Object.defineProperty(HTMLElement.prototype, 'offsetParent', { configurable: true, get() { return this.parentElement } })
})
afterAll(() => {
  Object.defineProperty(HTMLElement.prototype, 'offsetParent', offsetParent)
})

beforeEach(() => {
  SizedObserver.viewport = 4000
  vi.stubGlobal('ResizeObserver', SizedObserver)
  StubSocket.install()
  resetItems()
  useStore.setState({
    detailsOpen: false,
    runs: {},
    info: serverInfo,
    members: { [alice.id]: alice, [bob.id]: bob },
    workspaces: { [workspace.id]: workspace },
    roomMessages: {},
    roomStatus: {},
    acpSessions: {},
    expandedRows: {},
    capabilities: { gateway: 'remote', methods: ['*'], ws: ['events', 'attach'] },
  })
  vi.mocked(api.runInputAnswer).mockResolvedValue({})
  vi.mocked(api.runACPCancel).mockResolvedValue({})
})

afterEach(async () => {
  await cleanupSessionView()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('the Enhanced session view', () => {
  it('streams the session into rows and folds a finished turn\'s steps behind one header', async () => {
    open()
    acpSocket().open({ has_control: true, control_generation: 4 }, [
      item('turn_start', 1),
      say(1, 'user', 'Round the totals'),
      tool(1, 'r1', 'read', 'Read src/billing.js', 'completed', { locations: [{ path: '/workspace/src/billing.js' }] }),
      tool(1, 'r2', 'read', 'Read /tmp/notes.md', 'completed', { locations: [{ path: '/tmp/notes.md' }] }),
      tool(1, 'x1', 'execute', 'npm test', 'completed', { output: 'ok\n', exit_code: 0 }),
      say(1, 'assistant', 'Totals now **round** to cents.'),
      item('turn_end', 1, { stop_reason: 'end_turn' }),
    ])
    const log = await screen.findByRole('log', { name: 'Chat' })
    expect(await within(log).findByText('Round the totals')).toBeDefined()
    const copy = within(log).getByRole('button', { name: 'Copy the message' })
    expect(copy.compareDocumentPosition(copy.closest('[data-slot="message-row"]')!.querySelector('time')!)).toBe(Node.DOCUMENT_POSITION_FOLLOWING)
    expect(within(log).getByText('round').tagName).toBe('STRONG')
    const header = within(log).getByRole('button', { name: /Read 2 files and ran 1 command/ })
    expect(header.getAttribute('aria-expanded')).toBe('false')
    expect(within(log).getByText('Finished in 6s')).toBeDefined()
    expect(within(log).queryByRole('button', { name: /Ran npm test/ })).toBeNull()
    await userEvent.click(header)
    expect(within(log).queryByRole('button', { name: 'notes.md' })).toBeNull()
    await userEvent.click(within(log).getByRole('button', { name: 'billing.js' }))
    expect(useStore.getState().route.params).toMatchObject({ view: 'files', file: 'src/billing.js' })
    await userEvent.click(await within(log).findByRole('button', { name: /Ran npm test/ }))
    expect(await within(log).findByText((_, element) => element?.tagName === 'CODE' && element.textContent === '$ npm test')).toBeDefined()
    expect(within(log).getByText('Exit code 0').className).toContain('select-none')
    expect(within(log).getByRole('button', { name: 'Copy the output' })).toBeDefined()
  })

  it('puts the to-dos in the shelf over the message box once the agent reports a plan, and keeps them out of the strip under it', async () => {
    open()
    const session = acpSocket().open({}, [item('turn_start', 1), say(1, 'user', 'Round the totals')])
    await screen.findByRole('log', { name: 'Chat' })
    const shelf = document.querySelector<HTMLElement>('[data-slot="composer-shelf"]')!
    expect(within(shelf).queryByRole('region', { name: 'To-dos' })).toBeNull()
    session.items(item('plan', 1, { plan: [{ content: 'Run the tests', status: 'in_progress' }] }))
    expect(await within(shelf).findByRole('region', { name: 'To-dos' })).toBeDefined()
    const box = screen.getByRole('combobox', { name: 'Message the agent' })
    expect(box.compareDocumentPosition(shelf) & Node.DOCUMENT_POSITION_PRECEDING).toBeTruthy()
    const tray = document.querySelector<HTMLElement>('[data-slot="composer-tray"]')!
    expect(box.compareDocumentPosition(tray) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(within(tray).queryByRole('region')).toBeNull()
  })

  it('says above the message box, never in its tray, that the diff is not current', async () => {
    open()
    acpSocket().open({}, [item('turn_start', 1), say(1, 'user', 'Round the totals')])
    await screen.findByRole('log', { name: 'Chat' })
    act(() => useStore.getState().noteDiffSnapshot('run_1', diffSnapshot('2026-08-14T10:06:00Z', {
      files: [], not_current: { since: '2026-08-14T10:06:00Z', error: 'git diff: exit status 128' },
    })))
    const note = await screen.findByText(/^Diff not current since /, { selector: '[data-slot=callout] span' })
    expect(note.closest('[data-slot="composer-shelf"], [data-slot="composer-tray"]')).toBeNull()
    expect(note.compareDocumentPosition(screen.getByRole('combobox', { name: 'Message the agent' }))).toBe(Node.DOCUMENT_POSITION_FOLLOWING)
  })

  it('stands a skeleton in for the conversation until its replay lands', async () => {
    open()
    act(() => useStore.getState().upsertRoomMessage(roomMessage({ kind: 'steer_request', body: 'Round the totals' })))
    expect(await screen.findByText('Loading the conversation…')).toBeDefined()
    expect(screen.queryByRole('region', { name: 'Session overview' })).toBeNull()
    expect(screen.queryByText('Round the totals')).toBeNull()

    acpSocket().open({}, [item('turn_start', 1), say(1, 'user', 'Round the totals'), say(1, 'assistant', 'Rounded.')])
    const log = await screen.findByRole('log', { name: 'Chat' })
    expect(await within(log).findByText('Rounded.')).toBeDefined()
    expect(screen.queryByText('Loading the conversation…')).toBeNull()
  })

  it('waits for the conversation of a session opened while the stream of its start reconnects', async () => {
    useStore.getState().upsertRun(run({ mode: 'acp', acp: true, status: 'needs-attention', task: 'Round the totals' }))
    const release = subscribeSession(useStore, 'run_1', false)
    acpSocket().open({ live: false, starting: true, state: undefined }).close(1012)
    open({ status: 'needs-attention', task: 'Round the totals' })
    expect(await screen.findByText('Loading the conversation…')).toBeDefined()
    expect(screen.queryByRole('region', { name: 'Session overview' })).toBeNull()

    acpSocket().open({}, [item('turn_start', 1), say(1, 'user', 'Round the totals')])
    expect(await within(await screen.findByRole('log', { name: 'Chat' })).findByText('Round the totals')).toBeDefined()
    release()
  })

  it('shows the overview, not a skeleton, while the session switches mode', async () => {
    open({ switching: 'tui' })
    expect(await screen.findByRole('region', { name: 'Session overview' })).toBeDefined()
    await act(() => new Promise((resolve) => setTimeout(resolve, 300)))
    expect(screen.queryByText('Loading the conversation…')).toBeNull()
  })

  it('keeps the overview while an empty session reconnects', async () => {
    open()
    acpSocket().open({ state: undefined })
    expect(await screen.findByRole('region', { name: 'Session overview' })).toBeDefined()
    act(() => useStore.getState().acpStream('run_1', 'connecting'))
    await act(() => new Promise((resolve) => setTimeout(resolve, 300)))
    expect(screen.getByRole('region', { name: 'Session overview' })).toBeDefined()
    expect(screen.queryByText('Loading the conversation…')).toBeNull()
  })

  it('carries the live turn in its block header and shuts the block when the turn ends', async () => {
    open()
    const session = acpSocket().open({ has_control: true, control_generation: 4 }, [
      item('turn_start', 1),
      say(1, 'user', 'Round the totals'),
      item('thought', 1, { message: { role: 'assistant', message_id: 't1', text: 'Check the module first.', complete: true } }),
      tool(1, 'x1', 'execute', 'npm test', 'in_progress'),
    ])
    const log = await screen.findByRole('log', { name: 'Chat' })
    const header = await within(log).findByRole('button', { name: /^Running npm test, Ran 1 command/ })
    expect(header.getAttribute('aria-expanded')).toBe('true')
    expect(within(log).queryByText('Working')).toBeNull()
    expect(within(log).getByText('Check the module first.')).toBeDefined()
    session.items(tool(1, 'x1', 'execute', 'npm test', 'completed', { exit_code: 0 }), say(1, 'assistant', 'All green.'), item('turn_end', 1, { stop_reason: 'end_turn' }))
    await waitFor(() => expect(within(log).getByRole('button', { name: /^Ran 1 command/ }).getAttribute('aria-expanded')).toBe('false'))
    expect(within(log).getByText('All green.')).toBeDefined()
    expect(within(log).queryByText('Check the module first.')).toBeNull()
  })

  describe('after input on an earlier block and a scroll away from the end', () => {
    async function scrolledAfter(input: (header: HTMLElement) => Promise<void>) {
      SizedObserver.viewport = 120
      open()
      const session = acpSocket().open({}, [
        item('turn_start', 1),
        say(1, 'user', 'Round the totals'),
        tool(1, 'x1', 'execute', 'npm test', 'completed'),
        ...['All green.', 'Totals round to cents.', 'Nothing else changed.'].map((text) => say(1, 'assistant', text)),
        item('turn_end', 1, { stop_reason: 'end_turn' }),
        item('turn_start', 2),
        say(2, 'user', 'Now the build'),
        tool(2, 'b1', 'execute', 'npm run build', 'in_progress'),
      ])
      const log = await screen.findByRole('log', { name: 'Chat' })
      // jsdom has no scrollHeight; eight 24px rows under a 120px viewport end at 72.
      log.scrollTop = 72
      fireEvent.scroll(log)
      const live = await within(log).findByRole('button', { name: /^Running npm run build, Ran 1 command/ })
      expect(live.getAttribute('aria-expanded')).toBe('true')
      await input(within(log).getByRole('button', { name: /^Ran 1 command/ }))
      log.scrollTop = 0
      fireEvent.scroll(log)
      session.items(tool(2, 'b1', 'execute', 'npm run build', 'completed'), item('turn_end', 2, { stop_reason: 'end_turn' }))
      await waitFor(() => expect(within(log).getAllByRole('button', { name: /^Ran 1 command/ })).toHaveLength(2))
      return within(log).getAllByRole('button', { name: /^Ran 1 command/ })[1]!
    }

    it.each([
      ['Enter', async (header: HTMLElement) => {
        act(() => header.focus())
        await userEvent.keyboard('{Enter}')
      }],
      ['a click', (header: HTMLElement) => userEvent.click(header)],
    ])('shuts the finished turn\'s block when %s opened the earlier one', async (_, input) => {
      expect((await scrolledAfter(input)).getAttribute('aria-expanded')).toBe('false')
    })

    it('holds the finished turn\'s block open when Tab moved focus first', async () => {
      const block = await scrolledAfter(async (header) => {
        act(() => header.focus())
        await userEvent.tab()
      })
      expect(block.getAttribute('aria-expanded')).toBe('true')
    })
  })

  it('folds a block over 40 steps to its first and last steps until asked', async () => {
    open()
    acpSocket().open({}, [
      item('turn_start', 1),
      ...Array.from({ length: 45 }, (_, n) => tool(1, `x${n}`, 'execute', `step ${n}`, 'completed')),
      item('turn_end', 1, { stop_reason: 'end_turn' }),
    ])
    const log = await screen.findByRole('log', { name: 'Chat' })
    await userEvent.click(await within(log).findByRole('button', { name: /^Ran 45 commands/ }))
    expect(within(log).getByRole('button', { name: /Ran step 4(?!\d)/ })).toBeDefined()
    expect(within(log).queryByRole('button', { name: /Ran step 5(?!\d)/ })).toBeNull()
    await userEvent.click(within(log).getByRole('button', { name: 'Show 10 more steps' }))
    expect(within(log).getByRole('button', { name: /Ran step 5(?!\d)/ })).toBeDefined()
    expect(document.activeElement).toBe(within(log).getByRole('button', { name: 'Show fewer steps' }))
  })

  it('keeps a focused step in view while its live block grows past the fold', async () => {
    open()
    const session = acpSocket().open({}, [
      item('turn_start', 1),
      ...Array.from({ length: 40 }, (_, n) => tool(1, `x${n}`, 'execute', `step ${n}`, 'completed')),
    ])
    const log = await screen.findByRole('log', { name: 'Chat' })
    const step = (await within(log).findByText('step 7')).closest('button')!
    act(() => step.focus())
    session.items(tool(1, 'x40', 'execute', 'step 40', 'in_progress'))
    expect(await within(log).findByLabelText(/^Running step 40, Ran 41 commands/)).toBeDefined()
    expect(document.activeElement).toBe(step)
    expect(within(log).queryByRole('button', { name: /^Show \d+ more steps/ })).toBeNull()
  })

  it('keeps a step opened in the first loaded block once the turn\'s prompt pages in', async () => {
    const earlier = [item('turn_start', 1), say(1, 'user', 'Round the totals')]
    const loaded = [tool(1, 'x1', 'execute', 'npm test', 'completed', { output: 'ok\n', exit_code: 0 }), tool(1, 'x2', 'execute', 'npm run build', 'in_progress')]
    const page = Promise.withResolvers<SessionHistory>()
    vi.mocked(api.runACPHistory).mockClear().mockReturnValueOnce(page.promise)
    open()
    acpSocket().open({ oldest_seq: loaded[0]!.seq }, loaded)
    const log = await screen.findByRole('log', { name: 'Chat' })
    await userEvent.click(await within(log).findByRole('button', { name: /Ran npm test/ }))
    expect(await within(log).findByText((_, element) => element?.tagName === 'CODE' && element.textContent === '$ npm test')).toBeDefined()
    await waitFor(() => expect(api.runACPHistory).toHaveBeenCalledTimes(1))
    await act(async () => page.resolve({ frames: earlier.map((it) => ({ seq: it.seq, item: it })), oldest_seq: earlier[0]!.seq }))
    expect(await within(log).findByText('Round the totals')).toBeDefined()
    expect(within(log).getByText((_, element) => element?.tagName === 'CODE' && element.textContent === '$ npm test')).toBeDefined()
  })

  it('keeps live Enhanced output and approvals usable after a retained-prefix replay reset', async () => {
    open()
    const session = acpSocket().open({
      seq: 20, replay: 1, oldest_seq: 20, truncated_before: true, has_control: true, control_generation: 4,
      state: state({ turn_in_flight: true, pending: [permission] }),
    })
    session.send({ reset: true, epoch: 0 })
    session.items({ ...say(1, 'assistant', 'Current retained response'), seq: 20 })
    const log = await screen.findByRole('log', { name: 'Chat' })
    expect(await within(log).findByText('Current retained response')).toBeDefined()
    expect(screen.getByText(/Earlier Enhanced history has expired/)).toBeDefined()
    // The tool-call frame expired; the authoritative pending request still permits an answer,
    // but cannot establish a command-specific title without inventing missing history.
    const card = await screen.findByRole('group', { name: /asks for permission rm -rf build/ })
    const allow = within(card).getByRole('button', { name: 'Allow' })
    expect(allow).toHaveProperty('disabled', false)
    await userEvent.click(allow)
    expect(api.runInputAnswer).toHaveBeenCalledWith('run_1', 'req_1', 'allow', expect.objectContaining({ control_generation: 4 }), undefined, undefined)
    session.items({ ...say(1, 'assistant', 'Live output after the gap'), seq: 21 })
    expect(await within(log).findByText('Live output after the gap')).toBeDefined()
    expect(within(log).getAllByText('Current retained response')).toHaveLength(1)
  })

  it('retains the output excerpt when its full Enhanced item expires', async () => {
    const expired = 'acphost: requested session history has expired'
    vi.mocked(api.runACPItem).mockRejectedValue(new Error(expired))
    open()
    const start = item('turn_start', 1)
    const entry = tool(1, 'x1', 'execute', 'npm test', 'completed', { output: 'retained excerpt', exit_code: 0 })
    acpSocket().open({}, [start, { ...entry, truncated: true }])
    const log = await screen.findByRole('log', { name: 'Chat' })
    await userEvent.click(await within(log).findByRole('button', { name: /Ran npm test/ }))
    expect(await within(log).findByText('retained excerpt')).toBeDefined()
    expect((await within(log).findByRole('alert')).textContent).toContain(expired)
    expect(within(log).queryByText('Loading the full output…')).toBeNull()
    expect(api.runACPItem).toHaveBeenCalledWith('run_1', entry.seq)
  })

  it('reads Queued on a message the agent holds behind its turn, then why it was not sent', async () => {
    open()
    acpSocket().open({ has_control: true, control_generation: 4, state: state({ turn_in_flight: true }) }, [item('turn_start', 1)])
    const log = await screen.findByRole('log', { name: 'Chat' })
    const queued = roomMessage({ id: 'msg_q', kind: 'steer_request', body: 'and docs', state: 'sent', agent_delivery: 'queued', updated_at: '2026-08-14T10:00:01Z' })
    act(() => useStore.getState().upsertRoomMessage(queued))
    expect(await within(log).findByText('Queued')).toBeDefined()
    act(() => useStore.getState().upsertRoomMessage({ ...queued, agent_delivery: 'delivered', updated_at: '2026-08-14T10:00:02Z' }))
    expect(await within(log).findByText('Sent')).toBeDefined()
    expect(within(log).queryByText('Queued')).toBeNull()
    act(() => useStore.getState().upsertRoomMessage(roomMessage({
      id: 'msg_lost', kind: 'steer_request', body: 'and tests', state: 'not_sent', agent_delivery: 'queued',
      failure: { code: 'agent_disconnected', message: 'acphost: agent connection closed' },
    })))
    expect(await within(log).findByText('Not sent')).toBeDefined()
    expect(within(log).getByText('acphost: agent connection closed')).toBeDefined()
  })

  it('keeps a message the session\'s protection cancelled on its row, with why', async () => {
    open()
    acpSocket().open({ has_control: true, control_generation: 4, state: state({ turn_in_flight: true }) }, [item('turn_start', 1)])
    const log = await screen.findByRole('log', { name: 'Chat' })
    const queued = roomMessage({ id: 'msg_q', kind: 'steer_request', body: 'and docs', state: 'sent', agent_delivery: 'queued', updated_at: '2026-08-14T10:00:01Z' })
    act(() => useStore.getState().upsertRoomMessage(queued))
    expect(await within(log).findByText('Queued')).toBeDefined()
    const reason = protectedReason
    act(() => useStore.getState().upsertRoomMessage({ ...queued, state: 'cancelled', failure: { code: 'session_protected', message: reason }, updated_at: '2026-08-14T10:00:02Z' }))
    expect(await within(log).findByText('Cancelled')).toBeDefined()
    expect(within(log).getByText(reason)).toBeDefined()
    expect(within(log).queryByText('Queued')).toBeNull()
    act(() => useStore.getState().upsertRoomMessage(roomMessage({ id: 'msg_back', kind: 'steer_request', body: 'taken back', state: 'cancelled' })))
    await waitFor(() => expect(within(log).queryByText('taken back')).toBeNull())
  })

  it('keeps a message cancelled with a reason when older history is not loaded', async () => {
    const [gone, prompt] = [item('turn_start', 1), say(1, 'user', 'continue')]
    vi.mocked(api.runACPHistory).mockClear().mockReturnValueOnce(Promise.withResolvers<SessionHistory>().promise)
    open()
    acpSocket().open({ oldest_seq: prompt.seq }, [prompt])
    const log = await screen.findByRole('log', { name: 'Chat' })
    const reason = protectedReason
    act(() => useStore.getState().upsertRoomMessage(roomMessage({
      id: 'msg_old', kind: 'steer_request', body: 'and docs', state: 'cancelled', agent_delivery: 'queued',
      failure: { code: 'session_protected', message: reason }, created_at: gone.time,
    })))
    expect(await within(log).findByText('and docs')).toBeDefined()
    expect(within(log).getByText('Cancelled')).toBeDefined()
    expect(within(log).getByText(reason)).toBeDefined()
  })

  it('keeps a cancelled message apart from the agent\'s prompt with the same text', async () => {
    const [start, task] = [item('turn_start', 1), say(1, 'user', 'continue')]
    open()
    acpSocket().open({}, [start, task])
    const log = await screen.findByRole('log', { name: 'Chat' })
    expect(await within(log).findByText('continue')).toBeDefined()
    const reason = protectedReason
    act(() => useStore.getState().upsertRoomMessage(roomMessage({
      id: 'msg_mate', kind: 'steer_request', actor_id: bob.id, body: 'continue', state: 'cancelled',
      failure: { code: 'session_protected', message: reason }, created_at: new Date(Date.parse(task.time) + 30_000).toISOString(),
    })))
    expect(await within(log).findByText('Cancelled')).toBeDefined()
    expect(within(log).getAllByText('continue')).toHaveLength(2)
    expect(within(log).getByText(reason)).toBeDefined()
  })

  it('shows a message the server cancelled as failed, outlined without its sender\'s colour', async () => {
    open()
    acpSocket().open({}, [item('turn_start', 1)])
    const log = await screen.findByRole('log', { name: 'Chat' })
    const outline = (body: string) => within(log).getByText(body).closest('[data-slot="message-row"]')?.querySelector('path')?.style.stroke
    act(() => useStore.getState().upsertRoomMessage(roomMessage({ id: 'msg_waits', kind: 'steer_request', actor_id: bob.id, body: 'still waiting', state: 'sent', agent_delivery: 'queued' })))
    expect(await within(log).findByText('still waiting')).toBeDefined()
    expect(outline('still waiting')).toBe('rgb(60, 180, 75)')
    act(() => useStore.getState().upsertRoomMessage(roomMessage({
      id: 'msg_refused', kind: 'steer_request', actor_id: bob.id, body: 'refused', state: 'cancelled',
      failure: { code: 'session_protected', message: protectedReason },
    })))
    const word = await within(log).findByText('Cancelled')
    expect(word.className).toContain('text-state-failed')
    expect(outline('refused')).toBe('var(--color-seam)')
    act(() => useStore.getState().upsertRoomMessage(roomMessage({ id: 'msg_back', kind: 'steer_request', actor_id: bob.id, body: 'taken back', state: 'cancelled' })))
    await waitFor(() => expect(within(log).queryByText('taken back')).toBeNull())
  })

  it('a cancelled mail-wake notice is not shown as the owner\'s message', async () => {
    open()
    acpSocket().open({ has_control: true, control_generation: 4, state: state({ turn_in_flight: true }) }, [item('turn_start', 1)])
    const log = await screen.findByRole('log', { name: 'Chat' })
    act(() => useStore.getState().upsertRoomMessage(roomMessage({ id: 'msg_owner', kind: 'steer_request', body: 'and docs', state: 'sent', agent_delivery: 'queued' })))
    expect(await within(log).findByText('and docs')).toBeDefined()
    const reason = protectedReason
    act(() => useStore.getState().upsertRoomMessage(roomMessage({
      id: 'msg_wake', kind: 'steer_request', via: agentMailVia, body: '2 unread messages from other agents.', state: 'cancelled',
      failure: { code: 'session_protected', message: reason },
    })))
    act(() => useStore.getState().upsertRoomMessage(roomMessage({ id: 'msg_after', kind: 'steer_request', body: 'and tests', state: 'sent', agent_delivery: 'queued' })))
    expect(await within(log).findByText('and tests')).toBeDefined()
    expect(within(log).queryByText(/Agent mail/)).toBeNull()
    expect(within(log).queryByText(reason)).toBeNull()
  })

  describe('a message queued behind the running turn', () => {
    const notes = `/home/alice/.cloudfield/terminal-files/${'a'.repeat(32)}/notes.md`
    const queued = roomMessage({ id: 'msg_q', kind: 'steer_request', body: 'and docs', state: 'sent', agent_delivery: 'queued', behind_turn_steerable: true, idempotency_key: 'key_q', attachments: [notes] })
    const steering = { has_control: true, control_generation: 4, state: state({ turn_in_flight: true, steering: true }) }

    async function openQueued(socket: Parameters<ScriptedSession['open']>[0] = steering, message = queued, over: Partial<Run> = {}) {
      vi.mocked(api.runInject).mockReset()
      open(over)
      acpSocket().open(socket, [item('turn_start', 1)])
      const log = await screen.findByRole('log', { name: 'Chat' })
      act(() => useStore.getState().upsertRoomMessage(message))
      await within(log).findByText(message.body)
      return log
    }

    it('says since when the turn it waits behind has run', async () => {
      const since = '2026-08-14T09:50:00Z'
      const log = await openQueued(steering, { ...queued, behind_turn_since: since })
      expect(within(log).getByText(`Queued behind a turn running since ${clockTime(since)}`)).toBeDefined()
      expect(within(log).getByText('Queued')).toBeDefined()
    })

    it('offers its sender Deliver now on a message the agent can take into its turn', async () => {
      const log = await openQueued()
      expect(within(log).getByRole('button', { name: 'Deliver now' }).getAttribute('title')).toBe('Send this message into the running turn instead of after it')
    })

    it('offers Deliver now on a protected session to an admin', async () => {
      const log = await openQueued(steering, queued, { protected: true })
      expect(within(log).getByRole('button', { name: 'Deliver now' })).toBeDefined()
    })

    it.each([
      ['the server does not say the agent can take it into the turn', steering, { ...queued, behind_turn_steerable: undefined }, {}],
      ['another member controls the session', { ...steering, has_control: false }, queued, { controller_member_id: bob.id }],
      ["another member controls the session a teammate's message waits in", { ...steering, has_control: false }, { ...queued, actor_id: bob.id }, { controller_member_id: bob.id }],
      ['it is held for the controller instead', steering, { ...queued, state: 'queued' as const, agent_delivery: undefined, deliver_after: '2099-01-01T00:00:00Z' }, {}],
    ])('offers no Deliver now when %s', async (_, socket, message, over) => {
      const log = await openQueued(socket, message, over)
      expect(within(log).queryByRole('button', { name: 'Deliver now' })).toBeNull()
    })

    it('repeats the send with steer and shows the message delivered', async () => {
      const log = await openQueued()
      const sent = Promise.withResolvers<RoomPostResult>()
      vi.mocked(api.runInject).mockReturnValue(sent.promise)
      await userEvent.click(within(log).getByRole('button', { name: 'Deliver now' }))
      expect(api.runInject).toHaveBeenCalledWith('run_1', 'and docs', 'key_q', { steer: true, lease: expect.objectContaining({ control_generation: 4 }), attachments: [notes] })
      expect((within(log).getByRole('button', { name: 'Delivering…' }) as HTMLButtonElement).disabled).toBe(true)
      await act(async () => sent.resolve({ message: { ...queued, agent_delivery: 'delivered' }, receipt: 'sent', outcome: 'injected' }))
      expect(await within(log).findByText('Sent')).toBeDefined()
      expect(within(log).queryByRole('button', { name: /Deliver/ })).toBeNull()
      expect(within(log).queryByRole('alert')).toBeNull()
    })

    it("delivers a teammate's message by its id for the member in control", async () => {
      vi.mocked(api.runRoomDecide).mockReset()
      const theirs = { ...queued, actor_id: bob.id }
      const log = await openQueued(steering, theirs)
      const reason = 'the agent is waiting for an answer to its request'
      vi.mocked(api.runRoomDecide).mockResolvedValueOnce({ message: theirs, receipt: 'sent', not_delivered: reason })
      await userEvent.click(within(log).getByRole('button', { name: 'Deliver now' }))
      expect(api.runRoomDecide).toHaveBeenCalledWith(expect.objectContaining({ message_id: 'msg_q', decision: 'deliver', control_generation: 4 }))
      expect(api.runInject).not.toHaveBeenCalled()
      expect((await within(log).findByRole('alert')).textContent).toBe(`Not delivered now: ${reason}`)
      vi.mocked(api.runRoomDecide).mockResolvedValueOnce({ message: { ...theirs, agent_delivery: 'delivered' }, receipt: 'sent', outcome: 'injected' })
      await userEvent.click(within(log).getByRole('button', { name: 'Deliver now' }))
      await waitFor(() => expect(within(log).queryByRole('button', { name: /Deliver/ })).toBeNull())
      expect(within(log).queryByRole('alert')).toBeNull()
    })

    it('says the server left it queued when the repeat changed nothing, and keeps since when', async () => {
      const since = '2026-08-14T09:50:00Z'
      const log = await openQueued(steering, { ...queued, behind_turn_since: since })
      vi.mocked(api.runInject).mockResolvedValue({ message: queued, receipt: 'sent' })
      await userEvent.click(within(log).getByRole('button', { name: 'Deliver now' }))
      expect((await within(log).findByRole('alert')).textContent).toBe('The server left it queued.')
      expect(within(log).getByText('Queued')).toBeDefined()
      expect(within(log).getByText(`Queued behind a turn running since ${clockTime(since)}`)).toBeDefined()
    })

    it('claims nothing when the turn ended as the steer arrived, nor which turn it waits behind', async () => {
      const since = '2026-08-14T09:50:00Z'
      const log = await openQueued(steering, { ...queued, behind_turn_since: since })
      vi.mocked(api.runInject).mockResolvedValue({ message: queued, receipt: 'sent', outcome: 'queued' })
      await userEvent.click(within(log).getByRole('button', { name: 'Deliver now' }))
      await waitFor(() => expect(within(log).queryByText(/^Queued behind a turn/)).toBeNull())
      expect(within(log).getByRole('button', { name: 'Deliver now' })).toBeDefined()
      expect(within(log).queryByRole('alert')).toBeNull()
      expect(within(log).getByText('Queued')).toBeDefined()
    })

    it('shows an uncertain steer with its error', async () => {
      const log = await openQueued()
      const failure = { code: 'write_uncertain', message: 'deliver now: acphost: agent connection closed' }
      vi.mocked(api.runInject).mockResolvedValue({ message: { ...queued, state: 'uncertain', failure }, receipt: 'uncertain' })
      await userEvent.click(within(log).getByRole('button', { name: 'Deliver now' }))
      expect(await within(log).findByText('Delivery uncertain')).toBeDefined()
      expect(within(log).getByText(failure.message)).toBeDefined()
      expect(within(log).queryByRole('button', { name: /Deliver/ })).toBeNull()
    })

    it('shows why the server sent nothing on the row and keeps the button', async () => {
      const log = await openQueued()
      const reason = 'only the member in control of the session can deliver a queued message into the running turn'
      vi.mocked(api.runInject).mockResolvedValue({ message: queued, receipt: 'sent', not_delivered: reason })
      await userEvent.click(within(log).getByRole('button', { name: 'Deliver now' }))
      expect((await within(log).findByRole('alert')).textContent).toBe(`Not delivered now: ${reason}`)
      expect(within(log).getByRole('button', { name: 'Deliver now' })).toBeDefined()
    })

    it('keeps why the server sent nothing when the row comes back no longer steerable', async () => {
      const log = await openQueued()
      const reason = 'prompt not sent: the session is paused; the message is delivered after it resumes and the turn ends'
      vi.mocked(api.runInject).mockResolvedValue({ message: { ...queued, behind_turn_steerable: undefined }, receipt: 'sent', not_delivered: reason })
      await userEvent.click(within(log).getByRole('button', { name: 'Deliver now' }))
      expect((await within(log).findByRole('alert')).textContent).toBe(`Not delivered now: ${reason}`)
      expect(within(log).queryByRole('button', { name: /Deliver/ })).toBeNull()
    })

    it('shows a failed call with its real error', async () => {
      const log = await openQueued()
      vi.mocked(api.runInject).mockRejectedValue(new ApiError(503, 'cloudfield-server unreachable: dial unix /run/cloudfield.sock: connect: connection refused'))
      await userEvent.click(within(log).getByRole('button', { name: 'Deliver now' }))
      expect((await within(log).findByRole('alert')).textContent).toBe('cloudfield-server unreachable: dial unix /run/cloudfield.sock: connect: connection refused')
    })
  })

  it('holds an earlier prompt back until the items after it are loaded', async () => {
    const [start, prompt, reply, latest] = [item('turn_start', 1), say(1, 'user', 'Round the totals'), say(1, 'assistant', 'Rounded.'), say(1, 'assistant', 'Tests pass.')]
    const page = Promise.withResolvers<SessionHistory>()
    vi.mocked(api.runACPHistory).mockClear().mockReturnValueOnce(page.promise)
    open()
    acpSocket().open({ oldest_seq: latest.seq }, [latest])
    const log = await screen.findByRole('log', { name: 'Chat' })
    act(() => {
      useStore.getState().upsertRoomMessage(roomMessage({ id: 'msg_first', kind: 'steer_request', body: 'Round the totals', agent_delivery: 'delivered', created_at: prompt.time }))
      useStore.getState().upsertRoomMessage(roomMessage({ id: 'msg_queued', kind: 'steer_request', body: 'and docs', agent_delivery: 'queued', created_at: prompt.time }))
    })
    expect(await within(log).findByText('Tests pass.')).toBeDefined()
    expect(await within(log).findByText('and docs')).toBeDefined()
    expect(within(log).queryByText('Round the totals')).toBeNull()
    await act(async () => page.resolve({ frames: [start, prompt, reply].map((it) => ({ seq: it.seq, item: it })), oldest_seq: start.seq }))
    const first = await within(log).findByText('Round the totals')
    expect(first.compareDocumentPosition(within(log).getByText('Rounded.')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(api.runACPHistory).toHaveBeenCalledTimes(1)
    expect(api.runACPHistory).toHaveBeenCalledWith('run_1', latest.seq, 1000)
  })

  it('keeps the reading position when earlier items merge into the first loaded row', async () => {
    SizedObserver.viewport = 240
    const earlier = [
      item('turn_start', 1), say(1, 'user', 'Round the totals'), tool(1, 'r1', 'read', 'Read a.js', 'completed'),
      tool(1, 'r2', 'read', 'Read b.js', 'completed'),
    ]
    const loaded = [
      tool(1, 'r3', 'read', 'Read c.js', 'completed'), ...Array.from({ length: 30 }, (_, n) => say(1, 'assistant', `Reply ${n}`)),
      item('turn_end', 1, { stop_reason: 'end_turn' }),
    ]
    const page = Promise.withResolvers<SessionHistory>()
    vi.mocked(api.runACPHistory).mockClear().mockReturnValueOnce(page.promise)
    open()
    acpSocket().open({ oldest_seq: loaded[0]!.seq }, loaded)
    const log = await screen.findByRole('log', { name: 'Chat' })
    log.scrollTo = vi.fn()
    log.scrollBy = ((to: ScrollToOptions) => {
      log.scrollTop += to.top ?? 0
      fireEvent.scroll(log)
    }) as typeof log.scrollBy
    const fromTop = () => Number.parseFloat(within(log).getByText('Reply 0').closest<HTMLElement>('[role=article]')!.parentElement!.style.top) - log.scrollTop
    expect(await within(log).findByRole('button', { name: /Read 1 file/ })).toBeDefined()
    fireEvent.wheel(log)
    log.scrollTop = 24
    fireEvent.scroll(log)
    await waitFor(() => expect(api.runACPHistory).toHaveBeenCalledTimes(1))
    const before = fromTop()
    await act(async () => page.resolve({ frames: earlier.map((it) => ({ seq: it.seq, item: it })), oldest_seq: 1 }))
    expect(await within(log).findByRole('button', { name: /Read 3 files/ })).toBeDefined()
    expect(fromTop()).toBe(before)
    // The end-anchored offset alone would move with a row growing below the reader, so the view also holds a row it shows.
    expect(log.scrollTo).toHaveBeenLastCalledWith({ top: log.scrollTop, behavior: 'instant' })
  })

  it('returns to a session at the row heights it measured, and measures again when its rows changed', async () => {
    const top = async (text: string) => {
      const log = await screen.findByRole('log', { name: 'Chat' })
      return (await within(log).findByText(text)).closest<HTMLElement>('[role=article]')!.parentElement!.style.top
    }
    open()
    acpSocket().open({}, [
      item('turn_start', 1), say(1, 'user', 'Round the totals'), ...Array.from({ length: 6 }, (_, n) => say(1, 'assistant', `Reply ${n}`)),
      item('turn_end', 1, { stop_reason: 'end_turn' }),
    ])
    const measured = await top('Reply 5')

    cleanup()
    // Rows report no size from here on, so a row's place can only come from what was kept.
    vi.stubGlobal('ResizeObserver', class extends SizedObserver {
      observe(target: Element) {
        if ((target as HTMLElement).style.overflowY) super.observe(target)
      }
    })
    open()
    expect(await top('Reply 5')).toBe(measured)

    cleanup()
    act(() => useStore.getState().upsertRoomMessage(roomMessage({ id: 'msg_late', kind: 'steer_request', body: 'one more row', agent_delivery: 'queued', created_at: '2026-10-06T11:00:00Z' })))
    open()
    expect(await top('one more row')).toBeDefined()
    expect(await top('Reply 5')).not.toBe(measured)
  })

  it('scrolls to a turn’s prompt another view asks for after a room message took its row', async () => {
    SizedObserver.viewport = 240
    const [start, prompt] = [item('turn_start', 1), say(1, 'user', 'Round the totals')]
    // Stubbed before the view mounts: its last scroll to the end can run before the log is found.
    vi.spyOn(Element.prototype, 'scrollTo').mockImplementation(function (this: Element, to: ScrollToOptions) {
      this.scrollTop = to.top ?? this.scrollTop
      fireEvent.scroll(this)
    } as typeof Element.prototype.scrollTo)
    open()
    acpSocket().open({}, [
      start, prompt, ...Array.from({ length: 120 }, (_, n) => say(1, 'assistant', `Reply ${n}`)),
      item('turn_end', 1, { stop_reason: 'end_turn' }),
    ])
    const log = await screen.findByRole('log', { name: 'Chat' })
    act(() => useStore.getState().upsertRoomMessage(roomMessage({ id: 'msg_first', kind: 'steer_request', body: 'Round the totals', agent_delivery: 'delivered', created_at: prompt.time })))
    expect(await within(log).findByText('Reply 119')).toBeDefined()
    expect(within(log).queryByText('Round the totals')).toBeNull()
    act(() => useStore.getState().revealSessionRow('run_1', `message:1:${prompt.message!.message_id}`))
    expect(await within(log).findByText('Round the totals')).toBeDefined()
  })

  it('keeps a queued copy of the oldest loaded prompt as its own row', async () => {
    const [gone, prompt] = [item('turn_start', 1), say(1, 'user', 'continue')]
    vi.mocked(api.runACPHistory).mockClear().mockReturnValueOnce(Promise.withResolvers<SessionHistory>().promise)
    open()
    acpSocket().open({ oldest_seq: prompt.seq }, [prompt])
    const log = await screen.findByRole('log', { name: 'Chat' })
    act(() => {
      useStore.getState().upsertRoomMessage(roomMessage({ id: 'msg_sent', kind: 'steer_request', body: 'continue', agent_delivery: 'delivered', created_at: gone.time }))
      useStore.getState().upsertRoomMessage(roomMessage({
        id: 'msg_queued', actor_id: bob.id, kind: 'steer_request', body: 'continue', agent_delivery: 'queued',
        created_at: new Date(Date.parse(prompt.time) + 1000).toISOString(),
      }))
    })
    expect(await within(log).findByText('Queued')).toBeDefined()
    expect(within(log).getAllByText('continue')).toHaveLength(2)
    expect(within(log).getAllByText('Sent')).toHaveLength(1)
  })

  it('shows a prompt with an attached file once, with the file under it', async () => {
    const file = `/home/alice/.cloudfield/terminal-files/${'a'.repeat(32)}/notes.md`
    const prompt = item('message', 1, { message: { role: 'user', message_id: 'u', text: 'read the notes', complete: true, attachments: [{ type: 'resource_link', uri: `file://${file}` }] } })
    open()
    acpSocket().open({}, [item('turn_start', 1), prompt])
    const log = await screen.findByRole('log', { name: 'Chat' })
    act(() => useStore.getState().upsertRoomMessage(roomMessage({ id: 'msg_file', kind: 'steer_request', body: 'read the notes', attachments: [file], agent_delivery: 'delivered', created_at: prompt.time })))
    expect(await within(log).findByText('Sent')).toBeDefined()
    expect(within(log).getAllByText('read the notes')).toHaveLength(1)
    expect(within(log).getByTitle(file).textContent).toBe('notes.md')
  })

  it('shows a repeated prompt once while its earlier copies are not loaded', async () => {
    const [gone, reply, prompt] = [item('turn_start', 1), say(1, 'assistant', 'Rounded.'), say(1, 'user', 'continue')]
    vi.mocked(api.runACPHistory).mockClear().mockReturnValueOnce(Promise.withResolvers<SessionHistory>().promise)
    open()
    acpSocket().open({ oldest_seq: reply.seq }, [reply, prompt])
    const log = await screen.findByRole('log', { name: 'Chat' })
    act(() => {
      useStore.getState().upsertRoomMessage(roomMessage({ id: 'msg_early', kind: 'steer_request', body: 'continue', agent_delivery: 'delivered', created_at: gone.time }))
      useStore.getState().upsertRoomMessage(roomMessage({ id: 'msg_recent', kind: 'steer_request', body: 'continue', agent_delivery: 'delivered', created_at: reply.time }))
    })
    expect(await within(log).findByText('Sent')).toBeDefined()
    expect(within(log).getAllByText('continue')).toHaveLength(1)
  })

  it('restores a half-written selection question after a permission request takes the composer', async () => {
    open()
    acpSocket().open({ has_control: true, control_generation: 4, state: state({ turn_in_flight: true }) })
    act(() => saveComposerDraft('run_1', { selectionQuestion: { text: 'Tests passed', body: '' } }))
    await userEvent.type(await screen.findByRole('textbox', { name: 'Side question' }), 'Which ones?')
    const session = useStore.getState().acpSessions.run_1!
    act(() => useStore.setState({ acpSessions: { run_1: { ...session, pending: [permission] } } }))
    expect(await screen.findByText('Answer the request above to continue.')).toBeDefined()
    const other = render(<textarea aria-label="Another session" />).getByLabelText('Another session')
    await userEvent.type(other, 'Keep typing')
    act(() => useStore.setState({ acpSessions: { run_1: session } }))
    await userEvent.keyboard(' here')
    expect(other).toHaveProperty('value', 'Keep typing here')
    expect(await screen.findByRole('textbox', { name: 'Side question' })).toHaveProperty('value', 'Which ones?')
    expect(screen.getByRole('blockquote').textContent).toBe('Tests passed')
    await userEvent.click(screen.getByRole('button', { name: 'Cancel side question' }))
  })

  it('docks a permission on the composer and answers it with the lease, by click or by digit', async () => {
    open()
    acpSocket().open({ has_control: true, control_generation: 4, state: state({ turn_in_flight: true, pending: [permission] }) }, [
      item('turn_start', 1),
      tool(1, 'x1', 'execute', 'rm -rf build', 'pending'),
      item('request', 1, { request: permission }),
    ])
    const card = await screen.findByRole('group', { name: /wants to run a command rm -rf build/ })
    expect(screen.getByText('Answer the request above to continue.')).toBeDefined()
    expect(within(card).getAllByRole('radio').map((r) => r.textContent)).toEqual(['Just once', "Agent's own rule"])
    expect(within(card).getByRole('button', { name: 'Copy command' }).parentElement!.querySelector('pre')!.className).toContain('whitespace-pre-wrap')
    expect(within(card).getAllByRole('button').filter((b) => b.hasAttribute('aria-keyshortcuts')).map((b) => [b.textContent, b.getAttribute('aria-keyshortcuts')])).toEqual([['Reject2', '2'], ['Allow1', '1']])
    act(() => card.focus())
    await userEvent.keyboard('1')
    await waitFor(() => expect(api.runInputAnswer).toHaveBeenCalledWith(
      'run_1', 'req_1', 'allow', { control_session_id: expect.stringMatching(/^acp-/), control_generation: 4 }, undefined, undefined,
    ))
    await userEvent.click(within(card).getByRole('button', { name: 'Reject' }))
    expect(api.runInputAnswer).toHaveBeenLastCalledWith('run_1', 'req_1', 'reject', expect.anything(), undefined, undefined)
    expect(card.querySelector('[data-scope-note="agent"]')!.className).toContain('invisible')
    await userEvent.click(within(card).getByRole('radio', { name: "Agent's own rule" }))
    expect(within(card).getByText(/saves a rule for requests like this one/)).toBeDefined()
    // Each scope's line holds its place in one cell, so picking a scope moves neither the pills nor the answers.
    expect(card.querySelector('[data-scope-note="agent"]')!.className).not.toContain('invisible')
    expect(within(card).getByText('Allows this request only. The next one asks you again.').parentElement!.className).toContain('invisible')
    await userEvent.click(await within(card).findByRole('button', { name: 'Always Allow' }))
    expect(api.runInputAnswer).toHaveBeenLastCalledWith('run_1', 'req_1', 'always', expect.anything(), undefined, undefined)
  })

  describe('Always allow', () => {
    const autoInfo = { ...serverInfo, features: [...(serverInfo.features ?? []), 'auto-allow'] }
    function openRequest(over: Partial<Run> = {}, request: typeof permission & { tool_kind?: string } = { ...permission, tool_kind: 'execute' }, kind = 'execute') {
      useStore.setState({ info: autoInfo })
      open({ launched_by: alice.id, ...over })
      acpSocket().open({ has_control: true, control_generation: 4, state: state({ turn_in_flight: true, pending: [request] }) }, [
        item('turn_start', 1),
        tool(1, 'x1', kind, 'rm -rf build', 'pending'),
        item('request', 1, { request }),
      ])
    }

    it('offers both scopes in How long, without digits, and answers allow_once with always', async () => {
      vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 0, defaults: {}, permission_prompts: { state: 'ask', sessions: 4 } })
      vi.mocked(api.runGet).mockResolvedValue(run({ mode: 'acp', acp: true, launched_by: alice.id, auto_allow: { from: 'session', set_by: alice.id, set_at: '2026-11-29T10:00:00Z', source: 'card', client: 'dashboard' } }))
      openRequest()
      const card = await screen.findByRole('group', { name: /wants to run a command rm -rf build/ })
      expect(within(card).getAllByRole('radio').map((r) => r.textContent)).toEqual(['Just once', "Agent's own rule", 'This session', 'All my sessions'])
      act(() => card.focus())
      await userEvent.keyboard('1')
      await waitFor(() => expect(api.runInputAnswer).toHaveBeenLastCalledWith('run_1', 'req_1', 'allow', expect.anything(), undefined, undefined))
      await userEvent.click(within(card).getByRole('radio', { name: 'This session' }))
      expect(within(card).getByText(/^Allows this and every later tool request in this session and its subsessions/)).toBeDefined()
      await userEvent.click(within(card).getByRole('button', { name: 'How it works' }))
      expect(within(card).getByText('Sudo requests, plan approvals, questions and link requests still ask you.')).toBeDefined()
      const session = within(card).getByRole('button', { name: 'Always allow in this session' })
      expect(session.getAttribute('aria-keyshortcuts')).toBeNull()
      // Digits answer only what is on screen, and never an Always allow.
      await userEvent.keyboard('1')
      expect(api.runInputAnswer).toHaveBeenCalledTimes(1)
      await userEvent.click(session)
      await waitFor(() => expect(api.runInputAnswer).toHaveBeenLastCalledWith('run_1', 'req_1', 'allow', expect.anything(), undefined, 'session'))
      await waitFor(() => expect(useStore.getState().runs.run_1?.auto_allow?.from).toBe('session'))
      await userEvent.click(within(card).getByRole('radio', { name: 'All my sessions' }))
      expect(await within(card).findByText('Allows this and every later tool request in your 4 running Enhanced sessions, and in Enhanced sessions you launch from now on. Turn it off in Settings > Launch.')).toBeDefined()
      await userEvent.click(within(card).getByRole('button', { name: 'Always allow in all my sessions' }))
      await waitFor(() => expect(api.runInputAnswer).toHaveBeenLastCalledWith('run_1', 'req_1', 'allow', expect.anything(), undefined, 'member'))
    })

    it('falls back to Just once when the Always allow offer goes while All my sessions is picked', async () => {
      openRequest()
      const card = await screen.findByRole('group', { name: /wants to run a command rm -rf build/ })
      await userEvent.click(within(card).getByRole('radio', { name: 'All my sessions' }))
      expect(within(card).getByRole('button', { name: 'Always allow in all my sessions' })).toBeDefined()
      act(() => useStore.getState().upsertRun({ ...useStore.getState().runs.run_1!, status: 'failed' }))
      expect(within(card).queryByRole('radio', { name: 'All my sessions' })).toBeNull()
      expect(within(card).getByRole('radio', { name: 'Just once' }).getAttribute('aria-checked')).toBe('true')
      expect(within(card).getByRole('button', { name: 'Allow' })).toBeDefined()
    })

    it('shows the server\'s refusal as it is', async () => {
      vi.mocked(api.runInputAnswer).mockRejectedValue(new Error('run.input.answer: always goes only with a pending permission request\'s allow_once option'))
      openRequest()
      const card = await screen.findByRole('group', { name: /wants to run a command rm -rf build/ })
      await userEvent.click(within(card).getByRole('radio', { name: 'This session' }))
      await userEvent.click(within(card).getByRole('button', { name: 'Always allow in this session' }))
      expect((await within(card).findByRole('alert')).textContent).toContain('always goes only with a pending permission request\'s allow_once option')
    })

    it('offers all my sessions only to the member who launched and owns the session', async () => {
      openRequest({ launched_by: '' })
      const card = await screen.findByRole('group', { name: /wants to run a command rm -rf build/ })
      expect(within(card).getByRole('radio', { name: 'This session' })).toBeDefined()
      expect(within(card).queryByRole('radio', { name: 'All my sessions' })).toBeNull()
    })

    it('offers neither on a request whose tool kind the server does not name', async () => {
      openRequest({}, permission)
      const card = await screen.findByRole('group', { name: /wants to run a command rm -rf build/ })
      expect(within(card).queryByRole('radio', { name: 'This session' })).toBeNull()
      expect(within(card).queryByRole('group', { name: 'Always allow' })).toBeNull()
    })

    it('offers neither on a change of mode', async () => {
      openRequest({}, { ...permission, tool_kind: 'switch_mode' }, 'switch_mode')
      const card = await screen.findByRole('group', { name: /wants to change how it works/ })
      expect(within(card).queryByRole('group', { name: 'Always allow' })).toBeNull()
    })

    it('offers neither on a server without the feature', async () => {
      open({ launched_by: alice.id })
      acpSocket().open({ has_control: true, control_generation: 4, state: state({ turn_in_flight: true, pending: [permission] }) }, [
        item('turn_start', 1),
        tool(1, 'x1', 'execute', 'rm -rf build', 'pending'),
        item('request', 1, { request: permission }),
      ])
      const card = await screen.findByRole('group', { name: /wants to run a command rm -rf build/ })
      expect(within(card).queryByRole('group', { name: 'Always allow' })).toBeNull()
    })
  })

  it('previews an edit with its files, finds a subagent\'s call, and steps between queued requests', async () => {
    const edit = { ...permission, id: 'req_e', title: 'Edit totals.go', tool_call_id: 'e1' }
    const patch = '@@ -1,2 +1,2 @@\n-a\n+b\n c\n'
    const diffs = ['totals.go', 'rounding.go', 'main.go', 'util.go'].map((path) => ({ path, patch }))
    open()
    const session = acpSocket().open({ has_control: true, control_generation: 4, state: state({ turn_in_flight: true, pending: [edit, permission] }) }, [
      item('turn_start', 1),
      tool(1, 'agent1', 'other', 'Round the totals', 'in_progress', { tool_name: 'Agent', subagent: { description: 'Round the totals', type: 'general-purpose' } }),
      tool(1, 'e1', 'edit', 'Edit totals.go', 'pending', { tool_name: 'Edit', parent_id: 'agent1', diffs }),
      tool(1, 'x1', 'execute', 'rm -rf build', 'pending', { tool_name: 'Bash' }),
    ])
    const card = await screen.findByRole('group', { name: /Round the totals wants to edit 4 files/ })
    expect(within(card).getByText('1 of 2')).toBeDefined()
    const files = within(within(card).getByRole('region', { name: /Files/ }))
    expect(files.getAllByText('+1')).toHaveLength(3)
    await userEvent.click(files.getByRole('button', { name: '1 more' }))
    expect(files.getByText('util.go')).toBeDefined()
    await userEvent.click(files.getByRole('button', { name: /totals\.go/ }))
    expect(within(card).getByText((_, element) => element?.tagName === 'CODE' && element.textContent === '+b')).toBeDefined()
    expect(within(card).getByText('@@ -1,2 +1,2 @@').className).toContain('select-none')

    await userEvent.click(within(card).getByRole('button', { name: 'Next request' }))
    const next = await screen.findByRole('group', { name: /wants to run a command rm -rf build/ })
    expect(within(next).getByText('2 of 2')).toBeDefined()

    session.items(item('request', 1, { request: { ...permission, status: 'answered', answer: 'allow' } }))
    expect(await screen.findByRole('group', { name: /Round the totals wants to edit 4 files/ })).toBeDefined()
    await waitFor(() => expect(screen.queryByRole('group', { name: /run a command/ })).toBeNull())
    expect(screen.queryByText(/of 2/)).toBeNull()
  })

  it('starts on the request a Needs you card named, and says when it has ended', async () => {
    const edit = { ...permission, id: 'req_e', title: 'Edit totals.go', tool_call_id: 'e1' }
    useStore.getState().upsertRun(run({ mode: 'acp', acp: true }))
    useStore.setState({ route: { name: 'run', params: { runId: 'run_1', view: 'session', request: permission.id } } })
    const View = lookupRoute('run')!
    render(<View params={{ runId: 'run_1', view: 'session' }} />)
    acpSocket().open({ has_control: true, control_generation: 4, state: state({ turn_in_flight: true, pending: [edit, permission] }) }, [
      item('turn_start', 1),
      tool(1, 'e1', 'edit', 'Edit totals.go', 'pending', { tool_name: 'Edit' }),
      tool(1, 'x1', 'execute', 'rm -rf build', 'pending', { tool_name: 'Bash' }),
    ])
    const card = await screen.findByRole('group', { name: /wants to run a command rm -rf build/ })
    expect(within(card).getByText('2 of 2')).toBeDefined()
    expect(screen.queryByText('The request you opened from Needs you is no longer waiting.')).toBeNull()
  })

  it('says the request a Needs you card named is no longer waiting', async () => {
    useStore.getState().upsertRun(run({ mode: 'acp', acp: true }))
    useStore.setState({ route: { name: 'run', params: { runId: 'run_1', view: 'session', request: 'req_gone' } } })
    const View = lookupRoute('run')!
    render(<View params={{ runId: 'run_1', view: 'session' }} />)
    acpSocket().open({ has_control: true, control_generation: 4, state: state({ turn_in_flight: true, pending: [permission] }) }, [
      item('turn_start', 1),
      tool(1, 'x1', 'execute', 'rm -rf build', 'pending', { tool_name: 'Bash' }),
    ])
    expect(await screen.findByText('The request you opened from Needs you is no longer waiting.')).toBeDefined()
    expect(await screen.findByRole('group', { name: /wants to run a command rm -rf build/ })).toBeDefined()
  })

  it('previews an edit the session log keeps cut once its read returns it still cut', async () => {
    const edit = { ...permission, id: 'req_e', title: 'Edit totals.go', tool_call_id: 'e1' }
    const start = item('turn_start', 1)
    const cut = { ...tool(1, 'e1', 'edit', 'Edit totals.go', 'pending', { tool_name: 'Edit', diffs: [{ path: 'totals.go', patch: '@@ -1 +1 @@\n-a\n+b\n' }] }), truncated: true }
    vi.mocked(api.runACPItem).mockResolvedValue(cut)
    open()
    acpSocket().open({ has_control: true, control_generation: 4, state: state({ turn_in_flight: true, pending: [edit] }) }, [start, cut])
    const card = await screen.findByRole('group', { name: /wants to edit totals\.go/ })
    expect(await within(card).findByRole('region', { name: /Files/ })).toBeDefined()
    expect(within(card).getByText('This call is longer than the conversation log keeps, so the preview may be incomplete.')).toBeDefined()
    expect(within(card).queryByText('Loading the full change…')).toBeNull()
    expect(api.runACPItem).toHaveBeenCalledWith('run_1', cut.seq)
  })

  it('fades a lone request into the controller\'s dock', async () => {
    open()
    const session = acpSocket().open({ has_control: true, control_generation: 4, state: state({ turn_in_flight: true }) }, [
      item('turn_start', 1),
      tool(1, 'x1', 'execute', 'rm -rf build', 'pending'),
    ])
    await screen.findByRole('combobox', { name: 'Message the agent' })
    const animate = vi.spyOn(Element.prototype, 'animate')
    session.items(item('request', 1, { request: permission }))
    const card = await screen.findByRole('group', { name: /wants to run a command rm -rf build/ })
    expect(screen.getByText('Answer the request above to continue.')).toBeDefined()
    expect(animate.mock.contexts).toContain(card.parentElement)
  })

  it('drops agent messages from the timeline from Details', async () => {
    const body = 'Worker A pushed the overlap warnings.'
    vi.mocked(api.coordMessagesList).mockResolvedValue({ messages: [{
      id: 'msg_1', workspace_id: workspace.id, from_run_id: 'run_2', to_run_id: 'run_1', kind: 'message', body, created_at: '2026-10-08T11:30:00Z',
    }] })
    open()
    acpSocket().open({ has_control: true, control_generation: 4 }, [
      item('turn_start', 1),
      say(1, 'user', 'Round the totals'),
      item('turn_end', 1, { stop_reason: 'end_turn' }),
    ])
    expect(await screen.findByText(body)).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Details' }))
    const details = within(await screen.findByRole('complementary', { name: 'Session details' }))
    fireEvent.click(details.getByRole('button', { name: 'Hide from Chat' }))
    expect(details.getByRole('button', { name: 'Show in Chat' })).toBeDefined()
    expect(screen.getAllByText(body)).toHaveLength(1)
    fireEvent.click(details.getByRole('button', { name: 'Show in Chat' }))
    await waitFor(() => expect(screen.getAllByText(body)).toHaveLength(2))
  })

  it('cuts a long owner name with an ellipsis inside the Details column', async () => {
    open()
    acpSocket().open({ has_control: true, control_generation: 4 }, [item('turn_start', 1), item('turn_end', 1, { stop_reason: 'end_turn' })])
    fireEvent.click(screen.getByRole('button', { name: 'Details' }))
    const details = within(await screen.findByRole('complementary', { name: 'Session details' }))
    const owner = details.getByText('Owner', { selector: 'dt' }).nextElementSibling!.firstElementChild!
    expect(owner.className).toContain('max-w-full')
    expect(owner.lastElementChild!.className).toContain('truncate')
  })

  it('points Details at the docked request instead of repeating it', async () => {
    // Laid out at the width the observer reports, so the workbench reads its size as settled.
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue(DOMRect.fromRect({ width: 736, height: 24 }))
    open().unmount()
    const View = lookupRoute('run')!
    const Routed = () => <View params={useStore((s) => s.route.params)} />
    render(<Routed />)
    acpSocket().open({ has_control: true, control_generation: 4, state: state({ turn_in_flight: true, pending: [permission] }) }, [
      item('turn_start', 1),
      tool(1, 'x1', 'execute', 'rm -rf build', 'pending'),
      item('request', 1, { request: permission }),
    ])
    expect(await screen.findByText('Waiting for your approval: rm -rf build')).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Details' }))
    const needs = within(within(await screen.findByRole('complementary', { name: 'Session details' })).getByRole('region', { name: 'Needs you' }))
    expect(needs.queryByRole('generic', { name: /Allow this command\?/ })).toBeNull()
    const docked = needs.getByRole('button', { name: /1 request, shown below the timeline$/ })
    expect(within(docked).getByText(/wants to run a command$/)).toBeDefined()
    expect(within(docked).getByText('rm -rf build').className).toContain('font-code')
    fireEvent.click(docked)
    await waitFor(() => expect(document.activeElement?.id).toBe('session-request-docked-run_1'))
  })

  it('shows no request from an earlier visit until the stream catches up, since it may have been answered elsewhere', async () => {
    const waiting = () => acpSocket().open({ has_control: true, control_generation: 4, state: state({ turn_in_flight: true, pending: [permission] }) }, [item('turn_start', 1), item('request', 1, { request: permission })])
    const docked = () => document.getElementById('session-request-docked-run_1')
    const first = open()
    waiting()
    await waitFor(() => expect(docked()).not.toBeNull())
    first.unmount()
    open()
    expect(useStore.getState().acpSessions.run_1?.pending).toEqual([permission])
    expect(docked()).toBeNull()
    waiting()
    await waitFor(() => expect(docked()).not.toBeNull())
  })

  it('keeps who is in control while a session opened again reconnects, for a blip', async () => {
    const inControl = async () => within(await screen.findByRole('complementary', { name: 'Session details' })).getByText('In control', { selector: 'dt' }).nextElementSibling!.textContent
    const first = open()
    acpSocket().open({ has_control: true, control_generation: 4 }, [item('turn_start', 1), item('turn_end', 1, { stop_reason: 'end_turn' })])
    fireEvent.click(screen.getByRole('button', { name: 'Details' }))
    await waitFor(async () => expect(await inControl()).toContain(alice.display_name))
    first.unmount()
    await act(async () => {})
    open()
    expect(await inControl()).toContain(alice.display_name)
    // The reopened stream first reports no control; only a grant or the end of the blip changes the row.
    acpSocket().open({ has_control: false, control_generation: 4 }, [])
    expect(await inControl()).toContain(alice.display_name)
    await waitFor(async () => expect(await inControl()).not.toContain(alice.display_name))
  })

  it('keeps no control for a session opened again whose stream will not ask for it back', async () => {
    const inControl = async () => within(await screen.findByRole('complementary', { name: 'Session details' })).getByText('In control', { selector: 'dt' }).nextElementSibling!.textContent
    const first = open({ member_id: bob.id })
    acpSocket().open({ has_control: true, control_generation: 4 }, [item('turn_start', 1), item('turn_end', 1, { stop_reason: 'end_turn' })])
    fireEvent.click(screen.getByRole('button', { name: 'Details' }))
    await waitFor(async () => expect(await inControl()).toContain(alice.display_name))
    first.unmount()
    await act(async () => {})
    open({ member_id: bob.id })
    acpSocket().open({ has_control: false, control_generation: 4 }, [])
    expect(await inControl()).not.toContain(alice.display_name)
  })

  it('holds a send pressed after a session opened again is live but before its control is back', async () => {
    vi.mocked(api.runInject).mockClear()
    const first = open()
    acpSocket().open({ has_control: true, control_generation: 4 }, [item('turn_start', 1), item('turn_end', 1, { stop_reason: 'end_turn' })])
    await screen.findByRole('combobox', { name: 'Message the agent' })
    first.unmount()
    await act(async () => {})
    open()
    acpSocket().open({ has_control: false, control_generation: 4 }, [])
    const field = await screen.findByRole('combobox', { name: 'Message the agent' })
    await userEvent.type(field, 'Hi{Enter}')
    expect(field.getAttribute('placeholder')).toBe('Connecting to the agent…')
    expect(screen.queryByText(/Nothing was sent/)).toBeNull()
    expect(api.runInject).not.toHaveBeenCalled()
  })

  it('shows at once a teammate who took control while the session was away', async () => {
    const inControl = async () => within(await screen.findByRole('complementary', { name: 'Session details' })).getByText('In control', { selector: 'dt' }).nextElementSibling!.textContent
    const first = open()
    acpSocket().open({ has_control: true, control_generation: 4 }, [item('turn_start', 1), item('turn_end', 1, { stop_reason: 'end_turn' })])
    fireEvent.click(screen.getByRole('button', { name: 'Details' }))
    await waitFor(async () => expect(await inControl()).toContain(alice.display_name))
    first.unmount()
    await act(async () => {})
    open({ controller_member_id: bob.id })
    expect(await inControl()).toContain(bob.display_name)
  })

  it('keeps the message box\'s controls while a session opened again reconnects', async () => {
    const first = open()
    acpSocket().open({ has_control: true, control_generation: 4, state: state({ turn_in_flight: true }) }, [item('turn_start', 1)])
    expect(await screen.findByRole('button', { name: 'Interrupt the agent' })).toBeDefined()
    first.unmount()
    await act(async () => {})
    open()
    await act(async () => {})
    expect(screen.getByRole('button', { name: 'Interrupt the agent' })).toBeDefined()
  })

  it('sends a form answer with its values', async () => {
    const question = { id: 'req_2', kind: 'question' as const, title: 'Which database?', status: 'pending' as const, schema: { type: 'object', properties: { db: { type: 'string', title: 'Database' } } }, options: [{ id: 'accept', name: 'Accept' }, { id: 'decline', name: 'Decline' }] }
    open()
    acpSocket().open({ has_control: true, control_generation: 2, state: state({ turn_in_flight: true, pending: [question] }) }, [item('turn_start', 1), item('request', 1, { request: question })])
    await userEvent.type(await screen.findByRole('textbox', { name: 'Database Optional' }), 'postgres')
    await userEvent.click(screen.getByRole('button', { name: 'Accept' }))
    expect(api.runInputAnswer).toHaveBeenCalledWith('run_1', 'req_2', 'accept', expect.anything(), { db: 'postgres' }, undefined)
  })

  const waitingItems = () => [
    item('turn_start', 1),
    say(1, 'user', 'start the build'),
    item('background', 1, { tasks: [{ id: 'bg1', holds: true }] }),
    item('turn_end', 1, { stop_reason: 'end_turn' }),
  ]

  it('shows a run waiting on a background task and stops the wait from the composer', async () => {
    open()
    acpSocket().open({ has_control: true, control_generation: 4, state: state({ background: true, tasks: [{ id: 'bg1', holds: true }] }) }, waitingItems())
    const log = await screen.findByRole('log', { name: 'Chat' })
    expect(await within(log).findByText('Working in background: 1 task')).toBeDefined()
    const box = screen.getByRole('combobox', { name: 'Message the agent' })
    expect(document.getElementById(box.getAttribute('aria-describedby')!)!.textContent, 'a message starts a turn; Stop waiting has its own button').toBe('Starts a turn.')
    await userEvent.click(screen.getByRole('button', { name: 'Stop waiting for background work' }))
    expect(api.runACPCancel).toHaveBeenCalledWith('run_1', expect.objectContaining({ control_generation: 4 }))
  })

  it('offers Stop waiting for a wait the run stalled in, without the live row', async () => {
    open({ status: 'needs-attention', reason: 'stalled: no output or file changes for 10m0s' })
    acpSocket().open({ has_control: true, control_generation: 4, state: state({ background: true, tasks: [{ id: 'bg1', holds: true }] }) }, waitingItems())
    const log = await screen.findByRole('log', { name: 'Chat' })
    expect(await within(log).findByText('start the build')).toBeDefined()
    expect(within(log).queryByText(/Working in background/)).toBeNull()
    await userEvent.click(await screen.findByRole('button', { name: 'Stop waiting for background work' }))
    expect(api.runACPCancel).toHaveBeenCalledWith('run_1', expect.objectContaining({ control_generation: 4 }))
  })

  it('offers neither once the wait was cancelled and the run is parked', async () => {
    open({ status: 'needs-attention', reason: 'turn cancelled' })
    acpSocket().open({ has_control: true, control_generation: 4, state: state({ background: true }) }, waitingItems())
    const log = await screen.findByRole('log', { name: 'Chat' })
    expect(await within(log).findByText('start the build')).toBeDefined()
    expect(within(log).queryByText(/Working in background/)).toBeNull()
    expect(screen.queryByRole('button', { name: 'Stop waiting for background work' })).toBeNull()
  })

  it('treats an autonomous turn as a running turn: live row, Interrupt, and Steer with text', async () => {
    open()
    acpSocket().open({ has_control: true, control_generation: 4, state: state({ turn_in_flight: true, background: true, steering: true }) }, [
      ...waitingItems(),
      item('turn_start', 2, { autonomous: true }),
    ])
    const log = await screen.findByRole('log', { name: 'Chat' })
    expect(await within(log).findByText('Working')).toBeDefined()
    expect(within(log).queryByText(/Working in background/)).toBeNull()
    expect(screen.queryByRole('button', { name: 'Stop waiting for background work' })).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Interrupt the agent' }))
    expect(api.runACPCancel).toHaveBeenCalledWith('run_1', expect.objectContaining({ control_generation: 4 }))
    await userEvent.type(await screen.findByRole('combobox', { name: 'Message the agent' }), 'also docs')
    expect(screen.getByRole('button', { name: 'Steer' })).toBeDefined()
  })

  it('steers a running turn, and interrupts it when the box is empty', async () => {
    vi.mocked(api.runInject).mockResolvedValue({ message: { id: 'm', run_id: 'run_1', workspace_id: workspace.id, kind: 'steer_request', state: 'sent', actor_id: alice.id, body: 'also docs', created_at: new Date().toISOString() } } as never)
    open()
    const session = acpSocket().open({ has_control: true, control_generation: 4, state: state({ turn_in_flight: true, steering: true, usage: { used: 86000, size: 200000 } }) }, [item('turn_start', 1)])
    const box = await screen.findByRole('combobox', { name: 'Message the agent' })
    expect(screen.getByRole('button', { name: 'Context window, 43% used, 86K of 200K tokens' }).textContent).toBe('43%')
    session.items(item('usage', 1, { usage: { used: 190000, size: 200000 } }))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Context window, 95% used, 190K of 200K tokens' }).textContent).toBe('95%'))
    expect(screen.getByRole('button', { name: 'Interrupt the agent' })).toBeDefined()
    await userEvent.click(screen.getByRole('button', { name: 'Interrupt the agent' }))
    expect(api.runACPCancel).toHaveBeenCalledWith('run_1', expect.objectContaining({ control_generation: 4 }))
    await userEvent.type(box, 'also docs')
    expect(screen.getByText('Added to the current turn.')).toBeDefined()
    fireEvent.keyDown(box, { key: 'Enter' })
    await waitFor(() => expect(api.runInject).toHaveBeenCalledWith('run_1', 'also docs', expect.any(String), expect.objectContaining({ steer: true, lease: expect.objectContaining({ control_generation: 4 }) })))
  })

  it('puts /compact in the message box from the context window, never over a draft', async () => {
    vi.mocked(api.runInject).mockClear()
    open()
    acpSocket().open({ has_control: true, control_generation: 4, state: state({ usage: { used: 86000, size: 200000 }, commands: [{ name: 'compact', description: 'Compact the conversation' }] }) }, [item('turn_start', 1)])
    const box = await screen.findByRole('combobox', { name: 'Message the agent' })
    await userEvent.type(box, 'keep this')
    await userEvent.click(screen.getByRole('button', { name: /^Context window/ }))
    const compact = await screen.findByRole('button', { name: 'Compact' })
    expect(compact.getAttribute('aria-disabled')).toBe('true')
    await userEvent.click(compact)
    expect((box as HTMLTextAreaElement).value).toBe('keep this')
    await userEvent.clear(box)
    await userEvent.click(screen.getByRole('button', { name: /^Context window/ }))
    await userEvent.click(await screen.findByRole('button', { name: 'Compact' }))
    await waitFor(() => expect((box as HTMLTextAreaElement).value).toBe('/compact '))
    await waitFor(() => expect(document.activeElement).toBe(box))
    expect(api.runInject).not.toHaveBeenCalled()
  })

  it('offers Compact only when the agent advertises it', async () => {
    open()
    acpSocket().open({ has_control: true, control_generation: 4, state: state({ usage: { used: 86000, size: 200000 } }) }, [item('turn_start', 1)])
    await screen.findByRole('combobox', { name: 'Message the agent' })
    await userEvent.click(screen.getByRole('button', { name: /^Context window/ }))
    expect(await screen.findByRole('meter', { name: 'Context window used' })).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Compact' })).toBeNull()
  })

  it('refreshes the model picker on another client’s Enhanced-to-Enhanced switch and retains the chat', async () => {
    open()
    const message = say(1, 'user', 'Keep these changes')
    const reply = say(1, 'assistant', 'Changes saved')
    const old = acpSocket().open({ state: state({ config_options: [
      { id: 'old', name: 'Model', category: 'model', type: 'select', currentValue: 'a', options: [{ value: 'a', name: 'Old model' }] },
    ] }) }, [message, reply])
    await screen.findByRole('button', { name: 'Model: Old model' })
    const nextRun = run({ mode: 'acp', acp: true, harness: 'codex' })
    await act(() => applyEvent(useStore, {
      id: 'evt_switch', seq: 1, time: '2026-08-14T11:00:00Z', workspace_id: workspace.id, run_id: 'run_1', actor_id: alice.id,
      type: 'run.mode', payload: { previous: 'acp', mode: 'acp' },
    }, fakeApi({ runGet: async () => nextRun })))
    await waitFor(() => expect(acpSocket().socket).not.toBe(old.socket))
    expect(screen.queryByRole('button', { name: 'Model: Old model' })).toBeNull()
    const switched = item('reset', 1, { epoch: 1, agent_change: { previous: 'claude', harness: 'codex', carry_context: false } })
    const next = acpSocket().open({ epoch: 1, state: state({ config_options: [
      { id: 'model', name: 'Model', type: 'select', currentValue: 'b', options: [{ group: 'g', name: 'Models', options: [{ value: 'b', name: 'New model' }] }] },
    ] }) }, [switched])
    expect(next.header().after_seq).toBe(reply.seq)
    await screen.findByRole('button', { name: 'Model: New model' })
    expect(screen.getByText('Keep these changes')).toBeDefined()
    const chat = within(screen.getByRole('log', { name: 'Chat' }))
    expect(chat.getByText('Changes saved')).toBeDefined()
    expect(chat.getByText('claude')).toBeDefined()
    expect(chat.getByText('Switched from claude to codex')).toBeDefined()
  })
  it('sets the effort from the model picker, which stays open beside the Send arrow', async () => {
    const answer = Promise.withResolvers<unknown>()
    vi.mocked(api.runACPSetOption).mockImplementationOnce(() => answer.promise)
    open()
    acpSocket().open({ has_control: true, control_generation: 4, state: state({ config_options: [
      { id: 'model', name: 'Model', category: 'model', type: 'select', currentValue: 'fable', options: [{ value: 'fable', name: 'Fable 5.2' }] },
      { id: 'effort', name: 'Effort', category: 'thought_level', type: 'select', currentValue: 'high', options: [{ value: 'low', name: 'Low' }, { value: 'high', name: 'High' }] },
    ] }) })
    await userEvent.click(await screen.findByRole('button', { name: 'Model: Fable 5.2, Effort: High' }))
    await userEvent.click(screen.getByRole('radio', { name: 'Low' }))
    expect(api.runACPSetOption).toHaveBeenCalledExactlyOnceWith('run_1', 'effort', 'low', expect.objectContaining({ control_generation: 4 }))
    expect(screen.getByRole('button', { name: 'Send' })).toBeDefined()
    expect(screen.getByRole('radiogroup', { name: 'Effort' })).toBeDefined()
    answer.resolve({})
    await waitFor(() => expect(screen.getByRole('button', { name: /^Model/ }).getAttribute('aria-busy')).toBeNull())
    expect(screen.getByRole('radiogroup', { name: 'Effort' })).toBeDefined()
  })

  it('drops an effort picked behind one the agent refuses, and keeps the refusal', async () => {
    const answer = Promise.withResolvers<unknown>()
    vi.mocked(api.runACPSetOption).mockReset().mockImplementationOnce(() => answer.promise)
    open()
    acpSocket().open({ has_control: true, control_generation: 4, state: state({ config_options: [
      { id: 'model', name: 'Model', category: 'model', type: 'select', currentValue: 'fable', options: [{ value: 'fable', name: 'Fable 5.2' }] },
      { id: 'effort', name: 'Effort', category: 'thought_level', type: 'select', currentValue: 'high', options: [{ value: 'low', name: 'Low' }, { value: 'medium', name: 'Medium' }, { value: 'high', name: 'High' }] },
    ] }) })
    await userEvent.click(await screen.findByRole('button', { name: 'Model: Fable 5.2, Effort: High' }))
    await userEvent.click(screen.getByRole('radio', { name: 'Low' }))
    await userEvent.click(screen.getByRole('radio', { name: 'Medium' }))
    answer.reject(new Error('Invalid value for config option effort: low'))
    expect((await screen.findByRole('alert')).textContent).toContain('Invalid value for config option effort: low')
    expect(api.runACPSetOption).toHaveBeenCalledOnce()
  })

  it('keeps Interrupt in the shelf over the box while a turn runs, and puts Queue beside Steer once the box holds text', async () => {
    open()
    acpSocket().open({ has_control: true, control_generation: 4, state: state({ turn_in_flight: true, steering: true }) }, [item('turn_start', 1)])
    const box = await screen.findByRole('combobox', { name: 'Message the agent' })
    const shelf = screen.getByRole('button', { name: 'Interrupt the agent' }).closest('[data-slot="composer-shelf"]')!
    expect(box.compareDocumentPosition(shelf) & Node.DOCUMENT_POSITION_PRECEDING).toBeTruthy()
    expect(document.getElementById(box.getAttribute('aria-describedby')!)!.textContent, 'the box describes what Enter does').toBe('Added to the current turn.')
    expect((screen.getByRole('button', { name: 'Steer' }) as HTMLButtonElement).disabled).toBe(true)
    expect(screen.queryByRole('button', { name: 'Queue' })).toBeNull()
    await userEvent.type(box, 'also the admin routes')
    expect(screen.getByRole('button', { name: 'Interrupt the agent' })).toBeDefined()
    expect(screen.getByRole('button', { name: 'Steer' }).className).toContain('bg-action')
    expect(screen.getByRole('button', { name: 'Queue' }).className).not.toContain('bg-action')
  })

  it('offers no Cancel on an interrupt the server has not answered', async () => {
    vi.mocked(api.runACPCancel).mockImplementationOnce(() => new Promise(() => {}))
    open()
    acpSocket().open({ has_control: true, control_generation: 4, state: state({ turn_in_flight: true, steering: true }) }, [item('turn_start', 1)])
    await screen.findByRole('combobox', { name: 'Message the agent' })
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      fireEvent.click(screen.getByRole('button', { name: 'Interrupt the agent' }))
      act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
      expect(screen.getByRole('button', { name: 'Interrupt the agent' }).textContent).toContain('Still waiting for the server…')
      expect(screen.queryByRole('button', { name: 'Cancel' })).toBeNull()
    } finally {
      vi.useRealTimers()
    }
  })

  it('shows a prompt\'s late refusal after Cancel without locking the composer again', async () => {
    const { promise, reject } = Promise.withResolvers<never>()
    vi.mocked(api.runInject).mockReturnValueOnce(promise)
    open()
    acpSocket().open({ has_control: true, control_generation: 4, state: state() }, [])
    const box = await screen.findByRole('combobox', { name: 'Message the agent' })
    await userEvent.type(box, 'add tests')
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      fireEvent.keyDown(box, { key: 'Enter' })
      act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
      fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    } finally {
      vi.useRealTimers()
    }
    await act(async () => reject(new Error('session is closed')))
    expect(screen.getByRole('alert').textContent).toContain('session is closed')
    expect(screen.getByRole('button', { name: /^Send/ })).toHaveProperty('disabled', false)
    expect(box).toHaveProperty('value', 'add tests')
  })

  it('does nothing on Enter with an empty box, and keeps Interrupt while a request waits', async () => {
    open()
    const session = acpSocket().open({ has_control: true, control_generation: 4, state: state({ turn_in_flight: true, steering: true }) }, [item('turn_start', 1)])
    vi.mocked(api.runACPCancel).mockClear()
    const box = await screen.findByRole('combobox', { name: 'Message the agent' })
    fireEvent.keyDown(box, { key: 'Enter' })
    expect(api.runACPCancel).not.toHaveBeenCalled()
    session.items(item('request', 1, { request: permission }))
    act(() => useStore.getState().acpAck('run_1', { ok: true, seq: 100, replay: 0, epoch: 0, live: true, has_control: true, state: state({ turn_in_flight: true, pending: [permission] }) }))
    expect(await screen.findByText('Answer the request above to continue.')).toBeDefined()
    await userEvent.click(screen.getByRole('button', { name: 'Interrupt the agent' }))
    expect(api.runACPCancel).toHaveBeenCalledWith('run_1', expect.objectContaining({ control_generation: 4 }))
  })

  it('keeps Accept off until a form\'s required fields have values, and offers enum fields as a choice', async () => {
    const question = {
      id: 'req_3', kind: 'question' as const, title: 'Which database?', status: 'pending' as const,
      schema: { type: 'object', required: ['db'], properties: { db: { type: 'string', title: 'Database', enum: ['postgres', 'sqlite'] }, port: { type: 'integer', title: 'Port' } } },
      options: [{ id: 'accept', name: 'Accept' }, { id: 'decline', name: 'Decline' }],
    }
    open()
    acpSocket().open({ has_control: true, control_generation: 2, state: state({ turn_in_flight: true, pending: [question] }) }, [item('turn_start', 1), item('request', 1, { request: question })])
    const accept = await screen.findByRole('button', { name: 'Accept' })
    expect((accept as HTMLButtonElement).disabled).toBe(true)
    const port = screen.getByRole('spinbutton', { name: 'Port Optional' })
    expect(port.getAttribute('aria-required')).toBeNull()
    expect(screen.getByRole('combobox', { name: 'Database' }).getAttribute('aria-required')).toBe('true')
    await userEvent.type(port, '5')
    await userEvent.clear(port)
    await pickOption(screen.getByRole('combobox', { name: 'Database' }), 'sqlite')
    const enabled = screen.getByRole('button', { name: 'Accept' }) as HTMLButtonElement
    expect(enabled.disabled).toBe(false)
    await userEvent.click(enabled)
    expect(api.runInputAnswer).toHaveBeenCalledWith('run_1', 'req_3', 'accept', expect.anything(), { db: 'sqlite' }, undefined)
  })

  it('leaves a closed turn\'s rows alone while the next turn streams', async () => {
    open()
    const session = acpSocket().open({ has_control: true, control_generation: 1 }, [
      item('turn_start', 1),
      say(1, 'user', 'first'),
      item('turn_end', 1, { stop_reason: 'end_turn' }),
      item('turn_start', 2),
    ])
    const log = await screen.findByRole('log', { name: 'Chat' })
    await within(log).findByText('Finished in 2s')
    const before = eventRenders.get('Finished in 2s')
    for (let i = 0; i < 5; i++) session.items(say(2, 'assistant', `part ${i}`, 'reply'))
    await within(log).findByText(/part 4/)
    expect(eventRenders.get('Finished in 2s')).toBe(before)
  })

  it('lets the owner of a run nobody controls send in one step, taking control first', async () => {
    vi.mocked(api.runInject).mockClear().mockResolvedValue({ message: { id: 'm', run_id: 'run_1', workspace_id: workspace.id, kind: 'steer_request', state: 'sent', actor_id: alice.id, body: 'go', created_at: new Date().toISOString() } } as never)
    open({ controller_member_id: '' })
    const session = acpSocket().open({ has_control: false }, [])
    await userEvent.type(await screen.findByRole('combobox', { name: 'Message the agent' }), 'go')
    await userEvent.click(screen.getByRole('button', { name: /Send/ }))
    const request = session.socket.frames().at(-1) as { type: string; write: boolean; request_id: number }
    expect(request).toMatchObject({ type: 'control', write: true })
    expect(api.runInject).not.toHaveBeenCalled()
    session.send({ type: 'control', request_id: request.request_id, ok: true, has_control: true, control_generation: 5 })
    await waitFor(() => expect(api.runInject).toHaveBeenCalledWith('run_1', 'go', expect.any(String), expect.objectContaining({ steer: false, lease: expect.objectContaining({ control_generation: 5 }) })))
  })

  it('shows the adapter failure with its stderr and the two ways on', async () => {
    open({ status: 'needs-attention', model: 'opus', effort: 'high' })
    acpSocket().open({ live: false }, [
      item('notice', 0, { notice: { severity: 'error', title: 'Enhanced agent exited', description: "the agent's ACP server exited with code 1; stderr: boom" } }),
    ])
    expect(await screen.findByText(/stderr: boom/, { selector: 'pre' })).toBeDefined()
    expect(screen.getByRole('button', { name: 'Retry Enhanced' })).toBeDefined()
    await userEvent.click(screen.getByRole('button', { name: 'Open in Standard' }))
    const start = await screen.findByRole<HTMLButtonElement>('button', { name: 'Start a Standard session' })
    await waitFor(() => expect(start.disabled).toBe(false))
    await userEvent.click(start)
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ mode: 'tui', model: 'opus', effort: 'high' })))
  })
})

describe('the Enhanced composer draft', () => {
  const View = lookupRoute('run')!
  const lease = { has_control: true, control_generation: 4, state: state({ prompt_images: true }) }
  const box = () => screen.findByRole('combobox', { name: 'Message the agent' })
  const reconnecting = 'Reconnecting to the agent…'
  const waits = () => screen.queryAllByRole('status').filter((el) => el.textContent === reconnecting)
  const drop = (stream: 'reconnecting' | 'live') => act(() => useStore.getState().acpStream('run_1', stream))
  const strip = 'Answer the request above to continue.'
  const prompt = 'Round the totals\n  then update the docs'
  const sent = { message: roomMessage({ id: 'm', kind: 'steer_request' }) }
  let show: (runID: string) => void

  /** Opens run_1 beside run_2, the run the member looks at in between. */
  function openBesideAnotherRun() {
    useStore.getState().upsertRun(run({ id: 'run_2', mode: 'acp', acp: true }))
    const view = open()
    show = (runID) => {
      view.rerender(<View params={{ runId: runID, view: 'session' }} />)
      acpSocket(runID).open(lease)
    }
    acpSocket().open(lease)
    return view
  }

  it('keeps the focused box and what is typed when the session falls asleep and wakes, whichever of the stream and the event comes first', async () => {
    const ack = (live: boolean) => act(() => useStore.getState().acpAck('run_1', { ok: true, seq: 0, replay: 0, epoch: 0, live, has_control: true, state: live ? state() : undefined }))
    const asleep = (since?: string) => act(() => useStore.getState().patchRun('run_1', { asleep_since: since }))
    open()
    acpSocket().open(lease)
    const field = await box()
    await userEvent.type(field, 'Round')
    const steps = [
      () => ack(false),
      () => asleep('2026-11-11T09:00:00Z'),
      () => asleep(),
      () => drop('reconnecting'),
      () => ack(true),
      () => drop('live'),
      () => drop('reconnecting'),
      () => ack(false),
      () => drop('live'),
    ]
    for (const [at, step] of steps.entries()) {
      step()
      expect(document.activeElement).toBe(field)
      await userEvent.keyboard(String(at))
    }
    expect(field).toHaveProperty('value', 'Round012345678')
    const refusal = 'scheduler: the Enhanced agent is not running'
    vi.mocked(api.runInject).mockClear().mockRejectedValueOnce(new Error(refusal))
    await userEvent.keyboard('{Enter}')
    expect((await screen.findByRole('alert')).textContent).toContain(refusal)
    expect(field).toHaveProperty('value', 'Round012345678')
  })

  it('keeps each run\'s unsent prompt and images while another run or page is shown, until the prompt is sent', async () => {
    let uploaded = (_: { path: string }) => {}
    vi.mocked(api.uploadTerminalImage).mockReturnValueOnce(new Promise((resolve) => { uploaded = resolve }))
    const view = openBesideAnotherRun()
    await userEvent.type(await box(), 'Round the totals{Shift>}{Enter}{/Shift}  then update the docs')
    await userEvent.upload(screen.getByLabelText('Choose files to attach'), new File(['png'], 'totals.png', { type: 'image/png' }))

    show('run_2')
    expect(await box()).toHaveProperty('value', '')
    await userEvent.type(await box(), 'Other session')
    uploaded({ path: '/home/alice/totals.png' })
    view.rerender(<p>Board</p>)
    show('run_1')
    const restored = await box()
    expect(restored).toHaveProperty('value', prompt)
    act(() => restored.focus())
    expect(restored).toHaveProperty('selectionStart', prompt.length)
    expect(screen.getByRole('button', { name: 'Remove attached image 1: totals.png' })).toBeDefined()

    vi.mocked(api.runInject).mockClear().mockRejectedValueOnce(new Error('acphost: agent connection closed'))
    await userEvent.click(screen.getByRole('button', { name: 'Send' }))
    expect((await screen.findByRole('alert')).textContent).toContain('acphost: agent connection closed')
    show('run_2')
    expect(await box()).toHaveProperty('value', 'Other session')
    show('run_1')
    expect(await box()).toHaveProperty('value', prompt)

    const tooMany = Array.from({ length: 8 }, (_, index) => new File(['png'], `extra-${index}.png`, { type: 'image/png' }))
    await userEvent.upload(screen.getByLabelText('Choose files to attach'), tooMany)
    expect(screen.getByText('Attach at most 8 files.')).toBeDefined()
    vi.mocked(api.runInject).mockResolvedValueOnce(sent)
    await userEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(screen.getByRole('combobox', { name: 'Message the agent' })).toHaveProperty('value', ''))
    expect(screen.queryByRole('alert')).toBeNull()
    const [failed, retried] = vi.mocked(api.runInject).mock.calls
    expect(retried).toEqual(['run_1', prompt, failed![2], expect.objectContaining({ attachments: ['/home/alice/totals.png'] })])
    show('run_2')
    expect(await box()).toHaveProperty('value', 'Other session')
    show('run_1')
    expect(await box()).toHaveProperty('value', '')
    expect(screen.queryByRole('button', { name: /Remove attached image/ })).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('waits for a send that outlives its composer, so nothing is added to it or sent twice', async () => {
    let settle = { resolve: (_: typeof sent) => {}, reject: (_: Error) => {} }
    const pending = () => new Promise<typeof sent>((resolve, reject) => { settle = { resolve, reject } })
    vi.mocked(api.runInject).mockReset().mockImplementationOnce(pending).mockImplementationOnce(pending)
    openBesideAnotherRun()
    await userEvent.type(await box(), 'Round the totals')
    await userEvent.click(screen.getByRole('button', { name: 'Send' }))
    show('run_2')
    show('run_1')
    const waiting = await box()
    expect(waiting).toMatchObject({ value: 'Round the totals', readOnly: true })
    expect(screen.getByRole('button', { name: 'Sending…' })).toHaveProperty('disabled', true)
    expect(screen.getByLabelText('Choose files to attach')).toHaveProperty('disabled', true)
    fireEvent.keyDown(waiting, { key: 'Enter' })
    act(() => settle.resolve(sent))
    await waitFor(() => expect(waiting).toMatchObject({ value: '', readOnly: false }))
    expect(api.runInject).toHaveBeenCalledTimes(1)

    await userEvent.type(waiting, 'Update the docs')
    await userEvent.click(screen.getByRole('button', { name: 'Send' }))
    show('run_2')
    show('run_1')
    expect(await box()).toMatchObject({ value: 'Update the docs', readOnly: true })
    act(() => settle.reject(new Error('acphost: agent connection closed')))
    expect((await screen.findByRole('alert')).textContent).toContain('acphost: agent connection closed')
    expect(await box()).toMatchObject({ value: 'Update the docs', readOnly: false })
  })

  it('refuses an image only when a live agent says it takes none', async () => {
    const ack = (live: boolean) => act(() => useStore.getState().acpAck('run_1', { ok: true, seq: 0, replay: 0, epoch: 0, live, has_control: true, state: live ? state() : undefined }))
    const unsupported = 'This agent does not support image prompts.'
    open()
    acpSocket().open(lease)
    await userEvent.type(await box(), 'Round the totals')
    await userEvent.upload(screen.getByLabelText('Choose files to attach'), new File(['png'], 'totals.png', { type: 'image/png' }))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Send' })).toHaveProperty('disabled', false))
    ack(false)
    expect(screen.queryByText(unsupported)).toBeNull()
    const refusal = 'scheduler: the Enhanced agent is not running'
    vi.mocked(api.runInject).mockClear().mockRejectedValueOnce(new Error(refusal))
    await userEvent.click(screen.getByRole('button', { name: 'Send' }))
    expect((await screen.findByRole('alert')).textContent).toContain(refusal)
    expect(vi.mocked(api.runInject).mock.calls[0]![3]).toMatchObject({ attachments: ['/home/alice/.cloudfield/uploads/image.png'] })
    ack(true)
    expect(screen.getByText(unsupported)).toBeDefined()
    expect(screen.getByRole('button', { name: 'Send' })).toHaveProperty('disabled', true)
  })

  it('waits for an upload that outlives its composer, so a resent prompt keeps its attachment and key', async () => {
    let uploaded = (_: { path: string }) => {}
    vi.mocked(api.uploadTerminalImage).mockReset().mockReturnValueOnce(new Promise((resolve) => { uploaded = resolve }))
    openBesideAnotherRun()
    await userEvent.type(await box(), 'Round the totals')
    await userEvent.upload(screen.getByLabelText('Choose files to attach'), new File(['png'], 'totals.png', { type: 'image/png' }))
    show('run_2')
    show('run_1')
    await box()
    expect(screen.getByText('Uploading…')).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Retry upload' })).toBeNull()
    expect(screen.getByLabelText('Choose files to attach')).toHaveProperty('disabled', true)
    act(() => uploaded({ path: '/home/alice/totals.png' }))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Send' })).toHaveProperty('disabled', false))
    expect(api.uploadTerminalImage).toHaveBeenCalledTimes(1)

    const uncertain = { message: roomMessage({ id: 'm', kind: 'steer_request', state: 'uncertain' as const }), receipt: 'uncertain' as const }
    vi.mocked(api.runInject).mockReset().mockResolvedValueOnce(uncertain).mockResolvedValueOnce(sent)
    await userEvent.click(screen.getByRole('button', { name: 'Send' }))
    expect((await screen.findByRole('alert')).textContent).toContain('Delivery is uncertain')
    await userEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(screen.getByRole('combobox', { name: 'Message the agent' })).toHaveProperty('value', ''))
    const [first, resent] = vi.mocked(api.runInject).mock.calls
    expect(first![3]).toMatchObject({ attachments: ['/home/alice/totals.png'] })
    expect(resent).toEqual(first)
  })

  it('uploads a file that is not an image as a file and sends its path', async () => {
    open()
    acpSocket().open(lease)
    await userEvent.type(await box(), 'Read the notes')
    await userEvent.upload(screen.getByLabelText('Choose files to attach'), new File(['notes'], 'notes.txt', { type: 'text/plain' }))
    expect(await screen.findByRole('button', { name: 'Remove attached file 1: notes.txt' })).toBeDefined()
    expect(screen.getByText('5 B')).toBeDefined()
    expect(api.uploadTerminalFile).toHaveBeenLastCalledWith(expect.objectContaining({ name: 'notes.txt' }), 'run_1')
    await userEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(api.runInject).toHaveBeenLastCalledWith('run_1', 'Read the notes', expect.any(String), expect.objectContaining({
      attachments: [`/home/alice/.cloudfield/terminal-files/${'0'.repeat(32)}/notes.txt`],
    })))
  })

  it('shows a veil while files are dragged over the box and attaches them when dropped', async () => {
    vi.mocked(api.uploadTerminalFile).mockClear()
    open()
    acpSocket().open(lease)
    const field = await box()
    const files = [new File(['a'], 'a.txt', { type: 'text/plain' }), new File(['b'], 'b.txt', { type: 'text/plain' })]
    const dataTransfer = { types: ['Files'], items: files.map(() => ({ kind: 'file' })), files }

    fireEvent.dragEnter(field, { dataTransfer })
    expect(screen.getByText('Drop to attach 2 files')).toBeDefined()
    expect(document.activeElement).not.toBe(screen.getByText('Drop to attach 2 files'))

    fireEvent.dragLeave(field, { dataTransfer })
    expect(screen.queryByText('Drop to attach 2 files')).toBeNull()

    fireEvent.dragEnter(field, { dataTransfer })
    fireEvent.dragEnd(field, { dataTransfer })
    expect(screen.queryByText('Drop to attach 2 files')).toBeNull()
    expect(api.uploadTerminalFile).not.toHaveBeenCalled()

    fireEvent.dragEnter(field, { dataTransfer })
    fireEvent.drop(field, { dataTransfer })
    expect(screen.queryByText('Drop to attach 2 files')).toBeNull()
    expect(await screen.findByRole('button', { name: 'Remove attached file 2: b.txt' })).toBeDefined()
    expect(api.uploadTerminalFile).toHaveBeenCalledTimes(2)
  })

  it('leaves a text drag over the box alone', async () => {
    open()
    acpSocket().open(lease)
    fireEvent.dragEnter(await box(), { dataTransfer: { types: ['text/plain'], items: [{ kind: 'string' }], files: [] } })
    expect(screen.queryByText(/Drop to attach/)).toBeNull()
  })

  it('offers a restored partial command its suggestions again, and follows the selection', async () => {
    useStore.getState().upsertRun(run({ id: 'run_2', mode: 'acp', acp: true }))
    const view = open()
    const withCommands = { ...lease, state: state({ commands: [{ name: 'help', description: 'List commands' }] }) }
    acpSocket().open(withCommands)
    await userEvent.type(await box(), '/hel')
    expect(screen.getByRole('option', { name: /\/help/ })).toBeDefined()
    view.rerender(<View params={{ runId: 'run_2', view: 'session' }} />)
    view.rerender(<View params={{ runId: 'run_1', view: 'session' }} />)
    acpSocket().open(withCommands)
    const restored = await box()
    expect(screen.queryByRole('option')).toBeNull()
    act(() => restored.focus())
    expect(screen.getByRole('option', { name: /\/help/ })).toBeDefined()
    await userEvent.keyboard('{Home}')
    expect(screen.queryByRole('option')).toBeNull()
    await userEvent.keyboard('{End}')
    expect(screen.getByRole('option', { name: /\/help/ })).toBeDefined()
  })

  it('says at once why a press while the stream opens does nothing', async () => {
    vi.mocked(api.runInject).mockClear().mockResolvedValue(sent)
    open()
    const field = await box()
    expect(field.getAttribute('placeholder')).not.toBe('Connecting to the agent…')
    await userEvent.type(field, 'Hi{Enter}')
    expect(field.getAttribute('placeholder')).toBe('Connecting to the agent…')
    expect(api.runInject).not.toHaveBeenCalled()
  })

  it.each(['reconnecting', 'offline'] as const)('keeps the message box and its focus while the stream is %s, and sends nothing until it is live', async (down) => {
    vi.mocked(api.runInject).mockClear().mockResolvedValue(sent)
    open()
    // The first connect's look waits out a blip.
    const opening = await box()
    expect(opening.getAttribute('placeholder')).not.toBe('Connecting to the agent…')
    await waitFor(() => expect(opening.getAttribute('placeholder')).toBe('Connecting to the agent…'))
    acpSocket().open(lease)
    const field = await box()
    const placeholder = 'Message the agent, / for commands, @ for files'
    await waitFor(() => expect(field.getAttribute('placeholder')).toBe(placeholder))
    const footer = screen.getByRole('button', { name: 'Send' }).closest('div')!.parentElement!
    const footerElements = footer.querySelectorAll('*').length
    await userEvent.type(field, 'Round')
    act(() => useStore.getState().acpStream('run_1', down))
    expect(document.activeElement).toBe(field)
    expect(field.getAttribute('placeholder')).toBe(reconnecting)
    await userEvent.keyboard(' the totals')
    expect(field).toHaveProperty('value', 'Round the totals')
    expect(waits()).toHaveLength(1)
    expect(waits()[0]!.className).toBe('sr-only')
    expect(footer.contains(waits()[0]!)).toBe(false)
    const why = document.getElementById(field.getAttribute('aria-describedby')!)!
    expect(why.textContent).toBe(reconnecting)
    expect(why.className, 'never a line under the box; the tooltip below shows it').toBe('sr-only')
    expect(footer.querySelectorAll('*')).toHaveLength(footerElements)
    expect(screen.getByRole('button', { name: 'Send' })).toHaveProperty('disabled', true)
    await userEvent.hover(screen.getByRole('button', { name: 'Send' }).parentElement!)
    expect((await screen.findByRole('tooltip')).textContent).toContain(reconnecting)
    await userEvent.unhover(screen.getByRole('button', { name: 'Send' }).parentElement!)
    expect(screen.getByLabelText('Choose files to attach')).toHaveProperty('disabled', true)
    await userEvent.keyboard('{Enter}{Control>}{Shift>}{Enter}{/Shift}{/Control}')
    expect(api.runInject).not.toHaveBeenCalled()
    expect(field).toHaveProperty('value', 'Round the totals')
    act(() => useStore.getState().acpStream('run_1', 'live'))
    expect(waits()).toHaveLength(0)
    expect(why.className).toBe('sr-only')
    expect(field.getAttribute('placeholder')).toBe(placeholder)
    await userEvent.keyboard('{Enter}')
    await waitFor(() => expect(api.runInject).toHaveBeenCalledWith('run_1', 'Round the totals', expect.any(String), expect.anything()))
  })

  it('says once why sending waits for an empty, blank and image-only draft, and keeps the running turn\'s pill', async () => {
    vi.mocked(api.uploadTerminalImage).mockReset().mockResolvedValue({ path: '/home/alice/totals.png' })
    open()
    acpSocket().open({ ...lease, state: state({ prompt_images: true, turn_in_flight: true, steering: true }) }, [item('turn_start', 1)])
    const field = await box()
    drop('reconnecting')
    expect(waits()).toHaveLength(1)
    expect(document.getElementById(field.getAttribute('aria-describedby')!)!.className).toBe('sr-only')
    expect(screen.getByRole('button', { name: 'Interrupt the agent' })).toHaveProperty('disabled', true)
    await userEvent.type(field, '   ')
    expect(waits()).toHaveLength(1)
    drop('live')
    await userEvent.clear(field)
    await userEvent.upload(screen.getByLabelText('Choose files to attach'), new File(['png'], 'totals.png', { type: 'image/png' }))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Steer' })).toHaveProperty('disabled', false))
    drop('reconnecting')
    expect(waits()).toHaveLength(1)
    expect(screen.getByRole('button', { name: 'Steer' })).toHaveProperty('disabled', true)
  })

  it('keeps the closed strip of a session that waits on a request through a reconnect', async () => {
    open()
    acpSocket().open({ ...lease, state: state({ turn_in_flight: true, pending: [permission] }) }, [item('turn_start', 1)])
    expect(await screen.findByText(strip)).toBeDefined()
    for (const stream of ['reconnecting', 'live'] as const) {
      drop(stream)
      expect(screen.getByText(strip)).toBeDefined()
      expect(screen.queryByRole('combobox', { name: 'Message the agent' })).toBeNull()
      expect(screen.getByRole('button', { name: 'Interrupt the agent' })).toHaveProperty('disabled', stream !== 'live')
      expect(waits()).toHaveLength(stream === 'live' ? 0 : 1)
    }
  })

  it('opens a session that waits on a request with the closed strip', async () => {
    useStore.getState().acpAck('run_1', { ok: true, seq: 0, replay: 0, epoch: 0, live: true, has_control: false, state: state({ pending: [permission] }) })
    open()
    expect(useStore.getState().acpSessions.run_1!.stream).not.toBe('live')
    expect(screen.getByText(strip)).toBeDefined()
    expect(screen.queryByRole('combobox', { name: 'Message the agent' })).toBeNull()
  })

  it('keeps a watcher\'s Send arrow while a turn runs through a reconnect', async () => {
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue(occupiedRoom)
    open({ member_id: bob.id, controller_member_id: bob.id })
    acpSocket().open({ has_control: false, state: state({ turn_in_flight: true, steering: true }) }, [item('turn_start', 1)])
    const field = await box()
    const pills = () => ['Send', 'Interrupt the agent', 'Steer'].filter((name) => screen.queryByRole('button', { name }))
    expect(pills()).toEqual(['Send'])
    drop('reconnecting')
    expect(pills()).toEqual(['Send'])
    await userEvent.type(field, 'Check the totals')
    expect(pills()).toEqual(['Send'])
    expect(screen.getByRole('button', { name: 'Send' })).toHaveProperty('disabled', true)
    drop('live')
    expect(screen.getByRole('button', { name: 'Send' })).toHaveProperty('disabled', false)
  })

  it.each([
    ['Stop waiting for background work', state({ background: true, tasks: [{ id: 'bg1', holds: true }] }), ''],
    ['Queue', state({ turn_in_flight: true }), 'Then the docs'],
  ])('keeps the controller\'s %s pill, disabled, through a reconnect', async (name, session, draft) => {
    open()
    acpSocket().open({ ...lease, state: session })
    if (draft) await userEvent.type(await box(), draft)
    const pill = () => screen.getByRole('button', { name })
    await waitFor(() => expect(pill()).toHaveProperty('disabled', false))
    drop('reconnecting')
    expect(pill()).toHaveProperty('disabled', true)
    drop('live')
    expect(pill()).toHaveProperty('disabled', false)
  })

  it('keeps the draft through the run\'s views, a reconnect, an event-log restart and a switch to Standard', async () => {
    const view = open()
    acpSocket().open(lease)
    await userEvent.type(await box(), prompt)
    view.rerender(<View params={{ runId: 'run_1', view: 'terminal' }} />)
    view.rerender(<View params={{ runId: 'run_1', view: 'session', focus: 'composer' }} />)
    expect(await box()).toHaveProperty('value', prompt)
    act(() => useStore.getState().acpStream('run_1', 'reconnecting'))
    expect(await box()).toHaveProperty('value', prompt)
    act(() => useStore.getState().acpStream('run_1', 'live'))
    expect(await box()).toHaveProperty('value', prompt)
    act(() => useStore.getState().resetSeq())
    acpSocket().open(lease)
    expect(await box()).toHaveProperty('value', prompt)
    act(() => useStore.getState().upsertRun(run({ mode: 'tui', acp: false })))
    expect(await screen.findByRole('textbox', { name: 'Message the agent' })).toHaveProperty('value', prompt)
  })
})

describe('Enhanced multiplayer controls', () => {
  const watchedRoom = { ...occupiedRoom, controller: undefined, watchers: [alice.id, bob.id] }

  it('keeps the controller identity tied to the acknowledged lease while presence catches up', async () => {
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue({ ...occupiedRoom, watchers: [alice.id, bob.id] })
    open()
    const session = acpSocket().open({ has_control: true, control_generation: 4 })
    const controls = within(await screen.findByRole('group', { name: 'Multiplayer controls' }))
    const mine = within(controls.getByRole('group', { name: 'Session controller' }))
    expect(await mine.findByText('You control')).toBeDefined()
    expect(mine.getByRole('img', { name: alice.display_name })).toBeDefined()
    expect(controls.getByRole('button', { name: 'Release' })).toBeDefined()
    session.send({ type: 'control', has_control: false, control_generation: 4, revocation_reason: 'takeover' })
    await waitFor(() => expect(mine.getByRole('img', { name: bob.display_name })).toBeDefined())
    expect(mine.getByText('Bob controls')).toBeDefined()
    expect(mine.queryByRole('img', { name: alice.display_name })).toBeNull()
    expect(controls.queryByRole('button', { name: 'Release' })).toBeNull()
    expect(controls.getByRole('button', { name: 'Request control' })).toBeDefined()
  })

  it('lets an owner alone release control from More', async () => {
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue({ ...watchedRoom, watchers: [alice.id] })
    open()
    const session = acpSocket().open({ has_control: true, control_generation: 4 })
    await waitFor(() => expect(useStore.getState().roomStatus.run_1).toBeDefined())
    await userEvent.click(await screen.findByRole('button', { name: 'More' }))
    await userEvent.click(await screen.findByRole('menuitem', { name: 'Release control' }))
    expect(session.socket.frames().at(-1)).toMatchObject({ type: 'control', write: false, control_generation: 4 })
  })

  it('hides the controls from an owner alone in the session', async () => {
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue({ ...watchedRoom, watchers: [alice.id] })
    open()
    acpSocket().open({ has_control: true, control_generation: 4 })
    await waitFor(() => expect(useStore.getState().roomStatus.run_1).toBeDefined())
    await screen.findByRole('combobox', { name: 'Message the agent' })
    expect(screen.queryByRole('group', { name: 'Multiplayer controls' })).toBeNull()
    act(() => useStore.getState().acpStream('run_1', 'reconnecting'))
    expect(within(screen.getByRole('group', { name: 'Multiplayer controls' })).getByText('Reconnecting')).toBeDefined()
  })

  it('names a hold in another session, and asks it with one click', async () => {
    const acquired = '2026-10-08T11:00:00Z'
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue({
      ...occupiedRoom, controller: { member_id: alice.id, control_session_id: 'acp-session-other', connected: true, acquired_at: acquired },
    })
    open()
    acpSocket().open({ has_control: false })
    const controls = within(await screen.findByRole('group', { name: 'Multiplayer controls' }))
    expect(await controls.findByText('Your other tab controls')).toBeDefined()
    const mine = controls.getByRole('group', { name: 'Session controller' })
    expect(mine.title).toBe(`Your other tab controls since ${clockTime(acquired)}`)
    expect(within(mine).getByRole('img', { name: alice.display_name })).toBeDefined()
    expect(controls.getByRole('button', { name: 'Request control' })).toBeDefined()
  })

  it('offers Take control as soon as the run says the lease is free, before presence catches up', async () => {
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue(occupiedRoom)
    open({ member_id: bob.id, controller_member_id: bob.id })
    acpSocket().open({ has_control: false })
    const controls = within(await screen.findByRole('group', { name: 'Multiplayer controls' }))
    expect(await controls.findByRole('button', { name: 'Request control' })).toBeDefined()
    act(() => useStore.getState().applyRunController('run_1', '', bob.id))
    expect(controls.getByRole('button', { name: 'Take control' })).toBeDefined()
    expect(controls.getByText('Nobody controls')).toBeDefined()
    expect(useStore.getState().roomStatus.run_1?.controller?.member_id).toBe(bob.id)
  })

  it('lets the connection word stand in for "(last known)" and the watchers while the stream is down', async () => {
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue({ ...occupiedRoom, watchers: [alice.id, bob.id, 'mem_carol'] })
    open({ member_id: bob.id, controller_member_id: bob.id })
    acpSocket().open({ has_control: false })
    const controls = within(await screen.findByRole('group', { name: 'Multiplayer controls' }))
    expect(await controls.findByRole('button', { name: /^Watching: / })).toBeDefined()
    act(() => useStore.getState().acpStream('run_1', 'reconnecting'))
    expect(controls.getByText('Bob controls')).toBeDefined()
    expect(controls.getByRole('group', { name: 'Session controller' }).title).toBe('Bob controls (last known)')
    expect(controls.getByText('Reconnecting')).toBeDefined()
    expect(controls.queryByRole('button', { name: /^Watching: / })).toBeNull()
  })

  /**
   * Lays the header row out as Chromium would, 8px a character it shows and 24px an icon button, with the reason taking
   * what the rest leaves; while the crumb shows, the row needs the reason's 96px floor too.
   * `resize` and `grow` tell the observers of the row, or of one of its parts, as a resize would.
   */
  function laidOut(initial: number) {
    let width = initial
    let grown = 0
    const header = () => document.querySelector<HTMLElement>('[data-slot=pane-header]')!
    const shown = (node: Element): number => {
      if (node.matches('.sr-only, .hidden, [data-slot=state-reason]')) return 0
      if (node.matches('[data-fold=text]') && header().className.includes('[data-fold=text]]:sr-only')) return 0
      if (node.matches('[data-fold=crumb]') && header().className.includes('[data-fold=crumb]]:hidden')) return 0
      if (node.matches('[data-fold=layout]') && header().className.includes('[data-fold=layout]]:sr-only')) return 0
      if (node.matches('[data-fold=chips]') && header().className.includes('[data-fold=chips]]:hidden')) return 0
      const inner = [...node.childNodes].reduce((sum, child) => sum + (child instanceof Element ? shown(child) : 8 * child.textContent!.length), 0)
      return inner === 0 && node.matches('button') ? 24 : inner
    }
    const content = () => shown(header()) + grown
    const yielding = () => !header().className.includes('[data-fold=crumb]]:hidden')
    const needs = () => content() + (yielding() ? 96 : 0)
    const row = (node: Element) => node.matches('[data-slot=pane-header]')
    vi.spyOn(Element.prototype, 'clientWidth', 'get').mockImplementation(function (this: Element) { return row(this) ? width : 0 })
    vi.spyOn(Element.prototype, 'scrollWidth', 'get').mockImplementation(function (this: Element) { return row(this) ? Math.max(width, content()) : 0 })
    vi.spyOn(HTMLElement.prototype, 'offsetWidth', 'get').mockImplementation(function (this: HTMLElement) {
      return this.matches('[data-slot=state-reason]') ? Math.max(0, width - content()) : 0
    })
    const observers = new Set<{ callback: ResizeObserverCallback; targets: Element[] }>()
    vi.stubGlobal('ResizeObserver', class {
      readonly targets: Element[] = []
      constructor(readonly callback: ResizeObserverCallback) {
        observers.add(this)
      }
      observe(target: Element) {
        this.targets.push(target)
      }
      unobserve() {}
      disconnect() {
        observers.delete(this)
      }
    })
    const resized = (target: Element) => act(() => [...observers].filter(({ targets }) => targets.includes(target)).forEach((observer) => {
      observer.callback(observer.targets.map((node) => ({ target: node, contentRect: node.getBoundingClientRect() }) as ResizeObserverEntry), observer as unknown as ResizeObserver)
    }))
    const resize = (to: number) => {
      width = to
      resized(header())
    }
    return {
      needs,
      spare: () => width - needs(),
      resize,
      grow(part: Element, by: number) {
        grown += by
        resized(part)
      },
      /** Narrows the row to a pixel under what it needs, a fold at a time, until `done`. */
      narrowUntil(done: () => boolean) {
        for (let i = 0; i < 8 && !done(); i++) resize(needs() - 1)
        expect(done()).toBe(true)
      },
    }
  }
  /** The words beside the controller's avatar. */
  const shownWords = () => screen.getByRole('group', { name: 'Session controller' }).querySelector(':scope > span:not([role=img]):not(.sr-only)')?.textContent ?? ''
  const folds = () => ({
    crumb: document.querySelector('[data-slot=pane-header]')!.className.includes('[data-fold=crumb]]:hidden'),
    pile: !screen.queryByRole('button', { name: /^Watching: / }),
    text: document.querySelector('[data-slot=pane-header]')!.className.includes('[data-fold=text]]:sr-only'),
    words: shownWords(),
  })

  it('folds the parent crumb, the watchers, the row\'s words, then the controller\'s words a step at a time, and brings each back, last folded first', async () => {
    const row = laidOut(2000)
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue({ ...occupiedRoom, watchers: [alice.id, bob.id, 'mem_carol'] })
    open({ member_id: bob.id, controller_member_id: bob.id })
    acpSocket().open({ has_control: false })
    await screen.findByRole('button', { name: /^Watching: / })
    const steps = [folds()]
    const needed = [row.needs()]
    for (let i = 0; i < 8 && steps.at(-1)!.words !== ''; i++) {
      row.resize(row.needs() - 1)
      steps.push(folds())
      needed.push(row.needs())
    }
    expect(steps).toEqual([
      { crumb: false, pile: false, text: false, words: 'Bob controls' },
      { crumb: true, pile: false, text: false, words: 'Bob controls' },
      { crumb: true, pile: true, text: false, words: 'Bob controls' },
      { crumb: true, pile: true, text: true, words: 'Bob controls' },
      { crumb: true, pile: true, text: true, words: 'Bob' },
      { crumb: true, pile: true, text: true, words: '' },
    ])
    // A part comes back once the row has 2px more than it took.
    for (let i = steps.length - 2; i >= 0; i--) {
      row.resize(needed[i]! + 2)
      expect(folds()).toEqual(steps[i + 1])
      row.resize(needed[i]! + 3)
      expect(folds()).toEqual(steps[i])
    }
  })

  it('gives the session title no room in the toolbar, so a long one leaves the panel bar and Layout theirs', async () => {
    const row = laidOut(2000)
    open()
    acpSocket().open({ has_control: false })
    await screen.findByRole('group', { name: 'Panels' })
    const needed = row.needs()
    act(() => useStore.getState().upsertRun(run({ mode: 'acp', acp: true, title: 'a session title long enough on its own to push the panel bar out of a narrow tile' })))
    expect(screen.getByRole('heading', { level: 1 }).textContent).toContain('a session title long enough')
    expect(row.needs()).toBe(needed)
  })

  it('lets the account line truncate only once every other part has folded', async () => {
    const row = laidOut(2000)
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue({ ...occupiedRoom, watchers: [alice.id, bob.id, 'mem_carol'] })
    open({ member_id: bob.id, controller_member_id: bob.id, account_member_id: bob.id, account_login: 'lgn-work0001', account_login_name: 'Work' })
    acpSocket().open({ has_control: false })
    const line = await screen.findByText(/login Work$/)
    row.narrowUntil(() => folds().words === '')
    row.narrowUntil(() => document.querySelector('[data-slot=pane-header]')!.className.includes('[data-fold=chips]]:hidden'))
    expect(line.className).toContain('shrink-0')
    row.resize(row.needs() - 1)
    expect(line.className).toContain('min-w-0')
    row.resize(row.needs() + 3)
    expect(line.className).toContain('shrink-0')
  })

  it('drops the line naming your own login first, whole, and brings it back last', async () => {
    const row = laidOut(2000)
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue({ ...occupiedRoom, watchers: [alice.id, bob.id, 'mem_carol'] })
    open({ member_id: bob.id, controller_member_id: bob.id, account_member_id: alice.id, account_login: 'lgn-work0001', account_login_name: 'Work' })
    acpSocket().open({ has_control: false })
    await screen.findByText('On your account, login Work')
    await screen.findByRole('button', { name: /^Watching: / })
    const needed = row.needs()
    row.resize(needed - 1)
    expect(screen.queryByText('On your account, login Work')).toBeNull()
    expect(folds().pile).toBe(false)
    row.resize(needed + 2)
    expect(screen.queryByText('On your account, login Work')).toBeNull()
    row.resize(needed + 3)
    expect(screen.getByText('On your account, login Work')).toBeDefined()
  })

  it('folds again from the start when the session moves off your own login', async () => {
    const row = laidOut(2000)
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue({ ...occupiedRoom, watchers: [alice.id, bob.id, 'mem_carol'] })
    open({ member_id: bob.id, controller_member_id: bob.id, account_member_id: alice.id, account_login: 'lgn-work0001', account_login_name: 'Work' })
    acpSocket().open({ has_control: false })
    await screen.findByText('On your account, login Work')
    await screen.findByRole('button', { name: /^Watching: / })
    row.resize(row.needs() - 1)
    expect(screen.queryByText('On your account, login Work')).toBeNull()
    act(() => useStore.getState().applyRunAccount('run_1', { account_member_id: bob.id, previous_account_member_id: alice.id, requested_account_member_id: alice.id, login: 'lgn-work0002', login_name: 'Work' }))
    expect(screen.getByText("On Bob's account, login Work")).toBeDefined()
    expect(row.spare()).toBeGreaterThanOrEqual(0)
    expect(screen.getByRole('group', { name: 'Panels' })).toBeDefined()
  })

  it('folds multiplayer controls that appear after the row, and again when their words grow', async () => {
    const row = laidOut(2000)
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue({ ...watchedRoom, watchers: [alice.id] })
    open()
    acpSocket().open({ has_control: true, control_generation: 4 })
    await waitFor(() => expect(useStore.getState().roomStatus.run_1).toBeDefined())
    row.resize(row.needs() + 240)
    act(() => useStore.getState().acpStream('run_1', 'reconnecting'))
    const controls = screen.getByRole('group', { name: 'Multiplayer controls' })
    expect(row.spare()).toBeGreaterThanOrEqual(0)
    expect(folds()).toMatchObject({ pile: true })
    const before = folds()
    const action = () => within(controls).getByRole('button', { name: 'Take control' })
    expect(action().classList.contains('hidden')).toBe(false)
    row.grow(controls, row.spare() + 1)
    expect(row.spare()).toBeGreaterThanOrEqual(0)
    // The stream being down already hides the pile, so the pile's step takes the action and leaves every word.
    expect(action().classList.contains('hidden')).toBe(true)
    expect(folds()).toEqual(before)
  })

  it('shows a name whole or not at all, in a group that never narrows', async () => {
    const row = laidOut(2000)
    useStore.setState({ members: { [alice.id]: alice, [bob.id]: { ...bob, display_name: 'Roberta Example' } } })
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue(occupiedRoom)
    open({ member_id: bob.id, controller_member_id: bob.id })
    acpSocket().open({ has_control: false })
    await screen.findByText('Roberta Example controls')
    const group = screen.getByRole('group', { name: 'Multiplayer controls' })
    expect(group.className).toContain('whitespace-nowrap')
    expect(group.className).not.toContain('min-w-0')
    row.narrowUntil(() => shownWords() === 'Roberta Example')
    expect(group.querySelector('.truncate')).toBeNull()
    row.resize(row.needs() - 1)
    expect(shownWords()).toBe('')
  })

  it('folds the words to the controller\'s name, keeping the avatar and the sentence for screen readers', async () => {
    const row = laidOut(2000)
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue(occupiedRoom)
    open({ member_id: bob.id, controller_member_id: bob.id })
    acpSocket().open({ has_control: false })
    const mine = await screen.findByRole('group', { name: 'Session controller' })
    await waitFor(() => expect(useStore.getState().roomStatus.run_1).toBeDefined())
    row.narrowUntil(() => shownWords() === 'Bob')
    expect(within(mine).getByText('Bob controls').className).toContain('sr-only')
    expect(within(mine).getByRole('img', { name: bob.display_name })).toBeDefined()
  })

  it('keeps the ringed avatar alone on a row too tight for the name, and drops it too with the stream down', async () => {
    const row = laidOut(2000)
    useStore.setState({ members: { [alice.id]: alice, [bob.id]: { ...bob, display_name: 'Roberta Example' } } })
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue(occupiedRoom)
    open({ member_id: bob.id, controller_member_id: bob.id })
    acpSocket().open({ has_control: false })
    const mine = await screen.findByRole('group', { name: 'Session controller' })
    await waitFor(() => expect(useStore.getState().roomStatus.run_1).toBeDefined())
    row.narrowUntil(() => within(mine).queryByText('Roberta Example controls')?.className === 'sr-only' && shownWords() === '')
    expect(within(mine).getByRole('img', { name: 'Roberta Example' })).toBeDefined()
    expect(mine.title).toBe('Roberta Example controls')
    act(() => useStore.getState().acpStream('run_1', 'reconnecting'))
    row.narrowUntil(() => mine.className.includes('sr-only'))
    expect(within(mine).queryByRole('img')).toBeNull()
    expect(within(screen.getByRole('group', { name: 'Multiplayer controls' })).getByText('Reconnecting')).toBeDefined()
  })

  it('drops "Nobody" on a tight row and lets Take control say it', async () => {
    const row = laidOut(2000)
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue(watchedRoom)
    open({ member_id: bob.id, controller_member_id: '' })
    acpSocket().open({ has_control: false })
    const mine = await screen.findByRole('group', { name: 'Session controller' })
    await within(mine).findByText('Nobody controls')
    row.narrowUntil(() => shownWords() === 'Nobody')
    row.resize(row.needs() - 1)
    expect(within(mine).getByText('Nobody controls').className).toContain('sr-only')
    expect(shownWords()).toBe('')
    expect(within(mine).queryByRole('img')).toBeNull()
    expect(within(screen.getByRole('group', { name: 'Multiplayer controls' })).getByRole('button', { name: 'Take control' })).toBeDefined()
  })

  it('keeps the countdown beside the asked controller\'s avatar once the words fold away, and folds it last', async () => {
    const row = laidOut(2000)
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue(occupiedRoom)
    open({ member_id: bob.id, controller_member_id: bob.id })
    const session = acpSocket().open({ has_control: false })
    await userEvent.click(await screen.findByRole('button', { name: 'Request control' }))
    const start = session.socket.frames().at(-1) as { takeover_id: string }
    receiveTakeover(session, 'review', { id: start.takeover_id, requester_member_id: alice.id, requester_session_id: String(session.header().control_session_id), holder_session_id: 'holder-session' })
    const mine = screen.getByRole('group', { name: 'Session controller' })
    await waitFor(() => expect(mine.textContent).toMatch(/Bob has \ds to answer$/))
    row.narrowUntil(() => /^has \ds$/.test(shownWords()))
    expect(within(mine).getByRole('img', { name: bob.display_name })).toBeDefined()
    expect(within(mine).getByText(/^Bob has \ds to answer$/).className).toContain('sr-only')
    row.resize(row.needs() - 1)
    expect(shownWords()).toBe('')
    expect(within(mine).getByRole('img', { name: bob.display_name })).toBeDefined()
    expect(screen.getByRole('button', { name: 'Cancel request' })).toBeDefined()
  })

  it('keeps the verb in the shortened words beside View only, so the controller never reads as the one who is view only', async () => {
    const row = laidOut(2000)
    useStore.setState({ info: { ...serverInfo, member: bob }, members: { [alice.id]: { ...alice, display_name: 'Alice Example' }, [bob.id]: bob } })
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue({ ...occupiedRoom, controller: { ...occupiedRoom.controller, member_id: alice.id } })
    open({ protected: true, controller_member_id: alice.id })
    acpSocket().open({ has_control: false })
    const mine = await screen.findByRole('group', { name: 'Session controller' })
    await waitFor(() => expect(useStore.getState().roomStatus.run_1).toBeDefined())
    // Presence that failed leaves "(last known)" for the short words to drop.
    act(() => useStore.setState({ roomStatusError: { run_1: 'presence is down' } }))
    expect(shownWords()).toBe('Alice Example controls (last known)')
    row.narrowUntil(() => shownWords() === 'Alice Example controls')
    expect(within(mine).getByRole('img', { name: 'Alice Example' })).toBeDefined()
    expect(within(screen.getByRole('group', { name: 'Multiplayer controls' })).getByText('View only')).toBeDefined()
  })

  it('drops the controller\'s avatar beside View only once the words fold away', async () => {
    const row = laidOut(2000)
    useStore.setState({ info: { ...serverInfo, member: bob }, members: { [alice.id]: { ...alice, display_name: 'Alice Example' }, [bob.id]: bob } })
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue({ ...occupiedRoom, controller: { ...occupiedRoom.controller, member_id: alice.id } })
    open({ protected: true, controller_member_id: alice.id })
    acpSocket().open({ has_control: false })
    const mine = await screen.findByRole('group', { name: 'Session controller' })
    await waitFor(() => expect(useStore.getState().roomStatus.run_1).toBeDefined())
    row.narrowUntil(() => mine.className.includes('sr-only'))
    expect(within(mine).queryByRole('img')).toBeNull()
    expect(within(screen.getByRole('group', { name: 'Multiplayer controls' })).getByText('View only')).toBeDefined()
  })

  it('leaves no dot to lead the row when a viewer\'s controller folds away beside View only', async () => {
    const row = laidOut(2000)
    useStore.setState({ info: { ...serverInfo, member: { ...bob, role: 'viewer' } }, members: { [alice.id]: { ...alice, display_name: 'Alice Example' }, [bob.id]: bob } })
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue({ ...occupiedRoom, controller: { ...occupiedRoom.controller, member_id: alice.id } })
    open({ controller_member_id: alice.id })
    acpSocket().open({ has_control: false })
    const mine = await screen.findByRole('group', { name: 'Session controller' })
    await waitFor(() => expect(useStore.getState().roomStatus.run_1).toBeDefined())
    row.narrowUntil(() => mine.className.includes('sr-only'))
    const controls = screen.getByRole('group', { name: 'Multiplayer controls' })
    expect(within(controls).getByText('View only')).toBeDefined()
    expect(controls.textContent).not.toContain('·')
  })

  it('shows nothing for a finished session nobody else watches', async () => {
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue({ ...watchedRoom, watchers: [alice.id] })
    open({ member_id: bob.id, status: 'completed' })
    await waitFor(() => expect(useStore.getState().roomStatus.run_1).toBeDefined())
    expect(screen.queryByRole('group', { name: 'Multiplayer controls' })).toBeNull()
  })

  it('releases the acknowledged lease without closing the session and remains reachable on Terminal', async () => {
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue(watchedRoom)
    const view = open()
    const session = acpSocket().open({ has_control: true, control_generation: 4 })
    const controls = await screen.findByRole('group', { name: 'Multiplayer controls' })
    await userEvent.click(await within(controls).findByRole('button', { name: 'Release' }))
    const request = session.socket.frames().at(-1) as { request_id: number }
    expect(request).toMatchObject({ type: 'control', write: false, control_generation: 4 })
    session.send({ type: 'control', request_id: request.request_id, ok: true, has_control: false, control_generation: 4 })
    expect(await within(controls).findByRole('button', { name: 'Take control' })).toBeDefined()
    expect(within(controls).getByText('Nobody controls')).toBeDefined()
    const View = lookupRoute('run')!
    view.rerender(<View params={{ runId: 'run_1', view: 'terminal' }} />)
    expect(screen.getByText('No agent terminal')).toBeDefined()
    expect(within(screen.getByRole('group', { name: 'Multiplayer controls' })).getByRole('button', { name: 'Take control' })).toBeDefined()
    expect(session.socket.closed).toBe(false)
  })

  it('opens Details at the people card from the watching pile', async () => {
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue({ ...occupiedRoom, watchers: [alice.id, bob.id, 'mem_carol', 'mem_dan', 'mem_erin', 'mem_fay'] })
    open({ member_id: bob.id, controller_member_id: bob.id })
    acpSocket().open({ has_control: false })
    const pile = await screen.findByRole('button', { name: /^Watching: / })
    expect(pile.textContent).toContain('+1')
    await userEvent.click(pile)
    await waitFor(() => expect(document.activeElement?.closest('#details-people')).not.toBeNull())
  })

  it('names the teammate asking for control on the holder progress line and dialog', async () => {
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue(watchedRoom)
    open()
    const session = acpSocket().open({ has_control: true, control_generation: 4 })
    await screen.findByRole('button', { name: 'Release' })
    receiveTakeover(session, 'holding')
    expect(await screen.findByRole('progressbar', { name: 'Bob asks for control' })).toBeDefined()
    expect(within(screen.getByRole('group', { name: 'Session controller' })).getByText('Bob asks for control')).toBeDefined()
    receiveTakeover(session, 'review')
    await screen.findByRole('alertdialog', { name: 'Bob asks for control' })
    expect(screen.queryByRole('progressbar', { name: 'Bob asks for control' })).toBeNull()
  })

  it('keeps the holder from releasing while a teammate\'s request waits for the dialog', async () => {
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue(watchedRoom)
    open()
    const session = acpSocket().open({ has_control: true, control_generation: 4 })
    const release = await screen.findByRole('button', { name: 'Release' })
    receiveTakeover(session, 'holding')
    await waitFor(() => expect(release.getAttribute('aria-disabled')).toBe('true'))
    await userEvent.click(release)
    expect(session.socket.frames()).not.toContainEqual(expect.objectContaining({ type: 'control', write: false }))
  })

  it('claims free Enhanced control on click and waits for this tab’s grant even after the controller event names me', async () => {
    useStore.setState({ info: { ...serverInfo, member: bob } })
    vi.mocked(api.runInject).mockClear().mockResolvedValueOnce({ message: roomMessage({ actor_id: bob.id, kind: 'steer_request', body: 'go' }) })
    open({ controller_member_id: '' })
    const session = acpSocket().open()
    const box = await screen.findByRole('combobox', { name: 'Message the agent' })
    act(() => box.focus())
    expect(session.socket.frames()).toHaveLength(1)
    await userEvent.click(box)
    expect(session.socket.frames().at(-1)).toEqual({ type: 'control', write: true, request_id: 1 })
    act(() => useStore.getState().applyRunController('run_1', bob.id))
    await userEvent.keyboard('go{Enter}')
    expect(session.socket.frames().slice(1)).toHaveLength(1)
    expect(api.runInject).not.toHaveBeenCalled()
    session.send({ type: 'control', request_id: 1, ok: true, has_control: true, control_generation: 7 })
    await waitFor(() => expect(box).toHaveProperty('value', ''))
    expect(api.runInject).toHaveBeenCalledTimes(1)
    expect(api.runInject).toHaveBeenCalledWith('run_1', 'go', expect.any(String), expect.objectContaining({
      steer: false, lease: { control_session_id: session.header().control_session_id, control_generation: 7 },
    }))
  })

  it('does not submit edits made after Enter while waiting for a lease', async () => {
    useStore.setState({ info: { ...serverInfo, member: bob } })
    vi.mocked(api.runInject).mockClear()
    open({ controller_member_id: '' })
    const session = acpSocket().open()
    const box = await screen.findByRole('combobox', { name: 'Message the agent' })
    await userEvent.type(box, 'review{Enter} only')
    session.send({ type: 'control', request_id: 1, ok: true, has_control: true, control_generation: 5 })
    expect(await screen.findByText(/draft changed while waiting for control/)).toBeDefined()
    expect(box).toHaveProperty('value', 'review only')
    expect(api.runInject).not.toHaveBeenCalled()
  })

  it('keeps a refused Enhanced send unsent through further edits and a later manual grant', async () => {
    useStore.setState({ info: { ...serverInfo, member: bob } })
    vi.mocked(api.runInject).mockClear()
    open({ controller_member_id: '' })
    const session = acpSocket().open()
    const box = await screen.findByRole('combobox', { name: 'Message the agent' })
    act(() => box.focus())
    await userEvent.keyboard('not yet{Enter}')
    expect(session.socket.frames().slice(1)).toEqual([{ type: 'control', write: true, request_id: 1 }])
    session.send({ type: 'control', request_id: 1, ok: false, error: 'Control is occupied' })
    expect(await screen.findByText(/Nothing was sent\. Your draft was kept/)).toBeDefined()
    await userEvent.keyboard('!')
    expect(session.socket.frames().slice(1)).toHaveLength(1)
    const controls = screen.getByRole('group', { name: 'Multiplayer controls' })
    await userEvent.click(within(controls).getByRole('button', { name: 'Take control' }))
    expect(session.socket.frames().at(-1)).toMatchObject({ type: 'control', write: true, request_id: 2 })
    session.send({ type: 'control', request_id: 2, ok: true, has_control: true, control_generation: 8 })
    await waitFor(() => expect(useStore.getState().acpSessions.run_1?.control?.has_control).toBe(true))
    expect(box).toHaveProperty('value', 'not yet!')
    expect(api.runInject).not.toHaveBeenCalled()
  })

  it.each([
    { member: alice.id, connected: true },
    { member: alice.id, connected: false },
    { member: bob.id, connected: false },
  ])('does not ask for a lease held by another tab or reserved for reconnect: %j', async ({ member, connected }) => {
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue({ ...occupiedRoom, controller: { ...occupiedRoom.controller, member_id: member, connected } })
    open({ member_id: bob.id, controller_member_id: member })
    const session = acpSocket().open()
    await userEvent.type(await screen.findByRole('combobox', { name: 'Message the agent' }), 'edit')
    expect(session.socket.frames().slice(1)).toEqual([])
    expect(screen.queryByText(/Sends a suggestion/) !== null).toBe(member !== alice.id)
  })

  it('requests a handoff to decide my suggestion when my other tab now controls the session', async () => {
    const queued = roomMessage({ actor_id: alice.id, kind: 'steer_request', body: 'Check the migration', state: 'queued', deliver_after: '2099-01-01T00:00:00Z' })
    vi.spyOn(api, 'runRoomList').mockResolvedValue({ messages: [queued] })
    // The run event already names my other tab; the presence poll still shows the previous holder.
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue({ ...occupiedRoom, controller: { ...occupiedRoom.controller, connected: false } })
    open({ member_id: bob.id, controller_member_id: alice.id })
    const session = acpSocket().open({ has_control: false })
    const chat = within(await screen.findByRole('log', { name: 'Chat' }))
    await userEvent.click(await chat.findByRole('button', { name: 'Take control to decide' }))
    expect(session.socket.frames().slice(1)).toEqual([expect.objectContaining({ type: 'takeover', action: 'start' })])
    expect(chat.queryByRole('button', { name: 'Approve' })).toBeNull()
    session.send({ type: 'control', ok: true, has_control: true, control_generation: 7 })
    expect(await chat.findByRole('button', { name: 'Approve' })).toBeDefined()
  })

  it('lets a collaborator take free control and approve their own message before the countdown ends', async () => {
    useStore.setState({ info: { ...serverInfo, member: bob } })
    const queued = roomMessage({ actor_id: bob.id, kind: 'steer_request', body: 'Check the migration', state: 'queued', deliver_after: '2099-01-01T00:00:00Z' })
    vi.mocked(api.runInject).mockResolvedValueOnce({ message: queued })
    vi.mocked(api.runRoomDecide).mockResolvedValueOnce({ message: { ...queued, state: 'sent' } })
    open({ controller_member_id: alice.id })
    const session = acpSocket().open()
    await userEvent.type(await screen.findByRole('combobox', { name: 'Message the agent' }), queued.body)
    act(() => useStore.getState().applyRunController('run_1', ''))
    await userEvent.click(screen.getByRole('button', { name: 'Send' }))
    expect(session.socket.frames().slice(1)).toEqual([])
    const chat = within(await screen.findByRole('log', { name: 'Chat' }))
    await userEvent.click(await chat.findByRole('button', { name: 'Take control to decide' }))
    const request = session.socket.frames().at(-1) as { request_id: number }
    expect(request).toMatchObject({ type: 'control', write: true })
    expect(chat.queryByRole('button', { name: 'Approve' })).toBeNull()

    session.send({ type: 'control', request_id: request.request_id, ok: true, has_control: true, control_generation: 5 })
    expect(chat.getByText(/^Delivers in \d+s$/)).toBeDefined()
    await userEvent.click(chat.getByRole('button', { name: 'Approve' }))
    expect(api.runRoomDecide).toHaveBeenCalledWith({
      message_id: queued.id, decision: 'approve', control_session_id: session.header().control_session_id, control_generation: 5,
    })
    // Agent mail in the same log carries its own delivery word.
    const bubble = within(chat.getByText(queued.body).closest('[data-slot="message-row"]') as HTMLElement)
    expect(await bubble.findByText('Sent')).toBeDefined()
    expect(chat.queryByRole('button', { name: 'Approve' })).toBeNull()
  })

  it.each([false, true])('lets a collaborator send without taking the lease (pending request: %s)', async (pending) => {
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue(occupiedRoom)
    const queued = roomMessage({ actor_id: alice.id, kind: 'steer_request', body: 'Please review the migration', state: 'queued', deliver_after: new Date(Date.now() + 45_000).toISOString() })
    vi.spyOn(api, 'runInject').mockResolvedValue({ message: queued })
    vi.mocked(api.runInputAnswer).mockClear()
    open({ member_id: bob.id, controller_member_id: bob.id })
    const session = acpSocket().open({ has_control: false, state: state({ turn_in_flight: true, steering: true, pending: pending ? [permission] : [] }) })
    const box = await screen.findByRole('combobox', { name: 'Message the agent' })
    expect(screen.queryByRole('button', { name: 'Interrupt the agent' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Steer' })).toBeNull()
    await userEvent.type(box, queued.body)
    await userEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(box).toHaveProperty('value', ''))
    expect(useStore.getState().roomMessages.run_1).toContainEqual(queued)
    const chat = within(screen.getByRole('log', { name: 'Chat' }))
    expect(await chat.findByText(queued.body)).toBeDefined()
    expect(chat.queryByRole('button', { name: /Approve|Deny|Take control to decide/ })).toBeNull()
    expect(useStore.getState().acpSessions.run_1?.control?.has_control).toBe(false)
    if (pending) expect(screen.getByRole('button', { name: 'Allow' })).toHaveProperty('disabled', true)
    expect(api.runInputAnswer).not.toHaveBeenCalled()
    expect(session.socket.frames()).not.toContainEqual(expect.objectContaining({ type: 'control', write: true }))
    expect(api.runInject).toHaveBeenCalledWith('run_1', queued.body, expect.any(String), expect.objectContaining({ steer: false, lease: undefined }))
  })

  it('keeps protected-run collaborators from messaging or answering a pending request', async () => {
    useStore.setState({ info: { ...serverInfo, member: bob } })
    open({ protected: true })
    acpSocket().open({ has_control: false, state: state({ turn_in_flight: true, pending: [permission] }) })
    expect(await screen.findByRole('button', { name: 'Allow' })).toHaveProperty('disabled', true)
    expect(screen.queryByRole('combobox', { name: 'Message the agent' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Send' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Interrupt the agent' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Take control' })).toBeNull()
    expect(within(screen.getByRole('group', { name: 'Multiplayer controls' })).getByText('View only')).toBeDefined()
  })

  it('requests an occupied session with one click and waits for the server grant while the session rerenders', async () => {
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue(occupiedRoom)
    open({ member_id: bob.id, controller_member_id: bob.id })
    const session = acpSocket().open({ has_control: false })
    await waitFor(() => expect(screen.getByText('Bob controls')).toBeDefined())
    const button = screen.getByRole('button', { name: 'Request control' })
    vi.useFakeTimers()
    try {
      fireEvent.click(button)
      const start = session.socket.frames().at(-1) as { takeover_id: string }
      expect(start).toMatchObject({ type: 'takeover', action: 'start' })
      const request = { id: start.takeover_id, requester_member_id: alice.id, requester_session_id: String(session.header().control_session_id), holder_session_id: 'holder-session' }
      receiveTakeover(session, 'holding', request)
      expect(button.getAttribute('aria-label')).toBe('Cancel request')
      expect(screen.getByText('Asking Bob for control')).toBeDefined()
      session.items(say(1, 'assistant', 'Still working during the request'))
      await act(async () => { await vi.advanceTimersByTimeAsync(2999) })
      expect(session.socket.frames()).not.toContainEqual(expect.objectContaining({ action: 'confirm' }))
      expect(session.socket.frames()).not.toContainEqual(expect.objectContaining({ action: 'cancel' }))
      await act(async () => { await vi.advanceTimersByTimeAsync(41) })
      expect(session.socket.frames().at(-1)).toMatchObject({ type: 'takeover', action: 'confirm', takeover_id: start.takeover_id })
      receiveTakeover(session, 'review', request)
      const controller = screen.getByRole('group', { name: 'Session controller' })
      expect(controller.textContent).toContain('Bob has 7s to answer')
      expect(within(controller).getByText('7').className).toContain('w-[1ch]')
      expect(button.getAttribute('aria-disabled')).toBe('false')
      expect(useStore.getState().acpSessions.run_1?.control?.has_control).toBe(false)
      session.send({ type: 'control', ok: true, has_control: true, control_generation: 5 })
      receiveTakeover(session, 'granted', request)
      expect(button.getAttribute('aria-label')).toBe('Release')
      expect(session.socket.frames()).not.toContainEqual(expect.objectContaining({ action: 'cancel' }))
      expect(session.socket.frames()).not.toContainEqual(expect.objectContaining({ type: 'control', write: true }))
    } finally {
      await cleanupSessionView()
      vi.useRealTimers()
    }
  })

  it.each(['holding', 'review'] as const)('cancels a request from its button while %s', async (phase) => {
    vi.spyOn(api, 'runRoomStatus').mockResolvedValue(occupiedRoom)
    open({ member_id: bob.id, controller_member_id: bob.id })
    const session = acpSocket().open({ has_control: false })
    await waitFor(() => expect(screen.getByText('Bob controls')).toBeDefined())
    const button = screen.getByRole('button', { name: 'Request control' })
    vi.useFakeTimers()
    try {
      fireEvent.click(button)
      const start = session.socket.frames().at(-1) as { takeover_id: string }
      expect(start).toMatchObject({ type: 'takeover', action: 'start' })
      const request = { id: start.takeover_id, requester_member_id: alice.id, requester_session_id: String(session.header().control_session_id), holder_session_id: 'holder-session' }
      receiveTakeover(session, 'holding', request)
      // The second press of a double click.
      fireEvent.click(button)
      expect(session.socket.frames()).not.toContainEqual(expect.objectContaining({ action: 'cancel' }))
      await act(async () => { await vi.advanceTimersByTimeAsync(phase === 'holding' ? 1000 : 3040) })
      if (phase === 'review') receiveTakeover(session, 'review', request)
      fireEvent.click(button)
      expect(session.socket.frames().at(-1)).toMatchObject({ type: 'takeover', action: 'cancel', takeover_id: start.takeover_id })
      await act(async () => { await vi.advanceTimersByTimeAsync(5000) })
      expect(session.socket.frames().filter((frame) => (frame as { action?: string }).action === 'confirm')).toHaveLength(phase === 'review' ? 1 : 0)
    } finally {
      await cleanupSessionView()
      vi.useRealTimers()
    }
  })

  it.each(['accept', 'deny'] as const)('lets the holder %s a takeover above the Session composer', async (decision) => {
    open()
    const session = acpSocket().open({ has_control: true, control_generation: 4 })
    const box = await screen.findByRole('combobox', { name: 'Message the agent' })
    box.focus()
    receiveTakeover(session, 'review')
    const dialog = await screen.findByRole('alertdialog', { name: 'Bob asks for control' })
    expect(document.activeElement).toBe(within(dialog).getByRole('button', { name: 'Deny' }))
    await userEvent.click(within(dialog).getByRole('button', { name: decision === 'accept' ? 'Accept' : 'Deny' }))
    expect(session.socket.frames().at(-1)).toMatchObject({ type: 'takeover', action: decision, takeover_id: 'takeover-request', control_generation: 4 })
    receiveTakeover(session, decision === 'accept' ? 'granted' : 'denied')
    if (decision === 'accept') session.send({ type: 'control', has_control: false, control_generation: 4, revocation_reason: 'takeover' })
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(useStore.getState().acpSessions.run_1?.control?.has_control).toBe(decision === 'deny')
    expect(screen.queryByRole('alert')).toBeNull()
    if (decision === 'deny') await waitFor(() => expect(document.activeElement).toBe(box))
  })
})
