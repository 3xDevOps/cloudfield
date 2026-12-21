import { act, cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type * as apiModule from '@/lib/api'
import { api } from '@/lib/api'
import type { SessionHistory, SessionItem, WorkflowProgress } from '@/lib/session-types'
import { CenterView } from '@/components/shell/center-view'
import { lookupRoute } from '@/routes/registry'
import '@/routes/run'
import { useStore } from '@/store'
import { item, resetItems, ScriptedSession, say, state, tool } from '@/test/acp-stream'
import { alice, assistantOn, run, serverInfo, workspace } from '@/test/fixtures'
import { StubSocket } from '@/test/stub-socket'
import { atViewport } from '@/test/viewport'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

function Harness() {
  const View = lookupRoute('run')!
  const params = useStore((s) => s.route.params)
  return <View params={params} />
}

function open(agent?: string) {
  useStore.getState().upsertRun(run({ mode: 'acp', acp: true }))
  useStore.setState({ route: { name: 'run', params: { runId: 'run_1', view: 'session', ...(agent ? { agent } : {}) } } })
  return render(<Harness />)
}

function acpSocket(): ScriptedSession {
  return new ScriptedSession(StubSocket.opened.filter((s) => s.url.includes('/ws/acp/run_1')).at(-1)!)
}

class SizedObserver {
  /** What every observed element measures, the run's row included. */
  static width = 736
  /** How tall every scroller measures; each row measures 24. */
  static viewport = 4000
  static reports: (() => void)[] = []
  static resize(width: number) {
    SizedObserver.width = width
    act(() => SizedObserver.reports.forEach((report) => report()))
  }
  constructor(private readonly callback: ResizeObserverCallback) {}
  observe(target: Element) {
    const report = () => {
      const height = (target as HTMLElement).style.overflowY ? SizedObserver.viewport : 24
      const width = SizedObserver.width
      const box = [{ blockSize: height, inlineSize: width }]
      this.callback([{ target, contentRect: { height, width }, borderBoxSize: box, contentBoxSize: box } as unknown as ResizeObserverEntry], this as unknown as ResizeObserver)
    }
    SizedObserver.reports.push(report)
    report()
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
  SizedObserver.width = 736
  SizedObserver.viewport = 4000
  SizedObserver.reports = []
  vi.stubGlobal('ResizeObserver', SizedObserver)
  StubSocket.install()
  resetItems()
  useStore.setState({
    runs: {},
    info: serverInfo,
    members: { [alice.id]: alice },
    workspaces: { [workspace.id]: workspace },
    roomMessages: {},
    acpSessions: {},
    expandedRows: {},
    capabilities: { gateway: 'remote', methods: ['*'], ws: ['events', 'attach'] },
  })
})

afterEach(async () => {
  cleanup()
  await Promise.resolve()
  useStore.setState(useStore.getInitialState(), true)
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

const launch = (turn: number, id: string, description: string, status: string, extra: Record<string, unknown> = {}) =>
  tool(turn, id, 'other', description, status, { tool_name: 'Agent', subagent: { description, type: 'Explore' }, ...extra })

const child = (turn: number, id: string, parent: string, title: string) =>
  tool(turn, id, 'read', title, 'completed', { tool_name: 'Read', parent_id: parent })

/** A finished turn's block is shut; its header opens it. */
async function openSteps(log: HTMLElement, name: RegExp) {
  await userEvent.click(await within(log).findByRole('button', { name }))
}

function transcript(): SessionItem[] {
  return [
    item('turn_start', 1),
    say(1, 'user', 'Map the billing code'),
    launch(1, 'a1', 'Find usages', 'in_progress', { raw_input: { prompt: 'Search the repo for round()' } }),
    launch(1, 'a2', 'Check tests', 'in_progress', { raw_input: { prompt: 'Run the billing tests' } }),
    child(1, 'c1', 'a1', 'Read billing.js'),
    launch(1, 'a1', 'Find usages', 'completed', { raw_input: { prompt: 'Search the repo for round()' }, content: [{ type: 'text', text: 'round() is used in **two** places.' }] }),
    item('turn_end', 1, { stop_reason: 'end_turn' }),
  ]
}

describe('subagents in the session view', () => {
  const waiting = () => {
    open()
    act(() => useStore.getState().upsertRun(run({ mode: 'acp', acp: true, status: 'running', state: 'waiting-agents' })))
    acpSocket().open({}, [item('turn_start', 1), launch(1, 'a1', 'Find usages', 'in_progress'), launch(1, 'a2', 'Check tests', 'in_progress')])
    return screen.findByText('/ 2 agents running')
  }

  const mode = () => screen.queryByText('Enhanced', { selector: 'header *' })

  it('counts the running subagents once in the header row, on the Session tree chip', async () => {
    const chip = await waiting()
    expect(chip.closest('header')!.textContent).not.toContain('subagents running')
    expect(mode()).not.toBeNull()
  })

  it('drops the reason whole when it has under 96px beside the view switch', async () => {
    vi.stubGlobal('ResizeObserver', class extends SizedObserver {
      observe(target: Element) {
        SizedObserver.width = target.matches('header > div:not([role])') ? 80 : 736
        super.observe(target)
      }
    })
    await waiting()
    expect(mode()).toBeNull()
  })

  it('groups consecutive subagents into cards and opens one in the inspector', async () => {
    open()
    acpSocket().open({}, transcript())
    const log = await screen.findByRole('log', { name: 'Chat' })
    await openSteps(log, /^Delegated 2 tasks/)
    expect(await within(log).findByRole('button', { name: /2 subagents \/ 1 stopped/ })).toBeDefined()
    const card = within(log).getByRole('button', { name: 'Find usages, Explore, Done' })
    expect(within(card).getByText('round() is used in two places.')).toBeDefined()
    expect(within(log).getByRole('button', { name: 'Check tests, Explore, Stopped' })).toBeDefined()

    await userEvent.click(card)
    expect(useStore.getState().route.params).toEqual({ runId: 'run_1', view: 'session', agent: 'a1' })
    const inspector = await screen.findByRole('dialog', { name: 'Subagent' })
    expect(within(inspector).getByRole('heading', { name: 'Find usages' })).toBeDefined()
    expect(within(inspector).getByText('Search the repo for round()')).toBeDefined()
    expect(within(inspector).getByRole('button', { name: /Read 1 file/ })).toBeDefined()
    expect(within(inspector).getByRole('heading', { name: 'Report' }).nextElementSibling?.textContent).toBe('round() is used in two places.')
    expect(within(inspector).getByText('1 of 2')).toBeDefined()
    expect(within(log).getByRole('button', { name: 'Find usages, Explore, Done' }).getAttribute('aria-current')).toBe('true')

    await userEvent.click(within(inspector).getByRole('button', { name: 'Next subagent' }))
    expect(useStore.getState().route.params.agent).toBe('a2')
    expect(within(inspector).getByRole('heading', { name: 'Check tests' })).toBeDefined()
    expect(within(inspector).getByText('No tool calls were reported.')).toBeDefined()
    expect(within(inspector).getByRole('button', { name: 'Next subagent' })).toHaveProperty('disabled', true)

    await userEvent.click(within(inspector).getByRole('button', { name: 'Close subagent' }))
    expect(useStore.getState().route.params).toEqual({ runId: 'run_1', view: 'session' })
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Subagent' })).toBeNull())
  })

  it('opens an agent from the address and walks up the breadcrumbs from a nested one', async () => {
    open('n1')
    acpSocket().open({}, [
      item('turn_start', 1),
      launch(1, 'a1', 'Outer', 'in_progress'),
      launch(1, 'n1', 'Inner', 'in_progress', { parent_id: 'a1' }),
      child(1, 'c1', 'n1', 'Read inner.js'),
    ])
    const inspector = await screen.findByRole('dialog', { name: 'Subagent' })
    const path = within(inspector).getByRole('navigation', { name: 'Subagent path' })
    expect(within(path).getByText('Inner').getAttribute('aria-current')).toBe('page')
    await userEvent.click(within(path).getByRole('button', { name: 'Outer' }))
    expect(useStore.getState().route.params.agent).toBe('a1')
    expect(await within(inspector).findByRole('button', { name: 'Inner, Explore, Running' })).toBeDefined()
    await userEvent.click(within(inspector).getByRole('button', { name: 'Chat' }))
    expect(useStore.getState().route.params.agent).toBeUndefined()
  })

  it('reads a prompt the brief item dropped from the whole item', async () => {
    const start = item('turn_start', 1)
    const launched = { ...launch(1, 'a1', 'Find usages', 'completed'), truncated: true }
    vi.mocked(api.runACPItem).mockResolvedValue({
      ...launched,
      tool_call: { ...launched.tool_call!, raw_input: { prompt: 'Search the repo for round()' } },
      truncated: false,
    })
    open('a1')
    acpSocket().open({}, [start, launched])
    const inspector = await screen.findByRole('dialog', { name: 'Subagent' })
    expect(await within(inspector).findByText('Search the repo for round()')).toBeDefined()
    expect(api.runACPItem).toHaveBeenCalledWith('run_1', launched.seq)
  })

  it('shows the real error when the whole item cannot be read', async () => {
    const start = item('turn_start', 1)
    const launched = { ...launch(1, 'a1', 'Find usages', 'completed'), truncated: true }
    vi.mocked(api.runACPItem).mockRejectedValue(new Error('acphost: requested session history has expired'))
    open('a1')
    acpSocket().open({}, [start, launched])
    const inspector = await screen.findByRole('dialog', { name: 'Subagent' })
    expect((await within(inspector).findAllByRole('alert')).map((alert) => alert.textContent)).toEqual([
      'The prompt could not be read: acphost: requested session history has expired',
      'The report could not be read: acphost: requested session history has expired',
    ])
  })

  it('shows a report read error beside a held prompt, and retries it', async () => {
    const start = item('turn_start', 1)
    const launched = { ...launch(1, 'a1', 'Find usages', 'completed', { raw_input: { prompt: 'Search' } }), truncated: true }
    vi.mocked(api.runACPItem).mockClear().mockRejectedValue(new Error('acphost: requested session history has expired'))
    open('a1')
    acpSocket().open({}, [start, launched])
    const inspector = await screen.findByRole('dialog', { name: 'Subagent' })
    expect(within(inspector).getByText('Search')).toBeDefined()
    expect((await within(inspector).findByRole('alert')).textContent).toBe('The report could not be read: acphost: requested session history has expired')
    await userEvent.click(within(inspector).getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(api.runACPItem).toHaveBeenCalledTimes(2))
  })

  it('pages earlier history until the launch is loaded, and says when an agent is unknown', async () => {
    const [start, launched] = [item('turn_start', 1), launch(1, 'a1', 'Find usages', 'in_progress', { raw_input: { prompt: 'Search' } })]
    const later = child(1, 'c1', 'a1', 'Read billing.js')
    const page = Promise.withResolvers<SessionHistory>()
    vi.mocked(api.runACPHistory).mockClear().mockReturnValueOnce(page.promise)
    open('a1')
    acpSocket().open({ oldest_seq: later.seq }, [later])
    const inspector = await screen.findByRole('dialog', { name: 'Subagent' })
    expect(await within(inspector).findByText('Loading earlier history…')).toBeDefined()
    await act(async () => page.resolve({ frames: [start, launched].map((it) => ({ seq: it.seq, item: it })), oldest_seq: start.seq }))
    expect(await within(inspector).findByRole('heading', { name: 'Find usages' })).toBeDefined()
    expect(within(inspector).queryByText('Loading earlier history…')).toBeNull()
    expect(api.runACPHistory).toHaveBeenCalledTimes(1)
  })

  it('says a run has no such subagent once there is no more history', async () => {
    open('missing')
    acpSocket().open({}, [item('turn_start', 1)])
    const inspector = await screen.findByRole('dialog', { name: 'Subagent' })
    expect(await within(inspector).findByText('The loaded history has no subagent missing.')).toBeDefined()
  })

  it('shows the failure and retries when earlier history cannot be read', async () => {
    item('turn_start', 1)
    const later = child(1, 'c1', 'a1', 'Read billing.js')
    vi.mocked(api.runACPHistory).mockClear().mockRejectedValueOnce(new Error('acphost: history unavailable'))
    open('a1')
    acpSocket().open({ oldest_seq: later.seq }, [later])
    const inspector = await screen.findByRole('dialog', { name: 'Subagent' })
    expect(await within(inspector).findByText('acphost: history unavailable')).toBeDefined()
    vi.mocked(api.runACPHistory).mockResolvedValueOnce({ frames: [], oldest_seq: 1 })
    await userEvent.click(within(inspector).getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(api.runACPHistory).toHaveBeenCalledTimes(2))
  })

  // A session log shorter than its viewport pages to fill it, and jsdom never scrolls it away from the top, so
  // it would page behind the inspector until history ran out. A log taller than its viewport leaves every
  // request to the inspector.
  const fullSessionLog = () => { SizedObserver.viewport = 16 }

  it('does not page history for an unknown subagent until asked', async () => {
    let page = 100
    vi.mocked(api.runACPHistory).mockClear().mockImplementation(async () => {
      const older = { ...child(1, `c${page}`, 'other', 'Read billing.js'), seq: --page }
      return { frames: [{ seq: older.seq, item: older }], oldest_seq: 1 }
    })
    fullSessionLog()
    open('missing')
    acpSocket().open({ oldest_seq: 100 }, [{ ...child(1, 'c100', 'other', 'Read billing.js'), seq: 100 }])
    const inspector = await screen.findByRole('dialog', { name: 'Subagent' })
    const more = await within(inspector).findByRole('button', { name: 'Load earlier history' })
    expect(api.runACPHistory).not.toHaveBeenCalled()
    await userEvent.click(more)
    await waitFor(() => expect(api.runACPHistory).toHaveBeenCalledTimes(1))
  })

  it('stops auto-paging for a known subagent after five pages and offers the button', async () => {
    let page = 100
    vi.mocked(api.runACPHistory).mockClear().mockImplementation(async () => {
      const older = { ...child(1, `c${page}`, 'a1', 'Read billing.js'), seq: --page }
      return { frames: [{ seq: older.seq, item: older }], oldest_seq: 1 }
    })
    fullSessionLog()
    open('a1')
    acpSocket().open({ oldest_seq: 100 }, [{ ...child(1, 'c100', 'a1', 'Read billing.js'), seq: 100 }])
    const inspector = await screen.findByRole('dialog', { name: 'Subagent' })
    await within(inspector).findByRole('button', { name: 'Load earlier history' })
    expect(api.runACPHistory).toHaveBeenCalledTimes(5)
  })

  it('shows a subagent whose launch is not loaded as a Not loaded card', async () => {
    open()
    acpSocket().open({ oldest_seq: 2 }, [item('turn_start', 1), say(1, 'user', 'Map it'), child(1, 'c1', 'ghost', 'Read billing.js')])
    const log = await screen.findByRole('log', { name: 'Chat' })
    expect(await within(log).findByRole('button', { name: 'Subagent, Not loaded' })).toBeDefined()
  })

  it('shows a not loaded subagent even when no main item of its turn is held', async () => {
    open()
    acpSocket().open({}, [child(1, 'c1', 'ghost', 'Read billing.js')])
    const log = await screen.findByRole('log', { name: 'Chat' })
    const card = await within(log).findByRole('button', { name: 'Subagent, Not loaded' })
    expect(within(card).getByText('Its launch is not in the conversation history / Read billing.js')).toBeDefined()
  })

  it('previews a report without Latin letters', async () => {
    open()
    acpSocket().open({}, [item('turn_start', 1), launch(1, 'a1', 'Check', 'completed', { content: [{ type: 'text', text: '## 检查完成' }] })])
    const log = await screen.findByRole('log', { name: 'Chat' })
    expect(await within(log).findByText('检查完成')).toBeDefined()
  })

  it('says when the server cut the launch input that held the prompt', async () => {
    open('a1')
    acpSocket().open({}, [item('turn_start', 1), launch(1, 'a1', 'Find usages', 'in_progress', { raw_input: '{"prompt":"Search the re' })])
    const inspector = await screen.findByRole('dialog', { name: 'Subagent' })
    expect(await within(inspector).findByText('The launch input is longer than the conversation log keeps, so its prompt is not available.')).toBeDefined()
  })

  it('says the prompt is unavailable when the stored launch stays cut', async () => {
    const start = item('turn_start', 1)
    const cut = { ...launch(1, 'a1', 'Find usages', 'in_progress', { raw_input: '{"prompt":"Search the re' }), truncated: true }
    vi.mocked(api.runACPItem).mockResolvedValue(cut)
    open('a1')
    acpSocket().open({}, [start, cut])
    const inspector = await screen.findByRole('dialog', { name: 'Subagent' })
    expect(await within(inspector).findByText('The launch input is longer than the conversation log keeps, so its prompt is not available.')).toBeDefined()
    expect(api.runACPItem).toHaveBeenCalledWith('run_1', cut.seq)
  })

  it('closes an inline inspector when Details opens', async () => {
    SizedObserver.width = 1180
    open('a1')
    acpSocket().open({}, transcript())
    expect(await screen.findByRole('complementary', { name: 'Subagent' })).toBeDefined()
    await userEvent.click(screen.getByRole('button', { name: 'Details' }))
    expect(useStore.getState().route.params.agent).toBeUndefined()
    expect(await screen.findByRole('complementary', { name: 'Session details' })).toBeDefined()
  })

  it('opens the inspector over the run where inline it would leave the run too narrow to read', async () => {
    SizedObserver.width = 1000
    open('a1')
    acpSocket().open({}, transcript())
    expect(await screen.findByRole('dialog', { name: 'Subagent' })).toBeDefined()
    expect(screen.queryByRole('complementary', { name: 'Subagent' })).toBeNull()
  })

  it('closes an inline inspector the docking assistant squeezes out, leaving focus where it was', async () => {
    atViewport(1500)
    SizedObserver.width = 1180
    useStore.getState().upsertRun(run({ mode: 'acp', acp: true }))
    useStore.setState({ route: { name: 'run', params: { runId: 'run_1', view: 'session', agent: 'a1' } }, assistantStatus: assistantOn })
    render(<main id="main"><CenterView /></main>)
    acpSocket().open({}, transcript())
    expect(await screen.findByRole('complementary', { name: 'Subagent' })).toBeDefined()
    const outside = document.body.appendChild(document.createElement('textarea'))
    outside.focus()
    act(() => useStore.getState().setAssistantOpen(true))
    SizedObserver.resize(1000)
    expect(useStore.getState().route.params.agent).toBeUndefined()
    expect(screen.queryByRole('complementary', { name: 'Subagent' })).toBeNull()
    expect(screen.queryByRole('dialog', { name: 'Subagent' })).toBeNull()
    expect(document.activeElement).toBe(outside)
    outside.remove()
  })

  it('keeps New session open over a session whose inline inspector the docking assistant squeezes out', async () => {
    atViewport(1500)
    SizedObserver.width = 1180
    useStore.getState().upsertRun(run({ mode: 'acp', acp: true }))
    useStore.setState({ route: { name: 'run', params: { runId: 'run_1', view: 'session', agent: 'a1' } }, assistantStatus: assistantOn })
    render(<main id="main"><CenterView /></main>)
    acpSocket().open({}, transcript())
    expect(await screen.findByRole('complementary', { name: 'Subagent' })).toBeDefined()
    act(() => useStore.getState().openLaunch())
    act(() => useStore.getState().setAssistantOpen(true))
    SizedObserver.resize(1000)
    expect(useStore.getState().route.name).toBe('launch')
  })

  it('moves an inline inspector to the side sheet when the run narrows for any other reason', async () => {
    SizedObserver.width = 1180
    open('a1')
    acpSocket().open({}, transcript())
    expect(await screen.findByRole('complementary', { name: 'Subagent' })).toBeDefined()
    SizedObserver.resize(1000)
    expect(await screen.findByRole('dialog', { name: 'Subagent' })).toBeDefined()
    expect(useStore.getState().route.params.agent).toBe('a1')
  })

  it('reads a background Agent as launched in the background, not done', async () => {
    const raw_input = { run_in_background: true, prompt: 'x' }
    open()
    acpSocket().open({}, [
      item('turn_start', 1),
      launch(1, 'a1', 'Watch CI', 'in_progress', { raw_input }),
      launch(1, 'a1', 'Watch CI', 'completed', { raw_input, content: [{ type: 'text', text: 'Async agent launched successfully.' }] }),
    ])
    const log = await screen.findByRole('log', { name: 'Chat' })
    const card = await within(log).findByRole('button', { name: 'Watch CI, Explore, Launched' })
    expect(within(card).getByText('Launched in the background')).toBeDefined()
    expect(within(log).queryByText('Async agent launched successfully.')).toBeNull()
  })

  it('reads older history for a running background subagent the replay left out', async () => {
    const raw_input = { description: 'Find usages', prompt: 'Search the repo for round()' }
    const earlier = [
      item('turn_start', 1),
      say(1, 'user', 'Map the billing code'),
      launch(1, 'a1', 'Find usages', 'pending', { raw_input }),
      launch(1, 'a1', 'Find usages', 'completed', { raw_input, task: { id: 't1', type: 'local_agent', status: 'running' }, content: [{ type: 'text', text: 'Async agent launched successfully.' }] }),
    ]
    const replayed = Array.from({ length: 12 }, (_, i) => say(1, 'assistant', `Still working ${i}`))
    vi.mocked(api.runACPHistory).mockClear().mockResolvedValue({ frames: earlier.map((it) => ({ seq: it.seq, item: it })), oldest_seq: earlier[0]!.seq })
    SizedObserver.viewport = 100
    open()
    acpSocket().open({ oldest_seq: replayed[0]!.seq, state: state({ turn_in_flight: true, tasks: [{ id: 't1', type: 'local_agent', holds: true }] }) }, replayed)
    const log = await screen.findByRole('log', { name: 'Chat' })
    expect(await within(log).findByRole('button', { name: 'Find usages, Explore, Running' })).toBeDefined()
    expect(api.runACPHistory).toHaveBeenCalledTimes(1)
  })

  it('reports a background subagent by its last message once its task ends', async () => {
    const task = (status: string) => ({ task: { id: `t-${status}`, type: 'local_agent', status }, content: [{ type: 'text', text: 'Async agent launched successfully.' }] })
    open()
    acpSocket().open({}, [
      item('turn_start', 1),
      launch(1, 'a1', 'Coverage', 'completed', task('running')),
      launch(1, 'a2', 'Broken', 'completed', task('running')),
      item('message', 1, { message: { role: 'assistant', message_id: 'r1', parent_id: 'a1', text: '## Coverage is ' } }),
      item('message', 1, { message: { role: 'assistant', message_id: 'r1', parent_id: 'a1', text: '91%\n\nDetails follow.', complete: true } }),
      item('message', 1, { message: { role: 'assistant', message_id: 'r2', parent_id: 'a2', text: 'API Error: 400', complete: true } }),
      launch(1, 'a1', 'Coverage', 'completed', task('completed')),
      launch(1, 'a2', 'Broken', 'completed', task('failed')),
      item('turn_end', 1, { stop_reason: 'end_turn' }),
    ])
    const log = await screen.findByRole('log', { name: 'Chat' })
    await openSteps(log, /^Delegated 2 tasks/)
    expect(within(await within(log).findByRole('button', { name: 'Coverage, Explore, Done' })).getByText('Coverage is 91%')).toBeDefined()
    expect(within(within(log).getByRole('button', { name: 'Broken, Explore, Failed' })).getByText('API Error: 400')).toBeDefined()
  })

  it('summarises a report by its first line without markdown marks', async () => {
    const report = (text: string) => [{ type: 'text', text }]
    open()
    acpSocket().open({}, [
      item('turn_start', 1),
      launch(1, 'a1', 'Coverage', 'completed', { content: report('## Coverage report\n\nbody') }),
      launch(1, 'a2', 'Listing', 'completed', { content: report('- **bold** item') }),
      item('turn_end', 1, { stop_reason: 'end_turn' }),
    ])
    const log = await screen.findByRole('log', { name: 'Chat' })
    await openSteps(log, /^Delegated 2 tasks/)
    expect(within(await within(log).findByRole('button', { name: 'Coverage, Explore, Done' })).getByText('Coverage report')).toBeDefined()
    expect(within(within(log).getByRole('button', { name: 'Listing, Explore, Done' })).getByText('bold item')).toBeDefined()
  })

  it('adds no changed-files row for a subagent edit', async () => {
    open()
    acpSocket().open({}, [
      item('turn_start', 1),
      launch(1, 'a1', 'Edit it', 'in_progress'),
      tool(1, 'e1', 'edit', 'Edit a.go', 'completed', { parent_id: 'a1', diffs: [{ path: 'a.go', patch: '+x\n-y\n' }] }),
      tool(1, 'e2', 'edit', 'Edit a.go', 'completed', { diffs: [{ path: 'a.go', patch: '+z\n' }] }),
      item('turn_end', 1, { stop_reason: 'end_turn' }),
    ])
    const log = await screen.findByRole('log', { name: 'Chat' })
    await openSteps(log, /^Delegated 1 task and edited 1 file/)
    await within(log).findByRole('button', { name: /Edit it/ })
    expect(log.textContent).not.toContain('Changed')
  })

  it('steps and closes subagents without history entries, and ties the group to its cards', async () => {
    open()
    acpSocket().open({}, transcript())
    const log = await screen.findByRole('log', { name: 'Chat' })
    await openSteps(log, /^Delegated 2 tasks/)
    const group = await within(log).findByRole('button', { name: /2 subagents/ })
    const list = document.getElementById(group.getAttribute('aria-controls')!)
    expect(list?.contains(within(log).getByRole('button', { name: 'Find usages, Explore, Done' }))).toBe(true)

    await userEvent.click(within(log).getByRole('button', { name: 'Find usages, Explore, Done' }))
    const inspector = await screen.findByRole('dialog', { name: 'Subagent' })
    const push = vi.spyOn(window.history, 'pushState')
    const replace = vi.spyOn(window.history, 'replaceState')
    await userEvent.click(within(inspector).getByRole('button', { name: 'Next subagent' }))
    expect(useStore.getState().route.params.agent).toBe('a2')
    await userEvent.click(within(inspector).getByRole('button', { name: 'Close subagent' }))
    expect(useStore.getState().route.params.agent).toBeUndefined()
    expect(push).not.toHaveBeenCalled()
    expect(replace).toHaveBeenCalled()
  })
})

const progress: WorkflowProgress = {
  name: 'fix-flaky-tests',
  phases: [{ index: 1, title: 'Reproduce' }, { index: 2, title: 'Fix' }],
  agents: [
    { index: 0, label: 'Warm cache', state: 'done', cached: true },
    { index: 1, label: 'Run suite', phase: 1, type: 'general-purpose', state: 'done', result: '**Found** 3 flaky tests\nmore', duration_ms: 80_000, tokens: 40_000 },
    { index: 2, label: 'Patch retry', phase: 2, state: 'running', tool: 'Bash', tool_summary: 'npm test -- auth', prompt: 'Patch the retry helper' },
    { index: 3, label: 'Bisect login', phase: 2, model: 'sonnet', state: 'failed', error: 'exit 1: bad revision', tool_calls: 4, tokens: 1000, attempt: 2, prompt: 'Bisect the login failure' },
    { index: 4, label: 'Verify', phase: 2, state: 'queued' },
  ],
  logs: ['phase 1 done', 'phase 2 started'],
}

const flow = (status: 'running' | 'completed' | 'failed' | 'stopped', workflow?: WorkflowProgress, extra: Record<string, unknown> = {}) =>
  tool(1, 'w1', 'other', 'Workflow', 'completed', { tool_name: 'Workflow', raw_input: { script: 'await agent("x")' }, task: { id: 't1', type: 'local_workflow', status, workflow }, ...extra })

/** The workflow's stat row, each figure after its label. */
const stats = (inspector: ReturnType<typeof within>) => inspector.getAllByRole('term').map((term: HTMLElement) => `${term.textContent} ${term.nextElementSibling?.textContent}`)

async function inspect(items: SessionItem[]) {
  open('w1')
  acpSocket().open({}, items)
  const inspector = within(await screen.findByRole('dialog', { name: 'Subagent' }))
  await inspector.findByRole('button', { name: 'Script' })
  return inspector
}

describe('the subagents bar', () => {
  it('stays out of a session that launched nothing', async () => {
    open()
    acpSocket().open({}, [item('turn_start', 1), say(1, 'user', 'Hello')])
    await screen.findByRole('log', { name: 'Chat' })
    expect(screen.queryByRole('region', { name: 'Subagents and workflows' })).toBeNull()
  })

  it('lists every top-level subagent and workflow, running first, and opens one', async () => {
    open()
    acpSocket().open({}, [...transcript(), item('turn_start', 2), launch(2, 'a3', 'Watch CI', 'in_progress'), flow('running', progress)])
    const bar = within(await screen.findByRole('region', { name: 'Subagents and workflows' }))
    const header = bar.getByRole('button', { name: '3 subagents and 1 workflow / 2 running, 1 stopped' })
    expect(header.getAttribute('aria-expanded')).toBe('false')
    expect(bar.queryAllByRole('listitem')).toHaveLength(0)

    await userEvent.click(header)
    expect(bar.getAllByRole('listitem').map((row) => row.textContent)).toEqual([
      expect.stringMatching(/^Watch CIRunning \d+h \d+m$/),
      'fix-flaky-testsRunning 2 of 5 agents done 1 failed ',
      'Check testsStopped 3.0s',
      'Find usagesDone 3.0s',
    ])
    // The list opens above the toggle, so the toggle stays under the pointer.
    expect(header.compareDocumentPosition(bar.getByRole('list')) & Node.DOCUMENT_POSITION_PRECEDING).toBeTruthy()
    await userEvent.click(bar.getByRole('button', { name: /^fix-flaky-tests/ }))
    expect(useStore.getState().route.params.agent).toBe('w1')
    // The inspector is a sheet at this width, which hides the bar behind it from the accessibility tree.
    expect(bar.getByRole('button', { name: /^fix-flaky-tests/, hidden: true }).getAttribute('aria-current')).toBe('true')
    expect(bar.getByRole('button', { name: /^Watch CI/, hidden: true }).getAttribute('aria-current')).toBeNull()
  })

  it('leaves the bar out of a finished session once every subagent is done', async () => {
    open()
    acpSocket().open({}, [item('turn_start', 1), launch(1, 'a1', 'Find usages', 'completed'), item('turn_end', 1, { stop_reason: 'end_turn' })])
    expect(await screen.findByRole('region', { name: 'Subagents and workflows' })).toBeDefined()
    act(() => useStore.getState().upsertRun(run({ mode: 'acp', acp: true, status: 'needs-attention', state: 'finished', reason: 'agent reported success', status_seq: 1 })))
    await waitFor(() => expect(screen.queryByRole('region', { name: 'Subagents and workflows' })).toBeNull())
  })
})

describe('a workflow', () => {
  it('shows its progress on the card', async () => {
    open()
    const socket = acpSocket()
    socket.open({}, [item('turn_start', 1), flow('running', progress)])
    const log = await screen.findByRole('log', { name: 'Chat' })
    const card = await within(log).findByRole('button', { name: 'fix-flaky-tests, Workflow, Running' })
    expect(within(card).getByText('2 of 5 agents')).toBeDefined()
    expect(within(card).getByText('Phase 2 of 2: Fix / 1 running / 1 failed')).toBeDefined()
    expect(within(card).getByText('Open')).toBeDefined()

    socket.items(flow('failed', progress))
    expect(await within(log).findByText('1 of 5 agents failed: exit 1: bad revision')).toBeDefined()
  })

  it('lists its agents under their phases, with the failed one open', async () => {
    const inspector = await inspect([item('turn_start', 1), flow('running', progress)])
    expect(inspector.getByRole('heading', { name: 'fix-flaky-tests' })).toBeDefined()
    expect(stats(inspector)).toEqual(['Agents done 2 of 5', 'Running 1', 'Failed 1', 'Queued 1', 'Tokens 41K'])
    expect(inspector.getAllByRole('heading', { level: 3 }).map((heading) => heading.textContent)).toEqual(['Reproduce 1 of 1 done', 'Fix 0 of 3 done'])
    expect([...screen.getByRole('dialog', { name: 'Subagent' }).querySelectorAll('[data-slot=agent-card]')].map((card) => card.getAttribute('aria-label'))).toEqual([
      'Warm cache, Done', 'Run suite, general-purpose, Done', 'Patch retry, Running', 'Bisect login, Failed', 'Verify, Queued',
    ])
    expect(within(inspector.getByRole('button', { name: 'Warm cache, Done' })).getByText('Reused a cached result')).toBeDefined()
    const suite = inspector.getByRole('button', { name: 'Run suite, general-purpose, Done' })
    expect(within(suite).getByText('Found 3 flaky tests')).toBeDefined()
    expect(within(suite).getByText('1m 20s')).toBeDefined()
    expect(within(inspector.getByRole('button', { name: 'Patch retry, Running' })).getByText('Bash: npm test -- auth')).toBeDefined()

    const failed = inspector.getByRole('button', { name: 'Bisect login, Failed' })
    expect(failed.getAttribute('aria-expanded')).toBe('true')
    expect(within(failed).getByText('attempt 2')).toBeDefined()
    expect(within(failed).queryByText('Open')).toBeNull()
    expect(inspector.getByText('sonnet / 4 tool calls / 1K tokens')).toBeDefined()
    expect(inspector.getAllByText('Workflow agents report status and a short result, not a transcript.')).toHaveLength(1)
    expect(inspector.getByText('Bisect the login failure')).toBeDefined()
    expect(inspector.getAllByText('exit 1: bad revision')).toHaveLength(1)
    await userEvent.click(failed)
    expect(failed.getAttribute('aria-expanded')).toBe('false')
    expect(inspector.queryByText('Bisect the login failure')).toBeNull()

    expect(suite.getAttribute('aria-expanded')).toBe('false')
    expect(suite.className).toContain('focus-visible:-outline-offset-2')
    expect(suite.className).not.toContain('shadow-card')
    await userEvent.click(suite)
    expect(inspector.getByText('Result')).toBeDefined()

    await userEvent.click(inspector.getByRole('button', { name: 'Log / last 2 lines' }))
    expect(inspector.getByText(/phase 2 started/)).toBeDefined()
    expect(inspector.queryByText('await agent("x")')).toBeNull()
    await userEvent.click(inspector.getByRole('button', { name: 'Script' }))
    expect(inspector.getByText('await agent("x")')).toBeDefined()
    expect(inspector.queryByText('No activity yet.')).toBeNull()
  })

  it('wraps a long phase title instead of cutting it', async () => {
    const title = 'Reproduce the flaky login test on every runner'
    const inspector = await inspect([item('turn_start', 1), flow('running', { ...progress, phases: [{ index: 1, title }, { index: 2, title: 'Fix' }] })])
    expect(inspector.getByText(title).closest('.truncate, .h-6')).toBeNull()
  })

  it('reads the rows a stopped workflow left behind as stopped and not started', async () => {
    const inspector = await inspect([item('turn_start', 1), flow('stopped', progress)])
    expect(stats(inspector)).toEqual(['Agents done 2 of 5', 'Failed 1', 'Stopped 1', 'Not started 1', 'Tokens 41K'])
    expect(within(inspector.getByRole('button', { name: 'Patch retry, Stopped' })).getByText('Stopped')).toBeDefined()
    expect(within(inspector.getByRole('button', { name: 'Verify, Not started' })).getByText('Not started')).toBeDefined()
  })

  it('says a running workflow is starting until it reports an agent, and a finished one launched none', async () => {
    const inspector = await inspect([item('turn_start', 1), flow('running', { name: 'fix-flaky-tests' })])
    expect(inspector.getByText('Agents appear here as the script launches them.')).toBeDefined()
    acpSocket().items(flow('completed', { name: 'fix-flaky-tests' }))
    expect(await inspector.findByText('This workflow launched no agents.')).toBeDefined()
  })

  it('offers only the script of a workflow recorded without progress', async () => {
    const inspector = await inspect([item('turn_start', 1), flow('completed')])
    expect(inspector.getByText('This workflow ran before Cloudfield recorded per-agent progress. Only its script is available.')).toBeDefined()
    expect(inspector.getByRole('button', { name: 'Script' }).getAttribute('aria-expanded')).toBe('true')
    expect(inspector.getByText('await agent("x")')).toBeDefined()
  })

  it('counts the agents the server left out', async () => {
    const inspector = await inspect([item('turn_start', 1), flow('running', { ...progress, omitted: 12 })])
    expect(inspector.getByText('12 more agents are not shown or counted.')).toBeDefined()
  })

  it('reads a workflow cut for the wire whole, and shows the real error when that fails', async () => {
    const start = item('turn_start', 1)
    const cut = { ...flow('running', { name: 'fix-flaky-tests' }, { raw_input: 'await agent(' }), truncated: true }
    vi.mocked(api.runACPItem).mockRejectedValue(new Error('acphost: requested session history has expired'))
    const inspector = await inspect([start, cut])
    expect((await inspector.findAllByRole('alert'))[0]!.textContent).toBe('The workflow could not be read: acphost: requested session history has expired')

    vi.mocked(api.runACPItem).mockResolvedValue({ ...cut, tool_call: { ...cut.tool_call!, task: { id: 't1', status: 'running', workflow: progress } }, truncated: false })
    await userEvent.click(inspector.getAllByRole('button', { name: 'Retry' })[0]!)
    expect(await inspector.findByRole('button', { name: 'Bisect login, Failed' })).toBeDefined()
  })

  it('keeps the rows and script of a cut workflow up while its next snapshot is read', async () => {
    const cut = () => ({ ...flow('running', { name: 'fix-flaky-tests' }, { raw_input: undefined }), truncated: true })
    const start = item('turn_start', 1)
    const first = cut()
    vi.mocked(api.runACPItem).mockClear().mockResolvedValue({ ...flow('running', progress), seq: first.seq })
    const inspector = await inspect([start, first])
    await inspector.findByRole('button', { name: 'Bisect login, Failed' })
    await userEvent.click(inspector.getByRole('button', { name: 'Script' }))

    vi.mocked(api.runACPItem).mockReturnValue(new Promise(() => {}))
    acpSocket().items(cut())
    await waitFor(() => expect(api.runACPItem).toHaveBeenCalledTimes(2))
    expect(inspector.getByRole('button', { name: 'Bisect login, Failed' })).toBeDefined()
    expect(inspector.getByText('await agent("x")')).toBeDefined()
    expect(inspector.queryByText('Loading the prompt…')).toBeNull()
  })
})
