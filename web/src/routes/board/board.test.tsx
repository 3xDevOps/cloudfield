import { act, fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { toast } from 'sonner'
import { PaletteDialogs } from '@/components/palette/dialogs'
import { api, ApiError } from '@/lib/api'
import { capture } from '@/lib/flip'
import type { AttentionItem, Event, GatewayCapabilities, MergeProposal, Run, TimelinePage, WorkspaceMirrorResult } from '@/lib/types'
import { Board } from '@/routes/board'
import { useReply } from '@/routes/board/card-action'
import { virtualizeAbove } from '@/routes/board/card-list'
import { EdgePopover } from '@/routes/board/lanes/lane-popover'
import { liveMailMs } from '@/routes/board/lanes/live-mail'
import { useBoard } from '@/routes/board/selectors'
import { useAttention } from '@/routes/needs-you/attention'
import '@/routes/diff/conflict-chips'
import { useStore } from '@/store'
import { historyBudget } from '@/store/lanes'
import { toRecord } from '@/store/runs'
import { applyEvent } from '@/store/sync'
import {
  agentInfo,
  alice,
  bob,
  fakeApi,
  otherWorkspace,
  roomMessage,
  run,
  ownerCounts,
  runHistory,
  runsLeft,
  serverInfo,
  workspace,
} from '@/test/fixtures'
import { pickOption } from '@/test/select'
import { atViewport } from '@/test/viewport'
import { sizedViewport } from '@/test/virtual'

vi.mock('@/lib/flip', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/flip')>()
  return { ...actual, capture: vi.fn(actual.capture) }
})

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/api')>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

vi.mock('sonner', () => ({
  toast: { success: vi.fn(), error: vi.fn(), info: vi.fn() },
}))

/** jsdom lays nothing out; the board learns its width from ResizeObserver. */
function atBoardWidth(width: number) {
  vi.stubGlobal('ResizeObserver', class {
    constructor(private readonly report: ResizeObserverCallback) {}
    observe(target: Element) {
      this.report([{ target, contentRect: { width, height: 800 } } as unknown as ResizeObserverEntry], this as unknown as ResizeObserver)
    }
    unobserve() {}
    disconnect() {}
  })
  onTestFinished(() => {
    vi.unstubAllGlobals()
  })
}

const everyMethod: GatewayCapabilities = { gateway: 'remote', methods: ['*'], ws: [] }

/** A merge proposal to alice, a card that joins the runs in Needs you. */
const proposal: MergeProposal = { id: 'prop_1', minted_id: alice.id, proposer_id: bob.id, keep_settings_of: bob.id, plan_digest: 'd', expires_at: '2026-10-14T00:10:00Z' }

function seed(runs: Run[], { active = workspace.id, self = alice } = {}) {
  useStore.setState({
    workspaces: { [workspace.id]: workspace, [otherWorkspace.id]: otherWorkspace },
    activeWorkspace: active,
    capabilities: everyMethod,
    info: { ...serverInfo, member: self },
    members: { [alice.id]: alice, [bob.id]: bob },
    devices: [],
    mergeProposals: [],
    runs: Object.fromEntries(runs.map((r) => [r.id, toRecord(r)])),
    agentList: null,
    pausedRuns: {},
    roomMessages: {},
    roomStatus: {},
    diffs: {},
    overlaps: {},
    runsLeft: {},
    ownerFilter: '',
    boardViews: {},
    boardMapAllWorkspaces: false,
    boardMapViewports: {},
    hydrated: true,
    hydrationError: null,
    paletteDialog: null,
    lastSeq: 0,
    route: { name: 'board', params: {} },
  })
}

function renderBoard() {
  return render(
    <>
      <Board />
      <PaletteDialogs />
    </>,
  )
}

function column(label: string) {
  return within(screen.getByRole('region', { name: label }))
}

function cardOf(task: string) {
  const title = screen.getByRole('button', { name: task })
  return within(title.closest('article')!)
}

const stopped = run({ id: 'run_stopped', task: 'waiting on you', status: 'needs-attention', state: 'needs-you', reason: 'needs input: Which port?' })
const working = run({ id: 'run_working', task: 'still going', status: 'running' })
const queued = run({
  id: 'run_queued',
  task: 'not started',
  status: 'queued',
  started_at: null,
  created_at: '2026-08-14T11:00:00Z',
})
const merged = run({ id: 'run_merged', task: 'landed already', status: 'merged', finished_at: '2026-08-14T10:30:00Z' })
const failed = run({ id: 'run_failed', task: 'broke', status: 'failed', reason: 'exit 1', finished_at: '2026-08-14T10:20:00Z' })
const archivedMerged = run({
  id: 'run_archived',
  task: 'already archived',
  status: 'merged',
  finished_at: '2020-08-10T10:30:00Z',
  archived_at: '2020-08-14T10:00:00Z',
})

function timeline(kind: 'pause' | 'resume', seq: number) {
  applyEvent(
    useStore,
    {
      id: `evt_${seq}`, seq, time: '2026-08-14T11:30:00Z', workspace_id: workspace.id,
      run_id: working.id, actor_id: alice.id, type: 'workspace.timeline', payload: { kind },
    },
    fakeApi(),
  )
}

beforeEach(() => vi.clearAllMocks())

describe('board columns', () => {
  it('deals runs into Needs you, Working and Finished with a count each', () => {
    seed([stopped, working, queued, merged, failed])
    renderBoard()

    expect(column('Needs you').getByText('waiting on you')).toBeDefined()
    expect(screen.getByRole('heading', { name: 'Needs you 1' })).toBeDefined()
    expect(screen.getByRole('heading', { name: 'Working 2' })).toBeDefined()
    expect(screen.getByRole('heading', { name: 'Finished 2' })).toBeDefined()
    const order = (label: string) =>
      column(label).getAllByRole('article').map((article) => article.querySelector('[data-card-open]')!.textContent)
    expect(order('Working')).toEqual(['not started', 'still going'])
    expect(order('Finished')).toEqual(['broke', 'landed already'])
  })

  it('filters Working and Finished, but not Needs you, by the owner chosen in the header', async () => {
    seed([stopped, working, merged, run({ id: 'run_bob', task: 'their change', member_id: bob.id }), run({ ...merged, id: 'run_bob_done', task: 'their landing', member_id: bob.id })])
    renderBoard()

    await pickOption(within(screen.getByRole('toolbar', { name: 'Home actions' })).getByRole('combobox', { name: 'Session owner' }), 'Bob')
    expect(useStore.getState().ownerFilter).toBe(bob.id)
    expect(column('Needs you').getByText('waiting on you')).toBeDefined()
    expect(column('Working').getByText('their change')).toBeDefined()
    expect(column('Working').queryByText('still going')).toBeNull()
    expect(column('Finished').getByText('their landing')).toBeDefined()
    expect(column('Finished').queryByText('landed already')).toBeNull()
  })

  it('draws a card as a title and a status footer, and nothing else', async () => {
    seed([merged])
    renderBoard()
    const merge = cardOf('landed already')

    expect(merge.getByText('Merged')).toBeDefined()
    // The viewer's own session names no owner; the agent is its logo, named.
    expect(merge.queryByRole('img', { name: 'Alice' })).toBeNull()
    await waitFor(() => expect(merge.getByRole('img', { name: 'Claude Code' })).toBeDefined())
    expect(merge.queryByText(/Details|Protected|tui/)).toBeNull()
    expect(merge.getAllByRole('button').map((button) => button.textContent)).toEqual(['landed already', 'Open'])
    expect(merge.getByRole('img', { name: 'Merged' }).closest('article')!.querySelector('p')).toBeNull()
  })

  it('shows a session whose end is under way as Closing in Finished, with the step and no action', () => {
    seed([run({ id: 'run_closing', task: 'wrapping up', status: 'needs-attention', state: 'finished', reason: 'agent reported success', review: 'ready', sandbox: { state: 'ending', step: 'Saving work' } })])
    renderBoard()
    const card = cardOf('wrapping up')

    expect(column('Finished').getByText('wrapping up')).toBeDefined()
    expect(card.getByText('Closing')).toBeDefined()
    expect(card.getByText('Saving work')).toBeDefined()
    expect(card.getAllByRole('button').map((button) => button.textContent)).toEqual(['wrapping up', 'Open'])
  })

  it('offers Mark all complete only when the review group holds a session of the member', () => {
    const ready = (id: string, member: string) =>
      run({ id, task: id, member_id: member, status: 'needs-attention', state: 'finished', reason: 'agent reported success', review: 'ready' })
    seed([ready('run_theirs', bob.id)])
    const { unmount } = renderBoard()
    expect(screen.getByText('run_theirs')).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Mark all complete…' })).toBeNull()
    unmount()

    seed([ready('run_theirs', bob.id), ready('run_mine', alice.id)])
    renderBoard()
    expect(screen.getAllByRole('button', { name: 'Mark all complete…' }).length).toBeGreaterThan(0)
  })

  it('adds the diff counts once a snapshot names them', () => {
    seed([working])
    useStore.getState().noteDiffSnapshot(working.id, {
      time: '2026-08-14T10:10:00Z',
      files: [{ path: 'a.ts', additions: 12, deletions: 3 }, { path: 'b.ts', additions: 1, deletions: 0 }],
    })
    renderBoard()

    expect(cardOf('still going').getByText('+13')).toBeDefined()
    expect(cardOf('still going').getByText('−3')).toBeDefined()
  })

  it('counts the newest snapshot, not the first one it saw', () => {
    seed([working])
    useStore.getState().noteDiffSnapshot(working.id, {
      time: '2026-08-14T10:10:00Z',
      files: [{ path: 'a.ts', additions: 900, deletions: 0 }],
    })
    useStore.getState().noteDiffSnapshot(working.id, {
      time: '2026-08-14T10:11:00Z',
      files: [{ path: 'a.ts', additions: 4, deletions: 1 }],
    })
    renderBoard()

    expect(cardOf('still going').getByText('+4')).toBeDefined()
    expect(cardOf('still going').queryByText('+900')).toBeNull()
  })

  it('says the diff is not current in place of its counts, until a snapshot succeeds', () => {
    seed([working])
    useStore.getState().noteDiffSnapshot(working.id, {
      time: '2026-08-14T10:10:00Z',
      files: [{ path: 'a.ts', additions: 12, deletions: 3 }],
    })
    useStore.getState().noteDiffSnapshot(working.id, {
      time: '2026-08-14T10:11:00Z',
      files: [],
      notCurrent: { since: '2026-08-14T10:11:00Z', error: 'git diff: exit status 128' },
    })
    renderBoard()

    const mark = cardOf('still going').getByText('Diff not current')
    expect(mark.title).toMatch(/^Diff not current since .*: git diff: exit status 128$/)
    expect(cardOf('still going').queryByText(/^\+/)).toBeNull()

    act(() => useStore.getState().noteDiffSnapshot(working.id, {
      time: '2026-08-14T10:12:00Z',
      files: [{ path: 'a.ts', additions: 12, deletions: 3 }],
    }))
    expect(cardOf('still going').queryByText('Diff not current')).toBeNull()
    expect(cardOf('still going').getByText('+12')).toBeDefined()
  })

  it('keeps every footer fact in sight: none sits in a box that clips what does not fit', () => {
    seed([working])
    useStore.getState().noteDiffSnapshot(working.id, {
      time: '2026-08-14T10:10:00Z',
      files: [],
      notCurrent: { since: '2026-08-14T10:10:00Z', error: 'git diff: exit status 128' },
    })
    renderBoard()

    const card = screen.getByRole('button', { name: 'still going' }).closest('article')!
    for (let box = cardOf('still going').getByText('Diff not current').parentElement; box !== card; box = box!.parentElement) {
      expect(box!.className).not.toMatch(/overflow-hidden|(^|\s)h-(4\.5|6\.5)(\s|$)/)
    }
  })

  it('shows the file count alone for a snapshot too large to count', () => {
    seed([working])
    useStore.getState().noteDiffSnapshot(working.id, {
      time: '2026-08-14T10:10:00Z',
      files: [{ path: 'a.ts', additions: 12, deletions: 3 }, { path: 'b.ts', additions: 1, deletions: 0 }],
      truncated: true,
    })
    renderBoard()

    expect(cardOf('still going').getByText('2 files')).toBeDefined()
    expect(cardOf('still going').queryByText('+13')).toBeNull()
  })

  it('marks a protected session card with a lock and no other', () => {
    seed([working, run({ ...queued, protected: true })])
    renderBoard()
    const lock = { name: 'Protected: only its owner or an admin can steer, message or close it' }
    expect(cardOf('not started').getByRole('img', lock)).toBeDefined()
    expect(cardOf('still going').queryByRole('img', lock)).toBeNull()
  })

  it('opens the run from anywhere on the card', () => {
    seed([working])
    renderBoard()
    fireEvent.click(screen.getByRole('button', { name: 'still going' }))
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: working.id } })
  })

  it('opens the run from the agent logo, which sits above the card\'s open overlay for its tooltip', () => {
    seed([working])
    renderBoard()
    fireEvent.click(cardOf('still going').getByRole('img', { name: 'claude' }))
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: working.id } })
  })

  it('lists what needs the viewer from every workspace, naming the other one', () => {
    seed([working, run({ ...stopped, workspace_id: otherWorkspace.id })])
    renderBoard()

    expect(cardOf('waiting on you').getByText(otherWorkspace.name)).toBeDefined()
    expect(column('Working').queryByText(otherWorkspace.name)).toBeNull()
  })

  it('puts a running Enhanced run in Working and one asking a question in Needs you', () => {
    const enhanced = { mode: 'acp', acp: true } as const
    seed([
      run({ ...enhanced, id: 'run_busy', task: 'busy agent', status: 'running', reason: 'working in background: 2 tasks' }),
      run({ ...enhanced, id: 'run_asking', task: 'asking agent', status: 'needs-attention', state: 'needs-you', reason: 'needs input: Which database?' }),
    ])
    renderBoard()

    expect(column('Working').getByText('busy agent')).toBeDefined()
    expect(column('Working').getByText('Working in background: 2 tasks')).toBeDefined()
    expect(column('Needs you').getByText('asking agent')).toBeDefined()
    expect(column('Needs you').getByText('Agent asks: Which database?')).toBeDefined()
  })

  it("keeps another member's stopped run in Working, waiting for its owner", () => {
    seed([run({ ...stopped, member_id: bob.id })])
    renderBoard()
    expect(cardOf('waiting on you').getByRole('img', { name: 'Waiting for Bob' })).toBeDefined()
    expect(cardOf('waiting on you').getByText('Waiting for Bob')).toBeDefined()
  })

  it('shows Paused off the timeline stream and clears it on resume', () => {
    seed([working])
    renderBoard()
    act(() => timeline('pause', 1))
    expect(cardOf('still going').getByText('Paused')).toBeDefined()
    act(() => timeline('resume', 2))
    expect(cardOf('still going').queryByText('Paused')).toBeNull()
  })

  it('leaves the badge off a Working card under Working, which would only repeat the column', () => {
    seed([working])
    renderBoard()
    expect(column('Working').getByText('still going')).toBeDefined()
    expect(cardOf('still going').queryByRole('img', { name: 'Working' })).toBeNull()
    act(() => timeline('pause', 1))
    expect(cardOf('still going').getByRole('img', { name: 'Paused' })).toBeDefined()
  })

  it('counts the open subsessions of a success that waits for them once, in its state, beside their state dots', () => {
    const lead = run({ id: 'run_lead', task: 'lead the checkout', status: 'needs-attention', state: 'finished', reason: 'agent reported success', review: 'ready', open_subsessions: 2 })
    seed([lead, ...['run_a', 'run_b'].map((id) => run({ id, task: `helper ${id}`, status: 'running', parent_run_id: lead.id }))])
    renderBoard()
    const card = cardOf('lead the checkout')

    expect(column('Working').getByText('lead the checkout')).toBeDefined()
    expect(card.getByText('Waiting for 2 subsessions')).toBeDefined()
    expect(card.queryByText('2 subsessions')).toBeNull()
    expect(card.getByRole('img', { name: '2 subsessions: 2 working' })).toBeDefined()
    // Laid out at its 40px least, the badge truncates before a fact moves to a second line.
    expect(card.getByText('Waiting for 2 subsessions').closest('[data-slot=state-badge]')!.className).toContain('basis-10')
  })

  it('renders an overlap count on a card', () => {
    seed([working, run({ id: 'run_peer', member_id: bob.id })])
    useStore.setState({ overlaps: { [working.id]: [{ run_id: 'run_peer', member_id: bob.id, files: ['src/a.ts'] }] } })
    renderBoard()

    expect(cardOf('still going').getByRole('button', { name: '1 overlap' })).toBeDefined()
  })

  it('keeps unchanged cards as the same objects across unrelated updates', () => {
    seed([working, merged])
    const { result } = renderHook(() => useBoard())
    const before = result.current.columns.flatMap((c) => c.cards)
    act(() => useStore.setState({ runs: { ...useStore.getState().runs, [stopped.id]: toRecord(stopped) } }))
    const after = result.current.columns.flatMap((c) => c.cards)
    expect(after.find((card) => card.run.id === working.id)).toBe(before.find((card) => card.run.id === working.id))
    expect(after.find((card) => card.run.id === merged.id)).toBe(before.find((card) => card.run.id === merged.id))
  })
})

