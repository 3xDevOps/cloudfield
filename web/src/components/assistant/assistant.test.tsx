import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AppShell } from '@/components/shell/app-shell'
import type * as apiModule from '@/lib/api'
import { ApiError, api, type ApiErrorData } from '@/lib/api'
import type { AssistantConfirmation, AssistantResume, AssistantSettings, AssistantStatus } from '@/lib/assistant-types'
import { AskAssistantButton } from '@/components/assistant/ask'
import { stopTimeout } from '@/components/assistant/composer'
import { hearBack } from '@/components/assistant/launch-summary'
import { capability } from '@/lib/capability'
import { boardCommands } from '@/lib/commands'
import { useStore, createRootStore } from '@/store'
import { loadWholeItem } from '@/store/session-stream'
import { assistantSessionID } from '@/store/assistant'
import { refreshAssistant } from '@/store/assistant-stream'
import { viewSyncDelay } from '@/store/view-context'
import { item, resetItems, ScriptedSession, say, state, tool } from '@/test/acp-stream'
import { alice, environmentInstallCard, serverInfo, workspace } from '@/test/fixtures'
import { StubSocket } from '@/test/stub-socket'
import { atViewport } from '@/test/viewport'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

Element.prototype.scrollIntoView = vi.fn()

class SizedObserver {
  constructor(private readonly callback: ResizeObserverCallback) {}
  observe(target: Element) {
    const height = (target as HTMLElement).style.overflowY ? 4000 : 24
    const box = [{ blockSize: height, inlineSize: 400 }]
    this.callback([{ target, contentRect: { height, width: 400 }, borderBoxSize: box, contentBoxSize: box } as unknown as ResizeObserverEntry], this as unknown as ResizeObserver)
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

const ready = [{ name: 'claude', display_name: 'Claude Code', ready: true }]

function status(over: Partial<AssistantStatus> = {}): AssistantStatus {
  return { state: 'idle', agent: 'claude', agents: ready, confirmations: [], auto_approve: false, suggest_auto_approve: false, share_view: true, ...over }
}

const stop: AssistantConfirmation = {
  id: 'c1',
  method: 'run.kill',
  summary: 'Stop session run-8x2 ("Fix flaky login test")',
  params: { run_id: 'run-8x2' },
  created_at: '2026-10-14T10:00:00Z',
  expires_at: '2099-10-14T10:10:00Z',
}

beforeEach(() => {
  vi.stubGlobal('ResizeObserver', SizedObserver)
  StubSocket.install()
  resetItems()
  localStorage.clear()
  useStore.setState({
    ...useStore.getInitialState(),
    assistantStatus: status(),
    info: serverInfo,
    members: { [alice.id]: alice },
    workspaces: { [workspace.id]: workspace },
    hydrated: true,
    route: { name: 'board', params: {} },
    capabilities: { gateway: 'remote', methods: ['*'], ws: ['events', 'attach'] },
    onboarded: true,
  }, true)
  vi.mocked(api.assistantStatus).mockResolvedValue(status())
})

afterEach(async () => {
  cleanup()
  await Promise.resolve()
  vi.clearAllMocks()
  vi.unstubAllGlobals()
})

const panel = () => screen.findByRole('complementary', { name: 'Assistant' })

function assistantSocket(): ScriptedSession {
  const socket = StubSocket.opened.filter((s) => s.url.includes('/ws/assistant')).at(-1)
  if (!socket) throw new Error('no /ws/assistant socket opened')
  return new ScriptedSession(socket)
}

async function openPanel() {
  render(<AppShell />)
  await userEvent.click(await screen.findByRole('button', { name: 'Assistant' }))
  return panel()
}

describe('opening the assistant', () => {
  it('opens from the New run row and closes from its header, returning focus to the button', async () => {
    render(<AppShell />)
    const button = screen.getByRole('button', { name: 'Assistant' })
    expect(button.getAttribute('aria-expanded')).toBe('false')
    expect(screen.queryByRole('complementary', { name: 'Assistant' })).toBeNull()

    await userEvent.click(button)
    const aside = await panel()
    expect(button.getAttribute('aria-expanded')).toBe('true')
    expect(aside.nextElementSibling).toBeNull()
    expect(aside.previousElementSibling?.id).toBe('side-panel-slot')
    expect(aside.previousElementSibling?.previousElementSibling?.id).toBe('main')

    await userEvent.click(within(aside).getByRole('button', { name: 'Close assistant' }))
    expect(screen.queryByRole('complementary', { name: 'Assistant' })).toBeNull()
    await waitFor(() => expect(document.activeElement).toBe(button))
  })

  it('puts the button beside New run in the sidebar, and in the top bar only when the sidebar is hidden', async () => {
    render(<AppShell />)
    const sidebar = within(screen.getByRole('navigation', { name: 'Cloudfield' }))
    const assistant = sidebar.getByRole('button', { name: 'Assistant' })
    expect(assistant.parentElement?.parentElement).toBe(sidebar.getByRole('group', { name: 'New session' }).parentElement)
    expect(assistant.parentElement?.parentElement).not.toBe(sidebar.getByRole('button', { name: 'Hide sidebar' }).parentElement)
    const header = screen.getAllByRole('banner')[0]!
    expect(within(header).queryByRole('button', { name: 'Assistant' })).toBeNull()

    act(() => useStore.getState().toggleSidebar())
    // The sidebar glides shut, inert, before it leaves.
    await waitFor(() => expect(screen.queryByRole('navigation', { name: 'Cloudfield' })).toBeNull())
    const button = within(header).getByRole('button', { name: 'Assistant' })
    await userEvent.click(button)
    expect(button.getAttribute('aria-expanded')).toBe('true')
    expect(screen.getAllByRole('button', { name: 'Assistant' })).toHaveLength(1)
  })

  it('opens from the palette command Ask Cloudfield', async () => {
    render(<AppShell />)
    act(() => useStore.getState().togglePalette(true))
    await userEvent.click(await screen.findByRole('option', { name: /Ask Cloudfield/ }))
    expect(await panel()).toBeDefined()
    expect(useStore.getState().assistantOpen).toBe(true)
  })

  it('opens from the keyboard shortcut and keeps the chord from a focused terminal or page', async () => {
    render(<AppShell />)
    const forwarded = vi.fn((event: KeyboardEvent) => event.key === ' ' && event.ctrlKey)
    document.body.addEventListener('keydown', forwarded)
    await userEvent.keyboard('{Control>}{Shift>} {/Shift}{/Control}')
    document.body.removeEventListener('keydown', forwarded)
    expect(await panel()).toBeDefined()
    expect(forwarded.mock.results.some((result) => result.value)).toBe(false)
  })

  it('closes from the keyboard shortcut while its own composer has focus', async () => {
    const aside = await openPanel()
    acpOpen()
    await userEvent.click(await within(aside).findByRole('textbox', { name: 'Message the assistant' }))
    await userEvent.keyboard('{Control>}{Shift>} {/Shift}{/Control}')
    expect(screen.queryByRole('complementary', { name: 'Assistant' })).toBeNull()
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Assistant' })))
  })

  it('titles itself below the page heading', async () => {
    const aside = await openPanel()
    expect(within(aside).getByRole('heading', { level: 2, name: 'Assistant' })).toBeDefined()
  })

  it('is absent for a viewer, who cannot launch, on every surface', async () => {
    useStore.setState({ info: { ...serverInfo, member: { ...alice, role: 'viewer' } }, members: { [alice.id]: { ...alice, role: 'viewer' } } })
    render(<AppShell />)
    expect(screen.queryByRole('button', { name: 'Assistant' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Ask Cloudfield' })).toBeNull()
    act(() => useStore.getState().toggleSidebar())
    expect(screen.queryByRole('button', { name: 'Assistant' })).toBeNull()
    act(() => useStore.getState().togglePalette(true))
    await screen.findByRole('dialog')
    expect(screen.queryByRole('option', { name: /Ask Cloudfield/ })).toBeNull()
    await userEvent.keyboard('{Escape}')
    await userEvent.keyboard('{Control>}{Shift>} {/Shift}{/Control}')
    expect(screen.queryByRole('complementary', { name: 'Assistant' })).toBeNull()
  })

  it('is absent from a server that does not serve assistant.status', async () => {
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['run.list'], ws: ['events', 'attach'] } })
    render(<AppShell />)
    expect(screen.queryByRole('button', { name: 'Assistant' })).toBeNull()
  })

  it('keeps the conversation out of the run lists', async () => {
    const aside = await openPanel()
    acpOpen()
    expect(within(aside).queryByRole('log')).toBeDefined()
    expect(Object.keys(useStore.getState().runs)).toEqual([])
  })
})

function acpOpen(items = [] as ReturnType<typeof say>[]) {
  return assistantSocket().open({}, items)
}

describe('entry points', () => {
  it('offers Ask Cloudfield on an empty board', async () => {
    render(<AppShell />)
    await userEvent.click(await screen.findByRole('button', { name: 'Ask Cloudfield' }))
    expect(await panel()).toBeDefined()
  })

  it('offers the Assistant in the onboarding toolbar, and closing it returns focus to the offer', async () => {
    useStore.setState({ route: { name: 'onboarding', params: {} } })
    render(<AppShell />)
    const offer = await screen.findByRole('button', { name: 'Ask the Assistant' })
    expect(offer.classList).toContain('shadow-button')
    await userEvent.click(offer)
    await userEvent.click(within(await panel()).getByRole('button', { name: 'Close assistant' }))
    await waitFor(() => expect(document.activeElement).toBe(offer))
  })

  it('keeps the Assistant on the phone tab bar without a second button in onboarding', async () => {
    atViewport(390, { pointer: 'coarse' })
    useStore.setState({ route: { name: 'onboarding', params: {} } })
    render(<AppShell />)
    await screen.findByRole('region', { name: 'Repository' })
    expect(screen.queryByRole('button', { name: 'Ask the Assistant' })).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Assistant' }))
    expect(await screen.findByRole('dialog', { name: 'Assistant' })).toBeDefined()
  })

  it('leaves the wizard on its step with the task draft when the panel closes', async () => {
    useStore.setState({
      onboarded: false,
      route: { name: 'onboarding', params: {} },
      onboardingStep: 'First session',
      onboardingFurthest: 'First session',
      onboardingWorkspace: workspace.id,
      onboardingFirstRun: { harness: 'claude', task: 'Fix the flaky login test' },
      assistantStatus: status({ state: 'setup', agent: undefined, agents: [{ name: 'claude', display_name: 'Claude Code', ready: false, reason: 'Not signed in for the assistant' }] }),
    })
    vi.mocked(api.assistantStatus).mockResolvedValue(useStore.getState().assistantStatus!)
    render(<AppShell />)
    const step = await screen.findByRole('region', { name: 'First session' })
    await userEvent.click(screen.getByRole('button', { name: 'Ask the Assistant' }))
    await userEvent.click(within(await panel()).getByRole('button', { name: 'Close assistant' }))
    expect(screen.getByRole('region', { name: 'First session' })).toBe(step)
    expect(within(step).getByRole('textbox', { name: 'Task' })).toHaveProperty('value', 'Fix the flaky login test')
    expect(StubSocket.opened.filter((socket) => socket.url.includes('assistant_login='))).toHaveLength(0)
  })
})

describe('states', () => {
  it('explains setup and lists each agent with its reason', async () => {
    useStore.setState({ assistantStatus: null })
    vi.mocked(api.assistantStatus).mockResolvedValue(status({
      state: 'setup',
      agent: undefined,
      sign_in_recorded: true,
      agents: [
        { name: 'claude', display_name: 'Claude Code', ready: false, reason: 'No login was found' },
        { name: 'codex', display_name: 'Codex', ready: false, reason: 'The Enhanced adapter is not installed' },
      ],
    }))
    const aside = await openPanel()
    expect(await within(aside).findByRole('heading', { name: 'Set up the Assistant' })).toBeDefined()
    expect(within(aside).getByText('Close this panel to keep working without the Assistant.')).toBeDefined()
    const agents = within(within(aside).getByRole('list', { name: 'Agents' }))
    expect(agents.getByText('No login was found')).toBeDefined()
    expect(agents.getByText('The Enhanced adapter is not installed')).toBeDefined()
    expect(StubSocket.opened).toHaveLength(0)
  })

  it('starts no sign-in on the first open until the member picks an agent, then signs in without the terminal', async () => {
    vi.mocked(api.assistantStatus).mockResolvedValue(status({
      state: 'setup',
      agent: undefined,
      sign_in_recorded: false,
      agents: [
        { name: 'claude', display_name: 'Claude Code', ready: false, reason: 'Not signed in for the assistant' },
        { name: 'codex', display_name: 'Codex', ready: false, reason: 'Not signed in for the assistant' },
      ],
    }))
    const signIns = () => StubSocket.opened.filter((socket) => socket.url.includes('assistant_login='))
    const aside = await openPanel()
    const list = await within(aside).findByRole('list', { name: 'Agents' })
    await act(async () => {})
    expect(signIns()).toHaveLength(0)
    await userEvent.click(within(within(list).getByText('Claude Code').closest('li')!).getByRole('button', { name: 'Sign in' }))
    const region = await within(aside).findByRole('region', { name: 'Sign in to Claude Code' })
    await waitFor(() => expect(signIns().map((socket) => socket.url)).toEqual([expect.stringMatching(/assistant_login=claude$/)]))
    expect(region.querySelector('.xterm')).toBeNull()

    const url = 'https://claude.com/cai/oauth/authorize?code=true&state=s'
    const socket = signIns()[0]!
    act(() => {
      socket.onopen?.()
      socket.onmessage?.({ data: JSON.stringify({ ok: true, has_control: true, cols: 80, rows: 24, replay: 0 }) })
      socket.onmessage?.({ data: new TextEncoder().encode(`visit: \x1b]8;;${url}\x07\x1b[94m${url}\x1b[39m\x1b]8;;\x07\r\nPaste code here if prompted > `).buffer })
    })
    expect((await within(region).findByRole('link', { name: 'Open sign-in page' })).getAttribute('href')).toBe(url)
    await userEvent.type(within(region).getByLabelText('Paste code'), 'code-123#state')
    await userEvent.click(within(region).getByRole('button', { name: 'Send' }))
    expect(socket.frames().filter((frame) => (frame as { type?: string }).type === 'input')).toEqual([
      { type: 'input', data: 'code-123#state' },
      { type: 'input', data: '\r' },
    ])

    await userEvent.click(within(region).getByRole('button', { name: 'Close' }))
    expect(await within(aside).findByRole('list', { name: 'Agents' })).toBeDefined()
    expect(signIns()).toHaveLength(1)
  })

  it("offers Codex's link after a saved screen, shows its terminal for the code, and stops the sign-in when the member chooses another agent", async () => {
    vi.mocked(api.assistantStatus).mockResolvedValue(status({
      state: 'setup', agent: undefined, sign_in_recorded: false,
      agents: [{ name: 'codex', display_name: 'Codex', ready: false, reason: 'Not signed in for the assistant' }],
    }))
    const aside = await openPanel()
    await userEvent.click(await within(aside).findByRole('button', { name: 'Sign in' }))
    const region = await within(aside).findByRole('region', { name: 'Sign in to Codex' })
    const socket = await waitFor(() => StubSocket.opened.find((s) => s.url.includes('assistant_login=codex'))!)
    const screen = new TextEncoder().encode('\x1b[H\x1b[2J')
    act(() => {
      socket.onopen?.()
      socket.onmessage?.({ data: JSON.stringify({ ok: true, has_control: true, cols: 80, rows: 24, replay: screen.length }) })
      socket.onmessage?.({ data: screen.buffer })
      socket.onmessage?.({ data: new TextEncoder().encode('1. Open this link\r\n   https://auth.openai.com/codex/device\r\n\r\n2. Enter this one-time code\r\n   WXYZ-12345\r\n').buffer })
    })
    expect((await within(region).findByRole('link', { name: 'Open sign-in page' })).getAttribute('href')).toBe('https://auth.openai.com/codex/device')
    expect(region.querySelector('.xterm')).not.toBeNull()
    await userEvent.click(within(region).getByRole('button', { name: 'Choose another agent' }))
    expect(socket.frames().filter((frame) => (frame as { type?: string }).type === 'input')).toEqual([{ type: 'input', data: '\x03' }])
    expect(await within(aside).findByRole('list', { name: 'Agents' })).toBeDefined()
  })

  it('signs an agent in for the assistant alone and leaves setup once it is ready', async () => {
    const setup = status({
      state: 'setup',
      agent: undefined,
      agents: [
        { name: 'claude', display_name: 'Claude Code', ready: false, reason: 'Not signed in for the assistant' },
        { name: 'codex', display_name: 'Codex', ready: true },
      ],
    })
    vi.mocked(api.assistantStatus).mockResolvedValue(setup)
    const aside = await openPanel()
    const buttons = await within(aside).findAllByRole('button', { name: 'Sign in' })
    expect(buttons).toHaveLength(1)
    await userEvent.click(buttons[0]!)
    expect(within(aside).getByRole('region', { name: 'Sign in to Claude Code' })).toBeDefined()
    await waitFor(() => expect(StubSocket.opened.some((socket) => socket.url.endsWith('/ws/terminal?assistant_login=claude'))).toBe(true))
    expect(StubSocket.opened.some((socket) => socket.url.includes('tab='))).toBe(false)

    const reads = vi.mocked(api.assistantStatus).mock.calls.length
    vi.mocked(api.assistantStatus).mockResolvedValue(status())
    await userEvent.click(within(aside).getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(vi.mocked(api.assistantStatus).mock.calls.length).toBeGreaterThan(reads))
    await waitFor(() => expect(useStore.getState().assistantStatus?.state).toBe('idle'))
  })

  it('names the agent beside its state in a narrow panel', async () => {
    const aside = await openPanel()
    acpOpen()
    const header = within(aside.querySelector<HTMLElement>('[data-slot="pane-header"]')!)
    expect(await header.findByText('Claude Code')).toBeDefined()
    expect(header.getByText('Ready')).toBeDefined()
  })

  it('folds a state word it has no room for instead of cutting it', async () => {
    useStore.setState({ assistantWidth: 360 })
    vi.mocked(api.assistantStatus).mockResolvedValue(status({ state: 'running' }))
    const aside = await openPanel()
    const header = within(aside.querySelector<HTMLElement>('[data-slot="pane-header"]')!)
    expect((await header.findByText('Generating…')).className).toContain('sr-only')
  })

  it('hides New conversation until there is a conversation', async () => {
    vi.mocked(api.assistantStatus).mockResolvedValue(status({ state: 'setup', agent: undefined }))
    const aside = await openPanel()
    await within(aside).findByRole('heading', { name: 'Set up the Assistant' })
    expect(within(aside).queryByRole('button', { name: 'New conversation' })).toBeNull()
  })

  it('shows the real error of a failed assistant and retries', async () => {
    vi.mocked(api.assistantStatus).mockResolvedValue(status({ state: 'failed', error: 'adapter exited: exit status 1' }))
    vi.mocked(api.assistantStart).mockResolvedValue(status())
    const aside = await openPanel()
    expect(await within(aside).findByText('adapter exited: exit status 1')).toBeDefined()
    await userEvent.click(within(aside).getByRole('button', { name: 'Retry' }))
    expect(api.assistantStart).toHaveBeenCalledWith({})
  })

  it('says when it acts without asking and links to the setting', async () => {
    const aside = await openPanel()
    expect(within(aside).queryByText(/Acts without asking/)).toBeNull()
    acpOpen()
    assistantSocket().send({ status: status({ auto_approve: true }) })
    expect(await within(aside).findByText(/Acts without asking/)).toBeDefined()
    expect(within(aside).getByText(/Launches, messages and stops your sessions and saves your environment without asking/)).toBeDefined()
    await userEvent.click(within(aside).getByRole('button', { name: 'Change in Settings' }))
    expect(useStore.getState().route).toEqual({ name: 'settings', params: { section: 'auto-approve' } })
    expect(useStore.getState().assistantOpen).toBe(true)
  })

  it('offers example prompts that fill the composer', async () => {
    const aside = await openPanel()
    acpOpen()
    await userEvent.click(await within(aside).findByRole('button', { name: 'Launch a session to …' }))
    expect((within(aside).getByRole('textbox', { name: 'Message the assistant' }) as HTMLTextAreaElement).value).toBe('Launch a session to ')
  })
})

describe('the conversation', () => {
  it('renders streamed items', async () => {
    const aside = await openPanel()
    acpOpen([
      item('turn_start', 1),
      say(1, 'user', 'What is running?'),
      say(1, 'assistant', 'Two sessions are **working**.'),
      item('turn_end', 1, { stop_reason: 'end_turn' }),
    ])
    const log = await within(aside).findByRole('log', { name: 'Assistant conversation' })
    expect(await within(log).findByText('What is running?')).toBeDefined()
    expect(within(log).getByText('working').tagName).toBe('STRONG')
    expect(assistantSocket().header()).toEqual({ after_seq: 0, epoch: 0, kinds: ['screen:rule', 'screen:memory', 'screen:recommend', 'screen:order', 'screen:open'] })
  })

  it('sends a prompt with Enter and keeps a newline on Shift+Enter', async () => {
    vi.mocked(api.assistantPrompt).mockResolvedValue({})
    const aside = await openPanel()
    acpOpen()
    const box = await within(aside).findByRole('textbox', { name: 'Message the assistant' })
    await userEvent.type(box, 'line one{Shift>}{Enter}{/Shift}line two')
    expect(api.assistantPrompt).not.toHaveBeenCalled()
    await userEvent.keyboard('{Enter}')
    await waitFor(() => expect(api.assistantPrompt).toHaveBeenCalledTimes(1))
    expect(vi.mocked(api.assistantPrompt).mock.calls[0]![0]).toBe('line one\nline two')
    expect(vi.mocked(api.assistantPrompt).mock.calls[0]![1]).toMatch(/\S/)
    await waitFor(() => expect((box as HTMLTextAreaElement).value).toBe(''))
  })

  it('does not send on Enter with a touch screen, where Enter is a newline', async () => {
    atViewport(1200, { pointer: 'coarse' })
    const aside = await openPanel()
    acpOpen()
    const box = await within(aside).findByRole('textbox', { name: 'Message the assistant' })
    await userEvent.type(box, 'one{Enter}two')
    expect(api.assistantPrompt).not.toHaveBeenCalled()
    expect((box as HTMLTextAreaElement).value).toBe('one\ntwo')
  })

  it('sends with the Send button and shows a refusal without losing the draft', async () => {
    vi.mocked(api.assistantPrompt).mockRejectedValue(new Error('assistant is not running'))
    const aside = await openPanel()
    acpOpen()
    const box = await within(aside).findByRole('textbox', { name: 'Message the assistant' })
    await userEvent.type(box, 'hello')
    await userEvent.click(within(aside).getByRole('button', { name: /^Send/ }))
    expect(await within(aside).findByRole('alert')).toHaveProperty('textContent', 'assistant is not running')
    expect((box as HTMLTextAreaElement).value).toBe('hello')
  })

  it('shows Stop while a turn runs and cancels it', async () => {
    vi.mocked(api.assistantCancel).mockResolvedValue({})
    const aside = await openPanel()
    assistantSocket().open({ state: state({ turn_in_flight: true }) }, [item('turn_start', 1), say(1, 'user', 'Install Rust')])
    await userEvent.click(await within(aside).findByRole('button', { name: 'Stop' }))
    expect(api.assistantCancel).toHaveBeenCalled()
  })

  it('gives Stop back with the real error when assistant.cancel never answers', async () => {
    let aborted: AbortSignal | undefined
    let timeOut!: () => void
    vi.mocked(api.assistantCancel).mockImplementation((signal) => new Promise((_, reject) => {
      aborted = signal
      timeOut = () => reject(new DOMException('signal timed out', 'TimeoutError'))
    }))
    const aside = await openPanel()
    assistantSocket().open({ state: state({ turn_in_flight: true }) }, [item('turn_start', 1), say(1, 'user', 'Install Rust')])
    await userEvent.click(await within(aside).findByRole('button', { name: 'Stop' }))
    expect(aborted).toBeInstanceOf(AbortSignal)
    expect(within(aside).getByRole('button', { name: 'Stopping…' })).toBeDefined()
    act(() => timeOut())
    expect(await within(aside).findByRole('alert')).toHaveProperty('textContent', `assistant.cancel got no answer within ${stopTimeout / 1000} seconds`)
    expect(within(aside).getByRole('button', { name: 'Stop' })).toBeDefined()
  })

  it('keeps a focused step of the reply in place when the turn ends', async () => {
    const aside = await openPanel()
    const session = assistantSocket().open({ state: state({ turn_in_flight: true }) }, [
      item('turn_start', 1),
      say(1, 'user', 'Check the tests'),
      tool(1, 'x1', 'execute', 'npm test', 'in_progress'),
    ])
    const log = await within(aside).findByRole('log', { name: 'Assistant conversation' })
    const step = await within(log).findByRole('button', { name: /^Running npm test(?!,)/ })
    act(() => step.focus())
    session.items(tool(1, 'x1', 'execute', 'npm test', 'completed', { exit_code: 0 }), say(1, 'assistant', 'All green.'), item('turn_end', 1, { stop_reason: 'end_turn' }))
    expect(await within(log).findByText('All green.')).toBeDefined()
    expect(document.activeElement).toBe(step)
    expect(step.textContent).toContain('Ran npm test')
  })

  it('answers a harness permission prompt with assistant.answer', async () => {
    vi.mocked(api.assistantAnswer).mockResolvedValue({})
    const aside = await openPanel()
    acpOpen()
    assistantSocket().items(item('request', 1, {
      request: {
        id: 'req_1',
        kind: 'permission',
        title: 'rm -rf build',
        status: 'pending',
        options: [
          { id: 'allow', name: 'Allow', kind: 'allow_once' },
          { id: 'reject', name: 'Reject', kind: 'reject_once' },
        ],
      },
    }))
    await userEvent.click(await within(aside).findByRole('button', { name: 'Allow' }))
    expect(api.assistantAnswer).toHaveBeenCalledWith('req_1', 'allow', undefined)
  })
})

describe('queue', () => {
  const at = '2026-11-03T12:00:00Z'

  it('queues a prompt sent during a turn, shows where queued ones came from, and removes one in a click', async () => {
    vi.mocked(api.assistantPrompt).mockResolvedValue({})
    vi.mocked(api.assistantQueueRemove).mockResolvedValue({})
    const aside = await openPanel()
    const session = assistantSocket().open({ state: state({ turn_in_flight: true }) }, [item('turn_start', 1), say(1, 'user', 'Install Rust')])
    const box = await within(aside).findByRole('textbox', { name: 'Message the assistant' })
    await userEvent.type(box, 'then the docs')
    expect(within(aside).getByRole('button', { name: 'Stop' })).toBeDefined()
    await userEvent.click(within(aside).getByRole('button', { name: /^Queue/ }))
    await waitFor(() => expect(api.assistantPrompt).toHaveBeenCalledWith('then the docs', expect.any(String), expect.anything(), undefined, expect.any(AbortSignal)))
    session.send({ status: status({ state: 'running', queue: [
      { id: 'turn-1', state: 'running', text: 'Install Rust', origin: { door: 'dashboard' }, created_at: at },
      { id: 'turn-2', state: 'queued', text: 'then the docs', origin: { door: 'phone' }, created_at: at },
      { id: 'turn-3', state: 'failed', text: 'and lint', origin: { door: 'connector', client: 'ChatGPT', connector_id: 'con_1' }, error: 'assistant: no agent is ready', created_at: at },
    ] }) })
    const queued = await within(aside).findByRole('group', { name: 'Queued: then the docs' })
    expect(within(queued).getByText('from phone')).toBeDefined()
    expect(within(aside).getByText('1 queued, runs after this turn')).toBeDefined()
    const failed = within(aside).getByRole('group', { name: 'Not sent: and lint' })
    expect(within(failed).getByText('from ChatGPT (connector)')).toBeDefined()
    expect(within(failed).getByText('assistant: no agent is ready')).toBeDefined()
    expect(within(failed).getByRole('button', { name: 'Dismiss: and lint' })).toBeDefined()
    await userEvent.click(within(queued).getByRole('button', { name: 'Remove: then the docs' }))
    expect(api.assistantQueueRemove).toHaveBeenCalledWith('turn-2')
    await waitFor(() => expect(document.activeElement).toBe(within(failed).getByRole('button', { name: 'Retry: and lint' })))
    await userEvent.click(within(failed).getByRole('button', { name: 'Retry: and lint' }))
    await waitFor(() => expect(useStore.getState().assistantDraft).toBe('and lint'))
    expect(useStore.getState().assistantAttempt).toBeNull()
  })

  it('shows a prompt queued before the conversation has any message', async () => {
    const aside = await openPanel()
    const session = acpOpen()
    session.send({ status: status({ state: 'starting', queue: [{ id: 'turn-1', state: 'queued', text: 'first question', origin: { door: 'desktop' }, created_at: at }] }) })
    const queued = await within(aside).findByRole('group', { name: 'Queued: first question' })
    expect(within(queued).getByText('from desktop')).toBeDefined()
  })

  it('shows a prompt that could not start while the assistant needs setup', async () => {
    const aside = await openPanel()
    acpOpen()
    assistantSocket().send({ status: status({ state: 'setup', agent: '', queue: [{ id: 'turn-1', state: 'failed', text: 'deploy status?', origin: { door: 'phone' }, error: 'assistant: no agent is ready', created_at: at, updated_at: at }] }) })
    const failed = await within(aside).findByRole('group', { name: 'Not sent: deploy status?' })
    expect(within(failed).getByText('assistant: no agent is ready')).toBeDefined()
  })

  it('names the door a past prompt came through', async () => {
    const aside = await openPanel()
    const session = acpOpen([say(1, 'user', 'What is running?', 'u1'), say(1, 'assistant', 'Two sessions.', 'a1')])
    session.send({ status: status({ queue: [
      { id: 'turn-1', state: 'done', text: 'What is running?', origin: { door: 'connector', client: 'ChatGPT', connector_id: 'con_1' }, message_id: 'u1', created_at: at },
    ] }) })
    expect(await within(aside).findByText('(ChatGPT connector)')).toBeDefined()
  })

  it('names a phone as the door a past prompt came through', async () => {
    const aside = await openPanel()
    const session = acpOpen([say(1, 'user', 'What is running?', 'u1'), say(1, 'assistant', 'Two sessions.', 'a1')])
    session.send({ status: status({ queue: [
      { id: 'turn-1', state: 'done', text: 'What is running?', origin: { door: 'phone' }, message_id: 'u1', created_at: at },
    ] }) })
    expect(await within(aside).findByText(/via phone$/)).toBeDefined()
    expect(within(aside).queryByText(/connector/)).toBeNull()
  })
})

describe('confirmations', () => {
  it('says what a launch starts, and renders a message readably', async () => {
    const aside = await openPanel()
    acpOpen()
    assistantSocket().send({ status: status({ confirmations: [
      { ...stop, id: 'l', method: 'run.launch', summary: 'Launch claude (acp) in api: "Fix the flaky login test…"', params: { workspace_id: 'ws_1', harness: 'claude', mode: 'acp', model: 'opus', task: 'Fix the flaky login test\nthen open a PR' } },
      { ...stop, id: 'm', method: 'run.inject', summary: 'Message a session', params: { run_id: 'run_9', message: 'Please stop and summarise' } },
    ] }) })
    const launch = await within(aside).findByRole('group', { name: /^Approve this action\? Launch claude \(acp\) in api/ })
    expect(within(launch).getByText('Launch claude (acp) in api')).toBeDefined()
    const rows = Object.fromEntries(within(launch).getAllByRole('term').map((term) => [term.textContent, term.nextElementSibling?.textContent]))
    expect(rows).toEqual({
      Kind: 'Session: one agent on one task',
      Workspace: 'ws_1',
      Agent: 'Claude Code opus (Enhanced)',
      Permission: 'default',
      Task: 'Fix the flaky login test\nthen open a PR',
      'You hear back': hearBack.run,
    })
    const inject = within(aside).getByRole('group', { name: 'Approve this action? Message a session' })
    expect(within(inject).getByText('Message')).toBeDefined()
    expect(within(inject).getByText('Please stop and summarise')).toBeDefined()
  })

  it('says which launch choices match saved defaults and what the launch asks for instead of a saved one', async () => {
    const aside = await openPanel()
    acpOpen()
    assistantSocket().send({ status: status({ confirmations: [
      { ...stop, id: 'l', method: 'run.launch', summary: 'Launch claude (tui) in api: "Add the export"',
        params: { workspace_id: 'ws_1', harness: 'claude', mode: 'tui', task: 'Add the export' },
        defaults: { applied: ['harness'], skipped: [{ field: 'mode', reason: 'this launch asks for tui' },
          { field: 'model', reason: "this launch leaves it to Cloudfield's default" }] } },
    ] }) })
    const launch = await within(aside).findByRole('group', { name: /^Approve this action\? Launch claude/ })
    const rows = Object.fromEntries(within(launch).getAllByRole('term').map((term) => [term.textContent, term.nextElementSibling?.textContent]))
    expect(rows['Matches your saved defaults']).toBe('agent')
    expect(rows['Saved mode not used']).toBe('this launch asks for tui')
    expect(rows['Saved model not used']).toBe("this launch leaves it to Cloudfield's default")
  })

  it("shows the assistant's reason and a template's whole task as their own rows", async () => {
    const aside = await openPanel()
    acpOpen()
    assistantSocket().send({ status: status({ confirmations: [
      { ...stop, id: 'l', method: 'run.launch', summary: 'Launch claude (acp) in api: "Fix it". The assistant\'s reason: "you asked"', reason: 'you asked', params: { workspace_id: 'ws_1', harness: 'claude', mode: 'acp', task: 'Fix it' } },
      { ...stop, id: 't', method: 'template.launch', summary: 'Launch template "triage" in api: claude (acp) on your account: "triage issue 42…". The assistant\'s reason: "you asked for 42"', reason: 'you asked for 42', task: 'triage issue 42\nthen label it', params: { workspace_id: 'ws_1', name: 'triage', params: { issue: '42' } } },
    ] }) })
    const launch = await within(aside).findByRole('group', { name: /^Approve this action\? Launch claude/ })
    expect(within(launch).getByText('Launch claude (acp) in api')).toBeDefined()
    const rows = Object.fromEntries(within(launch).getAllByRole('term').map((term) => [term.textContent, term.nextElementSibling?.textContent]))
    expect(rows.Reason).toBe('you asked')
    const template = within(aside).getByRole('group', { name: /^Approve this action\? Launch template/ })
    expect(within(template).getByText('Launch template "triage" in api: claude (acp) on your account')).toBeDefined()
    expect(within(template).getByText('you asked for 42')).toBeDefined()
    expect(within(template).getByText((_, el) => el?.textContent === 'triage issue 42\nthen label it')).toBeDefined()
  })

  it('asks before approving everything from a card while the assistant needs setup', async () => {
    const aside = await openPanel()
    acpOpen()
    assistantSocket().send({ status: status({ state: 'setup', agent: '', confirmations: [stop] }) })
    await within(aside).findByRole('group', { name: `Approve this action? ${stop.summary}` })
    act(() => useStore.getState().setAssistantConfirmAutoApprove(true))
    expect(await screen.findByRole('alertdialog', { name: 'Let the assistant act without asking?' })).toBeDefined()
  })

  it('keeps stored cards decidable while the assistant needs setup or failed', async () => {
    const aside = await openPanel()
    acpOpen()
    assistantSocket().send({ status: status({ state: 'setup', agent: '', confirmations: [stop] }) })
    expect(await within(aside).findByRole('group', { name: `Approve this action? ${stop.summary}` })).toBeDefined()
    assistantSocket().send({ status: status({ state: 'failed', error: 'assistant: no agent is ready', confirmations: [stop] }) })
    expect(await within(aside).findByRole('group', { name: `Approve this action? ${stop.summary}` })).toBeDefined()
  })

  it('brings the card a notification named into view and focus, and says when it no longer waits', async () => {
    useStore.getState().setAssistantCard(stop.id)
    const aside = await openPanel()
    acpOpen()
    assistantSocket().send({ status: status({ state: 'setup', agent: '', confirmations: [stop] }) })
    const notified = await within(aside).findByLabelText(`From your notification: ${stop.summary}. Approve or decline below.`)
    await waitFor(() => expect(document.activeElement).toBe(notified))

    assistantSocket().send({ status: status({ state: 'setup', agent: '', confirmations: [] }) })
    expect(await within(aside).findByText('The card from your notification no longer waits for you: it was decided, expired or withdrawn.')).toBeDefined()
    useStore.getState().setAssistantCard(null)
  })

  it('keeps an approved card that runs on the server without buttons, and names a connector turn', async () => {
    const aside = await openPanel()
    acpOpen()
    assistantSocket().send({ status: status({ confirmations: [
      { ...stop, state: 'running' },
      { ...stop, id: 'c2', summary: 'Save your environment', origin: { door: 'connector', client: 'ChatGPT', connector_id: 'con_1' } },
    ] }) })
    const running = await within(aside).findByRole('group', { name: `Approved, running: ${stop.summary}` })
    expect(running.textContent).toContain('running…')
    expect(within(aside).getByText('2 cards: 1 waits for you, 1 running')).toBeDefined()
    expect(within(running).queryByRole('button')).toBeNull()
    const parked = within(aside).getByRole('group', { name: 'Approve this action? Save your environment' })
    expect(within(parked).getByText('from ChatGPT (connector)')).toBeDefined()
    expect(within(parked).getByRole('button', { name: 'Approve' })).toBeDefined()
  })

  it('keeps an Environment install on its card until the server removes it', async () => {
    vi.mocked(api.assistantConfirm).mockResolvedValue({})
    const aside = await openPanel()
    acpOpen()
    const install = { ...environmentInstallCard(), summary: 'Other action', rule: { wording: 'Always approve' } }
    const send = (changes: Partial<AssistantConfirmation>) =>
      assistantSocket().send({ status: status({ confirmations: [stop, { ...install, ...changes }] }) })
    send({})
    const label = 'Install sample-tool version 1.2.3 in your Environment draft Tools, revision 7'
    const card = await within(aside).findByRole('group', { name: label })
    expect(await within(aside).findByText(`Approval needed: ${label}`)).toBeDefined()
    expect(aside.textContent).not.toContain(install.summary)
    expect(within(card).getAllByRole('button').map((button) => button.textContent)).toEqual(['Decline', 'Approve once'])
    await userEvent.click(within(card).getByRole('button', { name: 'Approve once' }))
    expect(vi.mocked(api.assistantConfirm).mock.calls).toEqual([[install.id, true]])
    expect(api.assistantApproveAlways).not.toHaveBeenCalled()
    expect(within(card).getByRole('status').textContent).toBe('Waiting for the server…')
    send({ state: 'approved' })
    expect(await within(aside).findByText('2 cards: 1 waits for you')).toBeDefined()
    expect(within(card).getByRole('status').textContent).toBe('Waiting for the server…')
    send({ state: 'running' })
    expect(await within(card).findByText('Approved. Installing in the draft…')).toBeDefined()
    send({ state: 'succeeded', environment_result: { status: 'published' } })
    expect(await within(card).findByText('Published for future sessions. Existing sessions stay unchanged.')).toBeDefined()
    expect(within(aside).getByRole('group', { name: label })).toBe(card)
    expect(within(aside).getByText('2 cards: 1 waits for you')).toBeDefined()
    expect(within(card).queryByRole('button')).toBeNull()
    assistantSocket().send({ status: status() })
    await waitFor(() => expect(within(aside).queryByRole('group', { name: label })).toBeNull())
  })

  it('approves and declines through assistant.confirm and clears on a status frame', async () => {
    vi.mocked(api.assistantConfirm).mockResolvedValue({})
    const aside = await openPanel()
    acpOpen()
    assistantSocket().send({ status: status({ confirmations: [stop, { ...stop, id: 'c2', summary: 'Save your environment' }] }) })
    const card = await within(aside).findByRole('group', { name: `Approve this action? ${stop.summary}` })
    expect(within(card).getByText('run.kill')).toBeDefined()
    expect(within(card).getByText('Session')).toBeDefined()
    expect(within(card).getByText('run-8x2')).toBeDefined()
    expect(within(card).getByText(/expires/)).toBeDefined()

    await userEvent.click(within(card).getByRole('button', { name: 'Approve' }))
    expect(api.assistantConfirm).toHaveBeenCalledWith('c1', true)
    for (const name of ['Approving…', 'Decline']) expect(within(card).getByRole('button', { name })).toHaveProperty('disabled', true)
    await userEvent.click(within(card).getByRole('button', { name: 'Decline' }))
    expect(api.assistantConfirm).toHaveBeenCalledTimes(1)
    expect(within(aside).getByText(stop.summary)).toBeDefined()

    const second = within(aside).getByRole('group', { name: 'Approve this action? Save your environment' })
    await userEvent.click(within(second).getByRole('button', { name: 'Decline' }))
    expect(api.assistantConfirm).toHaveBeenCalledWith('c2', false)

    assistantSocket().send({ status: status() })
    await waitFor(() => expect(within(aside).queryByText(stop.summary)).toBeNull())
  })

  it('discards the conversation only after the member confirms', async () => {
    vi.mocked(api.assistantReset).mockResolvedValue(status())
    const aside = await openPanel()
    acpOpen([item('turn_start', 1), say(1, 'user', 'old question'), item('turn_end', 1)])
    expect(await within(aside).findByText('old question')).toBeDefined()
    await userEvent.click(within(aside).getByRole('button', { name: 'New conversation' }))
    expect(api.assistantReset).not.toHaveBeenCalled()
    await userEvent.click(await screen.findByRole('button', { name: 'Start new conversation' }))
    await waitFor(() => expect(api.assistantReset).toHaveBeenCalledWith())
    await waitFor(() => expect(within(aside).queryByText('old question')).toBeNull())
  })
})

describe('temporary chat', () => {
  beforeEach(() => {
    vi.mocked(api.assistantStatus).mockResolvedValue(status({ temporary: false }))
  })

  it('switches on from the header, says what it means in the composer and clears on a new conversation', async () => {
    vi.mocked(api.assistantSettings).mockResolvedValue({ auto_approve: false, suggest_auto_approve: false, suggestion_off: false, share_view: true, temporary: true })
    vi.mocked(api.assistantReset).mockResolvedValue(status({ temporary: false }))
    const aside = await openPanel()
    acpOpen([item('turn_start', 1), say(1, 'user', 'old question'), item('turn_end', 1)])
    const toggle = await within(aside).findByRole('button', { name: 'Temporary chat' })
    expect(toggle.getAttribute('aria-pressed')).toBe('false')
    expect(within(aside).queryByText(/Temporary: the assistant won't read or save your preferences/)).toBeNull()

    await userEvent.click(toggle)
    expect(api.assistantSettings).toHaveBeenCalledWith({ temporary: true })
    expect(await within(aside).findByText("Temporary: the assistant won't read or save your preferences until New conversation.")).toBeDefined()
    expect(toggle.getAttribute('aria-pressed')).toBe('true')

    await userEvent.click(within(aside).getByRole('button', { name: 'New conversation' }))
    await userEvent.click(await screen.findByRole('button', { name: 'Start new conversation' }))
    await waitFor(() => expect(within(aside).queryByText(/Temporary: the assistant won't read/)).toBeNull())
  })

  it('offers no toggle on a server whose status has no temporary chat', async () => {
    vi.mocked(api.assistantStatus).mockResolvedValue(status())
    const aside = await openPanel()
    acpOpen([item('turn_start', 1), say(1, 'user', 'hello'), item('turn_end', 1)])
    await within(aside).findByRole('button', { name: 'New conversation' })
    expect(within(aside).queryByRole('button', { name: 'Temporary chat' })).toBeNull()
  })

  it('drops a reply that arrives after New conversation', async () => {
    let finish: (value: AssistantSettings) => void = () => {}
    vi.mocked(api.assistantSettings).mockReturnValue(new Promise((resolve) => { finish = resolve }))
    vi.mocked(api.assistantReset).mockResolvedValue(status({ temporary: false }))
    const aside = await openPanel()
    acpOpen([item('turn_start', 1), say(1, 'user', 'old question'), item('turn_end', 1)])
    await userEvent.click(await within(aside).findByRole('button', { name: 'Temporary chat' }))
    await userEvent.click(within(aside).getByRole('button', { name: 'New conversation' }))
    await userEvent.click(await screen.findByRole('button', { name: 'Start new conversation' }))
    await waitFor(() => expect(api.assistantReset).toHaveBeenCalled())
    await act(async () => finish({ auto_approve: false, suggest_auto_approve: false, suggestion_off: false, share_view: true, temporary: true }))
    expect(within(aside).queryByText(/Temporary: the assistant won't read/)).toBeNull()
    expect(useStore.getState().assistantStatus?.temporary).not.toBe(true)
  })

  it('shows the server refusal as it came', async () => {
    vi.mocked(api.assistantSettings).mockRejectedValue(new Error('assistant.settings: memory is off: the owner turned memory off'))
    const aside = await openPanel()
    acpOpen([item('turn_start', 1), say(1, 'user', 'hello'), item('turn_end', 1)])
    await userEvent.click(await within(aside).findByRole('button', { name: 'Temporary chat' }))
    expect((await within(aside).findByRole('alert')).textContent).toContain('memory is off: the owner turned memory off')
  })
})

describe('the auto-approval suggestion', () => {
  const title = 'Skip approval cards for the assistant?'
  const conversation = () => [item('turn_start', 1), say(1, 'user', 'Stop the flaky session'), item('turn_end', 1, { stop_reason: 'end_turn' })]

  it('keeps a completed Environment install visible without blocking the conversation', async () => {
    const aside = await openPanel()
    acpOpen()
    const install = environmentInstallCard()
    const show = (changes: Partial<AssistantConfirmation>) =>
      assistantSocket().send({ status: status({ suggest_auto_approve: true, confirmations: [{ ...install, ...changes }] }) })
    show({ state: 'succeeded', environment_result: { status: 'published' } })
    const result = await within(aside).findByText('Published for future sessions. Existing sessions stay unchanged.')
    expect(result.closest('[data-slot="card-dock"]')).not.toBeNull()
    expect(within(aside).getByRole('button', { name: 'Launch a session to …' })).toBeDefined()
    assistantSocket().items(...conversation())
    await within(aside).findByRole('group', { name: title })
    show({ state: 'running' })
    await within(aside).findByText('Approved. Installing in the draft…')
    expect(within(aside).queryByRole('group', { name: title })).toBeNull()
  })

  it('shows only while the assistant is idle with a conversation and nothing waiting', async () => {
    const aside = await openPanel()
    acpOpen()
    assistantSocket().send({ status: status({ suggest_auto_approve: true }) })
    await within(aside).findByRole('button', { name: 'Launch a session to …' })
    expect(within(aside).queryByRole('group', { name: title })).toBeNull()

    assistantSocket().items(...conversation())
    const notice = await within(aside).findByRole('group', { name: title })
    expect(within(notice).getByText(/Each action is still noted here before it runs/)).toBeDefined()
    expect(within(notice).getByText("Still asks: messaging or stopping another member's session.")).toBeDefined()
    for (const name of ['Turn on auto-approval', 'Not now', "Don't suggest again"]) {
      expect(within(notice).getByRole('button', { name }).className).toBe(within(notice).getByRole('button', { name: 'Not now' }).className)
    }

    assistantSocket().send({ status: status({ suggest_auto_approve: true, confirmations: [stop] }) })
    await waitFor(() => expect(within(aside).queryByRole('group', { name: title })).toBeNull())
    assistantSocket().send({ status: status({ suggest_auto_approve: true, state: 'running' }) }).items(item('turn_start', 2))
    await waitFor(() => expect(within(aside).queryByRole('button', { name: 'Stop' })).not.toBeNull())
    expect(within(aside).queryByRole('group', { name: title })).toBeNull()
    assistantSocket().send({ status: status({ suggest_auto_approve: false }) }).items(item('turn_end', 2, { stop_reason: 'end_turn' }))
    await waitFor(() => expect(within(aside).queryByRole('button', { name: 'Stop' })).toBeNull())
    expect(within(aside).queryByRole('group', { name: title })).toBeNull()
  })

  it('turns auto-approval on without a second dialog and confirms until the next turn', async () => {
    vi.mocked(api.assistantSettings).mockResolvedValue({ auto_approve: true, suggest_auto_approve: false, suggestion_off: false, share_view: true })
    const aside = await openPanel()
    acpOpen(conversation())
    assistantSocket().send({ status: status({ suggest_auto_approve: true }) })
    await userEvent.click(within(await within(aside).findByRole('group', { name: title })).getByRole('button', { name: 'Turn on auto-approval' }))
    expect(api.assistantSettings).toHaveBeenCalledWith({ auto_approve: true })
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(await within(aside).findByText(/Auto-approval is on\. Turn it off any time in/)).toBeDefined()
    expect(within(aside).queryByRole('group', { name: title })).toBeNull()
    expect(useStore.getState().assistantStatus?.auto_approve).toBe(true)

    assistantSocket().send({ status: status({ auto_approve: true, state: 'running' }) }).items(item('turn_start', 2))
    await waitFor(() => expect(within(aside).queryByText(/Auto-approval is on\./)).toBeNull())
  })

  it.each([
    ['Not now', { suggestion: 'later' }, false, /You can turn this on later in/],
    ['Not now', { suggestion: 'later' }, true, /We won't suggest this again\. Auto-approval stays available in/],
    ["Don't suggest again", { suggestion: 'never' }, true, /We won't suggest this again\. Auto-approval stays available in/],
  ] as const)('answers %s (suggestion_off %s) and links to Settings > Assistant', async (button, params, off, confirmation) => {
    vi.mocked(api.assistantSettings).mockResolvedValue({ auto_approve: false, suggest_auto_approve: false, suggestion_off: off, share_view: true })
    const aside = await openPanel()
    acpOpen(conversation())
    assistantSocket().send({ status: status({ suggest_auto_approve: true }) })
    await userEvent.click(within(await within(aside).findByRole('group', { name: title })).getByRole('button', { name: button }))
    expect(api.assistantSettings).toHaveBeenCalledWith(params)
    const said = await within(aside).findByText(confirmation)
    expect(document.activeElement).toBe(said)
    expect(within(aside).queryByRole('group', { name: title })).toBeNull()
    await userEvent.click(within(said).getByRole('button', { name: 'Settings > Assistant' }))
    expect(useStore.getState().route).toEqual({ name: 'settings', params: { section: 'assistant' } })
    expect(useStore.getState().assistantOpen).toBe(true)
  })

  it('drops the answer when the conversation is discarded', async () => {
    vi.mocked(api.assistantSettings).mockResolvedValue({ auto_approve: false, suggest_auto_approve: false, suggestion_off: false, share_view: true })
    vi.mocked(api.assistantReset).mockResolvedValue(status())
    const aside = await openPanel()
    acpOpen(conversation())
    assistantSocket().send({ status: status({ suggest_auto_approve: true }) })
    await userEvent.click(within(await within(aside).findByRole('group', { name: title })).getByRole('button', { name: 'Not now' }))
    expect(await within(aside).findByText(/You can turn this on later in/)).toBeDefined()
    await userEvent.click(within(aside).getByRole('button', { name: 'New conversation' }))
    await userEvent.click(await screen.findByRole('button', { name: 'Start new conversation' }))
    await waitFor(() => expect(within(aside).queryByText(/You can turn this on later in/)).toBeNull())
  })

  it('ignores an answer that resolves after another member signed in', async () => {
    let resolve: (s: AssistantSettings) => void = () => {}
    vi.mocked(api.assistantSettings).mockReturnValue(new Promise((r) => { resolve = r }))
    const aside = await openPanel()
    acpOpen(conversation())
    assistantSocket().send({ status: status({ suggest_auto_approve: true }) })
    await userEvent.click(within(await within(aside).findByRole('group', { name: title })).getByRole('button', { name: 'Turn on auto-approval' }))
    act(() => useStore.setState({ identityKey: 'someone else' }))
    await act(async () => resolve({ auto_approve: true, suggest_auto_approve: false, suggestion_off: false, share_view: true }))
    expect(useStore.getState().assistantStatus?.auto_approve).toBe(false)
    expect(within(aside).queryByText(/Auto-approval is on\./)).toBeNull()
  })

  it('drops an answer that resolves after the next turn started', async () => {
    let resolve: (s: AssistantSettings) => void = () => {}
    vi.mocked(api.assistantSettings).mockReturnValue(new Promise((r) => { resolve = r }))
    const aside = await openPanel()
    acpOpen(conversation())
    assistantSocket().send({ status: status({ suggest_auto_approve: true }) })
    await userEvent.click(within(await within(aside).findByRole('group', { name: title })).getByRole('button', { name: 'Turn on auto-approval' }))
    assistantSocket().send({ status: status({ state: 'running' }) }).items(item('turn_start', 2))
    await waitFor(() => expect(within(aside).queryByRole('button', { name: 'Stop' })).not.toBeNull())
    await act(async () => resolve({ auto_approve: true, suggest_auto_approve: false, suggestion_off: false, share_view: true }))
    expect(useStore.getState().assistantStatus?.auto_approve).toBe(true)
    expect(within(aside).queryByText(/Auto-approval is on\./)).toBeNull()
    assistantSocket().send({ status: status({ auto_approve: true }) }).items(item('turn_end', 2, { stop_reason: 'end_turn' }))
    await waitFor(() => expect(within(aside).queryByRole('button', { name: 'Stop' })).toBeNull())
    expect(within(aside).queryByText(/Auto-approval is on\./)).toBeNull()
  })

  it('keeps the notice and shows the error when the answer fails', async () => {
    vi.mocked(api.assistantSettings).mockRejectedValue(new Error('assistant.settings: store: put assistant settings: disk I/O error'))
    const aside = await openPanel()
    acpOpen(conversation())
    assistantSocket().send({ status: status({ suggest_auto_approve: true }) })
    const notice = await within(aside).findByRole('group', { name: title })
    await userEvent.click(within(notice).getByRole('button', { name: 'Not now' }))
    expect(await within(notice).findByRole('alert')).toHaveProperty('textContent', expect.stringContaining('disk I/O error'))
  })
})

describe('the approval card', () => {
  it('links to the setting while auto-approval is off', async () => {
    const aside = await openPanel()
    acpOpen()
    assistantSocket().send({ status: status({ confirmations: [stop] }) })
    const card = await within(aside).findByRole('group', { name: `Approve this action? ${stop.summary}` })
    await userEvent.click(within(card).getByRole('button', { name: 'Skip these cards…' }))
    expect(useStore.getState().route).toEqual({ name: 'settings', params: { section: 'assistant' } })
  })

  it.each([
    ['run.review', 'Mark session run-8x2 ("Fix flaky login test") complete, which closes it'],
    ['run.pause', 'Pause session run-8x2 ("Fix flaky login test")'],
  ])('offers no link on a %s card, which no setting can pass', async (method, summary) => {
    const aside = await openPanel()
    acpOpen()
    assistantSocket().send({ status: status({ confirmations: [{ ...stop, method, summary }] }) })
    const card = await within(aside).findByRole('group', { name: `Approve this action? ${summary}` })
    expect(within(card).queryByRole('button', { name: 'Skip these cards…' })).toBeNull()
  })

  it("says why another member's run still asks, with no link", async () => {
    const aside = await openPanel()
    acpOpen()
    assistantSocket().send({ status: status({ auto_approve: true, confirmations: [{ ...stop, summary: `${stop.summary}, owned by Grace`, other_member: true, other_owner: 'Grace' }] }) })
    const card = await within(aside).findByRole('group', { name: `Approve this action? ${stop.summary}, owned by Grace` })
    expect(within(card).getByText('Grace owns this session, so this asks even with auto-approval on.')).toBeDefined()
    expect(within(card).queryByRole('button', { name: 'Skip these cards…' })).toBeNull()
  })

  it('shows the line the server wrote for the rule that asked', async () => {
    const aside = await openPanel()
    acpOpen()
    const line = 'Asked because of your rule: "ask me before you message my sessions in shop"'
    assistantSocket().send({ status: status({ confirmations: [{ ...stop, asked_by: { rule_id: 'rul-1', line } }] }) })
    const card = await within(aside).findByRole('group', { name: `Approve this action? ${stop.summary}` })
    expect(within(card).getByText(line)).toBeDefined()
  })

  it('says why the level did not answer alone, in body text, before anything else above the buttons', async () => {
    const aside = await openPanel()
    acpOpen()
    const why = 'Ada controls this session, so it is theirs to answer.'
    assistantSocket().send({ status: status({ confirmations: [{ ...stop, not_alone: why, private_read: 'This conversation has read a private note, so I ask before I send anything.' }] }) })
    const card = await within(aside).findByRole('group', { name: `Approve this action? ${stop.summary}` })
    const reason = within(card).getByText(why)
    expect(reason.className).toContain('text-text')
    expect(reason.className).not.toContain('text-muted')
    const footer = reason.closest('[data-slot="request-footer"]')!
    expect(footer.firstElementChild).toBe(reason)
    expect(reason.compareDocumentPosition(within(card).getByRole('button', { name: 'Approve' })) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('shows only the conversation\'s reason when the level did not answer alone either', async () => {
    const aside = await openPanel()
    acpOpen()
    const why = 'Ada controls this session, so it is theirs to answer.'
    const note = 'Asked because this conversation has read text from outside your team.'
    assistantSocket().send({ status: status({ confirmations: [{ ...stop, not_alone: why, level_note: note }] }) })
    const card = await within(aside).findByRole('group', { name: `Approve this action? ${stop.summary}` })
    expect(within(card).getByText(note)).toBeDefined()
    expect(within(card).queryByText(why)).toBeNull()
  })

  it('shows the server\'s reason when the conversation read a private note', async () => {
    const aside = await openPanel()
    acpOpen()
    const reason = 'This conversation has read a private note, so I ask before I send anything.'
    assistantSocket().send({ status: status({ confirmations: [{ ...stop, private_read: reason }] }) })
    const card = await within(aside).findByRole('group', { name: `Approve this action? ${stop.summary}` })
    expect(within(card).getByText(reason, { exact: false })).toBeDefined()
  })

  it('shows the card\'s reason line first in its footer, above the private-note reason and the rule line, only while it waits', async () => {
    const aside = await openPanel()
    acpOpen()
    const note = 'Asked because this conversation has read text from outside your team.'
    const asking = { ...stop, private_read: 'This conversation has read a private note.', level_note: note, asked_by: { line: 'Asked by your rule: ask before stopping.' } }
    assistantSocket().send({ status: status({ confirmations: [asking] }) })
    const card = await within(aside).findByRole('group', { name: `Approve this action? ${stop.summary}` })
    const lines = [...card.querySelectorAll('p')].map((p) => p.textContent)
    const at = lines.indexOf(note)
    expect(at).toBeGreaterThan(-1)
    expect(lines[at + 1]).toContain('This conversation has read a private note.')
    expect(lines[at + 2]).toBe('Asked by your rule: ask before stopping.')
    expect(card.querySelector('[data-slot="request-footer"] p')?.textContent).toBe(note)

    assistantSocket().send({ status: status({ confirmations: [{ ...asking, state: 'running', decided_at: '2026-10-14T10:01:00Z' }] }) })
    const running = await within(aside).findByRole('group', { name: `Approved, running: ${stop.summary}` })
    expect(within(running).queryByText(note)).toBeNull()
  })

  it('Start fresh after the private-note reason runs the header\'s New conversation', async () => {
    vi.mocked(api.assistantReset).mockResolvedValue(status())
    const aside = await openPanel()
    acpOpen()
    const reason = 'This conversation has read a private note, so I ask before I send anything.'
    assistantSocket().send({ status: status({ confirmations: [{ ...stop, private_read: reason }] }) })
    const card = await within(aside).findByRole('group', { name: `Approve this action? ${stop.summary}` })
    const startFresh = within(card).getByRole('button', { name: 'Start fresh' })
    expect(startFresh.closest('p')?.textContent).toBe(`${reason} Start fresh`)

    await userEvent.click(within(aside).getByRole('button', { name: 'New conversation' }))
    const fromHeader = await screen.findByRole('alertdialog', { name: 'Start a new conversation?' })
    const headerDialog = fromHeader.textContent
    await userEvent.click(within(fromHeader).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())

    await userEvent.click(startFresh)
    const fromCard = await screen.findByRole('alertdialog', { name: 'Start a new conversation?' })
    expect(fromCard.textContent).toBe(headerDialog)
    expect(api.assistantReset).not.toHaveBeenCalled()
    await userEvent.click(within(fromCard).getByRole('button', { name: 'Start new conversation' }))
    await waitFor(() => expect(api.assistantReset).toHaveBeenCalledTimes(1))
  })
})

describe('on a phone', () => {
  it('renders a side sheet instead of an aside', async () => {
    atViewport(500)
    render(<AppShell />)
    await userEvent.click(screen.getByRole('button', { name: 'Assistant' }))
    const sheet = await screen.findByRole('dialog', { name: 'Assistant' })
    expect(sheet.getAttribute('data-variant')).toBe('side')
    expect(screen.queryByRole('complementary', { name: 'Assistant' })).toBeNull()
    expect(within(sheet).getByRole('button', { name: 'New conversation' })).toBeDefined()
  })

  it('closes the sheet when a card links to Settings', async () => {
    atViewport(500)
    render(<AppShell />)
    await userEvent.click(screen.getByRole('button', { name: 'Assistant' }))
    const sheet = await screen.findByRole('dialog', { name: 'Assistant' })
    acpOpen()
    assistantSocket().send({ status: status({ confirmations: [stop] }) })
    await userEvent.click(await within(sheet).findByRole('button', { name: 'Skip these cards…' }))
    expect(useStore.getState().route).toEqual({ name: 'settings', params: { section: 'assistant' } })
    expect(useStore.getState().assistantOpen).toBe(false)
  })

  it('closes the sheet when the auto-approval line links to Settings', async () => {
    atViewport(500)
    render(<AppShell />)
    await userEvent.click(screen.getByRole('button', { name: 'Assistant' }))
    const sheet = await screen.findByRole('dialog', { name: 'Assistant' })
    acpOpen()
    assistantSocket().send({ status: status({ auto_approve: true }) })
    await userEvent.click(await within(sheet).findByRole('button', { name: 'Change in Settings' }))
    expect(useStore.getState().route.name).toBe('settings')
    expect(useStore.getState().assistantOpen).toBe(false)
  })
})

describe('while closed', () => {
  it('badges the button and keeps the stream up while an approval is pending', async () => {
    useStore.setState({ assistantStatus: null })
    vi.mocked(api.assistantStatus).mockResolvedValue(status({ confirmations: [stop] }))
    render(<AppShell />)
    expect(await screen.findByRole('button', { name: 'Assistant, 1 request waiting' })).toBeDefined()
    await waitFor(() => expect(StubSocket.opened.some((s) => s.url.includes('/ws/assistant'))).toBe(true))
    assistantSocket().open().send({ status: status() })
    expect(await screen.findByRole('button', { name: 'Assistant' })).toBeDefined()
  })

  it('badges a harness prompt too and keeps the stream for it', async () => {
    useStore.setState({ assistantStatus: status({ state: 'running' }) })
    render(<AppShell />)
    await waitFor(() => expect(StubSocket.opened.some((s) => s.url.includes('/ws/assistant'))).toBe(true))
    assistantSocket().open({ state: { turn_in_flight: true, queued: 0, pending: [], last_activity: '', prompt_images: false } }).send(
      { status: status() },
      { seq: 1, item: item('request', 1, { request: { id: 'r', kind: 'question', title: 'Which branch?', status: 'pending', options: [{ id: 'accept', name: 'Answer' }] } }) },
    )
    expect(await screen.findByRole('button', { name: 'Assistant, 1 request waiting' })).toBeDefined()
    assistantSocket().send({ status: status({ confirmations: [stop] }) })
    expect(await screen.findByRole('button', { name: 'Assistant, 2 requests waiting' })).toBeDefined()
  })

  it('stays disconnected while idle with nothing pending', async () => {
    useStore.setState({ assistantStatus: null })
    render(<AppShell />)
    await waitFor(() => expect(api.assistantStatus).toHaveBeenCalledTimes(1))
    expect(StubSocket.opened).toHaveLength(0)
  })
})

describe('a retained draft', () => {
  it('is retried under the same key after the panel is closed and reopened', async () => {
    vi.mocked(api.assistantPrompt).mockRejectedValueOnce(new Error('reply lost')).mockResolvedValue({})
    const aside = await openPanel()
    acpOpen()
    await userEvent.type(await within(aside).findByRole('textbox', { name: 'Message the assistant' }), 'install rust')
    await userEvent.click(within(aside).getByRole('button', { name: /^Send/ }))
    await within(aside).findByRole('alert')
    await userEvent.click(within(aside).getByRole('button', { name: 'Close assistant' }))
    await userEvent.click(screen.getByRole('button', { name: 'Assistant' }))
    const reopened = await panel()
    acpOpen()
    await userEvent.click(await within(reopened).findByRole('button', { name: /^Send/ }))
    await waitFor(() => expect(api.assistantPrompt).toHaveBeenCalledTimes(2))
    const [first, second] = vi.mocked(api.assistantPrompt).mock.calls
    expect(second![1]).toBe(first![1])
    expect(first![2]).toMatchObject({ version: 1, route: { name: 'board' } })
    expect(second![2]).toBe(first![2])
    expect(useStore.getState().assistantAttempt).toBeNull()
  })

  it('gets a new key once its text changes', async () => {
    vi.mocked(api.assistantPrompt).mockRejectedValueOnce(new Error('lost')).mockResolvedValue({})
    const aside = await openPanel()
    acpOpen()
    const box = await within(aside).findByRole('textbox', { name: 'Message the assistant' })
    await userEvent.type(box, 'one')
    await userEvent.click(within(aside).getByRole('button', { name: /^Send/ }))
    await within(aside).findByRole('alert')
    await userEvent.type(box, ' two')
    await userEvent.click(within(aside).getByRole('button', { name: /^Send/ }))
    await waitFor(() => expect(api.assistantPrompt).toHaveBeenCalledTimes(2))
    const [first, second] = vi.mocked(api.assistantPrompt).mock.calls
    expect(second![1]).not.toBe(first![1])
  })
})

describe('the view context', () => {
  it('shows what is sent, and once turned off sends nothing more', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      vi.mocked(api.assistantPrompt).mockResolvedValue({})
      vi.mocked(api.assistantSettings).mockResolvedValue({ auto_approve: false, suggest_auto_approve: false, suggestion_off: false, share_view: false })
      useStore.getState().navigate('run', { runId: 'run-8x2', view: 'changes' })
      const aside = await openPanel()
      acpOpen()
      await act(() => vi.advanceTimersByTimeAsync(viewSyncDelay))
      expect(api.assistantView).toHaveBeenCalledTimes(1)
      expect(vi.mocked(api.assistantView).mock.calls[0]![0].route).toMatchObject({ run_id: 'run-8x2', view: 'changes' })

      const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime })
      const chips = await within(aside).findByRole('list', { name: 'Sent with this message' })
      expect(within(chips).getByRole('button', { name: 'Remove page run-8x2 from the message' })).toBeDefined()
      await user.click(within(aside).getByRole('button', { name: 'Inspect what is shared' }))
      const shared = await screen.findByRole('dialog', { name: 'What is shared' })
      expect(within(shared).getByRole('region', { name: 'Sent with the next message' }).textContent).toContain('run-8x2, changes')
      await user.click(within(shared).getByRole('checkbox', { name: 'Share the page I am on with the assistant' }))
      expect(api.assistantSettings).toHaveBeenCalledWith({ share_view: false })
      await user.keyboard('{Escape}')
      expect(within(aside).getByRole('button', { name: /^Page not shared/ })).toBeDefined()

      act(() => useStore.getState().navigate('board'))
      await act(() => vi.advanceTimersByTimeAsync(5 * viewSyncDelay))
      await user.type(within(aside).getByRole('textbox', { name: 'Message the assistant' }), 'what is this?{Enter}')
      await waitFor(() => expect(api.assistantPrompt).toHaveBeenCalledTimes(1))
      expect(vi.mocked(api.assistantPrompt).mock.calls[0]![2]).toBeUndefined()
      expect(api.assistantView).toHaveBeenCalledTimes(1)
      expect(useStore.getState().assistantStatus?.share_view).toBe(false)
    } finally {
      vi.useRealTimers()
    }
  })
})

describe('a new conversation', () => {
  it('clears the transcript when a reconnect meets a new epoch', async () => {
    const aside = await openPanel()
    acpOpen([item('turn_start', 1), say(1, 'user', 'old question'), item('turn_end', 1)])
    expect(await within(aside).findByText('old question')).toBeDefined()
    const held = useStore.getState().acpSessions.assistant!.epoch
    const before = StubSocket.opened.length
    assistantSocket().close(1006)
    await waitFor(() => expect(StubSocket.opened.length).toBeGreaterThan(before))
    resetItems()
    const reconnected = assistantSocket().open({ epoch: 1, seq: 2, replay: 2 }, [item('turn_start', 1), say(1, 'user', 'new question')])
    expect(reconnected.header()).toEqual({ after_seq: 3, epoch: held, kinds: ['screen:rule', 'screen:memory', 'screen:recommend', 'screen:order', 'screen:open'] })
    expect(await within(aside).findByText('new question')).toBeDefined()
    expect(within(aside).queryByText('old question')).toBeNull()
  })

  it('drops a full-item read that finishes after the reset', async () => {
    const whole = item('tool_call', 1, { tool_call: { id: 't', title: 'late', status: 'completed' } })
    let finish: (value: typeof whole) => void = () => {}
    vi.mocked(api.assistantItem).mockReturnValue(new Promise((resolve) => { finish = resolve }))
    const read = loadWholeItem(useStore, api, 'assistant', whole.seq)
    act(() => useStore.getState().restartAssistantConversation())
    const replace = vi.spyOn(useStore.getState(), 'acpReplaceItem')
    finish(whole)
    await read
    expect(replace).not.toHaveBeenCalled()
  })

  it('drops a full-item read that finishes after another tab reset the conversation', async () => {
    const whole = item('tool_call', 1, { tool_call: { id: 't', title: 'late', status: 'completed' } })
    let finish: (value: typeof whole) => void = () => {}
    vi.mocked(api.assistantItem).mockReturnValue(new Promise((resolve) => { finish = resolve }))
    act(() => useStore.getState().acpAck('assistant', { ok: true, seq: 0, replay: 0, epoch: 0, live: true, has_control: false }))
    const read = loadWholeItem(useStore, api, 'assistant', whole.seq)
    act(() => useStore.getState().acpAck('assistant', { ok: true, seq: 0, replay: 0, epoch: 1, live: true, has_control: false }))
    const replace = vi.spyOn(useStore.getState(), 'acpReplaceItem')
    finish(whole)
    await read
    expect(replace).not.toHaveBeenCalled()
  })

  it('sends the next prompt under a fresh idempotency key', async () => {
    vi.mocked(api.assistantPrompt).mockRejectedValueOnce(new Error('lost')).mockResolvedValue({})
    const aside = await openPanel()
    acpOpen()
    const box = await within(aside).findByRole('textbox', { name: 'Message the assistant' })
    await userEvent.type(box, 'same words')
    await userEvent.click(within(aside).getByRole('button', { name: /^Send/ }))
    await within(aside).findByRole('alert')
    act(() => useStore.getState().restartAssistantConversation())
    await userEvent.click(within(aside).getByRole('button', { name: /^Send/ }))
    await waitFor(() => expect(api.assistantPrompt).toHaveBeenCalledTimes(2))
    const [first, second] = vi.mocked(api.assistantPrompt).mock.calls
    expect(second![1]).not.toBe(first![1])
  })
})

describe('truncated items', () => {
  it('are read whole with assistant.item, not run.acp.item', async () => {
    const whole = item('tool_call', 1, { tool_call: { id: 't', title: 'ls', status: 'completed' } })
    vi.mocked(api.assistantItem).mockResolvedValue(whole)
    await loadWholeItem(useStore, api, 'assistant', whole.seq)
    expect(api.assistantItem).toHaveBeenCalledWith(whole.seq)
    expect(api.runACPItem).not.toHaveBeenCalled()
  })
})

describe('width', () => {
  it('resizes from the keyboard and persists open and width', async () => {
    atViewport(1600)
    const aside = await openPanel()
    const handle = within(aside).getByRole('separator', { name: 'Resize assistant' })
    expect(handle.getAttribute('aria-valuenow')).toBe('400')
    handle.focus()
    fireEvent.keyDown(handle, { key: 'ArrowLeft' })
    expect(useStore.getState().assistantWidth).toBe(416)
    expect(aside.style.width).toBe('416px')
    fireEvent.keyDown(handle, { key: 'End' })
    expect(useStore.getState().assistantWidth).toBe(640)
    fireEvent.keyDown(handle, { key: 'Home' })
    expect(useStore.getState().assistantWidth).toBe(320)

    const stored = JSON.parse(localStorage.getItem('cloudfield.ui')!).state
    expect(stored.assistantOpen).toBe(true)
    expect(stored.assistantWidth).toBe(320)
  })

  it('never persists or restores an open sheet on a phone', async () => {
    atViewport(500)
    render(<AppShell />)
    await userEvent.click(screen.getByRole('button', { name: 'Assistant' }))
    await screen.findByRole('dialog', { name: 'Assistant' })
    expect(JSON.parse(localStorage.getItem('cloudfield.ui')!).state.assistantOpen).toBe(false)
    localStorage.setItem('cloudfield.ui', JSON.stringify({ state: { assistantOpen: true }, version: 8 }))
    expect(createRootStore().getState().assistantOpen).toBe(false)
  })

  it('clamps to the room beside the sidebar and re-clamps on resize', async () => {
    useStore.setState({ assistantWidth: 640, sidebarWidth: 260, sidebarCollapsed: false })
    const resize = atViewport(1500)
    const aside = await openPanel()
    expect(aside.style.width).toBe('640px')
    resize(1200)
    await waitFor(() => expect(aside.style.width).toBe('380px'))
    expect(useStore.getState().assistantWidth).toBe(640)
    resize(1500)
    await waitFor(() => expect(aside.style.width).toBe('640px'))
  })

  it('floats over main without a backdrop when docking would squeeze it, and closes on Escape', async () => {
    useStore.setState({ assistantWidth: 400, sidebarWidth: 260, sidebarCollapsed: false })
    atViewport(1000)
    render(<AppShell />)
    const button = screen.getByRole('button', { name: 'Assistant' })
    await userEvent.click(button)
    const aside = await panel()
    expect(screen.queryByRole('dialog', { name: 'Assistant' })).toBeNull()
    expect(aside.style.width).toBe('400px')
    expect(within(aside).queryByRole('separator', { name: 'Resize assistant' })).toBeNull()
    expect(document.getElementById('main')?.closest('[inert], [aria-hidden="true"]')).toBeNull()

    useStore.getState().setAssistantDraft('keep this')
    await userEvent.click(within(aside).getByRole('button', { name: 'New conversation' }))
    await userEvent.keyboard('{Escape}')
    expect(await panel()).toBe(aside)
    within(aside).getByRole('button', { name: 'Close assistant' }).focus()
    await userEvent.keyboard('{Escape}')
    expect(screen.queryByRole('complementary', { name: 'Assistant' })).toBeNull()
    await waitFor(() => expect(document.activeElement).toBe(button))
    expect(useStore.getState().assistantDraft).toBe('keep this')
  })

  it('keeps the same panel and its focused composer when it switches between docked and floating', async () => {
    useStore.setState({ assistantWidth: 640, sidebarWidth: 260, sidebarCollapsed: false })
    const resize = atViewport(1500)
    const aside = await openPanel()
    acpOpen()
    const composer = await within(aside).findByRole('textbox', { name: 'Message the assistant' })
    await userEvent.click(composer)
    resize(1000)
    await waitFor(() => expect(within(aside).queryByRole('separator', { name: 'Resize assistant' })).toBeNull())
    expect(await panel()).toBe(aside)
    expect(aside.style.width).toBe('500px')
    expect(document.activeElement).toBe(composer)
  })

  it('restores a stored width within its bounds', () => {
    localStorage.setItem('cloudfield.ui', JSON.stringify({ state: { assistantOpen: true, assistantWidth: 9000 }, version: 8 }))
    const restored = createRootStore().getState()
    expect(restored.assistantOpen).toBe(true)
    expect(restored.assistantWidth).toBe(640)
  })
})

describe('approval rules', () => {
  const launch: AssistantConfirmation = {
    ...stop,
    id: 'c3',
    method: 'run.launch',
    summary: 'Launch claude (acp) in api: "Fix the flaky login test"',
    params: { workspace_id: workspace.id, harness: 'claude', mode: 'acp', task: 'Fix the flaky login test' },
    rule: { wording: 'Always approve launches of Claude Code (Enhanced) in api on your account, permission default, for any task' },
  }
  const card = (aside: HTMLElement) => within(aside).findByRole('group', { name: `Approve this action? ${launch.summary}` })

  it('saves the rule a card offers, in the server’s wording, with assistant.confirm always', async () => {
    vi.mocked(api.assistantApproveAlways).mockResolvedValue({ rule: { id: 'rule-1', method: 'run.launch', wording: launch.rule!.wording, summary: launch.summary, created_at: '2026-11-03T10:00:00Z', uses: 0 } })
    const aside = await openPanel()
    acpOpen()
    assistantSocket().send({ status: status({ confirmations: [launch, stop] }) })
    const offered = await card(aside)
    await userEvent.click(within(offered).getByRole('button', { name: launch.rule!.wording }))
    expect(api.assistantApproveAlways).toHaveBeenCalledWith('c3')
    expect(api.assistantConfirm).not.toHaveBeenCalled()

    const plain = within(aside).getByRole('group', { name: `Approve this action? ${stop.summary}` })
    expect(within(plain).queryByRole('button', { name: /^Always approve/ })).toBeNull()
    expect(within(plain).queryByRole('button', { name: 'Approve everything from now on' })).toBeNull()
  })

  it('highlights the rule after three cards of its kind', async () => {
    const aside = await openPanel()
    acpOpen()
    assistantSocket().send({ status: status({ confirmations: [{ ...launch, rule: { ...launch.rule!, suggested: true } }] }) })
    const offered = await card(aside)
    expect(within(offered).getByText(/^You approved this kind three times in a row\./)).toBeDefined()
  })

  it('approves the card with Approve everything, then confirms before turning auto-approval on', async () => {
    vi.mocked(api.assistantConfirm).mockResolvedValue({})
    vi.mocked(api.assistantSettings).mockResolvedValue({ auto_approve: true, suggest_auto_approve: false, suggestion_off: false, share_view: true })
    const aside = await openPanel()
    acpOpen()
    assistantSocket().send({ status: status({ confirmations: [launch] }) })
    await userEvent.click(within(await card(aside)).getByRole('button', { name: 'Approve everything from now on' }))
    expect(api.assistantConfirm).toHaveBeenCalledWith('c3', true)
    assistantSocket().send({ status: status() })
    const dialog = await screen.findByRole('alertdialog', { name: 'Let the assistant act without asking?' })
    expect(api.assistantSettings).not.toHaveBeenCalledWith({ auto_approve: true })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Turn on' }))
    expect(api.assistantSettings).toHaveBeenCalledWith({ auto_approve: true })
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  })

  it('asks once after sign-in how the assistant should act, and stores either answer', async () => {
    vi.mocked(api.assistantStatus).mockResolvedValue(status({ approval_chosen: false }))
    vi.mocked(api.assistantSettings).mockResolvedValue({ auto_approve: false, suggest_auto_approve: false, suggestion_off: false, share_view: true, approval_chosen: true })
    const aside = await openPanel()
    acpOpen()
    const question = await within(aside).findByRole('group', { name: 'How should your assistant act?' })
    expect(within(question).getByText(/launch sessions, message and stop your sessions and save your environment on its own/)).toBeDefined()
    await userEvent.click(within(question).getByRole('button', { name: 'Ask before acting' }))
    expect(api.assistantSettings).toHaveBeenCalledWith({ auto_approve: false })
    await waitFor(() => expect(within(aside).queryByRole('group', { name: 'How should your assistant act?' })).toBeNull())
  })

  it('asks in one place from before the conversation connects, with nothing cut off', async () => {
    vi.mocked(api.assistantStatus).mockResolvedValue(status({ approval_chosen: false }))
    const aside = await openPanel()
    const question = await within(aside).findByRole('group', { name: 'How should your assistant act?' })
    expect(question.className).not.toContain('max-h-[40dvh]')
    acpOpen()
    await waitFor(() => expect(useStore.getState().acpSessions[assistantSessionID]).toBeDefined())
    expect(within(aside).getByRole('group', { name: 'How should your assistant act?' })).toBe(question)
  })

  it('keeps a choice being saved, and its error, when the first message moves it above the composer', async () => {
    vi.mocked(api.assistantStatus).mockResolvedValue(status({ approval_chosen: false }))
    let fail!: (err: Error) => void
    vi.mocked(api.assistantSettings).mockReturnValue(new Promise((_, reject) => { fail = reject }))
    const aside = await openPanel()
    acpOpen()
    const question = await within(aside).findByRole('group', { name: 'How should your assistant act?' })
    await userEvent.click(within(question).getByRole('button', { name: 'Ask before acting' }))
    assistantSocket().items(item('turn_start', 1), say(1, 'user', 'What is running?'))
    await within(aside).findByText('What is running?')
    const moved = within(aside).getByRole('group', { name: 'How should your assistant act?' })
    expect(within(moved).getByRole('button', { name: 'Saving…' })).toHaveProperty('disabled', true)
    await act(async () => fail(new Error('assistant.settings: store: put assistant settings: disk I/O error')))
    expect(await within(moved).findByRole('alert')).toHaveProperty('textContent', expect.stringContaining('disk I/O error'))
  })

  it('asks once without the auto-approval suggestion beside it, and not from a failed status', async () => {
    vi.mocked(api.assistantStatus).mockResolvedValue(status({ approval_chosen: false, suggest_auto_approve: true }))
    const aside = await openPanel()
    acpOpen()
    expect(await within(aside).findByRole('group', { name: 'How should your assistant act?' })).toBeDefined()
    expect(within(aside).queryByRole('group', { name: 'Skip approval cards for the assistant?' })).toBeNull()
    assistantSocket().send({ status: status({ state: 'failed', error: 'assistant: read settings: database is locked', approval_chosen: false }) })
    await waitFor(() => expect(within(aside).queryByRole('group', { name: 'How should your assistant act?' })).toBeNull())
  })

  it('does not ask a member who already chose', async () => {
    vi.mocked(api.assistantStatus).mockResolvedValue(status({ approval_chosen: true }))
    const aside = await openPanel()
    acpOpen()
    await within(aside).findByRole('region', { name: 'Suggestions' })
    expect(within(aside).queryByRole('group', { name: 'How should your assistant act?' })).toBeNull()
  })
})

describe('with Use the Assistant off', () => {
  const off = () => status({ use_assistant: false })
  const assistantCommands = () => boardCommands({ cap: capability(useStore.getState().capabilities), self: { id: alice.id, role: 'collaborator' } })
    .filter((command) => command.id.startsWith('assistant'))

  it('shows no button, panel, shortcut, ask button or palette command, and starts nothing', async () => {
    useStore.setState({ assistantStatus: off(), assistantOpen: true })
    vi.mocked(api.assistantStatus).mockResolvedValue(off())
    render(<><AppShell /><AskAssistantButton ask={{ draft: 'Fix this' }}>Fix this</AskAssistantButton></>)
    await waitFor(() => expect(api.assistantStatus).toHaveBeenCalled())
    expect(screen.queryByRole('button', { name: 'Assistant' })).toBeNull()
    expect(screen.queryByRole('complementary', { name: 'Assistant' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Fix this' })).toBeNull()
    await userEvent.keyboard('{Control>}{Shift>} {/Shift}{/Control}')
    expect(screen.queryByRole('complementary', { name: 'Assistant' })).toBeNull()
    expect(assistantCommands()).toEqual([])
    expect(api.assistantStart).not.toHaveBeenCalled()
    expect(StubSocket.opened).toHaveLength(0)
  })

  it('follows a switch turned elsewhere when the window comes back, keeping the draft', async () => {
    useStore.setState({ assistantOpen: true })
    render(<AppShell />)
    const box = await within(await panel()).findByRole('textbox')
    await userEvent.type(box, 'Why is the build red?')
    vi.mocked(api.assistantStatus).mockResolvedValue(off())
    act(() => { window.dispatchEvent(new Event('focus')) })
    await waitFor(() => expect(screen.queryByRole('complementary', { name: 'Assistant' })).toBeNull())
    expect(screen.queryByRole('button', { name: 'Assistant' })).toBeNull()
    expect(useStore.getState().assistantDraft).toBe('Why is the build red?')
    vi.mocked(api.assistantStatus).mockResolvedValue(status())
    act(() => { document.dispatchEvent(new Event('visibilitychange')) })
    expect(await within(await screen.findByRole('complementary', { name: 'Assistant' })).findByDisplayValue('Why is the build red?')).toBeDefined()
  })

  it('hides every surface until the first status read says the switch is on', async () => {
    useStore.setState({ assistantStatus: null })
    let answer: (s: AssistantStatus) => void = () => {}
    vi.mocked(api.assistantStatus).mockImplementation(() => new Promise((resolve) => { answer = resolve }))
    render(<><AppShell /><AskAssistantButton ask={{ draft: 'Fix this' }}>Fix this</AskAssistantButton></>)
    await waitFor(() => expect(api.assistantStatus).toHaveBeenCalled())
    expect(screen.queryByRole('button', { name: 'Assistant' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Fix this' })).toBeNull()
    act(() => answer(status()))
    expect(await screen.findByRole('button', { name: 'Assistant' })).toBeDefined()
    expect(screen.getByRole('button', { name: 'Fix this' })).toBeDefined()
    expect(assistantCommands().map((command) => command.id)).toEqual(['assistant', 'assistant-page'])
    expect(api.assistantStart).not.toHaveBeenCalled()
  })
})

const heldLine = 'Held since you turned the Assistant off: your approval rules, grants and auto-approval ask on a card until you resume them.'

function hold(digest: string, ...wording: string[]): AssistantResume {
  return { held_since: '2026-12-15T09:30:00Z', digest, items: wording.map((w, i) => ({ kind: 'rule', id: `rule-${i}`, wording: w })) }
}

describe('the hold in the panel', () => {
  beforeEach(() => {
    vi.mocked(api.assistantStatus).mockResolvedValue(status({ auto_approve: true, resume: hold('d1', 'Always approve launches of claude in api', 'Auto-approval') }))
  })

  it('shows one line in place of auto-approval, with the list behind What resumes', async () => {
    const aside = await openPanel()
    acpOpen()
    expect(await within(aside).findByText(heldLine)).toBeDefined()
    expect(within(aside).queryByText(/^Acts without asking/)).toBeNull()
    const more = within(aside).getByRole('button', { name: 'What resumes (2)' })
    expect(more.getAttribute('aria-expanded')).toBe('false')
    const list = within(aside).getByText('Always approve launches of claude in api').closest('ul')!
    expect(list.hidden).toBe(true)
    await userEvent.click(more)
    expect(more.getAttribute('aria-expanded')).toBe('true')
    expect(list.hidden).toBe(false)
  })

  it('resumes the list it shows, and the line goes once the status no longer holds', async () => {
    vi.mocked(api.assistantResume).mockResolvedValue({ resumed: true })
    const aside = await openPanel()
    acpOpen()
    await within(aside).findByText(heldLine)
    vi.mocked(api.assistantStatus).mockResolvedValue(status({ auto_approve: true }))
    await userEvent.click(within(aside).getByRole('button', { name: 'Resume these' }))
    expect(api.assistantResume).toHaveBeenCalledWith('d1')
    await waitFor(() => expect(within(aside).queryByText(heldLine)).toBeNull())
    expect(within(aside).getByText(/^Acts without asking/)).toBeDefined()
  })

  it('replaces the list on a conflict, shows the server message and resumes the new list', async () => {
    const changed = hold('d2', 'Always approve launches of codex in web')
    vi.mocked(api.assistantResume).mockRejectedValueOnce(new ApiError(200, 'assistant.resume: what resumes changed since you looked; review the new list', -32003, changed as unknown as ApiErrorData))
    const aside = await openPanel()
    acpOpen()
    await within(aside).findByText(heldLine)
    await userEvent.click(within(aside).getByRole('button', { name: 'Resume these' }))
    expect((await within(aside).findByRole('alert')).textContent).toBe('assistant.resume: what resumes changed since you looked; review the new list')
    expect(within(aside).getByRole('button', { name: 'What resumes (1)' }).getAttribute('aria-expanded')).toBe('true')
    expect(within(aside).getByText('Always approve launches of codex in web').closest('ul')!.hidden).toBe(false)
    vi.mocked(api.assistantResume).mockResolvedValue({ resumed: true })
    await userEvent.click(within(aside).getByRole('button', { name: 'Resume these' }))
    expect(api.assistantResume).toHaveBeenCalledTimes(1)
    const now = Date.now()
    vi.spyOn(Date, 'now').mockReturnValue(now + 700)
    await userEvent.click(within(aside).getByRole('button', { name: 'Resume these' }))
    expect(api.assistantResume).toHaveBeenLastCalledWith('d2')
    vi.mocked(Date.now).mockRestore()
  })

  it('keeps a pending failure and an open list when a status update changes the list, and opens a list it replaced', async () => {
    let refuse: (err: Error) => void = () => {}
    vi.mocked(api.assistantResume).mockReturnValue(new Promise((_, reject) => { refuse = reject }))
    const aside = await openPanel()
    acpOpen()
    await within(aside).findByText(heldLine)
    await userEvent.click(within(aside).getByRole('button', { name: 'Resume these' }))
    assistantSocket().send({ status: status({ auto_approve: true, resume: hold('d3', 'Always approve launches of opencode in docs') }) })
    const more = await within(aside).findByRole('button', { name: 'What resumes (1)' })
    expect(more.getAttribute('aria-expanded')).toBe('true')
    await act(async () => refuse(new ApiError(200, 'assistant.resume: store unavailable', -32603)))
    expect((await within(aside).findByRole('alert')).textContent).toBe('assistant.resume: store unavailable')

    assistantSocket().send({ status: status({ auto_approve: true }) })
    await waitFor(() => expect(within(aside).queryByText(heldLine)).toBeNull())
    expect(within(aside).getByRole('alert').textContent).toBe('assistant.resume: store unavailable')
  })

  it('drops a conflict\'s list once the status moves off the list it replaced, even when it comes back', async () => {
    const changed = hold('d2', 'Always approve launches of codex in web')
    vi.mocked(api.assistantResume).mockRejectedValueOnce(new ApiError(200, 'assistant.resume: what resumes changed since you looked; review the new list', -32003, changed as unknown as ApiErrorData))
    const aside = await openPanel()
    acpOpen()
    await within(aside).findByText(heldLine)
    await userEvent.click(within(aside).getByRole('button', { name: 'Resume these' }))
    await within(aside).findByRole('button', { name: 'What resumes (1)' })
    assistantSocket().send({ status: status({ auto_approve: true, resume: hold('d3', 'Always approve launches of opencode in docs') }) })
    await within(aside).findByText('Always approve launches of opencode in docs')
    assistantSocket().send({ status: status({ auto_approve: true, resume: hold('d1', 'Always approve launches of claude in api', 'Auto-approval') }) })
    expect(await within(aside).findByRole('button', { name: 'What resumes (2)' })).toBeDefined()
    vi.mocked(api.assistantResume).mockResolvedValue({ resumed: true })
    vi.spyOn(Date, 'now').mockReturnValue(Date.now() + 700)
    await userEvent.click(within(aside).getByRole('button', { name: 'Resume these' }))
    expect(api.assistantResume).toHaveBeenLastCalledWith('d1')
    vi.mocked(Date.now).mockRestore()
  })

  it('names the CLI\'s command only in a paused grant\'s Pause suffix and in a Pause reason', async () => {
    const named = 'Always approve launches of claude in paused until cfd grant resume'
    vi.mocked(api.assistantStatus).mockResolvedValue(status({ resume: { held_since: '2026-12-15T09:30:00Z', digest: 'd1', items: [
      { kind: 'rule', id: 'r1', wording: named, paused: true, inactive: 'paused until cfd grant resume; you no longer reach its workspace' },
      { kind: 'grant', id: 'g1', wording: 'In api: observe only (grant v1) · paused until cfd grant resume', paused: true },
    ] } }))
    const aside = await openPanel()
    acpOpen()
    await within(aside).findByText(heldLine)
    expect(within(aside).getByText(named)).toBeDefined()
    const paragraph = (text: string) => (_: string, element: Element | null) => element?.tagName === 'P' && element.textContent === text
    const stopped = within(aside).getByText(paragraph('Still stopped: paused until you run cloudfield grant resume; you no longer reach its workspace'))
    expect(stopped.querySelector('code')?.textContent).toBe('cloudfield grant resume')
    const grant = within(aside).getByText('In api: observe only (grant v1)').closest('li')!
    const pause = within(grant).getByText(paragraph('paused until you run cloudfield grant resume'))
    expect(pause.className).toContain('text-muted')
    expect(pause.querySelector('code')?.textContent).toBe('cloudfield grant resume')
  })

  it('shows any other failure as the server sent it, and keeps the button', async () => {
    vi.mocked(api.assistantResume).mockRejectedValue(new ApiError(200, 'assistant.resume: the assistant is off', -32002))
    const aside = await openPanel()
    acpOpen()
    await within(aside).findByText(heldLine)
    await userEvent.click(within(aside).getByRole('button', { name: 'Resume these' }))
    expect((await within(aside).findByRole('alert')).textContent).toBe('assistant.resume: the assistant is off')
    expect(within(aside).getByRole('button', { name: 'Resume these' })).toHaveProperty('disabled', false)
  })

  it('shows no line without a hold', async () => {
    vi.mocked(api.assistantStatus).mockResolvedValue(status())
    const aside = await openPanel()
    acpOpen()
    await within(aside).findByRole('textbox')
    expect(within(aside).queryByText(heldLine)).toBeNull()
    expect(within(aside).queryByRole('button', { name: 'Resume these' })).toBeNull()
  })
})

describe('the status read', () => {
  it('applies only the latest read, whichever reply arrives last', async () => {
    const replies: [(s: AssistantStatus) => void, (e: Error) => void][] = []
    vi.mocked(api.assistantStatus).mockImplementation(() => new Promise((resolve, reject) => { replies.push([resolve, reject]) }))
    const older = refreshAssistant(useStore, api)
    const newer = refreshAssistant(useStore, api)
    replies[1]![0](status({ use_assistant: true, auto_approve: true }))
    await newer
    replies[0]![0](status({ use_assistant: false }))
    await older
    expect(useStore.getState().assistantStatus?.use_assistant).toBe(true)

    const failed = refreshAssistant(useStore, api)
    const latest = refreshAssistant(useStore, api)
    replies[3]![0](status({ auto_approve: false }))
    await latest
    replies[2]![1](new Error('assistant.status: unavailable'))
    await failed
    expect(useStore.getState().assistantStatusError).toBeNull()
    expect(useStore.getState().assistantStatus?.auto_approve).toBe(false)
  })
})

const unreadable = 'This conversation could not be read. Start a new conversation.'

describe('a conversation that cannot be read', () => {
  it('stops on the refusal, shows the server sentence and starts a new conversation at one tap', async () => {
    vi.mocked(api.assistantReset).mockResolvedValue(status())
    const aside = await openPanel()
    assistantSocket().open({ ok: false, code: -32603, error: unreadable, reason: 'conversation_unreadable' })
    const callout = (await within(aside).findByText(unreadable)).closest('[data-slot="callout"]') as HTMLElement
    expect(within(aside).queryByText('The conversation stream was refused')).toBeNull()
    const sockets = StubSocket.opened.length
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 20)) })
    expect(StubSocket.opened.length).toBe(sockets)

    await userEvent.click(within(callout).getByRole('button', { name: 'New conversation' }))
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(api.assistantReset).toHaveBeenCalledWith(true)
    await waitFor(() => expect(within(aside).queryByText(unreadable)).toBeNull())
    expect(StubSocket.opened.length).toBeGreaterThan(sockets)
  })

  it('shows a failed New conversation as it came and lets it be tried again', async () => {
    vi.mocked(api.assistantReset).mockRejectedValue(new Error('The previous conversation could not be read, and New conversation did not finish. Try again.'))
    const aside = await openPanel()
    assistantSocket().open({ ok: false, code: -32603, error: unreadable, reason: 'conversation_unreadable' })
    const callout = (await within(aside).findByText(unreadable)).closest('[data-slot="callout"]') as HTMLElement
    const start = within(callout).getByRole('button', { name: 'New conversation' })
    await userEvent.click(start)
    expect(await within(callout).findByText('The previous conversation could not be read, and New conversation did not finish. Try again.')).toBeDefined()
    expect(start).toHaveProperty('disabled', false)
  })

  it('reloads the conversation with no message when the server kept a readable one', async () => {
    vi.mocked(api.assistantReset).mockResolvedValue({ ...status(), kept: true })
    const aside = await openPanel()
    assistantSocket().open({ ok: false, code: -32603, error: unreadable, reason: 'conversation_unreadable' })
    const callout = (await within(aside).findByText(unreadable)).closest('[data-slot="callout"]') as HTMLElement
    const sockets = StubSocket.opened.length
    await userEvent.click(within(callout).getByRole('button', { name: 'New conversation' }))
    await waitFor(() => expect(within(aside).queryByText(unreadable)).toBeNull())
    expect(StubSocket.opened.length).toBeGreaterThan(sockets)
    expect(within(aside).queryByRole('alert')).toBeNull()
  })

  it('drops a New conversation reply that arrives after the signed-in member changed', async () => {
    let finish: (value: AssistantStatus) => void = () => {}
    vi.mocked(api.assistantReset).mockReturnValue(new Promise((resolve) => { finish = resolve }))
    const aside = await openPanel()
    assistantSocket().open({ ok: false, code: -32603, error: unreadable, reason: 'conversation_unreadable' })
    const callout = (await within(aside).findByText(unreadable)).closest('[data-slot="callout"]') as HTMLElement
    await userEvent.click(within(callout).getByRole('button', { name: 'New conversation' }))
    const generation = useStore.getState().assistantGeneration
    act(() => useStore.setState({ identityKey: 'someone else', assistantStatus: status({ auto_approve: true }) }))
    await act(async () => finish(status({ resume: hold('d9', 'Always approve launches of claude in api') })))
    expect(useStore.getState().assistantStatus?.resume).toBeUndefined()
    expect(useStore.getState().assistantGeneration).toBe(generation)
  })

  it('clears the sentence once the stream opens again, which opening the panel or coming back to the window does', async () => {
    const aside = await openPanel()
    assistantSocket().open({ ok: false, code: -32603, error: unreadable, reason: 'conversation_unreadable' })
    await within(aside).findByText(unreadable)
    const sockets = StubSocket.opened.length
    act(() => { window.dispatchEvent(new Event('focus')) })
    await waitFor(() => expect(StubSocket.opened.length).toBeGreaterThan(sockets))
    acpOpen()
    await waitFor(() => expect(within(aside).queryByText(unreadable)).toBeNull())
  })

  it('shows the sentence beside stored cards while the Assistant needs setup', async () => {
    vi.mocked(api.assistantStatus).mockResolvedValue(status({ state: 'setup', agent: undefined, confirmations: [stop],
      agents: [{ name: 'claude', display_name: 'Claude Code', ready: false, reason: 'Not signed in for the assistant' }] }))
    useStore.setState({ assistantStatus: await api.assistantStatus() })
    const aside = await openPanel()
    assistantSocket().open({ ok: false, code: -32603, error: unreadable, reason: 'conversation_unreadable' })
    const callout = (await within(aside).findByText(unreadable)).closest('[data-slot="callout"]') as HTMLElement
    expect(within(callout).getByRole('button', { name: 'New conversation' })).toBeDefined()
  })

  it('keeps the waiting cards the reply carries when the server kept the conversation during setup', async () => {
    const setup = status({ state: 'setup', agent: undefined, confirmations: [stop],
      agents: [{ name: 'claude', display_name: 'Claude Code', ready: false, reason: 'Not signed in for the assistant' }] })
    vi.mocked(api.assistantStatus).mockResolvedValue(setup)
    vi.mocked(api.assistantReset).mockResolvedValue({ ...setup, kept: true })
    useStore.setState({ assistantStatus: setup })
    const aside = await openPanel()
    assistantSocket().open({ ok: false, code: -32603, error: unreadable, reason: 'conversation_unreadable' })
    const callout = (await within(aside).findByText(unreadable)).closest('[data-slot="callout"]') as HTMLElement
    await userEvent.click(within(callout).getByRole('button', { name: 'New conversation' }))
    await waitFor(() => expect(within(aside).queryByText(unreadable)).toBeNull())
    expect(useStore.getState().assistantConfirmations.map((c) => c.id)).toEqual([stop.id])
    expect(within(aside).getByRole('group', { name: `Approve this action? ${stop.summary}` })).toBeDefined()
  })

  it('shows the same message when reading an item says the conversation cannot be read', async () => {
    vi.mocked(api.assistantItem).mockRejectedValue(new ApiError(200, unreadable, -32603, { reason: 'conversation_unreadable' }))
    await expect(loadWholeItem(useStore, api, 'assistant', 1)).rejects.toThrow()
    expect(useStore.getState().assistantUnreadable).toBe(unreadable)
  })
})
