import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type * as apiModule from '@/lib/api'
import { api, ApiError, codeInvalidState } from '@/lib/api'
import type { SessionState } from '@/lib/session-types'
import type { Run, SideQuestion } from '@/lib/types'
import { lookupRoute } from '@/routes/registry'
import '@/routes/run'
import { saveComposerDraft, sentDraft } from '@/routes/run/composer-state'
import { useStore } from '@/store'
import { applyEvent } from '@/store/sync'
import { ScriptedSession, state } from '@/test/acp-stream'
import { agentInfo, alice, assistantOn, bob, run, serverInfo, workspace } from '@/test/fixtures'
import { StubSocket } from '@/test/stub-socket'
import { atViewport } from '@/test/viewport'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

/** jsdom lays nothing out: every element reports `width`, so the session's row decides whether the panel docks. */
class SizedObserver {
  static width = 1400
  constructor(private readonly callback: ResizeObserverCallback) {}
  observe(target: Element) {
    const height = (target as HTMLElement).style.overflowY ? 4000 : 24
    const box = [{ blockSize: height, inlineSize: SizedObserver.width }]
    this.callback([{ target, contentRect: { height, width: SizedObserver.width }, borderBoxSize: box, contentBoxSize: box } as unknown as ResizeObserverEntry], this as unknown as ResizeObserver)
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
  SizedObserver.width = 1400
  vi.stubGlobal('ResizeObserver', SizedObserver)
  StubSocket.install()
  useStore.setState({
    runs: {},
    info: serverInfo,
    agentList: { identity: null, agents: [agentInfo({ side_questions: true })] },
    members: { [alice.id]: alice, [bob.id]: bob },
    workspaces: { [workspace.id]: workspace },
    roomMessages: {},
    acpSessions: {},
    capabilities: { gateway: 'remote', methods: ['*'], ws: ['events', 'attach'] },
  })
  vi.mocked(api.runSideList).mockReset().mockResolvedValue([])
  vi.mocked(api.runSideAsk).mockReset()
  vi.mocked(api.runInject).mockClear()
  vi.mocked(api.runRoomPost).mockClear()
  vi.mocked(api.runWake).mockClear()
  vi.mocked(api.runResume).mockClear()
})