describe('Needs you actions', () => {
  it('says to open the terminal for a request a Standard run answers there', () => {
    seed([run({ ...working, pending_inputs: [{ id: 'p', session_id: 's', kind: 'permission' }] })])
    renderBoard()

    fireEvent.click(cardOf('still going').getByRole('button', { name: 'Open terminal' }))
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: working.id, view: 'terminal' } })
  })

  it('opens the changes of an unreviewed failure', () => {
    seed([run({ ...merged, status: 'needs-attention', state: 'failed', reason: 'agent reported failure', outcome_unseen: true, finished_at: null })])
    renderBoard()

    expect(column('Needs you').getByText('Agent reported failure; review the result. Session remains open for follow-up.')).toBeDefined()
    expect(cardOf('landed already').getByRole('img', { name: 'Failed' })).toBeDefined()
    fireEvent.click(cardOf('landed already').getByRole('button', { name: 'Review' }))
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: merged.id, view: 'changes', main: 'session' } })
  })

  it("replies to an agent's question from a popover anchored to the card", async () => {
    seed([stopped])
    renderBoard()

    fireEvent.click(cardOf('waiting on you').getByRole('button', { name: 'Reply' }))
    const composer = await screen.findByRole('dialog', { name: 'Reply to waiting on you' })
    expect(screen.getByRole('button', { name: 'waiting on you' }).closest('article')!.dataset.selected).toBe('true')
    await userEvent.type(within(composer).getByRole('textbox', { name: 'Message to the agent' }), 'try the other flag')
    await userEvent.keyboard('{Control>}{Enter}{/Control}')

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(api.runInject).toHaveBeenCalledWith(stopped.id, 'try the other flag', expect.any(String))
    expect(toast.success).toHaveBeenCalledWith('Message queued')
  })

  it('keeps the draft and shows the server error when a reply fails', async () => {
    seed([stopped])
    vi.mocked(api.runInject).mockRejectedValueOnce(new Error('session is not running'))
    renderBoard()

    fireEvent.click(cardOf('waiting on you').getByRole('button', { name: 'Reply' }))
    const composer = within(await screen.findByRole('dialog'))
    await userEvent.type(composer.getByRole('textbox'), 'hello')
    fireEvent.click(composer.getByRole('button', { name: 'Send' }))

    expect(await composer.findByRole('alert')).toHaveProperty('textContent', 'Send failed: session is not running')
    expect(composer.getByRole('textbox')).toHaveProperty('value', 'hello')
  })

  it('keeps the draft and shows the reason when the server does not send a reply', async () => {
    seed([stopped])
    const moving = 'ptyhost: no terminal for session: scheduler: the session is moving to another account or login; send the message when it finishes'
    vi.mocked(api.runInject).mockResolvedValueOnce({
      message: roomMessage({ kind: 'steer_request', state: 'not_sent', failure: { code: 'session_unavailable', message: moving } }),
      receipt: 'not_sent',
    })
    renderBoard()

    fireEvent.click(cardOf('waiting on you').getByRole('button', { name: 'Reply' }))
    const composer = within(await screen.findByRole('dialog'))
    await userEvent.type(composer.getByRole('textbox'), 'hello')
    fireEvent.click(composer.getByRole('button', { name: 'Send' }))

    expect(await composer.findByRole('alert')).toHaveProperty('textContent', `Message not sent: ${moving}`)
    expect(composer.getByRole('textbox')).toHaveProperty('value', 'hello')
    expect(toast.error).not.toHaveBeenCalled()
  })

  it('keeps an open reply and its draft while its group starts and stops virtualizing', async () => {
    sizedViewport(600, 100)
    const others = Array.from({ length: virtualizeAbove - 1 }, (_, i) => run({ ...stopped, id: `run_wait_${i}`, task: `ask ${i}` }))
    seed([stopped, ...others])
    renderBoard()

    fireEvent.click(cardOf('waiting on you').getByRole('button', { name: 'Reply' }))
    await userEvent.type(within(await screen.findByRole('dialog')).getByRole('textbox'), 'half a thought')
    const draft = async () => within(await screen.findByRole('dialog', { name: 'Reply to waiting on you' })).getByRole('textbox')

    act(() => useStore.setState({ mergeProposals: [proposal] }))
    expect(await draft()).toHaveProperty('value', 'half a thought')
    act(() => useStore.setState({ mergeProposals: [] }))
    expect(await draft()).toHaveProperty('value', 'half a thought')
  })

  it('keeps a pending send and its error while its group starts virtualizing', async () => {
    sizedViewport(600, 100)
    const others = Array.from({ length: virtualizeAbove - 1 }, (_, i) => run({ ...stopped, id: `run_wait_${i}`, task: `ask ${i}` }))
    seed([stopped, ...others])
    let fail!: (err: Error) => void
    vi.mocked(api.runInject).mockReturnValueOnce(new Promise((_, reject) => { fail = reject }))
    renderBoard()

    fireEvent.click(cardOf('waiting on you').getByRole('button', { name: 'Reply' }))
    const first = within(await screen.findByRole('dialog'))
    await userEvent.type(first.getByRole('textbox'), 'hello')
    fireEvent.click(first.getByRole('button', { name: 'Send' }))

    act(() => useStore.setState({ mergeProposals: [proposal] }))
    const composer = within(await screen.findByRole('dialog', { name: 'Reply to waiting on you' }))
    expect(composer.getByRole('button', { name: 'Sending…' })).toHaveProperty('disabled', true)
    await act(async () => fail(new Error('session is not running')))
    expect(await composer.findByRole('alert')).toHaveProperty('textContent', 'Send failed: session is not running')
    expect(composer.getByRole('button', { name: 'Send' })).toHaveProperty('disabled', false)
  })

  it('stops an open reply from sending once the session\'s need is one a message does not answer', async () => {
    const owed = run({ id: 'run_owed', task: 'read the report', status: 'needs-attention', state: 'needs-you', cause: 'wait-fault', stalled: 'owed-wake', reason: 'wait broken: a Cloudfield notice arrived at 2026-11-29 03:12 UTC and started no turn', status_seq: 2 })
    seed([owed])
    renderBoard()
    fireEvent.click(cardOf('read the report').getByRole('button', { name: 'Reply' }))
    const composer = within(await screen.findByRole('dialog'))
    await userEvent.type(composer.getByRole('textbox'), 'go on')
    act(() => useStore.getState().applyRunStatus('run_owed', { to: 'needs-attention', state: 'needs-you', cause: 'stall', stalled: 'message-behind-turn', reason: 'Stalled: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress. Interrupt the turn, or wait for it.', status_seq: 3 }, '2026-11-29T03:45:00Z'))
    expect(composer.getByRole('button', { name: 'Send' })).toHaveProperty('disabled', true)
    const status = composer.getByText('A message no longer answers what this session needs. Open it instead.')
    // After the send row: the line appears by itself, so it moves neither the box nor Send.
    expect(composer.getByRole('button', { name: 'Send' }).compareDocumentPosition(status) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    fireEvent.submit(composer.getByRole('textbox').closest('form')!)
    expect(api.runInject).not.toHaveBeenCalled()
  })

  it('leaves an open reply sendable when a need other than a stall takes the card, as before stalls', async () => {
    seed([stopped])
    renderBoard()
    fireEvent.click(cardOf('waiting on you').getByRole('button', { name: 'Reply' }))
    const composer = within(await screen.findByRole('dialog'))
    await userEvent.type(composer.getByRole('textbox'), 'port 8080')
    act(() => useStore.getState().applyRunInput('run_stopped', [{ id: 'permission_1', session_id: 'session_1', kind: 'permission' }]))
    expect(composer.getByRole('button', { name: 'Send' })).toHaveProperty('disabled', false)
  })

  it('lets a send close only the reply it was sent from', async () => {
    seed([stopped])
    let deliver!: () => void
    vi.mocked(api.runInject).mockReturnValueOnce(new Promise((resolve) => {
      deliver = () => resolve({ message: roomMessage({ kind: 'steer_request', state: 'queued' }) })
    }))
    renderBoard()

    fireEvent.click(cardOf('waiting on you').getByRole('button', { name: 'Reply' }))
    const first = within(await screen.findByRole('dialog'))
    await userEvent.type(first.getByRole('textbox'), 'first')
    fireEvent.click(first.getByRole('button', { name: 'Send' }))
    fireEvent.click(first.getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    fireEvent.click(cardOf('waiting on you').getByRole('button', { name: 'Reply' }))
    await userEvent.type(within(await screen.findByRole('dialog')).getByRole('textbox'), 'second thought')
    await act(async () => deliver())
    expect(toast.success).toHaveBeenCalledWith('Message queued')
    expect(within(screen.getByRole('dialog')).getByRole('textbox')).toHaveProperty('value', 'second thought')
  })

  it("drops a member's reply and its pending send when another member signs in", async () => {
    useStore.getState().setIdentityKey('alice')
    seed([stopped])
    let fail!: (err: Error) => void
    vi.mocked(api.runInject).mockReturnValueOnce(new Promise((_, reject) => { fail = reject }))
    renderBoard()

    fireEvent.click(cardOf('waiting on you').getByRole('button', { name: 'Reply' }))
    const alices = within(await screen.findByRole('dialog'))
    await userEvent.type(alices.getByRole('textbox'), 'from alice')
    fireEvent.click(alices.getByRole('button', { name: 'Send' }))

    act(() => useStore.getState().setIdentityKey('bob'))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    fireEvent.click(cardOf('waiting on you').getByRole('button', { name: 'Reply' }))
    const bobs = within(await screen.findByRole('dialog'))
    await act(async () => fail(new Error('member signed out')))
    expect(bobs.queryByRole('alert')).toBeNull()
    expect(bobs.getByRole('button', { name: 'Send' })).toHaveProperty('disabled', true)
    expect(bobs.getByRole('textbox')).toHaveProperty('value', '')
  })

  it('answers r and o on the focused card', async () => {
    seed([stopped, working])
    renderBoard()

    screen.getByRole('button', { name: 'waiting on you' }).focus()
    await userEvent.keyboard('r')
    expect(await screen.findByRole('dialog', { name: 'Reply to waiting on you' })).toBeDefined()
    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'waiting on you' })))

    screen.getByRole('button', { name: 'waiting on you' }).focus()
    await userEvent.keyboard('o')
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: stopped.id } })
  })

  it('leaves r and o alone when no card has focus or the card has no such action', () => {
    seed([stopped, run({ ...merged, status: 'completed', outcome_unseen: true })])
    renderBoard()

    expect(fireEvent.keyDown(document.body, { key: 'r' })).toBe(true)
    act(() => screen.getByRole('button', { name: 'landed already' }).focus())
    expect(fireEvent.keyDown(document.activeElement!, { key: 'r' })).toBe(true)
    expect(fireEvent.keyDown(document.activeElement!, { key: 'o' })).toBe(false)
  })

  it('opens the run for a teammate question', () => {
    seed([working])
    useStore.setState({
      roomMessages: {
        [working.id]: [roomMessage({ run_id: working.id, actor_id: bob.id, kind: 'question', body: 'which flag?' })],
      },
    })
    renderBoard()

    expect(column('Needs you').getByText('still going')).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'still going' }))
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: working.id } })
  })

  it('answers a question from Needs you without the Assistant, and more asks of the same family leave the board as it was', () => {
    vi.setSystemTime(new Date('2026-12-14T10:00:00Z'))
    onTestFinished(() => { vi.useRealTimers() })
    const asker = run({ id: 'run_asker', task: 'picks a port', status: 'running' })
    const child = run({ id: 'run_child', task: 'tries the ports', status: 'running', parent_run_id: asker.id })
    const question = (id: string, text: string) => ({ id, text, source: 'ask' as const, urgency: 'blocking' as const, state: 'open' as const, answers: true })
    const ask = (runID: string, id: string, text: string): AttentionItem => ({
      kind: 'ask', run_id: runID, workspace_id: workspace.id, title: runID, harness: 'claude', reason: text, since: '2026-08-14T10:10:00Z', question: question(id, text),
    })
    seed([asker, child, stopped, working, merged])
    useStore.setState({ assistantOpen: false })
    act(() => useAttention.setState({ items: [ask(asker.id, 'q_first', 'Which port?')] }))
    renderBoard()

    const look = () => ({
      headings: screen.getAllByRole('heading', { level: 2 }).map((heading) => heading.textContent),
      columns: ['Needs you', 'Working', 'Finished'].map((label) =>
        column(label).queryAllByRole('article').map((article) => article.textContent)),
      actions: cardOf('picks a port').getAllByRole('button').map((button) => button.textContent),
    })
    const before = look()
    expect(screen.getByRole('heading', { name: 'Needs you 2' })).toBeDefined()
    expect(column('Needs you').getByText('picks a port')).toBeDefined()
    expect(cardOf('picks a port').getByText('Which port?')).toBeDefined()
    expect(cardOf('picks a port').getByRole('img', { name: '1 subsession: 1 working' })).toBeDefined()

    act(() => {
      useAttention.setState({
        items: [
          ask(asker.id, 'q_first', 'Which port?'),
          ask(asker.id, 'q_second', 'Which host?'),
          ask(child.id, 'q_child', 'Which protocol?'),
          { kind: 'permission', run_id: child.id, workspace_id: workspace.id, title: child.id, harness: 'claude', reason: 'Permission requested' },
        ],
      })
    })
    // No card, heading or action moves: the lead card's subsession count only marks its one subsession as needing you.
    expect(cardOf('picks a port').getByRole('img', { name: '1 subsession: 1 needs you' })).toBeDefined()
    const [[lead, ...waiting], ...others] = before.columns
    expect(look()).toEqual({ ...before, columns: [[lead.replace('4mo1Answer', '4mo11Answer'), ...waiting], ...others] })

    fireEvent.click(cardOf('picks a port').getByRole('button', { name: 'Answer' }))
    expect(useStore.getState().route).toEqual({ name: 'needs-you', params: { question: 'q_first' } })
    expect(api.assistantStatus).not.toHaveBeenCalled()
    expect(api.assistantStart).not.toHaveBeenCalled()
    expect(api.assistantPrompt).not.toHaveBeenCalled()
  })

  it('offers Open as the one quiet action on Working and Finished cards, and Review on one to review', () => {
    seed([working, merged, run({ id: 'run_ready', task: 'ready to look at', status: 'needs-attention', state: 'finished', review: 'ready' })])
    renderBoard()
    for (const task of ['still going', 'landed already']) {
      const open = cardOf(task).getByRole('button', { name: 'Open' })
      expect(open.className).toContain('bg-soft')
      fireEvent.click(open)
      expect(useStore.getState().route.name).toBe('run')
    }
    expect(cardOf('ready to look at').getByRole('button', { name: 'Review' }).className).toContain('bg-soft')
    expect(screen.queryByRole('button', { name: /^(Approve|Reply)$/ })).toBeNull()
  })
})

