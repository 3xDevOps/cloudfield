import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { AgentSetup } from '@/components/agents/agent-setup'
import { ModeComparison } from '@/components/agents/mode-comparison'
import { api, ApiError, type Api } from '@/lib/api'
import type { AgentInfo, AgentInstallOutput, AgentInstallResult, GatewayCapabilities } from '@/lib/types'
import { useStore } from '@/store'
import { useLaunchDefaults } from '@/store/launch-defaults'
import { agentInfo, fakeApi, serverInfo } from '@/test/fixtures'
import { StubSocket } from '@/test/stub-socket'

const oldServer = { agentInstallOutput: vi.fn(async () => { throw new ApiError(404, 'method not found: agent.install.output', -32601) }) }

const { terminalDock } = vi.hoisted(() => ({ terminalDock: vi.fn(() => null) }))
vi.mock('@/routes/environment/terminal-dock', () => ({ TerminalDock: terminalDock }))

const caps: GatewayCapabilities = { gateway: 'local', methods: ['*'], ws: ['events', 'attach'] }

const claude = agentInfo({ display_name: 'Claude Code', installed: false, enhanced: 'adapter', default_mode: 'tui' })
const codex = agentInfo({
  name: 'codex',
  display_name: 'Codex',
  installed: true,
  enhanced: 'adapter',
  enhanced_installed: true,
  default_mode: 'acp',
  install_script: 'npm install -g --prefix "$HOME/.local" @openai/codex',
})
const custom = agentInfo({ name: 'mycli', display_name: 'mycli', source: 'member', glyph: 'custom', enhanced: 'none', install_script: undefined })

beforeEach(() => {
  terminalDock.mockClear()
  useStore.setState(useStore.getInitialState(), true)
  useStore.setState({ capabilities: caps })
  useLaunchDefaults.setState({ result: null, error: null })
  // Saves go through the shared client, not the one a test passes.
  vi.spyOn(api, 'launchDefaultsGet').mockReset().mockResolvedValue({ revision: 0, defaults: {} })
  vi.spyOn(api, 'launchDefaultsSet').mockReset().mockImplementation(async ({ revision, defaults }) => ({ revision: revision + 1, defaults: defaults ?? {} }))
})

function setUp(agent: AgentInfo, client: Api = fakeApi()) {
  const onDone = vi.fn()
  render(<AgentSetup agent={agent} client={client} onDone={onDone} />)
  return { client, onDone }
}