afterEach(async () => {
  cleanup()
  saveComposerDraft('run_1', { ...sentDraft, error: undefined, selectionQuestion: undefined })
  await Promise.resolve()
  useStore.setState(useStore.getInitialState(), true)
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

function question(over: Partial<SideQuestion> = {}): SideQuestion {
  return { id: 'sq_1', run_id: 'run_1', asker_member_id: alice.id, question: 'Why is the build red?', state: 'pending', created_at: '2026-12-11T10:00:00Z', ...over }
}

function showSession(record: Run) {
  const View = lookupRoute('run')!
  useStore.getState().upsertRun(record)
  const params = { runId: 'run_1', view: 'session' }
  useStore.setState({ route: { name: 'run', params } })
  render(<View params={params} />)
}

/** Opens run_1's Chat with its agent stream live and holding control; `null` is a session with no agent running, as one asleep. */
function open(over: Partial<SessionState> | null = {}, harness = 'claude') {
  showSession(run({ mode: 'acp', acp: true, harness }))
  const socket = StubSocket.opened.filter((s) => s.url.includes('/ws/acp/run_1')).at(-1)!
  new ScriptedSession(socket).open({ has_control: true, control_generation: 4, state: over ? state(over) : undefined })
}

const box = () => screen.findByRole('combobox', { name: 'Message the agent' })
const panel = () => screen.findByRole('complementary', { name: 'Side questions' })

describe('/btw in the composer', () => {
  it('lists /btw first, over an agent command of the same name, where the agent catalogue says the agent answers side questions', async () => {
    open({ commands: [{ name: 'help', description: 'List commands' }, { name: 'btw', description: 'The agent’s own btw' }] })
    await userEvent.type(await box(), '/')
    const options = screen.getAllByRole('option')
    // The picked row carries the Enter keycap.
    expect(options.map((option) => option.textContent)).toEqual(['/btwAsk a side question without interruptingEnter', '/helpList commands'])
  })

  it('offers no /btw for an agent whose catalogue entry does not answer side questions', async () => {
    useStore.setState({ agentList: { identity: null, agents: [agentInfo()] } })
    open({ commands: [{ name: 'help', description: 'List commands' }] })
    await userEvent.type(await box(), '/')
    expect(screen.getAllByRole('option').map((option) => option.textContent)).toEqual(['/helpList commandsEnter'])
    expect(screen.queryByRole('button', { name: 'Side questions' })).toBeNull()
  })

  it('asks with Enter during a running turn, never steering, and shows the question pending in the panel it opens', async () => {
    vi.mocked(api.runSideAsk).mockResolvedValue(question())
    open({ turn_in_flight: true, steering: true })
    const field = await box()
    await userEvent.type(field, '/btw Why is the build red?')
    expect(screen.getByRole('button', { name: 'Ask' })).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Steer' })).toBeNull()
    await userEvent.keyboard('{Enter}')

    const aside = await panel()
    expect(api.runSideAsk).toHaveBeenCalledWith('run_1', 'Why is the build red?', expect.any(String))
    expect(api.runInject).not.toHaveBeenCalled()
    expect(within(aside).getByText('Why is the build red?')).toBeDefined()
    expect(within(aside).getByText('Answering…')).toBeDefined()
    expect(field).toHaveProperty('value', '')
    expect(document.activeElement).toBe(field)
    expect(screen.queryByRole('complementary', { name: 'Session details' }), 'one panel on the right at a time').toBeNull()
    expect(screen.getByRole('button', { name: 'Side questions' }).getAttribute('aria-expanded')).toBe('true')
  })

  it('asks while the session has no agent running, as when it sleeps, and keeps the header toggle', async () => {
    vi.mocked(api.runSideAsk).mockResolvedValue(question({ question: 'what is left?' }))
    open(null)
    expect(screen.getByRole('button', { name: 'Side questions' })).toBeDefined()
    await userEvent.type(await box(), '/btw what is left?')
    await userEvent.keyboard('{Enter}')
    await panel()
    expect(api.runSideAsk).toHaveBeenCalledWith('run_1', 'what is left?', expect.any(String))
    expect(api.runInject).not.toHaveBeenCalled()
  })

  it('asks with the queue keys too', async () => {
    vi.mocked(api.runSideAsk).mockResolvedValue(question())
    open({ turn_in_flight: true, steering: true })
    await userEvent.type(await box(), '/btw Why is the build red?')
    await userEvent.keyboard('{Control>}{Shift>}{Enter}{/Shift}{/Control}')
    await panel()
    expect(api.runSideAsk).toHaveBeenCalledTimes(1)
    expect(api.runInject).not.toHaveBeenCalled()
  })

  it('shows the server’s refusal word for word and keeps the draft', async () => {
    const refusal = 'run.side.ask: A side question is still being answered.'
    vi.mocked(api.runSideAsk).mockRejectedValue(new ApiError(400, refusal, codeInvalidState))
    open()
    const field = await box()
    await userEvent.type(field, '/btw And the tests?')
    await userEvent.keyboard('{Enter}')
    expect((await screen.findByRole('alert')).textContent).toContain(refusal)
    expect(field).toHaveProperty('value', '/btw And the tests?')
    expect(screen.queryByRole('complementary', { name: 'Side questions' })).toBeNull()
  })

  it('opens the panel for a bare /btw and asks nothing', async () => {
    open()
    const field = await box()
    await userEvent.type(field, '/btw')
    // The first Enter picks the suggestion, the second runs it.
    await userEvent.keyboard('{Enter}{Enter}')
    expect(await panel()).toBeDefined()
    expect(api.runSideAsk).not.toHaveBeenCalled()
    expect(field).toHaveProperty('value', '')
  })
})

describe('/btw in Standard', () => {
  function standard(harness = 'claude', over: Partial<Run> = {}) {
    useStore.setState({ agentList: { identity: null, agents: [agentInfo({ name: harness, standard_side_questions: true })] } })
    showSession(run({ harness, mode: 'tui', acp: false, ...over }))
    return screen.getByRole('textbox', { name: 'Message the agent' })
  }

  it('offers /btw and asks without moderation while another member controls the terminal', async () => {
    vi.mocked(api.runSideAsk).mockResolvedValue(question())
    const field = standard('claude', { controller_member_id: bob.id })
    expect(field.getAttribute('placeholder')).toContain('/btw')
    await userEvent.type(field, '/btw Why is the build red?')
    expect(screen.getByRole('button', { name: 'Ask' })).toBeDefined()
    expect(screen.getByText(/Uses the model the session started with, not changes made in the terminal/)).toBeDefined()
    expect(api.runSideAsk).not.toHaveBeenCalled()
    await userEvent.keyboard('{Enter}')
    const aside = await panel()
    expect(api.runSideAsk).toHaveBeenCalledWith('run_1', 'Why is the build red?', expect.any(String))
    expect(api.runRoomPost).not.toHaveBeenCalled()
    expect(api.runInject).not.toHaveBeenCalled()
    expect(within(aside).getByText('Why is the build red?')).toBeDefined()
    expect(within(aside).getByText(/Claude’s saved conversation/)).toBeDefined()
    expect(field).toHaveProperty('value', '')
    expect(screen.getByRole('button', { name: 'Side questions' }).getAttribute('aria-expanded')).toBe('true')
  })

  it.each(['pi', 'omp'])('explains the limited context for %s on a bare /btw', async (harness) => {
    const field = standard(harness)
    await userEvent.type(field, '/btw')
    await userEvent.click(screen.getByRole('button', { name: 'Ask' }))
    const aside = await panel()
    expect(within(aside).getByText(/only the session task, recent sent user messages and the latest report, without tools or raw terminal contents/)).toBeDefined()
    expect(api.runSideAsk).not.toHaveBeenCalled()
    expect(api.runRoomPost).not.toHaveBeenCalled()
    expect(field).toHaveProperty('value', '')
  })

  it('keeps the draft and retry key on refusal without starting a sandbox', async () => {
    const refusal = 'run.side.ask: The session has no sandbox.'
    vi.mocked(api.runSideAsk).mockRejectedValueOnce(new Error(refusal)).mockResolvedValueOnce(question())
    const field = standard('claude', { sandbox: { state: 'none', released_at: '2026-08-14T10:30:00Z' } })
    await userEvent.type(field, '/btw Why is the build red?{Enter}')
    // Standard keeps a separate copy of the draft error on the Terminal tab.
    for (const alert of await screen.findAllByRole('alert')) expect(alert.textContent).toContain(refusal)
    expect(field).toHaveProperty('value', '/btw Why is the build red?')
    expect(screen.queryByRole('complementary', { name: 'Side questions' })).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Ask' }))
    await panel()
    expect(vi.mocked(api.runSideAsk).mock.calls[1]).toEqual(vi.mocked(api.runSideAsk).mock.calls[0])
    expect(api.runRoomPost).not.toHaveBeenCalled()
    expect(api.runResume).not.toHaveBeenCalled()
    expect(api.runWake).not.toHaveBeenCalled()
  })

  it('refuses attached files instead of sending the question or dropping the attachment', async () => {
    const field = standard()
    await userEvent.upload(screen.getByLabelText('Choose files to attach'), new File(['notes'], 'notes.txt', { type: 'text/plain' }))
    await userEvent.type(field, '/btw Read this?{Enter}')
    for (const alert of await screen.findAllByRole('alert')) expect(alert.textContent).toContain('A side question takes no attached files.')
    expect(field).toHaveProperty('value', '/btw Read this?')
    expect(screen.getByText('notes.txt')).toBeDefined()
    expect(api.runRoomPost).not.toHaveBeenCalled()
    expect(api.runSideAsk).not.toHaveBeenCalled()
  })

  it('requires review instead of passing /btw to a CLI absent from the viewer’s catalogue', async () => {
    useStore.setState({ assistantStatus: assistantOn })
    showSession(run({ harness: 'custom', mode: 'tui', acp: false, controller_member_id: bob.id }))
    await userEvent.type(screen.getByRole('textbox', { name: 'Message the agent' }), '/btw hello{Enter}')
    expect((await screen.findByRole('alertdialog')).textContent).toContain('recent sent messages')
    expect(api.runRoomPost).not.toHaveBeenCalled()
    expect(api.runSideAsk).not.toHaveBeenCalled()
  })

  it('leaves /btw as ordinary text for an Enhanced-only catalogue entry', async () => {
    showSession(run({ mode: 'tui', acp: false, controller_member_id: bob.id }))
    const field = screen.getByRole('textbox', { name: 'Message the agent' })
    expect(field.getAttribute('placeholder')).not.toContain('/btw')
    expect(screen.queryByRole('button', { name: 'Side questions' })).toBeNull()
    await userEvent.type(field, '/btw hello{Enter}')
    expect(api.runRoomPost).toHaveBeenCalledWith(expect.objectContaining({ kind: 'steer_request', body: '/btw hello' }))
    expect(api.runSideAsk).not.toHaveBeenCalled()
  })

  it('sends a near match normally even where /btw is supported', async () => {
    const field = standard('pi', { controller_member_id: bob.id })
    await userEvent.type(field, '/btwice  and /btw here{Enter}')
    expect(api.runRoomPost).toHaveBeenCalledWith(expect.objectContaining({ kind: 'steer_request', body: '/btwice  and /btw here' }))
    expect(api.runSideAsk).not.toHaveBeenCalled()
  })
})

describe('explicit Assistant side questions', () => {
  beforeEach(() => {
    useStore.setState({ assistantStatus: { ...assistantOn, agent: 'claude', agents: [{ name: 'claude', display_name: 'Claude Code', ready: true }] }, agentList: { identity: null, agents: [agentInfo({ assistant_side_questions: true })] } })
  })

  const off = { ...assistantOn, use_assistant: false }
  const privateDraft = '/btw Private question'
  function expectHeld(field: HTMLElement) {
    expect(field).toHaveProperty('value', privateDraft)
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(screen.getByRole('button', { name: 'Ask' })).toHaveProperty('disabled', true)
    // Visible to touch and the keyboard, and above the box, so the box does not move.
    const reason = screen.getAllByText('Side questions are unavailable right now. Your draft won’t be sent to the agent.').find((el) => el.className !== 'sr-only')
    expect(reason?.compareDocumentPosition(field), 'the reason shows above the box').toBe(Node.DOCUMENT_POSITION_FOLLOWING)
    expect(api.runRoomPost).not.toHaveBeenCalled()
    expect(api.runInject).not.toHaveBeenCalled()
    expect(api.runSideAsk).not.toHaveBeenCalled()
    expect(api.runWake).not.toHaveBeenCalled()
    expect(api.runResume).not.toHaveBeenCalled()
  }

  for (const [mode, harness] of [['tui', 'antigravity'], ['acp', 'codex']] as const) {
    const entry = agentInfo({ name: harness, assistant_side_questions: true })
    function start() {
      if (mode === 'acp') {
        open({ commands: [{ name: 'btw', description: 'Agent command' }] }, harness)
        return box()
      }
      showSession(run({ harness, mode, controller_member_id: bob.id }))
      return screen.findByRole('textbox', { name: 'Message the agent' })
    }

    it(`holds ${mode} questions until the catalogue arrives, then requires a fresh press and review`, async () => {
      const catalogue = Promise.withResolvers<typeof entry[]>()
      vi.mocked(api.agentList).mockReturnValueOnce(catalogue.promise)
      useStore.setState({ hydrated: true, agentList: null })
      const field = await start()
      await userEvent.type(field, `${privateDraft}{Enter}`)
      expectHeld(field)
      await act(async () => catalogue.resolve([entry]))
      expect(screen.queryByRole('alertdialog')).toBeNull()
      await userEvent.click(screen.getByRole('button', { name: 'Ask' }))
      expect(await screen.findByRole('alertdialog')).toBeDefined()
      expect(api.runSideAsk).not.toHaveBeenCalled()
      expect(api.runRoomPost).not.toHaveBeenCalled()
      expect(api.runInject).not.toHaveBeenCalled()
    })

    it(`keeps ${mode} questions private when the catalogue fails`, async () => {
      vi.mocked(api.agentList).mockRejectedValueOnce(new Error('Catalogue unavailable'))
      useStore.setState({ hydrated: true, agentList: null })
      const field = await start()
      await userEvent.type(field, `${privateDraft}{Enter}`)
      expectHeld(field)
    })

    it(`keeps ${mode} history readable but offers no Assistant when opted out`, async () => {
      useStore.setState({ assistantStatus: off, agentList: { identity: null, agents: [entry] } })
      vi.mocked(api.runSideList).mockResolvedValue([question()])
      const field = await start()
      expect(field.getAttribute('placeholder')).not.toContain('/btw')
      await userEvent.type(field, '/')
      expect(screen.queryByRole('option', { name: /btw/ })).toBeNull()
      await userEvent.keyboard(`${privateDraft.slice(1)}{Enter}{Control>}{Shift>}{Enter}{/Shift}{/Control}`)
      expectHeld(field)
      await userEvent.click(screen.getByRole('button', { name: 'Side questions' }))
      const aside = await panel()
      expect(await within(aside).findByText('Why is the build red?')).toBeDefined()
      expect(aside.textContent).not.toContain('Assistant')
    })
  }

  it('offers setup without submitting a side question or clearing the draft when Claude Code is not ready', async () => {
    useStore.setState({ assistantStatus: assistantOn })
    open()
    const field = await box()
    await userEvent.type(field, `${privateDraft}{Enter}`)
    const dialog = await screen.findByRole('alertdialog')
    expect(within(dialog).queryByRole('button', { name: 'Ask my Assistant' })).toBeNull()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Open Assistant settings' }))
    expect(api.runSideAsk).not.toHaveBeenCalled()
    expect(api.runInject).not.toHaveBeenCalled()
    expect(field).toHaveProperty('value', privateDraft)
  })

  it('drops approval when the member opts out and does not restore it on re-enable', async () => {
    open()
    const field = await box()
    await userEvent.type(field, `${privateDraft}{Enter}`)
    const approve = await screen.findByRole('button', { name: 'Ask my Assistant' })
    act(() => useStore.getState().setAssistantStatus(off))
    fireEvent.click(approve)
    expectHeld(field)
    act(() => useStore.getState().setAssistantStatus(assistantOn))
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(field).toHaveProperty('value', privateDraft)
  })

  it('does not deliver a replacement question when control arrives after the catalogue', async () => {
    useStore.setState({ agentList: null })
    showSession(run({ mode: 'acp', acp: true, controller_member_id: '' }))
    const socket = StubSocket.opened.filter((s) => s.url.includes('/ws/acp/run_1')).at(-1)!
    const session = new ScriptedSession(socket).open({ has_control: false })
    const field = await box()
    await userEvent.type(field, 'ordinary message{Enter}')
    const request = socket.frames().at(-1) as { request_id: number }
    expect(request).toMatchObject({ type: 'control', write: true })
    act(() => {
      useStore.getState().setAgentList(null, [agentInfo({ assistant_side_questions: true })])
      saveComposerDraft('run_1', { body: privateDraft })
    })
    await act(async () => { session.send({ type: 'control', request_id: request.request_id, ok: true, has_control: true, control_generation: 5 }) })
    expect(field).toHaveProperty('value', privateDraft)
    expect(api.runInject).not.toHaveBeenCalled()
    expect(api.runSideAsk).not.toHaveBeenCalled()
    expect(screen.queryByRole('alertdialog')).toBeNull()
  })

  it('requires a separate decision for every Standard question and leaves the draft on Cancel', async () => {
    vi.mocked(api.runSideAsk).mockResolvedValue(question())
    showSession(run({ mode: 'tui', acp: false }))
    const field = screen.getByRole('textbox', { name: 'Message the agent' })
    await userEvent.type(field, '/btw Why is the build red?{Enter}')
    const dialog = await screen.findByRole('alertdialog')
    expect(dialog.textContent).toContain('the session task, recent sent messages, and the agent’s latest report')
    expect(dialog.textContent).toContain('earlier side questions and answers')
    expect(dialog.textContent).toContain('No terminal captures')
    expect(dialog.textContent).toContain('your own Claude Code sign-in')
    expect(dialog.textContent).toContain('Everyone with access to this session')
    expect(dialog.textContent).not.toContain('Set up Claude Code')
    expect(api.runSideAsk).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(within(dialog).getByRole('button', { name: 'Cancel' }))
    await userEvent.keyboard('{Enter}')
    expect(api.runSideAsk).not.toHaveBeenCalled()
    expect(field).toHaveProperty('value', '/btw Why is the build red?')
    await userEvent.click(screen.getByRole('button', { name: 'Ask' }))
    await userEvent.click(await screen.findByRole('button', { name: 'Ask my Assistant' }))
    await panel()
    expect(api.runSideAsk).toHaveBeenCalledWith('run_1', 'Why is the build red?', expect.any(String), 'tui')
    expect(field).toHaveProperty('value', '')
    await userEvent.type(field, '/btw And the tests?{Enter}')
    expect((await screen.findByRole('alertdialog')).textContent).toContain('And the tests?')
    expect(api.runSideAsk).toHaveBeenCalledTimes(1)
    expect(api.runRoomPost).not.toHaveBeenCalled()
  })

  it('holds the draft and blocks repeated approval until the Assistant request settles', async () => {
    const pending = Promise.withResolvers<SideQuestion>()
    vi.mocked(api.runSideAsk).mockReturnValueOnce(pending.promise)
    showSession(run())
    const field = screen.getByRole('textbox', { name: 'Message the agent' })
    await userEvent.type(field, '/btw Why is the build red?{Enter}')
    const dialog = await screen.findByRole('alertdialog')
    const approve = within(dialog).getByRole('button', { name: 'Ask my Assistant' })
    await userEvent.click(approve)
    expect(approve).toHaveProperty('disabled', true)
    expect(field).toHaveProperty('readOnly', true)
    fireEvent.click(approve)
    expect(api.runSideAsk).toHaveBeenCalledTimes(1)
    await act(async () => pending.resolve(question()))
    await panel()
    expect(field).toHaveProperty('value', '')
    expect(field).toHaveProperty('readOnly', false)
  })

  it('keeps the selection question but drops its approval when the agent changes', async () => {
    const agents = ['codex', 'gemini'].map((name) => agentInfo({ name, assistant_side_questions: true }))
    useStore.setState({ agentList: { identity: null, agents } })
    open({}, 'codex')
    act(() => saveComposerDraft('run_1', { selectionQuestion: { text: 'Tests passed', body: 'Which tests?' } }))
    const field = () => screen.findByRole('textbox', { name: 'Side question' })
    await userEvent.type(await field(), '{Enter}')
    const approve = await screen.findByRole('button', { name: 'Ask my Assistant' })
    act(() => useStore.getState().upsertRun(run({ mode: 'acp', acp: true, harness: 'gemini' })))
    fireEvent.click(approve)
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(await field()).toHaveProperty('value', 'Which tests?')
    expect(api.runSideAsk).not.toHaveBeenCalled()
    await userEvent.type(await field(), '{Enter}')
    expect((await screen.findByRole('alertdialog')).textContent).toContain('Tests passed')
  })

  it('reviews Enhanced Chat sharing even on queue keys and invalidates a replaced draft', async () => {
    open({ turn_in_flight: true })
    const field = await box()
    await userEvent.type(field, '/btw What changed?')
    await userEvent.keyboard('{Control>}{Shift>}{Enter}{/Shift}{/Control}')
    const dialog = await screen.findByRole('alertdialog')
    expect(dialog.textContent).toContain('recent Chat messages')
    expect(dialog.textContent).toContain('tool output, and code changes')
    const approve = within(dialog).getByRole('button', { name: 'Ask my Assistant' })
    act(() => saveComposerDraft('run_1', { body: '/btw Replacement' }))
    fireEvent.click(approve)
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(api.runSideAsk).not.toHaveBeenCalled()
    expect(api.runInject).not.toHaveBeenCalled()
    expect(field).toHaveProperty('value', '/btw Replacement')
  })

  it('offers /btw for a registered Enhanced CLI and requires an explicit retry after refusal', async () => {
    vi.mocked(api.runSideAsk).mockRejectedValueOnce(new Error('Sign in to Claude Code first.')).mockResolvedValueOnce(question())
    useStore.setState({ agentList: { identity: null, agents: [agentInfo({ name: 'mycli', source: 'member', assistant_side_questions: true })] } })
    open({}, 'mycli')
    const field = await box()
    const user = userEvent.setup()
    await user.type(field, '/')
    // A keystroke can follow the pick before the browser paints.
    fireEvent.mouseDown(await screen.findByRole('option', { name: /btw/ }))
    expect(field).toHaveProperty('value', '/btw ')
    fireEvent.change(field, { target: { value: '/btw Why' } })
    await act(async () => { await new Promise(requestAnimationFrame) })
    expect(field).toHaveProperty('selectionStart', '/btw Why'.length)
    await user.paste(' is the build red?')
    await user.keyboard('{Enter}')
    const dialog = await screen.findByRole('alertdialog')
    const approve = within(dialog).getByRole('button', { name: 'Ask my Assistant' })
    await user.click(approve)
    expect((await within(dialog).findByRole('alert')).textContent).toContain('Sign in to Claude Code first.')
    expect(field).toHaveProperty('value', '/btw Why is the build red?')
    expect(api.runSideAsk).toHaveBeenCalledTimes(1)
    await user.click(approve)
    await panel()
    expect(vi.mocked(api.runSideAsk).mock.calls[1]).toEqual(vi.mocked(api.runSideAsk).mock.calls[0])
    expect(api.runSideAsk).toHaveBeenCalledWith('run_1', 'Why is the build red?', expect.any(String), 'acp')
    expect(api.runInject).not.toHaveBeenCalled()
  }, 15_000)

  it('opens the list without consent or a request for bare /btw', async () => {
    showSession(run())
    await userEvent.type(screen.getByRole('textbox', { name: 'Message the agent' }), '/btw{Enter}')
    expect((await panel()).textContent).toContain('With your approval')
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(api.runSideAsk).not.toHaveBeenCalled()
  })

  it.each([assistantOn, off])('keeps native requests native with use_assistant=$use_assistant', async (assistantStatus) => {
    useStore.setState({ assistantStatus, agentList: { identity: null, agents: [agentInfo({ name: 'pi', side_questions: true, assistant_side_questions: true })] } })
    vi.mocked(api.runSideAsk).mockResolvedValue(question())
    open({}, 'pi')
    await userEvent.type(await box(), '/btw Why is the build red?{Enter}')
    await panel()
    expect(api.runSideAsk).toHaveBeenCalledWith('run_1', 'Why is the build red?', expect.any(String))
    expect(screen.queryByRole('alertdialog')).toBeNull()
  })
})

describe('the Side questions panel', () => {
  const history = [
    question({ id: 'sq_1', asker_member_id: bob.id, question: 'What does totals.go do?', state: 'answered', answer: 'It **sums** the lines.', answered_at: '2026-12-11T10:00:05Z', created_at: '2026-12-11T10:00:00Z' }),
    question({ id: 'sq_2', question: 'Which tests cover it?', state: 'failed', error: 'claude: the side question timed out after 120s', created_at: '2026-12-11T10:01:00Z' }),
    question({ id: 'sq_3', question: 'Is the build red?', created_at: '2026-12-11T10:02:00Z' }),
  ]

  it('lists past questions oldest first, with who asked, the answer, the failure and the one still answering', async () => {
    vi.mocked(api.runSideList).mockResolvedValue(history)
    open()
    await userEvent.click(await screen.findByRole('button', { name: 'Side questions' }))
    const aside = await panel()
    await waitFor(() => expect(within(aside).getAllByRole('listitem')).toHaveLength(3))
    const [answered, failed, pending] = within(aside).getAllByRole('listitem')
    expect(answered!.textContent).toContain('What does totals.go do?')
    expect(answered!.textContent).toContain('Bob')
    expect(within(answered!).getByText('sums').tagName).toBe('STRONG')
    expect(within(answered!).getByRole('button', { name: 'Copy the answer' })).toBeDefined()
    expect(failed!.textContent).not.toContain('Alice')
    expect(within(failed!).getByText('claude: the side question timed out after 120s')).toBeDefined()
    expect(within(pending!).getByText('Answering…')).toBeDefined()
    expect(within(aside).getByText('Answers use the conversation and recorded activity. They can’t run tools.')).toBeDefined()
  })

  it('says how to ask when there is nothing yet', async () => {
    open()
    await userEvent.click(await screen.findByRole('button', { name: 'Side questions' }))
    const aside = await panel()
    const heading = await within(aside).findByRole('heading', { name: 'No side questions yet' })
    expect(heading.nextElementSibling!.textContent).toBe('Type /btw and a question in the composer. The agent keeps working, and the question stays out of its conversation.')
    expect(within(aside).getByText('/btw').tagName).toBe('CODE')
    expect(within(aside).queryByText('Answers use the conversation and recorded activity. They can’t run tools.'), 'the note sits under a list').toBeNull()
  })

  it('reads the list again on a run.side_question event and announces the answer', async () => {
    vi.mocked(api.runSideList).mockResolvedValueOnce([question()]).mockResolvedValueOnce([question({ state: 'answered', answer: 'A missing import.' })])
    open()
    await userEvent.click(await screen.findByRole('button', { name: 'Side questions' }))
    const aside = await panel()
    expect(await within(aside).findByText('Answering…')).toBeDefined()
    const scrolled = vi.spyOn(Element.prototype, 'scrollTo')
    await act(() => applyEvent(useStore, {
      id: 'evt_1', seq: 1, time: '2026-12-11T10:00:05Z', workspace_id: workspace.id, run_id: 'run_1', actor_id: '',
      type: 'run.side_question', payload: { id: 'sq_1', state: 'answered' },
    }, api))
    expect(await within(aside).findByText('A missing import.')).toBeDefined()
    expect(scrolled, 'the newest answer scrolls into view').toHaveBeenCalled()
    expect(api.runSideList).toHaveBeenCalledTimes(2)
    expect(within(aside).queryByText('Answering…')).toBeNull()
    expect(screen.getAllByRole('status').some((region) => region.textContent === 'Side question “Why is the build red?” answered')).toBe(true)
  })

  it('shows any other read failure word for word', async () => {
    vi.mocked(api.runSideList).mockRejectedValue(new ApiError(403, 'run.side.list: permission denied'))
    open()
    await userEvent.click(await screen.findByRole('button', { name: 'Side questions' }))
    expect((await within(await panel()).findByRole('alert')).textContent).toBe('run.side.list: permission denied')
  })

  it('closes on Escape and hands the keyboard back to what opened it', async () => {
    open()
    await box()
    const toggle = screen.getByRole('button', { name: 'Side questions' })
    await userEvent.click(toggle)
    const close = within(await panel()).getByRole('button', { name: 'Close side questions' })
    act(() => close.focus())
    await userEvent.keyboard('{Escape}')
    expect(screen.queryByRole('complementary', { name: 'Side questions' })).toBeNull()
    expect(document.activeElement).toBe(toggle)
    expect(screen.getByRole('complementary', { name: 'Session details' }), 'Details comes back').toBeDefined()
    expect(useStore.getState().route.name, 'the session stays open').toBe('run')
  })

  it('opens as a side sheet in a row too narrow to dock it, and gives the keyboard back to what opened it on close', async () => {
    SizedObserver.width = 736
    open()
    await box()
    const toggle = screen.getByRole('button', { name: 'Side questions' })
    await userEvent.click(toggle)
    const sheet = await screen.findByRole('dialog', { name: 'Side questions' })
    await userEvent.click(within(sheet).getByRole('button', { name: 'Close side questions' }))
    expect(screen.queryByRole('dialog', { name: 'Side questions' })).toBeNull()
    await waitFor(() => expect(document.activeElement).toBe(toggle))
  })

  it('gives the keyboard to the composer when what had it at open is gone', async () => {
    open()
    const field = await box()
    const elsewhere = document.body.appendChild(document.createElement('button'))
    act(() => elsewhere.focus())
    fireEvent.click(screen.getByRole('button', { name: 'Side questions' }))
    const aside = await panel()
    elsewhere.remove()
    await userEvent.click(within(aside).getByRole('button', { name: 'Close side questions' }))
    expect(document.activeElement).toBe(field)
  })

  it('marks an answer that lands while the panel is closed, never opening it, until the panel opens', async () => {
    open()
    await box()
    let seq = 0
    const answered = (state: SideQuestion['state']) => act(() => applyEvent(useStore, {
      id: `evt_${++seq}`, seq, time: '2026-12-11T10:00:05Z', workspace_id: workspace.id, run_id: 'run_1', actor_id: '',
      type: 'run.side_question', payload: { id: 'sq_1', state },
    }, api))
    await answered('pending')
    expect(screen.getByRole('button', { name: 'Side questions' })).toBeDefined()
    await answered('answered')
    expect(screen.queryByRole('complementary', { name: 'Side questions' })).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Side questions, new answer' }))
    await panel()
    expect(screen.getByRole('button', { name: 'Side questions' }).getAttribute('aria-expanded')).toBe('true')
    await answered('failed')
    expect(screen.getByRole('button', { name: 'Side questions' }), 'an answer the open panel shows is seen').toBeDefined()
  })
})

describe('side questions on a phone', () => {
  it('opens as a bottom sheet from More, and asks with the Ask button', async () => {
    atViewport(390, { pointer: 'coarse' })
    SizedObserver.width = 390
    vi.mocked(api.runSideAsk).mockResolvedValue(question())
    open({ turn_in_flight: true, steering: true })
    fireEvent.pointerDown(await screen.findByRole('button', { name: 'More' }), { button: 0, ctrlKey: false })
    await userEvent.click(within(await screen.findByRole('menu')).getByRole('menuitem', { name: 'Side questions' }))
    const sheet = await screen.findByRole('dialog', { name: 'Side questions' })
    expect(within(sheet).getByRole('heading', { name: 'No side questions yet' })).toBeDefined()
    await userEvent.click(within(sheet).getByRole('button', { name: 'Close side questions' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Side questions' })).toBeNull())

    await userEvent.type(await box(), '/btw Why is the build red?')
    await userEvent.click(screen.getByRole('button', { name: 'Ask' }))
    expect(within(await screen.findByRole('dialog', { name: 'Side questions' })).getByText('Why is the build red?')).toBeDefined()
    expect(api.runInject).not.toHaveBeenCalled()
  })
})

describe('an unseen side question on a phone', () => {
  it('puts the dot on More and on its Side questions item', async () => {
    atViewport(390, { pointer: 'coarse' })
    SizedObserver.width = 390
    open()
    await act(() => applyEvent(useStore, {
      id: 'evt_1', seq: 1, time: '2026-12-11T10:00:05Z', workspace_id: workspace.id, run_id: 'run_1', actor_id: '',
      type: 'run.side_question', payload: { id: 'sq_1', state: 'failed' },
    }, api))
    fireEvent.pointerDown(await screen.findByRole('button', { name: 'More, new answer' }), { button: 0, ctrlKey: false })
    const item = within(await screen.findByRole('menu')).getByRole('menuitem', { name: /^Side questions/ })
    expect(within(item).getByRole('img', { name: 'new answer' })).toBeDefined()
  })
})

describe('side questions in the store', () => {
  it('keeps a question asked after a read began that the read does not name', () => {
    const asked = question({ id: 'sq_2', created_at: '2026-12-11T10:05:00Z' })
    useStore.getState().upsertSideQuestion(asked)
    useStore.getState().setSideQuestions('run_1', [question({ state: 'answered', answer: 'Yes.' })])
    expect(useStore.getState().sideQuestions.run_1!.map((q) => [q.id, q.state])).toEqual([['sq_1', 'answered'], ['sq_2', 'pending']])
    useStore.getState().upsertSideQuestion({ ...asked, state: 'answered', answer: 'No.' })
    expect(useStore.getState().sideQuestions.run_1!.map((q) => [q.id, q.state])).toEqual([['sq_1', 'answered'], ['sq_2', 'answered']])
  })

  it('counts a run.side_question event against its session', async () => {
    useStore.setState({ runs: {}, workspaces: { [workspace.id]: workspace } })
    await applyEvent(useStore, { id: 'evt_1', seq: 1, time: '2026-12-11T10:00:05Z', workspace_id: workspace.id, run_id: 'run_1', actor_id: '', type: 'run.side_question', payload: { id: 'sq_1', state: 'pending' } }, api)
    expect(useStore.getState().sideQuestionEvents.run_1).toBe(1)
  })
})