describe('Resume on a card', () => {
  const released = run({ id: 'run_released', task: 'lost its sandbox', status: 'needs-attention', state: 'finished', review: 'ready', sandbox: { state: 'none', released_at: '2026-08-14T10:40:00Z' } })
  const asleep = run({ id: 'run_asleep', task: 'sleeping it off', status: 'needs-attention', state: 'finished', review: 'ready', asleep_since: '2026-08-14T10:40:00Z', sandbox: { state: 'asleep' } })
  const background = run({ id: 'run_background', task: 'ran in the background', mode: 'headless', status: 'merged', finished_at: '2026-08-14T10:25:00Z', sandbox: { state: 'none' } })
  const serveSandboxes = () => act(() => useStore.setState({ info: { ...serverInfo, member: alice, features: ['workspace-access', 'sandbox'] } }))
  const resumeOn = (task: string) => cardOf(task).queryByRole('button', { name: 'Resume' })

  it('shows Resume without hover on a card that can resume, and on no other', async () => {
    seed([working, asleep, released, background, { ...merged, sandbox: { state: 'none' } }])
    renderBoard()
    expect(screen.queryByRole('button', { name: 'Resume' })).toBeNull()

    serveSandboxes()
    for (const task of ['landed already', 'lost its sandbox']) expect(resumeOn(task)!.closest('.hidden, .invisible')).toBeNull()
    for (const task of ['still going', 'sleeping it off', 'ran in the background']) expect(resumeOn(task)).toBeNull()
    await userEvent.click(resumeOn('landed already')!)
    expect(api.runResume).toHaveBeenCalledWith(merged.id)
  })

  it('puts Resume in place of a plain Open on a Needs you card, and keeps any other action', async () => {
    const exited = 'the agent exited with code 0'
    seed([stopped, run({ id: 'run_agent', task: 'agent stopped', status: 'needs-attention', state: 'waiting', reason: `agent not running: ${exited}`, conversation_error: exited, conversation_resumable: true, sandbox: { state: 'awake' } })])
    serveSandboxes()
    renderBoard()

    expect(cardOf('agent stopped').getAllByRole('button').map((button) => button.textContent)).toEqual(['agent stopped', 'Resume'])
    expect(cardOf('waiting on you').getAllByRole('button').map((button) => button.textContent)).toEqual(['waiting on you', 'Reply'])
    await userEvent.click(resumeOn('agent stopped')!)
    expect(api.runResume).toHaveBeenCalledWith('run_agent')
  })

  it('keeps Open on a session whose model provider keeps refusing, though it has no sandbox', () => {
    seed([run({ id: 'run_refused', task: 'keeps being refused', mode: 'acp', acp: true, status: 'needs-attention', state: 'needs-you', reason: 'The model provider refused 3 turns in a row', sandbox: { state: 'none' } })])
    serveSandboxes()
    renderBoard()
    expect(cardOf('keeps being refused').getAllByRole('button').map((button) => button.textContent)).toEqual(['keeps being refused', 'Open'])
  })

  it("toasts a refused Resume in the server's words", async () => {
    vi.mocked(api.runResume).mockRejectedValueOnce(new Error('run.resume: host capacity unavailable'))
    seed([{ ...merged, sandbox: { state: 'none' } }])
    serveSandboxes()
    renderBoard()
    await userEvent.click(resumeOn('landed already')!)
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith('Resume failed: host capacity unavailable'))
  })

  it('shows Resume on a map card', async () => {
    seed([working, released])
    serveSandboxes()
    renderBoard()
    await userEvent.click(screen.getByRole('tab', { name: 'Map' }))

    expect(resumeOn('lost its sandbox')!.closest('.hidden, .invisible')).toBeNull()
    expect(resumeOn('still going')).toBeNull()
  })
})