describe('the Standard and Enhanced comparison', () => {
  it('draws both modes as one radio group with the copy and the per-agent lines', () => {
    render(<ModeComparison agent={claude} value="tui" onChange={vi.fn()} />)

    const group = screen.getByRole('radiogroup', { name: 'How sessions show Claude Code' })
    const standard = within(group).getByRole('radio', { name: 'Standard' })
    const enhanced = within(group).getByRole('radio', { name: 'Enhanced' })
    expect(standard.getAttribute('aria-checked')).toBe('true')
    expect(standard.getAttribute('aria-describedby')).toBeTruthy()
    expect(group.textContent).toContain("Your agent runs in its own terminal.")
    expect(group.textContent).toContain("Chat shows none of the agent's messages, tool calls or diffs. Built-in agents can act without asking. Custom commands use their own settings.")
    expect(group.textContent).toContain('Runs through an adapter, not the agent\'s own screen; some agent-specific commands and screens are missing; starts a few seconds slower.')
    expect(enhanced.getAttribute('aria-disabled')).toBeNull()

    const lines = screen.getByText('Support').closest('dl')!
    expect(lines.textContent).toContain('Claude Code: supported through an adapter published by Anthropic, Zed and JetBrains')
    expect(lines.textContent).toContain('Installed with the agent in the next step')
    expect(lines.textContent).toContain('Chosen when the session starts')
    expect(lines.textContent).toContain('If the adapter fails to start, the session tells you why and offers the terminal')
    expect(lines.textContent).toContain('Uses your Claude login through the Claude Agent SDK; the session shows which account pays')
  })

  it('shows the same moment in both mocks, with no permission prompt in either, hidden from assistive tech', () => {
    const { container } = render(<ModeComparison agent={claude} value="tui" onChange={vi.fn()} />)
    const [terminal, session] = container.querySelectorAll('[aria-hidden="true"].min-h-28')
    expect(terminal.textContent).toContain('Fix the flaky login test')
    expect(terminal.textContent).toContain('Run go test ./auth/...')
    expect(terminal.textContent).not.toContain('Approve')
    expect(session.textContent).toContain('Fix the flaky login test')
    expect(session.textContent).toContain('go test ./auth/...')
    expect(session.textContent).not.toContain('Approve')
  })

  it('says when a running agent can switch, and leaves billing to Claude', () => {
    render(<ModeComparison agent={{ ...codex, switchable: true }} value="acp" onChange={vi.fn()} />)
    const lines = screen.getByText('Support').closest('dl')!
    expect(lines.textContent).toContain('Switch a running agent from its header')
    expect(lines.textContent).toContain('If the adapter fails to start')
    expect(lines.textContent).toContain('Already installed')
    expect(lines.textContent).not.toContain('Billing')
  })

  it('says Enhanced, not an adapter, can fail to start for a native agent', () => {
    render(<ModeComparison agent={{ ...codex, name: 'opencode', display_name: 'OpenCode', enhanced: 'native' }} value="acp" onChange={vi.fn()} />)
    const lines = screen.getByText('Support').closest('dl')!
    expect(lines.textContent).toContain("OpenCode: supported by the agent's own CLI")
    expect(lines.textContent).toContain('If Enhanced fails to start, the session tells you why and offers the terminal')
    expect(lines.textContent).not.toContain('adapter')
  })

  it('distinguishes Cloudfield answers from the agent’s own bypass', () => {
    useStore.setState({ info: { ...serverInfo, features: ['permission-prompt-defaults'] } })
    render(<ModeComparison agent={codex} value="acp" onChange={vi.fn()} />)
    expect(screen.getByRole('radio', { name: 'Enhanced' }).textContent).toContain('The agent keeps its permission bypass. Ask me only affects tool requests sent to Cloudfield.')
  })

  it.each([
    ['claude', 'Runs with full permissions by default, like Standard; switch its mode in the session to be asked.'],
    ['codex', 'Runs with full permissions by default, like Standard; switch its mode in the session to be asked.'],
    ['omp', 'Runs with full permissions; its ACP mode has no asking option.'],
    ['pi', 'pi never asks for permission.'],
    ['opencode', "Runs with full permissions through its config; a workspace's own permission rules still apply."],
    ['copilot', 'Runs with full permissions through --allow-all, which a session cannot take back.'],
    ['gemini', 'Runs with full permissions by default, like Standard; switch its mode in the session to be asked.'],
    ['cursor', "Runs with full permissions through --force, unless your Cursor team's auto-run controls forbid it; switch to plan or ask in the session for read-only."],
  ])('says how %s handles permissions in Enhanced', (name, note) => {
    render(<ModeComparison agent={{ ...codex, name }} value="acp" onChange={vi.fn()} />)
    expect(screen.getByRole('radio', { name: 'Enhanced' }).textContent).toContain(note)
  })

  it('gives a custom agent with Enhanced a neutral permission note', () => {
    render(<ModeComparison agent={{ ...custom, enhanced: 'native' }} value="acp" onChange={vi.fn()} />)
    const enhanced = screen.getByRole('radio', { name: 'Enhanced' })
    expect(enhanced.textContent).toContain("Permissions follow the agent's enhanced command.")
    expect(enhanced.textContent).not.toContain('switch its mode')
  })

  it('disables Enhanced with the reason for an agent that has none', () => {
    render(<ModeComparison agent={custom} value="tui" onChange={vi.fn()} />)
    const enhanced = screen.getByRole('radio', { name: 'Enhanced' })
    expect((enhanced as HTMLButtonElement).disabled).toBe(true)
    expect(screen.getByText('mycli: not available. Add an enhanced command to the agent to use it.')).toBeDefined()
    expect(screen.queryByText('Support')).toBeNull()
  })
})