describe('Finished footer', () => {
  // The store holds a page of finished sessions; the footer counts the rest and reads them on request.
  it('offers the finished and archived sessions the server has not been asked for', async () => {
    seed([merged])
    const left = runsLeft({
      finished: 7, archived: 4, before: '1.run_x',
      owners: { [alice.id]: { finished: 2, archived: 1, failed: 0, archivedFailed: 0 }, [bob.id]: { finished: 5, archived: 3, failed: 0, archivedFailed: 0 } },
    })
    act(() => useStore.setState({ runsLeft: { [workspace.id]: left } }))
    const older = { ...merged, id: 'run_older', title: 'landed last month' }
    const filed = { ...archivedMerged, id: 'run_filed', title: 'filed last year' }
    vi.mocked(api.runList).mockImplementation(async (params = {}) => ({
      runs: [params.archived ? filed : older],
      history: [runHistory({ finished: 8, archived: 4, owners: [ownerCounts(alice, { finished: 3, archived: 1 }), ownerCounts(bob, { finished: 5, archived: 3 })] })],
    }))
    renderBoard()
    // The head counts the sessions the server has, read or not.
    expect(column('Finished').getByRole('heading', { name: 'Finished 8' })).toBeDefined()

    fireEvent.click(screen.getByRole('button', { name: 'Show older (7)' }))
    expect(api.runList).toHaveBeenLastCalledWith({ workspace_id: workspace.id, archived: false, top_level: true, ancestors: true, before: '1.run_x' })
    expect(await column('Finished').findByText('landed last month')).toBeDefined()
    await waitFor(() => expect(screen.getByRole('button', { name: 'Show older (6)' })).toBeDefined())
    expect(column('Finished').getByRole('heading', { name: 'Finished 8' })).toBeDefined()

    fireEvent.click(screen.getByRole('button', { name: 'Show archived (4)' }))
    expect(api.runList).toHaveBeenLastCalledWith({ workspace_id: workspace.id, archived: true, top_level: true, ancestors: true })
    expect(await screen.findByText('filed last year')).toBeDefined()
    expect(screen.getByRole('button', { name: 'Show older (3)' })).toBeDefined()

    act(() => useStore.setState({ ownerFilter: bob.id }))
    expect(screen.getByRole('button', { name: 'Show older (3)' })).toBeDefined()
    act(() => useStore.setState({ ownerFilter: alice.id }))
    expect(screen.queryByRole('button', { name: /Show older/ })).toBeNull()
  })

  it('keeps old archived runs reachable through the Finished toggle', () => {
    seed([merged, archivedMerged])
    renderBoard()

    expect(column('Finished').queryByText('already archived')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Show archived (1)' }))
    expect(cardOf('already archived').getByRole('button', { name: 'already archived' })).toBeDefined()
    expect(column('Finished').queryByText('landed already')).toBeNull()

    act(() => useStore.setState({ activeWorkspace: otherWorkspace.id }))
    act(() => useStore.setState({ activeWorkspace: workspace.id }))
    expect(column('Finished').getByText('landed already')).toBeDefined()
  })

  it('archives finished runs through the shared confirmation, keeping a completed one that still holds work', async () => {
    seed([merged, run({ ...merged, id: 'run_open', task: 'still open', status: 'completed' })], { self: bob })
    useStore.setState({ members: { [alice.id]: alice, [bob.id]: { ...bob, role: 'admin' } } })
    vi.mocked(api.runCloseCheck).mockResolvedValueOnce([
      { run_id: 'run_open', warnings: [{ kind: 'pull_request', detail: 'Pull request acme/shop#42 was open, not merged', url: 'https://github.com/acme/shop/pull/42', number: 42 }] },
    ])
    renderBoard()

    await userEvent.click(screen.getByRole('button', { name: 'More finished-session actions' }))
    await userEvent.click(await screen.findByRole('menuitem', { name: 'Archive finished sessions…' }))
    const dialog = within(await screen.findByRole('dialog'))
    expect(await dialog.findByRole('link', { name: 'acme/shop#42' })).toBeDefined()
    expect(within(dialog.getByRole('list', { name: 'Sessions to archive' })).getAllByRole('listitem').map((li) => li.textContent)).toEqual([expect.stringMatching(/^landed alreadyMerged \/ /)])
    fireEvent.click(dialog.getByRole('button', { name: 'Archive 1' }))

    await waitFor(() => expect(toast.success).toHaveBeenCalledWith('Archived 1 session'))
    expect(api.runArchive).toHaveBeenCalledWith(merged.id, true)
  })

  it('offers no way to free a finished session’s sandbox, which its end already removed', async () => {
    seed([run({ ...merged, reason: 'closed; retained container' })])
    renderBoard()
    await userEvent.click(screen.getByRole('button', { name: 'More finished-session actions' }))
    await screen.findByRole('menuitem', { name: 'Archive finished sessions…' })
    expect(screen.getAllByRole('menuitem').map((item) => item.textContent)).toEqual(['Archive finished sessions…'])
  })

  it('stacks into the list with Finished collapsed, and hides List, when three columns do not fit', async () => {
    atBoardWidth(600)
    seed([working, merged])
    renderBoard()

    expect(screen.getAllByRole('tab').map((tab) => tab.textContent)).toEqual(['Board', 'Map', 'Lanes', 'Overlaps'])
    // Short of room only the chosen view keeps its word on screen; the others keep it for assistive tech and on hover.
    expect(screen.getByRole('tab', { name: 'Map' }).querySelector('.sr-only')).not.toBeNull()
    expect(screen.getByRole('tab', { name: 'Board' }).querySelector('.sr-only')).toBeNull()
    await userEvent.hover(screen.getByRole('tab', { name: 'Map' }))
    expect((await screen.findByRole('tooltip')).textContent).toBe('Map')
    const toggle = screen.getByRole('button', { name: 'Finished 1' })
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    expect(screen.queryByText('landed already')).toBeNull()
    fireEvent.click(toggle)
    expect(screen.getByText('landed already')).toBeDefined()
  })

  it('drops the other views\' words before the title is cut, short of the 776px the toolbar needs', () => {
    atBoardWidth(770)
    seed([working])
    renderBoard()

    expect(screen.getByRole('tab', { name: 'Map' }).querySelector('.sr-only')).not.toBeNull()
    expect(screen.getAllByRole('tab').map((tab) => tab.textContent)).toEqual(['Board', 'List', 'Map', 'Lanes', 'Overlaps'])
  })

  it('keeps keyboard focus on a word-less view when it is chosen', async () => {
    atBoardWidth(600)
    seed([working])
    renderBoard()

    act(() => screen.getByRole('tab', { name: 'Board' }).focus())
    await userEvent.keyboard('{ArrowRight}')
    expect((await screen.findByRole('tooltip')).textContent).toBe('Map')
    await userEvent.keyboard('{Enter}')
    const map = screen.getByRole('tab', { name: 'Map' })
    expect(map.getAttribute('aria-selected')).toBe('true')
    expect(document.activeElement).toBe(map)
    expect(screen.queryByRole('tooltip')).toBeNull()
  })

  it('keeps every view’s word on a phone', () => {
    atBoardWidth(360)
    const phone = vi.spyOn(window, 'matchMedia').mockImplementation((query) =>
      Object.assign(new EventTarget(), { matches: query.includes('max-width'), media: query }) as unknown as MediaQueryList)
    onTestFinished(() => phone.mockRestore())
    seed([working])
    renderBoard()

    expect(screen.getAllByRole('tab').map((tab) => tab.querySelector('.sr-only'))).toEqual([null, null, null, null])
  })

  it('keeps the folded Finished group’s menu on its head', async () => {
    atBoardWidth(600)
    seed([working, merged])
    renderBoard()

    expect(screen.getByRole('button', { name: 'Finished 1' }).getAttribute('aria-expanded')).toBe('false')
    await userEvent.click(screen.getByRole('button', { name: 'More finished-session actions' }))
    expect(await screen.findByRole('menuitem', { name: 'Archive finished sessions…' })).toBeDefined()
  })

  it('moves the agent, age, owner and change size of a narrow list row under its title', () => {
    atBoardWidth(600)
    const bobs = run({ id: 'run_bob', task: 'bob works', member_id: bob.id, account_member_id: bob.id })
    seed([bobs])
    useStore.getState().noteDiffSnapshot(bobs.id, {
      time: '2026-08-14T10:10:00Z',
      files: [],
      notCurrent: { since: '2026-08-14T10:10:00Z', error: 'git diff: exit status 128' },
    })
    renderBoard()

    const line = screen.getByRole('button', { name: 'bob works' }).closest('h3')!.parentElement!.nextElementSibling as HTMLElement
    expect(within(line).getByRole('img', { name: 'claude' })).toBeDefined()
    expect(within(line).getByRole('img', { name: bob.display_name })).toBeDefined()
    expect(within(line).getByText('Diff not current')).toBeDefined()
    expect(line.querySelector('time')).not.toBeNull()
  })

  it('wraps the facts that do not fit a narrow list row, and truncates what the session does in place', () => {
    atBoardWidth(600)
    seed([stopped])
    renderBoard()

    const line = screen.getByRole('button', { name: 'waiting on you' }).closest('h3')!.parentElement!.nextElementSibling as HTMLElement
    expect(line.className.split(' ')).toEqual(expect.arrayContaining(['flex-wrap', 'min-h-4.5']))
    expect(line.className.split(' ')).not.toContain('h-4.5')
    expect(within(line).getByText(/Which port/).className.split(' ')).toEqual(expect.arrayContaining(['basis-0', 'grow', 'max-w-max']))
  })
})

describe('summary row and columns', () => {
  const paused = run({ id: 'run_paused', task: 'on hold', status: 'running' })

  it('counts what needs you, what failed, what works and what is paused, and opens a session from a count', async () => {
    seed([stopped, working, paused, failed, merged])
    useStore.setState({ pausedRuns: { [paused.id]: true } })
    renderBoard()

    expect(screen.getByText('1 working')).toBeDefined()
    expect(screen.getByText('1 paused')).toBeDefined()
    // A keycap without its words says nothing, so the hint leaves whole when the row runs short.
    const hint = screen.getByText('next that needs you').parentElement!
    expect(hint.className).toContain('@max-5xl:hidden')
    expect(hint.querySelector('kbd')).not.toBeNull()
    await userEvent.click(screen.getByRole('button', { name: '1 failed' }))
    await userEvent.click(within(await screen.findByRole('dialog', { name: 'Sessions that failed' })).getByRole('button', { name: /broke/ }))
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: failed.id } })

    onTestFinished(() => {
      useStore.setState({ singleKeyShortcuts: true })
    })
    act(() => useStore.setState({ singleKeyShortcuts: false }))
    expect(screen.queryByText('next that needs you')).toBeNull()
  })

  it('counts the failures of the archived sessions while Finished shows them', async () => {
    const filedFailure = run({ ...failed, id: 'run_filed_failure', task: 'broke last year', finished_at: '2020-08-10T10:20:00Z', archived_at: '2020-08-14T10:00:00Z' })
    seed([merged, filedFailure])
    useStore.setState({ runsLeft: { [workspace.id]: runsLeft({ finished: 3, failed: 3, archived: 1, archivedFailed: 1, archivedRead: true }) } })
    renderBoard()
    expect(screen.getByRole('button', { name: '3 failed' })).toBeDefined()

    fireEvent.click(screen.getByRole('button', { name: 'Show archived (2)' }))
    await userEvent.click(screen.getByRole('button', { name: '2 failed' }))
    const list = within(await screen.findByRole('dialog', { name: 'Sessions that failed' }))
    expect(list.getByRole('button', { name: /broke last year/ })).toBeDefined()
    expect(list.getByText('1 more not loaded. Show older reads them.')).toBeDefined()
  })

  it('lists a merge proposal under the needs you count, and leaves the count out when nothing needs you', async () => {
    seed([working])
    renderBoard()
    expect(screen.queryByRole('button', { name: /need/ })).toBeNull()

    act(() => useStore.setState({ mergeProposals: [proposal] }))
    await userEvent.click(screen.getByRole('button', { name: '1 needs you' }))
    expect(within(await screen.findByRole('dialog', { name: 'Sessions that need you' })).getByRole('button', { name: /Bob proposes merging their sign-ins/ })).toBeDefined()
  })

  it('folds a column to its head and opens it again', async () => {
    seed([working])
    renderBoard()
    const head = screen.getByRole('button', { name: 'Working 1' })
    await userEvent.click(head)
    expect(head.getAttribute('aria-expanded')).toBe('false')
    expect(screen.queryByText('still going')).toBeNull()
    await userEvent.click(head)
    expect(column('Working').getByText('still going')).toBeDefined()
  })

  it('separates quiet turns from review and completion without repeating the group on each card', () => {
    const ready = run({ id: 'run_ready', task: 'ready to look at', status: 'needs-attention', state: 'finished', review: 'ready' })
    const quiet = run({ id: 'run_quiet', task: 'check the logs', status: 'needs-attention', state: 'waiting', cause: 'turn-end' })
    const answered = run({ id: 'run_answered', task: 'explain the error', status: 'needs-attention', state: 'answered', cause: 'report', reason: 'Found the missing flag' })
    seed([failed, ready, quiet, answered, merged, run({ ...merged, id: 'run_done', task: 'all done', status: 'completed' })])
    renderBoard()

    expect(column('Finished').getAllByText(/^(Failed|To review|Turn ended|Done)$/).map((label) => label.textContent)).toEqual(['Failed', 'To review', 'Turn ended', 'Done'])
    expect(column('Finished').getByRole('heading', { name: 'Turn ended' }).nextElementSibling?.textContent).toBe('2')
    expect(column('Finished').getByText('Found the missing flag')).toBeDefined()
    expect(cardOf('check the logs').getByRole('button', { name: 'Open' })).toBeDefined()
    expect(cardOf('check the logs').getByRole('img', { name: 'Turn ended' })).toBeDefined()
    expect(screen.getByRole('heading', { name: 'Working 0' })).toBeDefined()
    expect(cardOf('broke').queryByText('Failed')).toBeNull()
    expect(cardOf('ready to look at').queryByText('Finished: review')).toBeNull()
    expect(cardOf('all done').queryByText('Completed')).toBeNull()
    expect(cardOf('landed already').getByText('Merged')).toBeDefined()
  })

  it('moves a session out of the narrow Finished list when work resumes, removing the empty subsection', () => {
    atBoardWidth(412)
    seed([run({ ...working, status: 'needs-attention', state: 'waiting' }), merged])
    renderBoard()
    fireEvent.click(screen.getByRole('button', { name: 'Finished 2 · 1 turn ended' }))
    expect(column('Finished').getByText('Turn ended')).toBeDefined()
    expect(column('Finished').getByText(working.task)).toBeDefined()
    act(() => useStore.setState({ runs: { [working.id]: toRecord(working), [merged.id]: toRecord(merged) } }))
    expect(column('Working').getByText(working.task)).toBeDefined()
    expect(column('Finished').queryByText('Turn ended')).toBeNull()
    expect(column('Finished').getByText(merged.task)).toBeDefined()
  })

  it('says what lands in an empty column', () => {
    seed([working])
    renderBoard()
    expect(column('Needs you').getByText('Nothing needs you')).toBeDefined()
    expect(column('Finished').getByText('Finished sessions show here')).toBeDefined()
  })
})