describe('an agent whose setup recommends Enhanced', () => {
  const fresh: AgentInfo = { ...claude, enhanced_installed: false, enhanced_default: true }
  const radios = () => screen.getAllByRole('radio')
  const checked = (name: string) => screen.getByRole('radio', { name }).getAttribute('aria-checked')
  const note = () => screen.queryByText('Standard leaves out parts of Cloudfield')

  it('starts Claude Code on Enhanced, first and tagged, before its adapter is installed', () => {
    setUp(fresh)
    expect(radios()[0]).toBe(screen.getByRole('radio', { name: 'Enhanced' }))
    expect(checked('Enhanced')).toBe('true')
    expect(within(radios()[0]).getByText('Recommended')).toBeDefined()
    expect(within(radios()[1]).queryByText('Recommended')).toBeNull()
    expect(screen.getByText("Enhanced is needed for full functionality. In Standard, the agent's conversation stays in its terminal.")).toBeDefined()
    expect(note()).toBeNull()
  })

  it('lists what Standard lacks while it is chosen, and Use Enhanced goes back', () => {
    setUp(fresh)
    fireEvent.click(screen.getByRole('radio', { name: 'Standard' }))
    expect(checked('Standard')).toBe('true')
    const callout = note()!.closest('[data-slot="callout"]') as HTMLElement
    expect(within(callout).getAllByRole('listitem').map((item) => item.textContent)).toEqual([
      'No agent messages, tool calls or diffs in Chat',
      'Permission prompts cannot be answered from Cloudfield',
      'No model, effort or session mode controls in a running session',
      'No cost in Insights or budgets',
    ])

    fireEvent.click(within(callout).getByRole('button', { name: 'Use Enhanced' }))
    expect(checked('Enhanced')).toBe('true')
    expect(note()).toBeNull()
    expect(document.activeElement).toBe(screen.getByRole('radio', { name: 'Enhanced' }))
  })

  it('starts on a remembered Standard, with the note', () => {
    useStore.getState().setLaunchDefault('claude', 'tui')
    setUp(fresh)
    expect(checked('Standard')).toBe('true')
    expect(note()).not.toBeNull()
  })

  describe('what Done saves', () => {
    const installed: AgentInfo = { ...fresh, installed: true, enhanced_installed: true, login_found: true }
    const client = (launchDefaultsGet: Api['launchDefaultsGet']) => fakeApi({ launchDefaultsGet: vi.fn(launchDefaultsGet), agentList: vi.fn(async () => [installed]) })
    const finish = async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Check' }))
      fireEvent.click(await screen.findByRole('button', { name: 'Done' }))
      await act(() => new Promise<void>((resolve) => setTimeout(resolve, 0)))
    }

    it.each(['tui', 'headless'] as const)('keeps a %s saved on the server that this browser does not know', async (mode) => {
      const { onDone } = setUp(installed, client(async () => ({ revision: 2, defaults: { agents: { claude: { mode } } } })))
      await waitFor(() => expect(checked('Standard')).toBe('true'))
      await finish()
      expect(onDone).toHaveBeenCalledTimes(1)
      expect(api.launchDefaultsSet).toHaveBeenCalledExactlyOnceWith({ defaults: { agent: 'claude', agents: { claude: { mode } } }, revision: 2 })
      expect(useStore.getState().launchDefaults.claude.mode).toBe(mode)
    })

    it('saves the suggested mode when none is remembered', async () => {
      setUp(installed, client(async () => ({ revision: 2, defaults: {} })))
      await waitFor(() => expect(useLaunchDefaults.getState().result).not.toBeNull())
      await finish()
      expect(api.launchDefaultsSet).toHaveBeenCalledExactlyOnceWith({ defaults: { agent: 'claude', agents: { claude: { mode: 'acp' } } }, revision: 2 })
    })

    it('saves no unpicked mode when the saved choices cannot be read again', async () => {
      useLaunchDefaults.setState({ result: { revision: 1, defaults: {} }, error: null })
      const { onDone } = setUp(installed, client(async () => { throw new Error('launch.defaults.get: connection refused') }))
      await waitFor(() => expect(useLaunchDefaults.getState().error).not.toBeNull())
      await finish()
      expect(onDone).toHaveBeenCalledTimes(1)
      expect(api.launchDefaultsSet).not.toHaveBeenCalled()
      expect(useStore.getState().launchDefaults.claude).toBeUndefined()
    })

    it('saves no unpicked mode while the saved choices are still being read', async () => {
      const { onDone } = setUp(installed, client(() => new Promise<never>(() => {})))
      await finish()
      expect(onDone).toHaveBeenCalledTimes(1)
      expect(api.launchDefaultsSet).not.toHaveBeenCalled()
      expect(useStore.getState().launchDefaults.claude).toBeUndefined()
    })

    it('saves a picked mode even when the saved choices cannot be read', async () => {
      setUp(installed, client(async () => { throw new Error('launch.defaults.get: connection refused') }))
      fireEvent.click(screen.getByRole('radio', { name: 'Standard' }))
      await finish()
      expect(api.launchDefaultsSet).toHaveBeenCalledExactlyOnceWith({ defaults: { agent: 'claude', agents: { claude: { mode: 'tui' } } }, revision: 0 })
    })
  })

  it('leaves cost out of the note for Codex, which reports none in Enhanced either', () => {
    render(<ModeComparison agent={{ ...codex, enhanced_default: true }} value="tui" onChange={vi.fn()} />)
    expect(note()).not.toBeNull()
    expect(screen.queryByText(/Insights/)).toBeNull()
  })

  it('keeps Standard first, with no tag, line or note, for an agent it does not recommend Enhanced for', () => {
    setUp({ ...fresh, name: 'pi', display_name: 'pi', enhanced_default: false })
    expect(radios()[0]).toBe(screen.getByRole('radio', { name: 'Standard' }))
    expect(checked('Standard')).toBe('true')
    expect(screen.queryByText('Recommended')).toBeNull()
    expect(screen.queryByText(/full functionality/)).toBeNull()
    expect(note()).toBeNull()
  })
})