describe('layouts', () => {
  it('offers List beside Board when the columns fit, and remembers it for the workspace', async () => {
    seed([working, merged])
    renderBoard()
    expect(screen.getByRole('button', { name: 'Finished 1' }).getAttribute('aria-expanded')).toBe('true')
    expect(cardOf('landed already')).toBeDefined()

    await userEvent.click(screen.getByRole('tab', { name: 'List' }))
    expect(useStore.getState().boardViews).toEqual({ [workspace.id]: 'list' })
    expect(screen.getByRole('button', { name: 'Finished 1' }).getAttribute('aria-expanded')).toBe('false')
    expect(column('Working').getByText('still going')).toBeDefined()
  })

  it('switches between Board and List at once, with no card travelling across the page', async () => {
    seed([working, merged])
    renderBoard()
    vi.mocked(capture).mockClear()
    await userEvent.click(screen.getByRole('tab', { name: 'List' }))
    await userEvent.click(screen.getByRole('tab', { name: 'Board' }))
    // Nothing measures the cards' old places to glide them from.
    expect(capture).not.toHaveBeenCalled()
  })

  it('renders a long group only as far as its scroll shows', async () => {
    sizedViewport(600, 100)
    const many = Array.from({ length: virtualizeAbove + 10 }, (_, i) =>
      run({ ...merged, id: `run_done_${i}`, task: `done ${i}`, finished_at: `2026-08-14T10:${String(i % 60).padStart(2, '0')}:00Z` }))
    seed([working, ...many])
    renderBoard()

    const shown = (await column('Finished').findAllByRole('article')).length
    expect(shown).toBeLessThan(many.length)
    expect(column('Working').getAllByRole('article')).toHaveLength(1)
  })

  it('shows the right cards of a long list group after a resize moves the group', async () => {
    const resize = sizedViewport(600, 100)
    let groupTop = 0
    const rect = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      const group = this.closest('section')?.getAttribute('aria-label') === 'Working' && this.firstElementChild?.tagName === 'UL'
      const top = group ? groupTop - this.closest('.overflow-y-auto')!.scrollTop : 0
      return { left: 0, top, width: 800, height: 100, right: 800, bottom: top + 100, x: 0, y: top, toJSON: () => ({}) }
    })
    onTestFinished(() => rect.mockRestore())
    seed(Array.from({ length: virtualizeAbove + 10 }, (_, i) => run({ ...working, id: `run_busy_${String(i).padStart(2, '0')}`, task: `busy ${i}` })))
    useStore.setState({ boardViews: { [workspace.id]: 'list' } })
    renderBoard()
    const list = (await column('Working').findByRole('button', { name: 'busy 0' })).closest<HTMLElement>('.overflow-y-auto')!

    // The groups above rewrap: Working now starts 2000px down, and the list is scrolled 1000px into it.
    groupTop = 2000
    list.scrollTop = 3000
    act(() => resize())
    fireEvent.scroll(list)
    expect(await column('Working').findByRole('button', { name: 'busy 10' })).toBeDefined()
  })

  it('starts the toolbar with the workspace, whose menu switches workspaces', async () => {
    seed([working])
    renderBoard()
    const toolbar = screen.getByRole('heading', { name: 'Home' }).closest('header')!
    await userEvent.click(within(toolbar).getByRole('button', { name: workspace.name }))
    await userEvent.click(screen.getByRole('menuitemradio', { name: otherWorkspace.name }))
    expect(useStore.getState().activeWorkspace).toBe(otherWorkspace.id)
  })

  it('heads the page on a phone with the workspace, Search and the owner filter over the title and views', () => {
    atViewport(390, { pointer: 'coarse' })
    seed([working])
    useStore.setState({ route: { name: 'board', params: {} } })
    renderBoard()
    const head = screen.getByRole('heading', { name: 'Home' }).closest('header')!
    expect(within(head).getByRole('button', { name: `Workspace: ${workspace.name}` })).toBeDefined()
    expect(within(head).getByRole('button', { name: 'Search' })).toBeDefined()
    expect(within(head).getByRole('combobox', { name: 'Session owner' })).toBeDefined()
    expect(within(head).getByRole('tablist', { name: 'Board view' })).toBeDefined()
  })

  it('announces how many items need the viewer', () => {
    seed([stopped, working])
    useStore.setState({ mergeProposals: [proposal] })
    renderBoard()
    expect(screen.getByRole('status').textContent).toBe('2 need you')
  })
})