describe('agent setup', () => {
  it('starts on the agent default mode', () => {
    setUp(codex)
    expect(screen.getByRole('radio', { name: 'Enhanced' }).getAttribute('aria-checked')).toBe('true')
  })

  it('starts on Enhanced for an agent that prefers it before its adapter is installed', () => {
    setUp({ ...codex, installed: false, enhanced_installed: false, default_mode: 'tui', enhanced_default: true })
    expect(screen.getByRole('radio', { name: 'Enhanced' }).getAttribute('aria-checked')).toBe('true')
  })

  it('starts on the mode the member chose over the one the agent prefers', () => {
    useStore.getState().setLaunchDefault('codex', 'tui')
    setUp({ ...codex, enhanced_default: true })
    expect(screen.getByRole('radio', { name: 'Standard' }).getAttribute('aria-checked')).toBe('true')
  })

  it('installs the adapter with the agent when Enhanced is chosen, then checks agent.list', async () => {
    const client = fakeApi({
      ...oldServer,
      agentInstall: vi.fn(async () => ({ log_tail: 'added 1 package\n', installed: true, enhanced_installed: true })),
      agentList: vi.fn(async () => [{ ...claude, installed: true, enhanced_installed: true, login_found: true }]),
    })
    const { onDone } = setUp(claude, client)

    fireEvent.click(screen.getByRole('radio', { name: 'Enhanced' }))
    fireEvent.click(screen.getByRole('button', { name: 'Install Claude Code' }))

    const status = within(await screen.findByRole('list', { name: 'Claude Code status' }))
    expect(client.agentInstall).toHaveBeenCalledWith('claude', true)
    expect(status.getByText('Installed')).toBeDefined()
    expect(status.getByText('Enhanced installed')).toBeDefined()
    expect(status.getByText('Login found')).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Install output' }))
    expect(screen.getByText('added 1 package')).toBeDefined()

    fireEvent.click(screen.getByRole('button', { name: 'Done' }))
    expect(onDone).toHaveBeenCalledTimes(1)
    expect(useStore.getState().launchDefaults.claude.mode).toBe('acp')
  })

  it('installs the agent alone for Standard', async () => {
    const { client } = setUp(claude)
    fireEvent.click(screen.getByRole('button', { name: 'Install Claude Code' }))
    await screen.findByRole('list', { name: 'Claude Code status' })
    expect(client.agentInstall).toHaveBeenCalledWith('claude', false)
  })

  it('shows a failed install with its error and output, and checks nothing', async () => {
    const client = fakeApi({
      ...oldServer,
      agentInstall: vi.fn(async () => ({
        log_tail: 'sh: curl: not found\n',
        installed: false,
        enhanced_installed: false,
        error: 'the install command exited 127',
      })),
    })
    setUp(claude, client)
    fireEvent.click(screen.getByRole('button', { name: 'Install Claude Code' }))

    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain('Install failed')
    expect(alert.textContent).toContain('the install command exited 127')
    expect(screen.getByText('sh: curl: not found')).toBeDefined()
    expect(client.agentList).not.toHaveBeenCalled()
    expect(screen.getByRole('button', { name: 'Install Claude Code' })).toBeDefined()
  })

  it('shows an install call that fails outright next to the install button', async () => {
    const client = fakeApi({ agentInstall: vi.fn(async () => { throw new Error('agent.install: environment is stopping') }) })
    setUp(claude, client)
    fireEvent.click(screen.getByRole('button', { name: 'Install Claude Code' }))

    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain('Install failed')
    expect(alert.textContent).toContain('agent.install: environment is stopping')
    expect(screen.getByRole('region', { name: 'Install and log in' }).contains(alert)).toBe(true)
  })

  it('says No login found and keeps the check open, never claiming a sign-in', async () => {
    const client = fakeApi({
      agentList: vi.fn(async () => [{ ...claude, installed: true, login_found: false }]),
    })
    setUp(claude, client)
    fireEvent.click(screen.getByRole('button', { name: 'Install Claude Code' }))

    expect(await screen.findByText('No login found')).toBeDefined()
    expect(screen.queryByText(/signed in/i)).toBeNull()
    expect(screen.queryByRole('button', { name: 'Done' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Check again' })).toBeDefined()
  })

  it('shows both Codex methods before starting any terminal and gates CLI key fallback on the server', () => {
    useStore.setState({ capabilities: { ...caps, methods: ['agent.install', 'agent.list'] } })
    setUp({ ...codex, api_key_login: true, login_found: true })
    expect(screen.getByText('cloudfield agent login codex --with-api-key --replace')).toBeDefined()
    expect(screen.getByText('cloudfield agent login codex')).toBeDefined()
    expect(terminalDock).not.toHaveBeenCalled()
  })

  it.each([
    new ApiError(400, 'agent.login.check: agent must be claude: only Claude Code keeps added logins', -32602),
    new ApiError(404, 'agent.login.check: method not found', -32601),
  ])('requires a server update when setup cannot check an existing Codex login (%s)', async (refusal) => {
    useStore.setState({ capabilities: { ...caps, ws: ['terminal'] }, info: serverInfo })
    const installed = { ...codex, login_found: true, login_command: 'codex login --device-auth' }
    const client = fakeApi({
      agentList: vi.fn(async () => [installed]),
      agentLoginCheck: vi.fn(async () => { throw refusal }),
    })
    setUp(installed, client)
    fireEvent.click(screen.getByRole('button', { name: 'ChatGPT device code' }))
    const dialog = within(await screen.findByRole('dialog'))
    const warning = await dialog.findByRole('alert')
    expect(client.agentLoginCheck).toHaveBeenCalledExactlyOnceWith('codex')
    expect(warning.textContent).toMatch(/update the Cloudfield server.*replacing your Codex login/i)
    expect(dialog.queryByRole('button', { name: 'Retry' })).toBeNull()
    expect(dialog.queryByRole('button', { name: 'Start device sign-in' })).toBeNull()
    expect(client.terminalSocket).not.toHaveBeenCalled()
    expect(client.agentLoginApiKey).not.toHaveBeenCalled()
  })

  it('starts first-time device sign-in on an old server and suggests updating for keys', async () => {
    StubSocket.install()
    useStore.setState({ capabilities: { ...caps, ws: ['terminal'] }, info: serverInfo })
    const installed = { ...codex, login_found: false, login_command: 'codex login --device-auth' }
    const client = fakeApi({ agentList: vi.fn(async () => [installed]) })
    setUp(installed, client)
    expect(screen.getByText(/For OpenAI API key sign-in/)).toBeDefined()
    expect(document.body.textContent).not.toContain('--with-api-key')
    expect(terminalDock).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'ChatGPT device code' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Start device sign-in' }))
    await waitFor(() => expect(StubSocket.opened).toHaveLength(1))
    expect(client.agentLoginCheck).not.toHaveBeenCalled()
  })

  it('offers Claude subscription, Console and the separate workspace key', () => {
    setUp({ ...claude, installed: true, login_command: 'claude auth login', console_login_command: 'claude auth login --console' })
    expect(screen.getByRole('radio', { name: 'Claude subscription' })).toBeDefined()
    fireEvent.click(screen.getByRole('radio', { name: 'Anthropic Console' }))
    expect(screen.getByText(/cloudfield terminal/).textContent).toContain('claude auth login --console')
    expect(screen.getByText(/ANTHROPIC_API_KEY/).textContent).toContain('workspace secret')
  })

  it.each([
    ['pi', '/login', 'OPENAI_API_KEY'],
    ['omp', '/login', 'ANTHROPIC_API_KEY'],
    ['opencode', 'opencode auth login', 'OPENAI_API_KEY'],
    ['copilot', 'Copilot Requests', 'COPILOT_GITHUB_TOKEN'],
    ['cursor', 'agent login', 'CURSOR_API_KEY'],
    ['gemini', 'Code Assist Standard or Enterprise', 'paid Gemini key'],
    ['antigravity', 'Google OAuth', '"modelProvider":"gemini"'],
  ])('names the native route and environment alternative for %s', (name, native, alternative) => {
    setUp(agentInfo({ name }))
    const step = screen.getByRole('region', { name: 'Install and log in' })
    expect(step.textContent).toContain(native)
    expect(step.textContent).toContain(alternative)
    expect(step.textContent).toContain('workspace secret')
    expect(step.querySelector('input[type=password]')).toBeNull()
  })

  it('names the login command for the agent once it is installed', () => {
    setUp({ ...claude, installed: true })
    expect(screen.getByText(/Start Claude Code, then type \/login/)).toBeDefined()
    expect(screen.getByText(/cloudfield terminal/).textContent).toBe('cloudfield terminal\nclaude')
  })

  it('types the Antigravity login command with its agy executable', () => {
    setUp(agentInfo({ name: 'antigravity', display_name: 'Antigravity CLI', executable: 'agy', enhanced: 'none' }))
    expect(screen.getByText(/cloudfield terminal/).textContent).toBe('cloudfield terminal\nagy')
  })

  it('types the Cursor login command with its agent executable', () => {
    setUp(agentInfo({ name: 'cursor', display_name: 'Cursor CLI', executable: 'agent', enhanced: 'native' }))
    expect(screen.getByText(/cloudfield terminal/).textContent).toBe('cloudfield terminal\nNO_OPEN_BROWSER=1 agent login')
  })

  it('types the install command on a gateway without agent.install', () => {
    useStore.setState({ capabilities: { gateway: 'local', methods: ['agent.list', 'agent.register'], ws: ['events', 'attach'] } })
    setUp(claude)
    expect(screen.queryByRole('button', { name: 'Install Claude Code' })).toBeNull()
    expect(screen.getByText(/cloudfield terminal/).textContent).toContain('curl -fsSL https://claude.ai/install.sh | bash')
  })
})


describe('an install on a server that reports its output', () => {
  const output = (over: Partial<AgentInstallOutput>): AgentInstallOutput => ({
    name: 'claude', command: 'curl -fsSL https://claude.ai/install.sh | bash', phase: 'installing', running: true,
    started_at: '2026-01-01T00:00:00Z', elapsed_ms: 65_000, start: 0, output: '', offset: 0, ...over,
  })
  const installed = { ...claude, installed: true, login_found: true }

  it('shows the output as it prints, then folds it to a line', async () => {
    let answer: (result: AgentInstallResult) => void = () => {}
    const client = fakeApi({
      agentInstall: vi.fn(() => new Promise<AgentInstallResult>((resolve) => { answer = resolve })),
      agentList: vi.fn(async () => [installed]),
    })
    setUp(claude, client)
    await waitFor(() => expect(client.agentInstallOutput).toHaveBeenCalledOnce())
    // The server still answers with the install before this one.
    vi.mocked(client.agentInstallOutput).mockResolvedValueOnce(output({ running: false, started_at: '2025-12-31T00:00:00Z', error: 'the install command exited 9' }))
      .mockResolvedValue(output({ output: '10%\r\x1b[K50%', offset: 9, received: 5 * 1024 * 1024 }))
    fireEvent.click(screen.getByRole('button', { name: 'Install Claude Code' }))
    expect(screen.getByRole('status').textContent).toBe('Starting your Environment')

    const log = await screen.findByRole('group', { name: 'Install output' }, { timeout: 3000 })
    await waitFor(() => expect(log.textContent).toBe('$ curl -fsSL https://claude.ai/install.sh | bash50%'))
    expect(screen.queryByText('the install command exited 9')).toBeNull()
    expect(screen.getByRole('status').textContent).toBe('Installing Claude Code')
    expect(screen.getByText(/5.0 MB received/).textContent).toMatch(/1m 0\ds$/)
    expect(screen.queryByText('Install failed')).toBeNull()

    vi.mocked(client.agentInstallOutput).mockResolvedValue(output({ running: false, start: 9, output: '\r\x1b[KDone\r\n', offset: 18, elapsed_ms: 70_000 }))
    await act(async () => answer({ log_tail: 'Done', installed: true, enhanced_installed: false }))
    fireEvent.click(await screen.findByRole('button', { name: 'Installed in 1m 10s' }))
    expect(screen.getByRole('group', { name: 'Install output' }).textContent).toContain('bashDone')
    expect(client.agentInstall).toHaveBeenCalledOnce()
  })

  it('picks up an install that was running before it opened, and checks the agent when it ends', async () => {
    const client = fakeApi({ agentList: vi.fn(async () => [installed]), agentInstallOutput: vi.fn(async () => output({ output: 'half', offset: 4 })) })
    setUp(claude, client)
    expect((await screen.findByRole('group', { name: 'Install output' })).textContent).toContain('half')
    expect(screen.getByRole('button', { name: 'Install Claude Code' }).getAttribute('aria-disabled')).toBe('true')
    vi.mocked(client.agentInstallOutput).mockResolvedValue(output({ running: false, start: 4, offset: 4 }))
    expect(await screen.findByRole('button', { name: /^Installed in/ }, { timeout: 3000 })).toBeDefined()
    await waitFor(() => expect(client.agentList).toHaveBeenCalledOnce())
    expect(client.agentInstall).not.toHaveBeenCalled()
  })

  it('stays open at a failure, and Try again installs again', async () => {
    const failed = output({ running: false, error: 'the install command exited 1', output: 'npm error code E404', offset: 19 })
    const client = fakeApi({ agentInstallOutput: vi.fn(async (offset) => ({ ...failed, start: offset, output: failed.output.slice(offset) })) })
    setUp(claude, client)
    expect((await screen.findByRole('alert')).textContent).toContain('the install command exited 1')
    expect(screen.getByRole('group', { name: 'Install output' }).textContent).toContain('npm error code E404')
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(client.agentInstall).toHaveBeenCalledExactlyOnceWith('claude', false)
  })

  const lost = () => Promise.reject(new ApiError(502, 'server unreachable: link down', -32004))

  it('keeps following an install whose request and reads were lost, to its end', async () => {
    const client = fakeApi({ agentInstall: vi.fn(lost), agentList: vi.fn(async () => [installed]) })
    setUp(claude, client)
    await waitFor(() => expect(client.agentInstallOutput).toHaveBeenCalledOnce())
    vi.mocked(client.agentInstallOutput).mockImplementation(lost)
    fireEvent.click(screen.getByRole('button', { name: 'Install Claude Code' }))
    await waitFor(() => expect(vi.mocked(client.agentInstallOutput).mock.calls.length).toBeGreaterThan(2), { timeout: 4000 })
    expect(screen.queryByRole('alert')).toBeNull()
    vi.mocked(client.agentInstallOutput).mockResolvedValue(output({}))
    await waitFor(() => expect(screen.getByRole('status').textContent).toBe('Installing Claude Code'), { timeout: 3000 })
    vi.mocked(client.agentInstallOutput).mockResolvedValue(output({ running: false }))
    expect(await screen.findByRole('button', { name: /^Installed in/ }, { timeout: 3000 })).toBeDefined()
    await waitFor(() => expect(client.agentList).toHaveBeenCalled())
    expect(screen.queryByText('Install failed')).toBeNull()
  })

  it('takes an install that ended while its request was lost for installed', async () => {
    const client = fakeApi({ agentInstall: vi.fn(lost), agentList: vi.fn(async () => [installed]) })
    setUp(claude, client)
    await waitFor(() => expect(client.agentInstallOutput).toHaveBeenCalledOnce())
    vi.mocked(client.agentInstallOutput).mockResolvedValue(output({ running: false }))
    fireEvent.click(screen.getByRole('button', { name: 'Install Claude Code' }))
    expect(await screen.findByRole('button', { name: /^Installed in/ })).toBeDefined()
    expect(await screen.findByText('Login found')).toBeDefined()
    expect(screen.queryByText('Install failed')).toBeNull()
  })

  it.each([
    { before: 'installed', error: undefined },
    { before: 'failed', error: 'the install command exited 9' },
  ])('shows only the error of a request that never arrived when the install before it $before', async ({ error }) => {
    const client = fakeApi({ agentInstall: vi.fn(lost), agentList: vi.fn(async () => [installed]), agentInstallOutput: vi.fn(async () => output({ running: false, error })) })
    setUp(installed, client)
    await waitFor(() => expect(client.agentInstallOutput).toHaveBeenCalledOnce())
    fireEvent.click(screen.getByRole('button', { name: 'Install again' }))
    expect((await screen.findByRole('alert')).textContent).toContain('server unreachable: link down')
    expect(screen.queryByRole('button', { name: /^Installed in/ })).toBeNull()
    expect(document.body.textContent).not.toContain('exited 9')
  })

  it('reads on when the last read of a finished install fails', async () => {
    let answer: (result: AgentInstallResult) => void = () => {}
    const client = fakeApi({
      agentInstall: vi.fn(() => new Promise<AgentInstallResult>((resolve) => { answer = resolve })),
      agentList: vi.fn(async () => [installed]),
      agentInstallOutput: vi.fn(async () => output({})),
    })
    vi.mocked(client.agentInstallOutput).mockResolvedValueOnce({ running: false, start: 0, output: '', offset: 0 })
    setUp(claude, client)
    await waitFor(() => expect(client.agentInstallOutput).toHaveBeenCalledOnce())
    fireEvent.click(screen.getByRole('button', { name: 'Install Claude Code' }))
    await waitFor(() => expect(screen.getByRole('status').textContent).toBe('Installing Claude Code'))
    vi.mocked(client.agentInstallOutput).mockRejectedValueOnce(new Error('link down')).mockResolvedValue(output({ running: false }))
    await act(async () => answer({ log_tail: '', installed: true, enhanced_installed: false }))
    expect(await screen.findByRole('button', { name: /^Installed in/ }, { timeout: 3000 })).toBeDefined()
  })

  it('checks the agent when its install ended before setup opened', async () => {
    const client = fakeApi({ agentList: vi.fn(async () => [installed]), agentInstallOutput: vi.fn(async () => output({ running: false })) })
    setUp(claude, client)
    expect(await screen.findByRole('button', { name: 'Install again' })).toBeDefined()
    expect(client.agentList).toHaveBeenCalledOnce()
  })

  it("shows another agent's install and waits for it", async () => {
    const client = fakeApi({ agentInstallOutput: vi.fn(async () => output({ name: 'codex' })) })
    useStore.setState({ agentList: { identity: null, agents: [codex] } } as never)
    setUp(claude, client)
    await waitFor(() => expect(screen.getByRole('status').textContent).toBe('Installing Codex'))
    fireEvent.click(screen.getByRole('button', { name: 'Install Claude Code' }))
    expect(client.agentInstall).not.toHaveBeenCalled()
  })
})

describe('guided Claude Code sign-in in setup', () => {
  const installed = { ...claude, installed: true, login_found: false, login_command: 'claude auth login', console_login_command: 'claude auth login --console' }

  beforeEach(() => useStore.setState({ capabilities: { ...caps, ws: ['terminal'] }, info: serverInfo, hydrated: true }))

  it('offers the sign-in dialog first and keeps the terminal steps behind Use the terminal instead', async () => {
    setUp(installed, fakeApi({ agentList: vi.fn(async () => [installed]) }))
    expect(screen.queryByRole('button', { name: 'Copy login command' })).toBeNull()
    expect(terminalDock).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Use the terminal instead' }))
    expect(screen.getByRole('radio', { name: 'Anthropic Console' })).toBeDefined()
    expect(screen.getByRole('button', { name: 'Copy login command' })).toBeDefined()
    expect(terminalDock).toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: 'Sign in to Claude Code' }))
    const dialog = within(await screen.findByRole('dialog'))
    expect(await dialog.findByRole('button', { name: 'Start sign-in' })).toBeDefined()
  })

  it.each([
    { read: 'ready', login_found: true },
    { read: 'not ready', login_found: false },
  ])('finishes setup when the dialog closes and the server reads it $read', async ({ login_found }) => {
    const client = fakeApi({ agentList: vi.fn(async () => [installed]) })
    const { onDone } = setUp(installed, client)
    fireEvent.click(screen.getByRole('button', { name: 'Sign in to Claude Code' }))
    const dialog = within(await screen.findByRole('dialog'))
    vi.mocked(client.agentList).mockResolvedValue([{ ...installed, login_found }])
    fireEvent.click(await dialog.findByRole('button', { name: 'Cancel' }))
    if (login_found) {
      await waitFor(() => expect(onDone).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ login_found: true })))
      return
    }
    expect(await screen.findByText('No login found')).toBeDefined()
    expect(onDone).not.toHaveBeenCalled()
    expect(screen.getByRole('button', { name: 'Check again' })).toBeDefined()
    expect(screen.getByRole('button', { name: 'Use the terminal instead' })).toBeDefined()
  })

  it('signs a signed-in default login in again only after the server checks it', async () => {
    const client = fakeApi({ agentList: vi.fn(async () => [{ ...installed, login_found: true }]) })
    setUp({ ...installed, login_found: true }, client)
    fireEvent.click(screen.getByRole('button', { name: 'Sign in to Claude Code' }))
    await waitFor(() => expect(client.agentLoginCheck).toHaveBeenCalledExactlyOnceWith('claude'))
  })

  it('signs in right after installing in setup, while the store still lists the agent as not installed', async () => {
    const fresh = { ...installed, installed: false }
    useStore.setState({ agentList: { identity: useStore.getState().identityKey, agents: [fresh] } })
    const client = fakeApi({ agentList: vi.fn(async () => [installed]) })
    const { onDone } = setUp(fresh, client)
    fireEvent.click(screen.getByRole('button', { name: 'Install Claude Code' }))
    const signIn = await screen.findByRole('button', { name: 'Sign in to Claude Code' })
    await waitFor(() => expect(vi.mocked(Element.prototype.scrollIntoView).mock.contexts).toContain(signIn))
    fireEvent.click(signIn)
    const dialog = within(await screen.findByRole('dialog'))
    expect(await dialog.findByRole('button', { name: 'Start sign-in' })).toBeDefined()
    expect(dialog.queryByText(/is not installed/)).toBeNull()

    vi.mocked(client.agentList).mockResolvedValue([{ ...installed, login_found: true }])
    fireEvent.click(dialog.getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(onDone).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ login_found: true })))
  })

  it('stays in setup when a signed-in agent opens the dialog and cancels', async () => {
    const signedIn = { ...installed, login_found: true }
    const client = fakeApi({ agentList: vi.fn(async () => [signedIn]) })
    const { onDone } = setUp(signedIn, client)
    fireEvent.click(screen.getByRole('button', { name: 'Sign in to Claude Code' }))
    fireEvent.click(await within(await screen.findByRole('dialog')).findByRole('button', { name: 'Cancel' }))
    expect(await screen.findByRole('button', { name: 'Done' })).toBeDefined()
    expect(onDone).not.toHaveBeenCalled()
  })

  it('keeps Sign in secondary while the Enhanced adapter still needs installing', () => {
    setUp({ ...installed, enhanced_default: true, enhanced_installed: false })
    expect(screen.getByRole('button', { name: 'Install Claude Code' }).className).toContain('bg-action')
    expect(screen.getByRole('button', { name: 'Sign in to Claude Code' }).className).not.toContain('bg-action')
  })

  it('keeps the terminal steps for Claude Code on a gateway without a terminal', () => {
    useStore.setState({ capabilities: caps })
    setUp(installed)
    expect(screen.queryByRole('button', { name: 'Sign in to Claude Code' })).toBeNull()
    expect(screen.getByText(/cloudfield terminal/).textContent).toContain('claude auth login')
  })
})