describe('empty board', () => {
  it('asks for a repository when there is no workspace', () => {
    seed([])
    useStore.setState({ workspaces: {}, activeWorkspace: '' })
    renderBoard()

    // The first run offers its one way in, with no views to switch and nobody's sessions to filter.
    expect(screen.queryByRole('tablist', { name: 'Board view' })).toBeNull()
    expect(screen.queryByRole('combobox', { name: 'Session owner' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Add your repository' }))
    expect(useStore.getState().route.name).toBe('onboarding')
    expect(useStore.getState().onboardingStep).toBe('Repository')
  })

  const collaborator = { ...alice, role: 'collaborator' as const }

  it('tells a collaborator with no workspace to ask for access and check it in Repository', async () => {
    seed([], { self: collaborator })
    useStore.setState({ workspaces: {}, activeWorkspace: '' })
    renderBoard()

    expect(screen.getByRole('heading', { name: 'Ask for workspace access' })).toBeDefined()
    expect(screen.getByText('Ask the workspace owner or a super admin for access.')).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Add your repository' })).toBeNull()
    await waitFor(() => expect(api.agentList).toHaveBeenCalled())
    expect(screen.queryByRole('button', { name: 'Set up an agent' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Check workspace access' }))
    expect(useStore.getState().route.name).toBe('onboarding')
    expect(useStore.getState().onboardingStep).toBe('Repository')
  })

  it('offers agent setup to a collaborator waiting for access with no agent installed', async () => {
    seed([], { self: collaborator })
    useStore.setState({ workspaces: {}, activeWorkspace: '' })
    vi.mocked(api.agentList).mockResolvedValueOnce([agentInfo({ installed: false })])
    renderBoard()

    fireEvent.click(await screen.findByRole('button', { name: 'Set up an agent' }))
    expect(useStore.getState().route.name).toBe('agents')
  })

  it('keeps No workspace yet while the workspace list is a saved one, and for a viewer', () => {
    seed([], { self: collaborator })
    useStore.setState({ workspaces: {}, activeWorkspace: '', staleSince: Date.parse('2026-10-25T12:00:00Z') })
    const view = renderBoard()
    expect(screen.getByRole('heading', { name: 'No workspace yet' })).toBeDefined()
    view.unmount()
    useStore.setState({ staleSince: null })

    seed([], { self: { ...alice, role: 'viewer' } })
    useStore.setState({ workspaces: {}, activeWorkspace: '' })
    renderBoard()
    expect(screen.getByRole('heading', { name: 'No workspace yet' })).toBeDefined()
  })

  it('offers a session on an accepted mirror instead of asking for a push to the local base', async () => {
    seed([])
    vi.mocked(api.workspaceMirrorStatus).mockResolvedValueOnce({ enabled: true, status: 'ready', branch: 'trunk', accepted_commit: 'a'.repeat(40) })
    renderBoard()
    expect(await screen.findByRole('heading', { name: 'Start your first session' })).toBeDefined()
    expect(api.filesTree).not.toHaveBeenCalled()
  })

  it('directs a pending source to review instead of a local base push', async () => {
    seed([])
    vi.mocked(api.workspaceMirrorStatus).mockResolvedValueOnce({ enabled: true, status: 'pending', branch: 'trunk' })
    renderBoard()
    fireEvent.click(await screen.findByRole('button', { name: 'Review repository' }))
    expect(useStore.getState().route).toEqual({ name: 'workspace', params: { workspaceId: workspace.id } })
  })

  it('asks for the base branch when the server cannot read it, with its error', async () => {
    seed([])
    vi.mocked(api.filesTree).mockRejectedValueOnce(
      new ApiError(200, 'files.tree: workspace has no repository yet', -32004),
    )
    renderBoard()

    expect(await screen.findByRole('heading', { name: 'Base branch missing' })).toBeDefined()
    expect(screen.getByText(/workspace has no repository yet/)).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Push your base branch' }))
    expect(useStore.getState().onboardingStep).toBe('Repository')
  })

  it('checks the base branch again when the window regains focus', async () => {
    seed([])
    vi.mocked(api.filesTree).mockRejectedValueOnce(
      new ApiError(200, 'files.tree: workspace has no repository yet', -32004),
    )
    renderBoard()
    expect(await screen.findByRole('heading', { name: 'Base branch missing' })).toBeDefined()

    const recheck = Promise.withResolvers<WorkspaceMirrorResult>()
    vi.mocked(api.workspaceMirrorStatus).mockReturnValueOnce(recheck.promise)
    act(() => window.dispatchEvent(new Event('focus')))
    expect(screen.getByRole('button', { name: 'Push your base branch' })).toBeDefined()
    expect(screen.getByText(/workspace has no repository yet/)).toBeDefined()
    await act(async () => recheck.resolve({ enabled: false }))
    expect(await screen.findByRole('heading', { name: 'Start your first session' })).toBeDefined()
  })

  it('shows any other base-branch check failure as an error', async () => {
    seed([])
    vi.mocked(api.filesTree).mockRejectedValueOnce(new Error('files.tree: fetch failed'))
    renderBoard()

    expect((await screen.findByRole('alert')).textContent).toContain('files.tree: fetch failed')
    expect(screen.queryByRole('button', { name: 'Push your base branch' })).toBeNull()
  })

  it("says when the owner filter hides every run and offers everyone's", async () => {
    seed([run({ ...working, member_id: bob.id })])
    useStore.setState({ ownerFilter: alice.id })
    renderBoard()

    expect(await screen.findByRole('heading', { name: 'No sessions of yours' })).toBeDefined()
    expect(screen.getByText("The owner filter is set to you, so other people's sessions are hidden.")).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: "Show everyone's sessions" }))
    expect(column('Working').getByText('still going')).toBeDefined()
    expect(useStore.getState().ownerFilter).toBe('')
  })

  it('names the teammate the owner filter is set to when it hides every run', async () => {
    seed([working])
    useStore.setState({ ownerFilter: bob.id })
    renderBoard()

    expect(await screen.findByRole('heading', { name: 'No sessions of Bob' })).toBeDefined()
    expect(screen.getByText("The owner filter is set to Bob, so other people's sessions are hidden.")).toBeDefined()
  })

  it('says in Working and Finished when the owner filter hid them while Needs you still holds a card', () => {
    const elsewhere = run({ ...stopped, id: 'run_elsewhere', task: 'waiting elsewhere', workspace_id: otherWorkspace.id })
    seed([elsewhere, run({ ...working, member_id: bob.id })])
    useStore.setState({ ownerFilter: alice.id })
    renderBoard()

    expect(column('Needs you').getByText('waiting elsewhere')).toBeDefined()
    expect(column('Needs you').queryByText(/^No sessions of yours here\./)).toBeNull()
    expect(column('Working').getByText(/^No sessions of yours here\./)).toBeDefined()
    expect(column('Finished').getByText(/^No sessions of yours here\./)).toBeDefined()
    fireEvent.click(column('Working').getByRole('button', { name: 'Show everyone' }))
    expect(useStore.getState().ownerFilter).toBe('')
    expect(column('Working').getByText('still going')).toBeDefined()
  })

  it('asks for an agent when none is installed', async () => {
    seed([])
    vi.mocked(api.agentList).mockResolvedValueOnce([{ name: 'claude', source: 'shipped', installed: false }])
    renderBoard()

    fireEvent.click(await screen.findByRole('button', { name: 'Set up an agent' }))
    expect(useStore.getState().route.name).toBe('agents')
  })

  it('offers New run with the definition of a run once everything is in place', async () => {
    seed([])
    renderBoard()

    expect(await screen.findByText('A session is one agent on its own branch, in its own sandbox.')).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'New session' }))
    expect(useStore.getState().route.name).toBe('launch')
  })

  it('leaves New run out without launch access', async () => {
    seed([])
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['run.list', 'files.tree', 'agent.list'], ws: [] } })
    renderBoard()

    expect(await screen.findByRole('heading', { name: 'Start your first session' })).toBeDefined()
    expect(screen.queryByRole('button', { name: 'New session' })).toBeNull()
  })

  it('names an unreachable server with its error instead of an empty board', () => {
    seed([])
    useStore.setState({ hydrated: false, hydrationError: 'dial tcp: connection refused', streamDead: true })
    renderBoard()
    expect(screen.getByRole('alert').textContent).toContain('dial tcp: connection refused')
  })
})

describe('map view', () => {
  it('switches from an aggregated family to individual runs and opens the selected child run', async () => {
    seed([
      run({ id: 'run_parent', task: 'coordinate' }),
      run({ id: 'child', task: 'implement checkout', parent_run_id: 'run_parent' }),
    ])
    renderBoard()
    expect(screen.getAllByRole('article')).toHaveLength(1)
    await userEvent.click(screen.getByRole('tab', { name: 'Map' }))
    expect(screen.getAllByRole('article').map((card) => card.dataset.runId).sort()).toEqual(['child', 'run_parent'])
    await userEvent.click(screen.getByRole('button', { name: 'implement checkout' }))
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'child' } })
  })

  it('reveals archived runs without hiding live runs, and keeps the all-workspaces choice out of Board', async () => {
    seed([working, merged, archivedMerged, run({ id: 'other', task: 'other workspace', workspace_id: otherWorkspace.id })])
    renderBoard()
    await userEvent.click(screen.getByRole('tab', { name: 'Map' }))
    await userEvent.click(screen.getByRole('button', { name: 'Show archived (1)' }))
    expect(screen.getByRole('button', { name: working.task })).toBeDefined()
    expect(screen.getByRole('button', { name: archivedMerged.task })).toBeDefined()
    expect(screen.queryByRole('button', { name: merged.task })).toBeNull()
    act(() => useStore.getState().setBoardMapAllWorkspaces(true))
    expect(screen.getByRole('button', { name: 'other workspace' })).toBeDefined()
    await userEvent.click(screen.getByRole('tab', { name: 'Board' }))
    expect(screen.queryByRole('button', { name: 'other workspace' })).toBeNull()
    expect(useStore.getState().activeWorkspace).toBe(workspace.id)
  })
  it('offers no older subsessions under a session from outside the scope, whose finished ones it never shows', async () => {
    const theirs = run({ ...working, id: 'run_theirs', task: 'teammate lead', member_id: bob.id, controller_member_id: alice.id, pending_inputs: [{ id: 'p', session_id: 's', kind: 'permission' }] })
    seed([working, theirs])
    useStore.setState((s) => ({ ownerFilter: alice.id, runs: { ...s.runs, run_theirs: { ...s.runs.run_theirs, subsessionsLeft: { finished: 300, failed: 0, read: false } } } }))
    const read = vi.spyOn(api, 'runList').mockResolvedValue({ runs: [] })
    renderBoard()
    await userEvent.click(screen.getByRole('tab', { name: 'Map' }))

    expect(within(screen.getByRole('region', { name: 'Needs you elsewhere' })).getByRole('button', { name: 'teammate lead' })).toBeDefined()
    expect(screen.queryByRole('button', { name: /^Show older/ })).toBeNull()
    expect(read).not.toHaveBeenCalled()
  })

  it("says the owner filter hid every session only once the chosen person has none left to read", async () => {
    seed([working])
    useStore.setState({ ownerFilter: bob.id, runsLeft: { [workspace.id]: runsLeft({ finished: 3, owners: { [bob.id]: { finished: 3, archived: 0, failed: 0, archivedFailed: 0 } } }) } })
    renderBoard()
    await userEvent.click(screen.getByRole('tab', { name: 'Map' }))

    expect(screen.getByRole('button', { name: 'Show older (3)' })).toBeDefined()
    expect(screen.queryByRole('heading', { name: 'No sessions of Bob' })).toBeNull()
    expect(screen.getByText('No sessions in this view.')).toBeDefined()

    act(() => useStore.setState({ runsLeft: {} }))
    expect(screen.getByRole('heading', { name: 'No sessions of Bob' })).toBeDefined()
  })
})

describe('lanes view', () => {
  async function openLanes() {
    renderBoard()
    await userEvent.click(screen.getByRole('tab', { name: 'Lanes' }))
    return screen.getByRole('tree', { name: 'Session lanes' })
  }

  it('lists runs as lanes by section, reads their history, and remembers the view', async () => {
    seed([stopped, working, merged])
    const tree = await openLanes()
    expect(useStore.getState().boardViews[workspace.id]).toBe('lanes')
    const items = within(tree).getAllByRole('treeitem').map((item) => item.getAttribute('aria-label'))
    expect(items[0]).toBe('Needs you, 1 session')
    expect(items[1]).toMatch(/^waiting on you, Needs you/)
    expect(items[2]).toBe('Working, 1 session')
    expect(items[4]).toBe('Finished, 0 sessions, 1 ended before this window')
    await waitFor(() => expect(api.workspaceTimeline).toHaveBeenCalledWith(expect.objectContaining({
      workspace_id: workspace.id, types: ['run.status', 'coord.message', 'coord.message.acked'], no_rereads: true, newest: true,
    })))
  })

  it('moves through the tree by keyboard, folds a section and opens a run from its popover', async () => {
    seed([stopped, working])
    const tree = await openLanes()
    const [needs, lane] = within(tree).getAllByRole('treeitem')
    act(() => lane.focus())
    await userEvent.keyboard('{ArrowLeft}')
    await waitFor(() => expect(document.activeElement).toBe(needs))
    await userEvent.keyboard('{ArrowLeft}')
    expect(needs.getAttribute('aria-expanded')).toBe('false')
    expect(within(tree).queryByRole('treeitem', { name: /^waiting on you/ })).toBeNull()
    await userEvent.keyboard('{ArrowRight}{ArrowDown}')
    await waitFor(() => expect(document.activeElement?.getAttribute('aria-label')).toMatch(/^waiting on you/))
    await userEvent.keyboard('{Enter}')
    const dialog = await screen.findByRole('dialog', { name: /^waiting on you/ })
    expect(within(dialog).getByRole('button', { name: 'Reply' })).toBeDefined()
    expect(within(dialog).getByText('Claude Code / Needs you', { exact: true })).toBeDefined()
    expect(within(dialog).getByText(/^Created .+ \/ \S+ old$/)).toBeDefined()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Open session' }))
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: stopped.id } })
  })

  it('marks agent mail on both lanes, joins its marks with a quiet line, and draws its link for the focused lane, with words for screen readers', async () => {
    seed([stopped, working])
    const sent: Event = {
      id: 'evt_mail', seq: 1, time: new Date(Date.now() - 10 * 60_000).toISOString(), workspace_id: workspace.id, run_id: working.id, actor_id: '',
      type: 'coord.message', payload: { message_id: 'm1', workspace_id: workspace.id, from_run_id: working.id, to_run_id: stopped.id, kind: 'question' },
    }
    vi.mocked(api.workspaceTimeline).mockResolvedValueOnce({ events: [sent], next_seq: 0, more: false })
    const tree = await openLanes()
    await waitFor(() => expect(document.querySelectorAll('[data-lane-mail] [data-mail]')).toHaveLength(2))
    expect(document.querySelector('[data-lane-mail] [data-mail="sent"] title')?.textContent).toMatch(/^Message from still going to waiting on you \/ .* \/ 1 not acknowledged$/)
    expect(document.querySelectorAll('[data-lane-hairlines] [data-hairline]')).toHaveLength(1)
    expect(document.querySelector('[data-lane-hairlines]')?.getAttribute('class')).toContain('text-series-5/45')
    expect(document.querySelectorAll('[data-lane-edges] [data-edge="message"]')).toHaveLength(0)
    expect(document.querySelectorAll('path[data-mail-control]')).toHaveLength(0)
    const lane = within(tree).getByRole('treeitem', { name: /^still going/ })
    expect(lane.getAttribute('aria-label')).toMatch(/messages: sent 1 to waiting on you, 1 not acknowledged$/)
    act(() => lane.focus())
    await waitFor(() => expect(document.querySelectorAll('[data-lane-edges] [data-edge="message"]')).toHaveLength(1))
    expect(document.querySelector('[data-lane-hairlines]')?.getAttribute('class')).toContain('text-seam')
    expect(document.querySelectorAll('[data-lane-mail] [data-mail]')).toHaveLength(0)
    const link = document.querySelector('path[data-mail-control]')!
    expect(link.querySelector('title')?.textContent).toMatch(/^Message from still going to waiting on you/)
    expect(screen.getByText('↔ 1')).toBeDefined()
    expect(screen.getByText('→1')).toBeDefined()
    await userEvent.keyboard('{Enter}')
    const dialog = await screen.findByRole('dialog', { name: /^still going/ })
    const messages = within(dialog).getByRole('region', { name: 'Messages' })
    expect(within(messages).getByText('Messages with 1 session')).toBeDefined()
    expect(within(messages).getByRole('button', { name: /^→ Agent message \/ .* \/ not acknowledged$/ })).toBeDefined()
    await userEvent.click(within(messages).getByRole('button', { name: 'waiting on you' }))
    await waitFor(() => expect(document.activeElement?.getAttribute('aria-label')).toMatch(/^waiting on you.*received 1 from still going/))
  })

  it('draws an arrow only for mail that arrives while the view is open, not a replay, then leaves its marks', async () => {
    seed([stopped, working])
    const mail = (seq: number, id: string, minutesAgo: number): Event => ({
      id: `evt_${id}`, seq, time: new Date(Date.now() - minutesAgo * 60_000).toISOString(), workspace_id: workspace.id, run_id: working.id, actor_id: '',
      type: 'coord.message', payload: { message_id: id, workspace_id: workspace.id, from_run_id: working.id, to_run_id: stopped.id, kind: 'question' },
    })
    vi.mocked(api.workspaceTimeline).mockResolvedValueOnce({ events: [mail(1, 'm1', 50)], next_seq: 0, more: false })
    await openLanes()
    await waitFor(() => expect(document.querySelectorAll('[data-lane-mail] [data-mail]')).toHaveLength(2))
    expect(document.querySelector('[data-mail-live]')).toBeNull()
    act(() => useStore.getState().appendLaneEvent(mail(2, 'replayed', 20)))
    expect(document.querySelector('[data-mail-live]')).toBeNull()
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      act(() => useStore.getState().appendLaneEvent(mail(3, 'm2', 0.5)))
      const arrow = document.querySelector<HTMLElement>('[data-mail-live]')!
      expect(arrow.className).toContain('animate-mail-live')
      expect(arrow.querySelector('.motion-safe\\:animate-mail-travel')).not.toBeNull()
      act(() => vi.advanceTimersByTime(1500))
      expect(screen.getByText('New message from still going to waiting on you')).toBeDefined()
      act(() => vi.advanceTimersByTime(liveMailMs))
      expect(document.querySelector('[data-mail-live]')).toBeNull()
      expect(document.querySelectorAll('[data-lane-mail] [data-mail]')).toHaveLength(6)
    } finally {
      vi.useRealTimers()
    }
  })

  it('shows a live arrow without travel or fade under reduced motion', async () => {
    const media = vi.spyOn(window, 'matchMedia').mockImplementation(
      (query: string) => ({ matches: query.includes('prefers-reduced-motion'), addEventListener() {}, removeEventListener() {} }) as unknown as MediaQueryList,
    )
    try {
      seed([stopped, working])
      await openLanes()
      act(() => useStore.getState().appendLaneEvent({
        id: 'evt_live', seq: 5, time: new Date().toISOString(), workspace_id: workspace.id, run_id: working.id, actor_id: '',
        type: 'coord.message', payload: { message_id: 'live', workspace_id: workspace.id, from_run_id: working.id, to_run_id: stopped.id, kind: 'message' },
      }))
      const arrow = document.querySelector<HTMLElement>('[data-mail-live]')!
      expect(arrow.className).not.toContain('animate-mail-live')
      expect(arrow.querySelectorAll('span.rounded-full')).toHaveLength(0)
    } finally {
      media.mockRestore()
    }
  })

  it('keeps the reply composer open after Reply in a lane popover', async () => {
    seed([stopped, working])
    const tree = await openLanes()
    act(() => within(tree).getAllByRole('treeitem')[1].focus())
    await userEvent.keyboard('{Enter}')
    const dialog = await screen.findByRole('dialog', { name: /^waiting on you/ })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Reply' }))
    const composer = await screen.findByRole('dialog', { name: /^Reply to / })
    await act(() => new Promise((resolve) => setTimeout(resolve, 50)))
    expect(composer.isConnected).toBe(true)
    const box = within(composer).getByRole('textbox', { name: 'Message to the agent' })
    expect(document.activeElement).toBe(box)
    await userEvent.type(box, 'use the staging IdP')
    expect((box as HTMLTextAreaElement).value).toBe('use the staging IdP')
    expect(within(composer).getByRole('button', { name: 'Send' }).hasAttribute('disabled')).toBe(false)
    await userEvent.click(within(composer).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: /^Reply to / })).toBeNull())
    expect(useReply.getState().reply).toBeNull()
  })

  it("never shows or sends another session's draft in a lane's reply composer", async () => {
    seed([stopped, working])
    act(() => useReply.setState({ reply: { runId: working.id, text: 'draft for still going' } }))
    const tree = await openLanes()
    act(() => within(tree).getAllByRole('treeitem')[1].focus())
    await userEvent.keyboard('r')
    const composer = await screen.findByRole('dialog', { name: /^Reply to / })
    const box = within(composer).getByRole('textbox', { name: 'Message to the agent' }) as HTMLTextAreaElement
    expect(box.value).toBe('')
    await userEvent.type(box, 'use the mock')
    await userEvent.click(within(composer).getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(api.runInject).toHaveBeenCalledWith(stopped.id, 'use the mock', expect.any(String)))
  })

  it('groups a run with its child runs under one lane', async () => {
    seed([
      run({ id: 'run_parent', task: 'coordinate' }),
      run({ id: 'child', task: 'implement checkout', parent_run_id: 'run_parent' }),
    ])
    const tree = await openLanes()
    expect(within(tree).getByRole('treeitem', { name: /^Session coordinate, 1 subsession/ }).getAttribute('aria-expanded')).toBe('true')
    const child = within(tree).getByRole('treeitem', { name: /^implement checkout, / })
    expect([child.getAttribute('aria-level'), child.getAttribute('aria-posinset'), child.getAttribute('aria-setsize')]).toEqual(['3', '2', '2'])
  })

  it('closes a popover whose lane folds away and focuses the lane that draws its run', async () => {
    seed([working])
    const tree = await openLanes()
    act(() => within(tree).getByRole('treeitem', { name: /^still going/ }).focus())
    await userEvent.keyboard('{Enter}')
    await screen.findByRole('dialog', { name: /^still going/ })
    act(() => useStore.setState((s) => ({ runs: { ...s.runs, [working.id]: toRecord({ ...working, status: 'merged', state: undefined, finished_at: new Date().toISOString() }) } })))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitFor(() => expect(document.activeElement?.getAttribute('aria-label')).toBe('1 finished'))
  })

  it('shows the mail of every sender bundled on a link', async () => {
    seed([run({ id: 'a' }), run({ id: 'b' }), run({ id: 'c' })])
    const sent = async ({ run_id }: { run_id?: string }) => ({ messages: [{
      id: `m_${run_id}`, workspace_id: workspace.id, from_run_id: run_id!, to_run_id: 'c', kind: 'message' as const, body: `from ${run_id}`, created_at: '2026-08-14T10:30:00Z',
    }] })
    vi.mocked(api.coordMessagesList).mockImplementationOnce(sent).mockImplementationOnce(sent)
    render(<EdgePopover edge={{ key: 'mail', kind: 'message', from: { lane: 'a', run: 'a', t: 0 }, to: { lane: 'c', run: 'c', t: 0 }, messages: { ids: ['m_a', 'm_b'], senders: ['a', 'b'], acked: false, items: [{ from: 'a', to: 'c', acked: false }, { from: 'b', to: 'c', acked: false }] } }} now={Date.now()} />)
    expect(await screen.findByText('from a')).toBeDefined()
    expect(await screen.findByText('from b')).toBeDefined()
  })

  it('keeps the timeline when nothing ran in the window, so it can still pan and zoom', async () => {
    seed([merged])
    await openLanes()
    expect(screen.getByText('Nothing ran in the last 6h.')).toBeDefined()
    expect(screen.getByRole('group', { name: 'Timeline window' })).toBeDefined()
  })

  it('shows a failed history read with its error and retries it', async () => {
    seed([working])
    vi.mocked(api.workspaceTimeline).mockRejectedValueOnce(new ApiError(500, 'timeline unavailable'))
    await openLanes()
    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain('timeline unavailable')
    await userEvent.click(within(alert).getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
  })

  it('reads on past a page the server filtered empty, to the history before it', async () => {
    seed([working])
    const first = Date.now() - 20 * 60_000
    const mail = (seq: number, time: number): Event => ({
      id: `evt_${seq}`, seq, time: new Date(time).toISOString(), workspace_id: workspace.id,
      run_id: working.id, actor_id: '', type: 'coord.message', payload: {},
    })
    vi.mocked(api.workspaceTimeline)
      .mockResolvedValueOnce({ events: [mail(900, first)], next_seq: 0, more: true, older_seq: 500 })
      .mockResolvedValueOnce({ events: [], next_seq: 0, more: true, older_seq: 100 })
      .mockResolvedValueOnce({ events: [mail(1, first - 24 * 60 * 60_000)], next_seq: 0, more: false })
    await openLanes()
    await waitFor(() => expect(api.workspaceTimeline).toHaveBeenCalledTimes(3))
    expect(vi.mocked(api.workspaceTimeline).mock.calls.map(([query]) => query.before_seq)).toEqual([undefined, 500, 100])
    await waitFor(() => expect(useStore.getState().laneHistory[workspace.id]).toMatchObject({ floor: -Infinity, loading: false, capped: false }))
    expect(useStore.getState().laneHistory[workspace.id].events.map((event) => event.seq)).toEqual([1, 900])
  })

  it('counts the stretch a page read with nothing to show as loaded, and stops there', async () => {
    seed([working])
    const now = Date.now()
    const mail: Event = {
      id: 'evt_900', seq: 900, time: new Date(now - 60_000).toISOString(), workspace_id: workspace.id,
      run_id: working.id, actor_id: '', type: 'coord.message', payload: {},
    }
    const reached = now - 3 * 24 * 60 * 60_000
    vi.mocked(api.workspaceTimeline).mockResolvedValueOnce({ events: [mail], next_seq: 0, more: true, older_seq: 500, older_time: new Date(reached).toISOString() })
    await openLanes()
    await waitFor(() => expect(useStore.getState().laneHistory[workspace.id]).toMatchObject({ floor: reached, loading: false }))
    expect(api.workspaceTimeline).toHaveBeenCalledTimes(1)
  })

  it('keeps only the newest of a page that its budget has room for', async () => {
    seed([working])
    const start = Date.now() - 30 * 60_000
    const mail = (seq: number): Event => ({
      id: `evt_${seq}`, seq, time: new Date(start + seq).toISOString(), workspace_id: workspace.id,
      run_id: working.id, actor_id: '', type: 'coord.message', payload: {},
    })
    const range = (from: number, to: number) => Array.from({ length: to - from + 1 }, (_, i) => mail(from + i))
    vi.mocked(api.workspaceTimeline)
      .mockResolvedValueOnce({ events: range(1001, historyBudget + 500), next_seq: 0, more: true, older_seq: 1001 })
      .mockResolvedValueOnce({ events: range(1, 1000), next_seq: 0, more: false })
    await openLanes()
    expect(await screen.findByText('Older history not loaded')).toBeDefined()
    expect(vi.mocked(api.workspaceTimeline).mock.calls.map(([query]) => query.limit)).toEqual([1000, 1000])
    const history = useStore.getState().laneHistory[workspace.id]
    expect(history.events).toHaveLength(historyBudget)
    expect(history).toMatchObject({ olderSeq: 501, floor: Date.parse(mail(501).time) })
    expect(history.events[0].seq).toBe(501)
  })

  it('offers Load more beside a capped history, shows the read running, and reads on from where it stopped', async () => {
    seed([working])
    const start = Date.now() - 30 * 60_000
    const mail = (seq: number): Event => ({
      id: `evt_${seq}`, seq, time: new Date(start + seq).toISOString(), workspace_id: workspace.id,
      run_id: working.id, actor_id: '', type: 'coord.message', payload: {},
    })
    const range = (from: number, to: number) => Array.from({ length: to - from + 1 }, (_, i) => mail(from + i))
    let older!: (page: TimelinePage) => void
    vi.mocked(api.workspaceTimeline)
      .mockResolvedValueOnce({ events: range(1001, historyBudget + 1000), next_seq: 0, more: true, older_seq: 1001 })
      .mockImplementationOnce(() => new Promise((resolve) => { older = resolve }))
    await openLanes()
    expect(await screen.findByText('Older history not loaded')).toBeDefined()
    expect(api.workspaceTimeline).toHaveBeenCalledTimes(1)
    await userEvent.click(screen.getByRole('button', { name: 'Load more' }))
    expect(useStore.getState().laneBudget).toBe(historyBudget + 10_000)
    // While the read runs the control stays, says so, and cannot start a second read.
    expect((await screen.findByRole('button', { name: 'Loading…' }) as HTMLButtonElement).disabled).toBe(true)
    expect(screen.getByText('Older history not loaded')).toBeDefined()
    expect(api.workspaceTimeline).toHaveBeenCalledTimes(2)
    expect(vi.mocked(api.workspaceTimeline).mock.calls[1][0]).toMatchObject({ before_seq: 1001 })
    await act(async () => older({ events: range(1, 1000), next_seq: 0, more: false }))
    await waitFor(() => expect(useStore.getState().laneHistory[workspace.id]).toMatchObject({ floor: -Infinity, capped: false, loading: false }))
    expect(useStore.getState().laneHistory[workspace.id].events).toHaveLength(historyBudget + 1000)
    expect(screen.queryByText('Older history not loaded')).toBeNull()
  })

  it('shows a failed Load more read with the server message and reads on from Retry', async () => {
    seed([working])
    const start = Date.now() - 30 * 60_000
    const mail = (seq: number): Event => ({
      id: `evt_${seq}`, seq, time: new Date(start + seq).toISOString(), workspace_id: workspace.id,
      run_id: working.id, actor_id: '', type: 'coord.message', payload: {},
    })
    const range = (from: number, to: number) => Array.from({ length: to - from + 1 }, (_, i) => mail(from + i))
    vi.mocked(api.workspaceTimeline)
      .mockResolvedValueOnce({ events: range(1001, historyBudget + 1000), next_seq: 0, more: true, older_seq: 1001 })
      .mockRejectedValueOnce(new ApiError(503, 'server did not answer workspace.timeline within 1m0s'))
      .mockResolvedValueOnce({ events: range(1, 1000), next_seq: 0, more: false })
    await openLanes()
    await userEvent.click(await screen.findByRole('button', { name: 'Load more' }))
    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain('server did not answer workspace.timeline within 1m0s')
    await userEvent.click(within(alert).getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(useStore.getState().laneHistory[workspace.id]).toMatchObject({ floor: -Infinity, error: null }))
    expect(vi.mocked(api.workspaceTimeline).mock.calls[2][0]).toMatchObject({ before_seq: 1001 })
    expect(useStore.getState().laneHistory[workspace.id].events).toHaveLength(historyBudget + 1000)
  })

  it('offers Load more only for history the window lacks and only where no read has failed', async () => {
    seed([working])
    await openLanes()
    await waitFor(() => expect(useStore.getState().laneHistory[workspace.id]?.loading).toBe(false))
    const hour = 60 * 60_000
    // Capped, but held back to three hours ago: the 1h window lacks nothing.
    act(() => useStore.getState().setLaneHistory(workspace.id, { capped: true, floor: Date.now() - 3 * hour, olderSeq: 10 }))
    expect(screen.queryByText('Older history not loaded')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Load more' })).toBeNull()
    act(() => useStore.getState().setLaneHistory(workspace.id, { floor: Date.now() - 10 * 60_000 }))
    expect(screen.getByRole('button', { name: 'Load more' })).toBeDefined()
    // A failed read is Retry's to repeat; Load more would raise the budget and read nothing.
    act(() => useStore.getState().setLaneHistory(workspace.id, { error: 'server did not answer workspace.timeline within 1m0s' }))
    expect(screen.queryByRole('button', { name: 'Load more' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Retry' })).toBeDefined()
  })

  it('keeps none of a page that live events left no room for', async () => {
    seed([working])
    const start = Date.now() - 30 * 60_000
    const mail = (seq: number): Event => ({
      id: `evt_${seq}`, seq, time: new Date(start + seq).toISOString(), workspace_id: workspace.id,
      run_id: working.id, actor_id: '', type: 'coord.message', payload: {},
    })
    const range = (from: number, to: number) => Array.from({ length: to - from + 1 }, (_, i) => mail(from + i))
    let older!: (page: TimelinePage) => void
    vi.mocked(api.workspaceTimeline)
      .mockResolvedValueOnce({ events: range(1001, historyBudget + 999), next_seq: 0, more: true, older_seq: 1001 })
      .mockImplementationOnce(() => new Promise((resolve) => { older = resolve }))
    await openLanes()
    await waitFor(() => expect(api.workspaceTimeline).toHaveBeenCalledTimes(2))
    act(() => useStore.getState().appendLaneEvent(mail(historyBudget + 1000)))
    await act(async () => older({ events: range(991, 1000), next_seq: 0, more: true, older_seq: 991 }))
    expect(await screen.findByText('Older history not loaded')).toBeDefined()
    const history = useStore.getState().laneHistory[workspace.id]
    expect(history.events).toHaveLength(historyBudget)
    expect(history.events[0].seq).toBe(1001)
    expect(history.floor).toBe(Date.parse(mail(1001).time))
  })

  it('reads history again when the signed-in member changed during a read, and does not stay loading', async () => {
    seed([working])
    let first!: (page: TimelinePage) => void
    vi.mocked(api.workspaceTimeline)
      .mockImplementationOnce(() => new Promise((resolve) => { first = resolve }))
      .mockResolvedValueOnce({ events: [], next_seq: 0, more: false })
    await openLanes()
    await waitFor(() => expect(api.workspaceTimeline).toHaveBeenCalledTimes(1))
    // Another member signs in on this dashboard while the page is on its way.
    const before = useStore.getState().identityKey
    onTestFinished(() => { useStore.setState({ identityKey: before }) })
    act(() => useStore.setState({ identityKey: 'another member' }))
    await act(async () => first({ events: [], next_seq: 0, more: false }))
    // The page was read for the member before: it is not kept, and the view reads for the new one.
    await waitFor(() => expect(api.workspaceTimeline).toHaveBeenCalledTimes(2))
    await waitFor(() => expect(useStore.getState().laneHistory[workspace.id]).toMatchObject({ loading: false, floor: -Infinity }))
    expect(screen.queryByText('Loading history…')).toBeNull()
  })

  it('drops an older history page read while live events trimmed held history, so no gap reads as loaded', async () => {
    seed([working])
    const start = Date.now() - 30 * 60_000
    const mail = (seq: number): Event => ({
      id: `evt_${seq}`, seq, time: new Date(start + seq).toISOString(), workspace_id: workspace.id,
      run_id: working.id, actor_id: '', type: 'coord.message', payload: {},
    })
    const range = (from: number, to: number) => Array.from({ length: to - from + 1 }, (_, i) => mail(from + i))
    let older!: (page: TimelinePage) => void
    vi.mocked(api.workspaceTimeline)
      .mockResolvedValueOnce({ events: range(1001, historyBudget + 999), next_seq: 0, more: true, older_seq: 1001 })
      .mockImplementationOnce(() => new Promise((resolve) => { older = resolve }))
    await openLanes()
    await waitFor(() => expect(api.workspaceTimeline).toHaveBeenCalledTimes(2))
    act(() => {
      useStore.getState().appendLaneEvent(mail(historyBudget + 1000))
      useStore.getState().appendLaneEvent(mail(historyBudget + 1001))
    })
    await act(async () => older({ events: range(1, 1000), next_seq: 0, more: true, older_seq: 1 }))
    expect(await screen.findByText('Older history not loaded')).toBeDefined()
    const history = useStore.getState().laneHistory[workspace.id]
    expect(history.events[0].seq).toBe(1002)
    expect(history.floor).toBe(Date.parse(mail(1002).time))
  })

  it('says when nothing is in scope', () => {
    seed([])
    useStore.setState({ boardViews: { [workspace.id]: 'lanes' } })
    renderBoard()
    expect(screen.getByText('No sessions in this view.')).toBeDefined()
  })

  it('says when the owner filter hides every run and shows everyone again', async () => {
    seed([working])
    useStore.setState({ ownerFilter: bob.id })
    renderBoard()
    await userEvent.click(screen.getByRole('tab', { name: 'Lanes' }))
    await userEvent.click(screen.getByRole('button', { name: "Show everyone's sessions" }))
    expect(screen.getByRole('tree', { name: 'Session lanes' })).toBeDefined()
  })

  it("does not say the owner filter hid every run while the chosen person's older sessions are left to read", async () => {
    seed([working])
    useStore.setState({ ownerFilter: bob.id, runsLeft: { [workspace.id]: runsLeft({ finished: 3, owners: { [bob.id]: { finished: 3, archived: 0, failed: 0, archivedFailed: 0 } } }) } })
    renderBoard()
    await userEvent.click(screen.getByRole('tab', { name: 'Lanes' }))

    expect(screen.getByText('No sessions in this view.')).toBeDefined()
    expect(screen.queryByRole('heading', { name: 'No sessions of Bob' })).toBeNull()
  })
})