describe('copying setup commands', () => {
  const opencode = agentInfo({ name: 'opencode', display_name: 'OpenCode' })
  afterEach(() => vi.unstubAllGlobals())

  it.each([
    ['login', opencode, 'Copy login command', 'opencode auth login', ['*']],
    ['install', { ...codex, installed: false, enhanced_installed: false }, 'Copy install command', codex.install_script!, []],
  ] as const)('copies the exact %s command without submitting terminal input', async (_kind, agent, label, command, methods) => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    vi.stubGlobal('navigator', { clipboard: { writeText } })
    useStore.setState({ capabilities: { ...caps, methods: [...methods], ws: ['terminal'] } })
    setUp(agent)
    expect(writeText).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: label }))

    await waitFor(() => expect(writeText).toHaveBeenCalledWith(command))
    expect(terminalDock).toHaveBeenCalled()
    for (const [props] of terminalDock.mock.calls as unknown as [{ initialLine?: string; runCommand?: unknown }][]) {
      expect(props.initialLine).toBeUndefined()
      expect(props.runCommand).toBeUndefined()
    }
  })

  it('selects the displayed login command when clipboard access fails', async () => {
    vi.stubGlobal('navigator', { clipboard: { writeText: vi.fn().mockRejectedValue(new Error('Clipboard denied')) } })
    useStore.setState({ capabilities: { ...caps, ws: ['terminal'] } })
    setUp(opencode)

    fireEvent.click(screen.getByRole('button', { name: 'Copy login command' }))

    await waitFor(() => expect(window.getSelection()?.toString()).toBe('opencode auth login'))
  })
})

describe('setup on a server that signs default logins in outside the dashboard', () => {
  const sentence = (agent: string) => `Run this command in your terminal to sign in.cloudfield agent login ${agent}`

  beforeEach(() => useStore.setState({ capabilities: { ...caps, ws: ['terminal'] }, info: serverInfo, hydrated: true }))

  it('gives the CLI command for Claude Code in place of the dialog and the terminal steps', () => {
    setUp({ ...claude, installed: true, login_found: false, login_command: 'claude auth login', console_login_command: 'claude auth login --console', sign_in_sandbox: true })
    expect(screen.getByRole('region', { name: 'Install and log in' }).textContent).toContain(sentence('claude'))
    for (const name of ['Sign in to Claude Code', 'Use the terminal instead', 'Copy login command']) {
      expect(screen.queryByRole('button', { name })).toBeNull()
    }
    expect(screen.queryByRole('radio', { name: 'Anthropic Console' })).toBeNull()
    expect(terminalDock).not.toHaveBeenCalled()
  })

  it('gives the CLI command for Codex in place of both sign-in methods', () => {
    const { client } = setUp({ ...codex, login_command: 'codex login --device-auth', login_found: false, api_key_login: true, sign_in_sandbox: true })
    const step = screen.getByRole('region', { name: 'Codex sign-in' })
    expect(step.textContent).toContain(sentence('codex'))
    expect(step.textContent).not.toContain('--with-api-key')
    for (const name of ['ChatGPT device code', 'OpenAI API key']) {
      expect(screen.queryByRole('button', { name })).toBeNull()
    }
    expect(client.terminalSocket).not.toHaveBeenCalled()
    expect(client.agentLoginApiKey).not.toHaveBeenCalled()
  })

  it("shows the server's reason for an agent it signs in nowhere, and no command to paste", () => {
    setUp(agentInfo({ name: 'opencode', display_name: 'OpenCode', login_found: false, login_command: 'opencode auth login', sign_in_refused: 'test: this server signs opencode in nowhere' }))
    expect(screen.getByRole('alert').textContent).toContain('test: this server signs opencode in nowhere')
    expect(screen.queryByRole('button', { name: 'Copy login command' })).toBeNull()
    expect(terminalDock).not.toHaveBeenCalled()
  })
})
