import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { toast } from 'sonner'
import { vi } from 'vitest'
import type * as apiModule from '@/lib/api'
import { api } from '@/lib/api'
import { settingsPrompt } from '@/lib/agent-guides'
import { clockTime } from '@/lib/format'
import { configPrompt } from '@/lib/config-prompt'
import { lookupRoute } from '@/routes/registry'
import '@/routes/agents'
import { agentLabels } from './labels'
import { useStore } from '@/store'
import { useLaunchDefaults } from '@/store/launch-defaults'
import { useSignInDialog } from '@/store/sign-in-dialog'
import type { AgentLogin } from '@/lib/types'
import { agentInfo, serverInfo, updateStatus } from '@/test/fixtures'
import { openSelect, pickOption } from '@/test/select'
import { StubSocket } from '@/test/stub-socket'

// vi.mock factories are hoisted above static imports, so the fixture module
// must be loaded inside the factory (same as terminal.test.tsx).
vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi(), API_BASE: '/api/v1', ApiError: Error }
})

const listed = (logins: AgentLogin[]) => ({ agent: 'claude', logins })

function mount() {
  const View = lookupRoute('agents')
  if (!View) throw new Error('agents route not registered')
  return render(<View params={{}} />)
}

async function flush() {
  await act(async () => {})
}

beforeEach(() => {
  useStore.setState(useStore.getInitialState(), true)
  vi.mocked(api.agentList).mockResolvedValue([
    agentInfo({ display_name: 'Claude Code', glyph: 'claude', login_found: true, enhanced: 'adapter' }),
    agentInfo({ name: 'myagent', display_name: 'myagent', glyph: 'custom', source: 'member', installed: false, install_script: undefined, enhanced: 'none' }),
  ])
  useStore.setState({
    capabilities: { gateway: 'local', methods: ['*'], ws: ['events', 'attach'] },
    hydrated: true,
  })
})

describe('agents page', () => {
  it('shows list-shaped placeholders while agent.list is pending', async () => {
    vi.mocked(api.agentList).mockReturnValue(new Promise<never>(() => {}))
    mount()

    expect((await screen.findByRole('status', { name: 'Loading agents' })).querySelectorAll('li')).toHaveLength(3)
  })

  it('keeps the listed agents under one load error when a re-read fails', async () => {
    useStore.getState().setAgentList(useStore.getState().identityKey, [agentInfo({ display_name: 'Claude Code', glyph: 'claude', login_found: true })])
    vi.mocked(api.agentList).mockRejectedValue(new Error('agent.list: connection refused'))
    mount()

    expect((await screen.findByRole('alert')).textContent).toContain('agent.list: connection refused')
    expect(screen.getAllByRole('alert')).toHaveLength(1)
    expect(screen.getByRole('list', { name: 'Agents' })).toBeDefined()
    expect(screen.getAllByText('Agents').filter((element) => element.closest('[aria-hidden]'))).toHaveLength(1)
  })

  it('reads agent.list once, under the identity hydration sets', async () => {
    vi.mocked(api.agentList).mockClear()
    useStore.setState({ hydrated: false })
    mount()
    await flush()
    expect(api.agentList).not.toHaveBeenCalled()
    act(() => useStore.setState({ identityKey: 'alice' }))
    act(() => useStore.setState({ hydrated: true }))
    await flush()
    expect(api.agentList).toHaveBeenCalledTimes(1)
    expect(useStore.getState().agentList?.identity).toBe('alice')
  })

  it('lists installed agents first and shows the setup gallery alongside them', async () => {
    mount()
    await flush()

    const rows = within(screen.getByRole('list', { name: 'Agents' })).getAllByRole('listitem')
    expect(rows).toHaveLength(1)
    expect(rows[0].textContent).toContain('Claude Code')
    expect(rows[0].textContent).toContain('Ready')
    expect(screen.getByRole('heading', { name: '1 ready to run' })).toBeDefined()
    expect(within(rows[0]).getByRole('button', { name: 'Run Claude Code' })).toBeDefined()
    expect(within(rows[0]).getByRole('combobox', { name: 'Default mode for Claude Code' })).toBeDefined()
    expect(screen.getByRole('list', { name: 'More agents' })).toBeDefined()

    fireEvent.click(screen.getByRole('button', { name: 'More agents (1)' }))
    const more = within(screen.getByRole('list', { name: 'More agents' })).getAllByRole('listitem')
    expect(more[0].textContent).toContain('myagent')
    expect(within(more[0]).getByLabelText('Supports Standard only')).toBeDefined()
    expect(within(more[0]).getByRole('button', { name: 'Set up myagent' })).toBeDefined()
    expect(within(more[0]).queryByRole('combobox')).toBeNull()
  })

  it.each(['Agents', 'More agents'])('gives exact shipped install commands in %s on a list-only gateway', async (list) => {
    useStore.setState({
      capabilities: { gateway: 'remote', methods: ['agent.list'], ws: [] },
      update: updateStatus({ update_command: 'cfd update' }),
    })
    vi.mocked(api.agentList).mockResolvedValue([
      ...(list === 'More agents' ? [agentInfo({ name: 'pi' })] : []),
      agentInfo({ name: 'codex', display_name: 'Codex', installed: false }),
      agentInfo({ name: 'claude', display_name: 'Claude Code', installed: false }),
      agentInfo({ name: 'mycli', source: 'member', installed: false }),
    ])
    mount()
    if (list === 'More agents') fireEvent.click(await screen.findByRole('button', { name: 'More agents (3)' }))
    const rows = within(await screen.findByRole('list', { name: list })).getAllByRole('listitem')
    expect(within(rows[0]).getByText('cfd agent add codex')).toBeDefined()
    expect(within(rows[1]).getByText('cfd agent add claude')).toBeDefined()
    expect(within(rows[2]).queryByText(/agent add/)).toBeNull()
    expect(screen.queryByText(/agent add (pi|<name>)/)).toBeNull()
    expect(screen.getByText(/CLI on your computer/)).toBeDefined()
    expect(screen.queryByRole('button', { name: /Set up/ })).toBeNull()
  })

  it('keeps setup visible before the first install and returns focus inside More agents', async () => {
    const codex = agentInfo({ name: 'codex', display_name: 'Codex', installed: false })
    vi.mocked(api.agentList).mockResolvedValue([codex])
    const view = mount()
    expect((await screen.findByRole('button', { name: 'Set up Codex' })).className).toContain('bg-action')
    expect(screen.queryByRole('button', { name: /More agents/ })).toBeNull()
    expect(screen.queryByText(/agent add/)).toBeNull()
    view.unmount()

    vi.mocked(api.agentList).mockResolvedValue([agentInfo(), codex])
    mount()
    fireEvent.click(await screen.findByRole('button', { name: 'More agents (1)' }))
    fireEvent.click(screen.getByRole('button', { name: 'Set up Codex' }))
    fireEvent.click(screen.getByRole('button', { name: 'All agents' }))
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Set up Codex' }))
  })

  it('focuses Run after a deferred install refresh and consumes the focus request', async () => {
    const catalog = [
      agentInfo({ name: 'pi' }),
      agentInfo({ name: 'claude', display_name: 'Claude Code', installed: false }),
      agentInfo({ name: 'cursor', installed: false }),
    ]
    const ready = catalog.map((agent) => agent.name === 'claude' ? { ...agent, installed: true, login_found: true } : agent)
    const refresh = Promise.withResolvers<typeof catalog>()
    vi.mocked(api.agentList).mockResolvedValueOnce(catalog).mockResolvedValueOnce(ready).mockReturnValueOnce(refresh.promise)
    mount()
    fireEvent.click(await screen.findByRole('button', { name: 'More agents (2)' }))
    fireEvent.click(screen.getByRole('button', { name: 'Set up Claude Code' }))
    fireEvent.click(screen.getByRole('button', { name: 'Install Claude Code' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Done' }))
    const staleSetup = screen.queryByRole('button', { name: 'Set up Claude Code' })
    await act(async () => refresh.resolve(ready))
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Run Claude Code' }))
    expect(staleSetup).toBeNull()
    expect(screen.getByRole('list', { name: 'More agents' })).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Add agent…' }))
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(document.activeElement).not.toBe(screen.getByRole('button', { name: 'Run Claude Code' }))
  })

  it('names missing Enhanced support and still lets the agent run in Background', async () => {
    vi.mocked(api.agentList).mockResolvedValue([agentInfo({ name: 'mycli', enhanced: 'none', source: 'member' })])
    mount()
    const mode = await screen.findByRole('combobox', { name: 'Default mode for mycli' })
    expect(screen.getByRole('listitem').textContent).toContain('No Enhanced mode')
    const options = within(await openSelect(mode))
    expect(options.getByRole('option', { name: 'Enhanced' }).getAttribute('aria-disabled')).toBe('true')
    expect(options.getByRole('option', { name: 'Background' }).hasAttribute('data-disabled')).toBe(false)
  })

  it('tags Enhanced as Recommended in Default mode only for an agent whose setup suggests it', async () => {
    vi.mocked(api.agentList).mockResolvedValue([
      agentInfo({ display_name: 'Claude Code', login_found: true, enhanced: 'adapter', enhanced_default: true }),
      agentInfo({ name: 'pi', display_name: 'pi', login_found: true, enhanced: 'adapter' }),
    ])
    mount()
    const options = within(await openSelect(await screen.findByRole('combobox', { name: 'Default mode for Claude Code' })))
    expect(options.getAllByRole('option').map((option) => option.textContent)).toEqual(['EnhancedRecommended', 'Standard', 'Background'])
    fireEvent.keyDown(options.getByRole('option', { name: 'Enhanced' }), { key: 'Escape' })
    const others = within(await openSelect(await screen.findByRole('combobox', { name: 'Default mode for pi' })))
    expect(others.getAllByRole('option').map((option) => option.textContent)).toEqual(['Enhanced', 'Standard', 'Background'])
  })

  it('keeps custom registration and settings reachable on an empty server', async () => {
    vi.mocked(api.agentList).mockResolvedValue([])
    mount()
    expect(await screen.findByRole('heading', { name: 'This server lists no agents' })).toBeDefined()
    expect(screen.getAllByRole('button', { name: 'Add agent…' })).toHaveLength(2)
    expect(screen.getByRole('heading', { name: 'Agent settings' })).toBeDefined()
    expect(screen.getByRole('button', { name: /^Git identity/ })).toBeDefined()
  })

  it('asks an installed agent without a login to log in', async () => {
    vi.mocked(api.agentList).mockResolvedValue([agentInfo({ display_name: 'Claude Code', login_found: false })])
    mount()
    await flush()

    expect(screen.getByRole('button', { name: 'Log in Claude Code' })).toBeDefined()
    expect(screen.queryByRole('button', { name: 'More agents (0)' })).toBeNull()
  })

  it('keeps CLI login choices reachable when the gateway can only list agents', async () => {
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['agent.list'], ws: [] } })
    vi.mocked(api.agentList).mockResolvedValue([agentInfo({ name: 'codex', display_name: 'Codex', login_found: false, api_key_login: true })])
    mount()
    fireEvent.click(await screen.findByRole('button', { name: 'Log in Codex' }))
    expect(screen.getByText('cloudfield agent login codex')).toBeDefined()
    expect(screen.getByText('cloudfield agent login codex --with-api-key')).toBeDefined()
    expect(document.querySelector('input[type=password]')).toBeNull()
  })

  it('explains Standard and Enhanced and returns focus to Compare modes on Escape', async () => {
    const user = userEvent.setup()
    mount()
    await flush()

    const compare = screen.getByRole('button', { name: 'Compare modes' })
    await user.click(compare)
    const dialog = within(screen.getByRole('dialog', { name: 'Standard or Enhanced' }))
    expect(dialog.getByText('Works with every agent.')).toBeDefined()
    const [first] = within(dialog.getByRole('list', { name: 'Standard and Enhanced' })).getAllByRole('listitem')
    expect(within(first).getByText('Enhanced')).toBeDefined()
    expect(dialog.queryByRole('radio')).toBeNull()
    await user.keyboard('{Escape}')
    await waitFor(() => expect(document.activeElement).toBe(compare))
  })

  it('keeps a default mode per agent without making it the most recent launch', async () => {
    useStore.setState({ launchDefaults: { claude: { mode: 'tui', at: 42 } } })
    mount()
    await flush()

    await pickOption(screen.getByRole('combobox', { name: 'Default mode for Claude Code' }), 'Enhanced')
    expect(useStore.getState().launchDefaults.claude).toEqual({ mode: 'acp', at: 42 })
  })

  it('opens the launch dialog on the agent Run names', async () => {
    mount()
    await flush()

    fireEvent.click(screen.getByRole('button', { name: 'Run Claude Code' }))
    expect(useStore.getState().route.name).toBe('launch')
    expect(useStore.getState().launchDefaults.claude?.mode).toBe('tui')
  })

  it('runs an agent in the mode saved on the server, not this browser\'s', async () => {
    useLaunchDefaults.setState({ result: null, error: null })
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 2, defaults: { agents: { claude: { mode: 'acp' } } } })
    useStore.setState({ launchDefaults: { claude: { mode: 'tui', at: 42 } } })
    mount()
    await flush()
    expect(screen.getByRole('combobox', { name: 'Default mode for Claude Code' }).textContent).toContain('Enhanced')

    fireEvent.click(screen.getByRole('button', { name: 'Run Claude Code' }))
    await waitFor(() => expect(api.launchDefaultsSet).toHaveBeenCalledWith({ defaults: { agent: 'claude', agents: { claude: { mode: 'acp' } } }, revision: 2 }))
  })

  it('opens the setup with the comparison, and comes back from it', async () => {
    mount()
    await flush()

    fireEvent.pointerDown(screen.getByRole('button', { name: 'More for Claude Code' }), { button: 0, ctrlKey: false })
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Set up again' }))
    expect(screen.getByRole('radiogroup', { name: 'How sessions show Claude Code' })).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'All agents' }))
    expect(screen.getByRole('list', { name: 'Agents' })).toBeDefined()
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Run Claude Code' }))
  })

  it('removes an agent after confirming, and reloads the list', async () => {
    mount()
    await flush()

    fireEvent.pointerDown(screen.getByRole('button', { name: 'More for Claude Code' }), { button: 0, ctrlKey: false })
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Remove…' }))
    const dialog = screen.getByRole('alertdialog', { name: 'Remove Claude Code?' })
    expect(dialog.textContent).toContain('Deletes ~/.local/bin/claude')
    expect(dialog.textContent).toContain("New sessions can't start it; running sessions keep going.")
    expect(dialog.textContent).toContain('Its login, settings and package files stay. Set up installs it again.')

    vi.mocked(api.agentList).mockClear()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Remove' }))
    await flush()
    expect(api.agentRemove).toHaveBeenCalledWith('claude')
    expect(api.agentList).toHaveBeenCalledTimes(1)
    expect(screen.queryByRole('alertdialog')).toBeNull()
    await new Promise((resolve) => setTimeout(resolve, 0))
    expect((document.activeElement as HTMLElement | null)?.dataset.agentAction).toBe('claude')
  })

  it('keeps the dialog open with the refusal when the server refuses a removal', async () => {
    vi.mocked(api.agentRemove).mockRejectedValueOnce(new Error('agent "claude" is not installed in your environment: ~/.local/bin/claude does not exist'))
    mount()
    await flush()

    fireEvent.pointerDown(screen.getByRole('button', { name: 'More for Claude Code' }), { button: 0, ctrlKey: false })
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Remove…' }))
    fireEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Remove' }))
    await flush()
    expect(within(screen.getByRole('alertdialog')).getByRole('alert').textContent).toContain('is not installed in your environment')
  })

  it('offers removing a member agent', async () => {
    mount()
    await flush()
    fireEvent.click(screen.getByRole('button', { name: 'More agents (1)' }))
    fireEvent.pointerDown(screen.getByRole('button', { name: 'More for myagent' }), { button: 0, ctrlKey: false })
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Remove…' }))
    const dialog = screen.getByRole('alertdialog', { name: 'Remove myagent?' })
    expect(dialog.textContent).toContain('Deletes your myagent definition.')
    expect(dialog.textContent).toContain('Add agent… registers it again.')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Remove' }))
    await flush()
    await new Promise((resolve) => setTimeout(resolve, 0))
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Add agent…' }))
  })

  it('hides Remove without agent.remove', async () => {
    useStore.setState({ capabilities: { gateway: 'server', methods: ['agent.list', 'agent.install', 'run.launch'], ws: [] } })
    mount()
    await flush()

    fireEvent.pointerDown(screen.getByRole('button', { name: 'More for Claude Code' }), { button: 0, ctrlKey: false })
    expect(await screen.findByRole('menuitem', { name: 'Set up again' })).toBeDefined()
    expect(screen.queryByRole('menuitem', { name: 'Remove…' })).toBeNull()
  })

  it.each(['Cancel', 'All agents'])('returns focus to Add agent after leaving registration with %s', async (exit) => {
    const user = userEvent.setup()
    mount()
    await flush()

    screen.getByRole('button', { name: 'Add agent…' }).focus()
    await user.keyboard('{Enter}')
    const form = within(screen.getByRole('form', { name: 'Add agent' }))
    expect(document.activeElement).toBe(form.getByRole('textbox', { name: 'Name' }))
    screen.getByRole('button', { name: exit }).focus()
    await user.keyboard('{Enter}')
    expect(screen.getByRole('list', { name: 'Agents' })).toBeDefined()
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Add agent…' }))
  })

  it('keeps git identity, GitHub and agent config files collapsed', async () => {
    mount()
    await flush()

    fireEvent.click(screen.getByRole('button', { name: /^Git identity/ }))
    expect(screen.queryByRole('form', { name: 'Git identity' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Set it in Profile' })).toBeDefined()
    expect(screen.getByRole('button', { name: /^GitHub/ })).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: /^Agent config files/ }))
    expect(screen.getByRole('region', { name: 'Agent config files' })).toBeDefined()
  })

  it.each(['config.roots', 'config.import'])('offers no agent config files when %s is unavailable', async (missing) => {
    useStore.setState({
      capabilities: {
        gateway: 'remote',
        methods: ['agent.list', 'config.roots', 'config.import'].filter((method) => method !== missing),
        ws: [],
      },
    })
    mount()
    await flush()

    expect(screen.getByRole('button', { name: /^GitHub/ })).toBeDefined()
    expect(screen.queryByRole('button', { name: /^Agent config files/ })).toBeNull()
  })
})

describe('Claude Code logins', () => {
  const claudeRow = () => within(screen.getByRole('list', { name: 'Agents' })).getAllByRole('listitem')[0]
  const manageLogins = () => fireEvent.click(within(claudeRow()).getByRole('button', { name: /^Manage logins, / }))
  const loginsServer = () => useStore.setState({ info: { ...serverInfo, features: ['logins'] } })

  beforeEach(() => {
    useStore.setState({ capabilities: { gateway: 'local', methods: ['*'], ws: ['events', 'attach', 'terminal'] } })
    loginsServer()
    useSignInDialog.setState({ target: null })
    vi.mocked(api.agentLoginResult).mockReset()
    StubSocket.install()
  })

  it('tabs from the main action through the row settings before the next agent', async () => {
    const user = userEvent.setup()
    vi.mocked(api.agentList).mockResolvedValue([
      agentInfo({ display_name: 'Claude Code', login_found: true, console_login_command: 'fixture' }),
      agentInfo({ name: 'codex', display_name: 'Codex', login_found: false, login_command: 'fixture' }),
    ])
    vi.mocked(api.agentLoginState).mockResolvedValue(listed([]))
    mount()
    const add = await screen.findByRole('button', { name: agentLabels.addLogin })
    screen.getByRole('button', { name: 'Run Claude Code' }).focus()
    for (const control of [
      screen.getByRole('button', { name: 'More for Claude Code' }),
      screen.getByRole('button', { name: 'Switch the account of Claude Code' }),
      add,
      screen.getByRole('combobox', { name: 'Default mode for Codex' }),
      screen.getByRole('button', { name: 'Sign in to Codex' }),
    ]) {
      await user.tab()
      expect(document.activeElement).toBe(control)
    }
  })

  it('shows no login controls and reads no logins on a server without added logins', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['permission'] } })
    vi.mocked(api.agentLoginState).mockClear()
    mount()
    await flush()
    expect(within(claudeRow()).queryByRole('button', { name: agentLabels.addLogin })).toBeNull()
    expect(screen.queryByRole('region', { name: 'Claude Code logins' })).toBeNull()
    expect(api.agentLoginState).not.toHaveBeenCalled()
  })

  it('leaves the row of a member with only the default login as it was, plus Add login', async () => {
    useStore.setState({ info: { ...serverInfo, features: [] } })
    const view = mount()
    await flush()
    const before = claudeRow().textContent
    expect(within(claudeRow()).queryByRole('button', { name: agentLabels.addLogin })).toBeNull()
    view.unmount()

    loginsServer()
    mount()
    await flush()
    expect(api.agentLoginState).toHaveBeenCalledWith('claude')
    expect(within(claudeRow()).getByRole('button', { name: agentLabels.addLogin })).toBeDefined()
    expect(claudeRow().textContent?.replace(agentLabels.addLogin, '')).toBe(before)
    expect(screen.queryByRole('region', { name: 'Claude Code logins' })).toBeNull()
  })

  it('lists a lone default login with a switch off, so it can be turned back on', async () => {
    vi.mocked(api.agentLoginState).mockResolvedValue(listed([{ id: 'default', name: 'default', kind: 'subscription', automatic: false, position: 0 }]))
    vi.mocked(api.agentLoginAutomatic).mockResolvedValue({})
    mount()
    await flush()
    manageLogins()
    const row = within(screen.getByRole('region', { name: 'Claude Code logins' })).getByRole('listitem', { name: 'Login default' })
    expect(within(row).queryByRole('button', { name: 'Rename default' })).toBeNull()
    expect(within(row).queryByRole('button', { name: 'Remove default' })).toBeNull()
    const logins = screen.getByRole('region', { name: 'Claude Code logins' })
    expect(logins.textContent).toContain('Your only login has Automatic off, so a session that names no login is refused until you turn Automatic on, here or with cloudfield agent logins auto default on.')
    const automatic = within(row).getByRole('switch', { name: 'Automatic, default' })
    expect(automatic.getAttribute('aria-checked')).toBe('false')
    automatic.focus()
    // Turned back on, the server drops the lone row and lists the default it makes up, with Automatic on.
    vi.mocked(api.agentLoginState).mockResolvedValue(listed([{ id: 'default', name: 'default', kind: 'subscription', automatic: true, position: 0 }]))
    fireEvent.click(automatic)
    expect(api.agentLoginAutomatic).toHaveBeenCalledWith('claude', 'default', true)
    await waitFor(() => expect(automatic.getAttribute('aria-checked')).toBe('true'))
    await flush()
    expect(automatic.isConnected).toBe(true)
    expect(document.activeElement).toBe(automatic)
    expect(automatic.getAttribute('aria-disabled')).toBe('true')
    expect(logins.textContent).toContain('Without a named login, Cloudfield uses your first eligible automatic login.')
  })

  it('lists a lone default login while a session reports usage credits in use, with no switch the server would refuse', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['logins'] } })
    vi.mocked(api.agentLoginState).mockResolvedValue(listed([{ id: 'default', name: 'default', kind: 'subscription', automatic: true, using_credits_at: new Date().toISOString(), position: 0 }]))
    mount()
    await flush()
    manageLogins()
    const row = within(screen.getByRole('listitem', { name: 'Login default' }))
    expect(row.getByText('Using usage credits')).toBeDefined()
    expect(row.queryAllByRole('switch')).toEqual([])
  })

  it.each([
    ['using_credits_at', 'ended', 'Using usage credits'],
    ['using_credits_at', 'still reported', 'Using usage credits'],
  ] as const)('reads the list again once when usage answers for a login with %s, which is then %s', async (field, next, words) => {
    const work = { id: 'lgn-work0000001', name: 'work', kind: 'subscription' as const, automatic: true, position: 1 }
    const first = { id: 'default', name: 'default', kind: 'subscription' as const, automatic: true, position: 0 }
    const reported = listed([first, { ...work, [field]: new Date(Date.now() + 60_000).toISOString() }])
    vi.mocked(api.agentLoginState).mockResolvedValue(reported)
    let answer = () => {}
    vi.mocked(api.accountUsage).mockImplementation((params = {}) => new Promise((resolve) => {
      if (params.login) answer = () => resolve({ account_member_id: serverInfo.member.id, login: params.login, providers: [] })
    }))
    mount()
    await flush()
    manageLogins()
    const row = screen.getByRole('listitem', { name: 'Login work' })
    expect(row.textContent).toContain(words)
    vi.mocked(api.agentLoginState).mockClear().mockResolvedValue(next === 'ended' ? listed([first, work]) : reported)
    answer()
    await flush()
    expect(row.textContent?.includes(words)).toBe(next !== 'ended')
    // One usage answer, one read, whatever the read says.
    expect(vi.mocked(api.agentLoginState).mock.calls.filter(([agent]) => agent === 'claude')).toHaveLength(1)
  })

  it('opens Claude Code logins beside the agent list', async () => {
    vi.mocked(api.agentLoginState).mockResolvedValue(listed([
      { id: 'default', name: 'default', kind: 'subscription', automatic: true, position: 0 },
      { id: 'lgn-work0000001', name: 'work', kind: 'subscription', automatic: true, position: 1 },
    ]))
    mount()
    await flush()
    expect(screen.queryByRole('region', { name: 'Claude Code logins' })).toBeNull()
    manageLogins()
    const logins = screen.getByRole('region', { name: 'Claude Code logins' })
    expect(claudeRow().contains(logins)).toBe(false)
    expect(document.activeElement).toBe(screen.getByRole('heading', { name: 'Claude Code logins' }))
    expect(within(logins).getAllByRole('listitem').map((item) => item.getAttribute('aria-label'))).toEqual(['Login default', 'Login work'])
    const footer = within(logins).getByRole('button', { name: agentLabels.addLogin })
    expect(within(claudeRow()).getAllByRole('button', { name: agentLabels.addLogin })).toHaveLength(1)
    fireEvent.click(footer)
    expect(useSignInDialog.getState().target).toEqual({ agent: 'claude', mode: 'add' })
    expect(claudeRow().textContent).toContain('2 logins')
    expect(within(logins).getAllByRole('link').map((link) => link.textContent?.trim())).toEqual(['How logins work'])
  })

  const two = [
    { id: 'default', name: 'default', kind: 'subscription' as const, automatic: true, position: 0 },
    { id: 'lgn-work0000001', name: 'work', kind: 'subscription' as const, email: 'alice@work.example.test', automatic: true, position: 1 },
  ]

  describe('starting sessions at the plan limit', () => {
    const label = 'Start new sessions at the plan limit'
    const preference = (login: string) => screen.getByRole('switch', { name: `${label}, ${login}` })
    const updated = new Date().toISOString()
    const usage = {
      provider: 'claude' as const, status: 'ok' as const, checked_at: updated, updated_at: updated,
      windows: [{ id: 'seven_day', label: '7 days', used_percent: 96 }],
      credit_notes: ['Usage credits spent: USD 12.34 of USD 50.00', 'Usage credits balance: USD 5.00'],
    }
    const member = serverInfo.member.id
    const personal = { ...two[0]!, email: 'owner@example.test', organization_name: 'Example', use_at_limit: true }

    beforeEach(() => {
      vi.mocked(api.agentLoginUseAtLimit).mockReset()
      vi.mocked(api.accountUsage).mockResolvedValue({ account_member_id: member, providers: [usage] })
      vi.mocked(api.agentLoginState).mockResolvedValue(listed([personal]))
      onTestFinished(() => {
        vi.mocked(api.accountUsage).mockResolvedValue({ account_member_id: member, providers: [] })
        vi.mocked(api.agentLoginState).mockResolvedValue(listed(two))
      })
    })

    it('keeps the lone subscription editable across reloads and shows provider amounts separately', async () => {
      const user = userEvent.setup()
      vi.mocked(api.agentLoginUseAtLimit).mockImplementation(async (_, on) => {
        vi.mocked(api.agentLoginState).mockResolvedValue(listed([{ ...personal, use_at_limit: on }]))
        return {}
      })
      const view = mount()
      await flush()
      expect(screen.queryByText('USD 12.34')).toBeNull()
      expect(claudeRow().textContent).not.toContain('Automatic starts paused')
      manageLogins()
      const row = screen.getByRole('listitem', { name: 'Login default' })
      expect(within(row).getAllByRole('switch')).toEqual([preference('default')])
      expect(preference('default').getAttribute('aria-checked')).toBe('true')
      expect(row.textContent).toContain('95%')
      expect(row.textContent).toContain('At its limit (7 days)')
      expect(row.textContent).toContain('SpentUSD 12.34Spending limitUSD 50.00BalanceUSD 5.00')
      expect(row.textContent).toContain(`Reported by Anthropic at ${clockTime(updated)}.`)
      expect(row.textContent).toContain('These amounts do not show whether usage credits are on.')
      expect(row.textContent).toContain('Settings → Usage at claude.ai, signed in as owner@example.test in Example.')
      preference('default').focus()
      await user.keyboard(' ')
      expect(api.agentLoginUseAtLimit).toHaveBeenCalledExactlyOnceWith('default', false)
      expect(document.activeElement).toBe(preference('default'))
      expect(preference('default').getAttribute('aria-checked')).toBe('false')
      expect(claudeRow().textContent).toContain('Automatic starts paused')
      expect(within(claudeRow()).getByRole('button', { name: 'Run Claude Code' })).toHaveProperty('disabled', false)
      expect(row.textContent).toContain('Automatic starts paused')
      expect(row.textContent).toContain('After a server restart or a login refresh')
      expect(row.textContent).toContain('until Cloudfield reads usage again')
      expect(row.textContent).toContain('Running sessions keep going and may spend credits.')
      expect(row.textContent).toContain('cloudfield session "<task>" --agent claude --login default')
      view.unmount()
      mount()
      await flush()
      manageLogins()
      expect(preference('default').getAttribute('aria-checked')).toBe('false')
      await user.click(preference('default'))
      expect(api.agentLoginUseAtLimit).toHaveBeenLastCalledWith('default', true)
      expect(preference('default').getAttribute('aria-checked')).toBe('true')
      expect(screen.queryByText('Automatic starts paused')).toBeNull()
    })

    it('marks only a login with a current plan limit, without changing the automatic choice', async () => {
      const work = { ...two[1]!, use_at_limit: false }
      vi.mocked(api.agentLoginState).mockResolvedValue(listed([{ ...personal, use_at_limit: false }, work]))
      vi.mocked(api.accountUsage).mockImplementation(async ({ login } = {}) => ({
        account_member_id: member, login,
        providers: [login ? { ...usage, status: 'stale' } : { ...usage, windows: [{ id: 'five_hour', label: '5 hours', used_percent: 95 }] }],
      }))
      mount()
      await flush()
      expect(claudeRow().textContent).toContain('Uses default')
      expect(within(claudeRow()).getByText('Automatic starts paused').parentElement?.textContent).toContain('default: At its limit (5 hours)')
      manageLogins()
      expect(screen.getByRole('listitem', { name: 'Login work' }).textContent).not.toContain('Automatic starts paused')
    })

    it('changes only the named subscription and never infers a balance or discloses another member’s amounts', async () => {
      const work = { ...two[1]!, use_at_limit: true }
      const consoleLogin: AgentLogin = { id: 'lgn-testconsole', name: 'console', kind: 'console', per_use: true, automatic: false, position: 2 }
      vi.mocked(api.agentLoginState).mockResolvedValue(listed([personal, work, consoleLogin]))
      vi.mocked(api.accountUsage).mockImplementation(async ({ login } = {}) => ({
        login, account_member_id: login ? 'another-member' : member,
        providers: login ? [usage] : [{ ...usage, credit_notes: ['Usage credits spent: JPY 0 of JPY 1500'] }],
      }))
      vi.mocked(api.agentLoginUseAtLimit).mockResolvedValue({})
      mount()
      await flush()
      manageLogins()
      expect(screen.getByText('JPY 0')).toBeDefined()
      expect(screen.queryByText('Balance')).toBeNull()
      expect(screen.queryByText('USD 12.34')).toBeNull()
      expect(screen.queryByRole('switch', { name: `${label}, console` })).toBeNull()
      vi.mocked(api.agentLoginState).mockResolvedValue(listed([personal, { ...work, use_at_limit: false }, consoleLogin]))
      fireEvent.click(preference('work'))
      await flush()
      expect(api.agentLoginUseAtLimit).toHaveBeenCalledExactlyOnceWith(work.id, false)
      expect(preference('work').getAttribute('aria-checked')).toBe('false')
      expect(preference('default').getAttribute('aria-checked')).toBe('true')
      expect(screen.getByRole('switch', { name: 'Automatic, work' }).getAttribute('aria-checked')).toBe('true')
      const row = screen.getByRole('listitem', { name: 'Login work' })
      expect(row.textContent).toContain('Usage returned for a different account or login.')
      expect(row.textContent).toContain('New sessions can still start and may spend credits.')
      expect(screen.queryByText('Automatic starts paused')).toBeNull()
    })

    it('shows a refusal and waits for a successful reread after an uncertain save', async () => {
      vi.mocked(api.agentLoginUseAtLimit).mockRejectedValueOnce(new Error('subscription login unavailable: set by your operator')).mockResolvedValueOnce({})
      mount()
      await flush()
      manageLogins()
      fireEvent.click(preference('default'))
      await flush()
      expect(screen.getByRole('alert').textContent).toContain('subscription login unavailable: set by your operator')
      expect(preference('default').getAttribute('aria-checked')).toBe('true')
      vi.mocked(api.agentLoginState).mockRejectedValueOnce(new Error('agent.login.list: server unreachable'))
        .mockResolvedValueOnce(listed([{ ...personal, use_at_limit: false }]))
      fireEvent.click(preference('default'))
      await flush()
      expect(screen.getByRole('alert').textContent).toContain('agent.login.list: server unreachable')
      expect(screen.queryByRole('switch', { name: `${label}, default` })).toBeNull()
      expect(screen.queryByText('Automatic starts paused')).toBeNull()
      fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
      await flush()
      expect(preference('default').getAttribute('aria-checked')).toBe('false')
    })

    it.each(['method', 'field'])('offers no control with a missing %s', async (missing) => {
      if (missing === 'method') {
        useStore.setState({ capabilities: { gateway: 'remote', methods: ['agent.list', 'agent.login.list', 'account.usage'], ws: [] } })
        vi.mocked(api.agentLoginState).mockResolvedValue(listed([{ ...personal, use_at_limit: false }]))
      } else vi.mocked(api.agentLoginState).mockResolvedValue(listed(two))
      mount()
      await flush()
      manageLogins()
      expect(screen.queryByRole('switch', { name: /Start new sessions/ })).toBeNull()
      expect(screen.queryByText('Automatic starts paused')).toBeNull()
      expect(api.agentLoginUseAtLimit).not.toHaveBeenCalled()
    })
  })

  it.each([
    ['temporary refusal', false, undefined, 'default'],
    ['blocking problem', true, undefined, 'work'],
    ['added logins refused', false, 'unsupported', 'default'],
  ] as const)('keeps the first login consistent with launch eligibility under %s', async (_, blocked, refused, expected) => {
    vi.mocked(api.agentList).mockResolvedValue([agentInfo({ login_found: true, login_problem: refused ? undefined : 'refused', login_blocks_launch: blocked })])
    vi.mocked(api.agentLoginState).mockResolvedValue({ ...listed(refused ? [two[1]!, two[0]!] : two), added_refused: refused })
    mount()
    await flush()
    expect(claudeRow().textContent).toContain(`Uses ${expected}`)
    manageLogins()
    expect(within(screen.getByRole('listitem', { name: `Login ${expected}` })).getByText('Used by default')).toBeDefined()
  })

  describe('an agent the server signs in nowhere', () => {
    const gemini = agentInfo({ name: 'gemini', display_name: 'Gemini CLI', login_found: false, login_command: 'fixture', sign_in_refused: 'test: this server signs gemini in nowhere' })
    const signedOut = agentInfo({ display_name: 'Claude Code', login_found: false, login_command: 'fixture', sign_in_sandbox: true })
    const signedIn = agentInfo({ display_name: 'Claude Code', login_found: true })

    it.each([
      { name: 'alone', agents: [gemini], headline: '1 needs attention' },
      { name: 'beside an agent that needs sign-in', agents: [signedOut, gemini], headline: '2 need attention' },
      { name: 'beside an agent that is ready', agents: [signedIn, gemini], headline: '1 ready to run / 1 needs attention' },
    ])('is counted as needing attention, never sign-in and never ready, $name', async ({ agents, headline }) => {
      vi.mocked(api.agentList).mockResolvedValue(agents)
      vi.mocked(api.agentLoginState).mockResolvedValue(listed([]))
      mount()
      await flush()
      expect(screen.getByRole('heading', { name: headline })).toBeDefined()
      expect(screen.queryByRole('heading', { name: /sign-in/ })).toBeNull()
    })

    it('has See why in place of Sign in, which opens the reason and starts nothing', async () => {
      vi.mocked(api.agentList).mockResolvedValue([signedOut, gemini])
      vi.mocked(api.agentLoginState).mockResolvedValue(listed([]))
      mount()
      await flush()
      expect(screen.getByRole('button', { name: 'Sign in to Claude Code' })).toBeDefined()
      expect(screen.queryByRole('button', { name: /^Sign in( again)? to Gemini CLI$/ })).toBeNull()
      const why = screen.getByRole('button', { name: 'See why Gemini CLI sign-in is unavailable' })
      expect(why.textContent).toBe('See why')
      fireEvent.click(why)
      expect(useSignInDialog.getState().target).toMatchObject({ agent: 'gemini' })
    })
  })

  it('offers sign-in instead of Run on both surfaces when only a refused added login exists', async () => {
    vi.mocked(api.agentList).mockResolvedValue([agentInfo({ display_name: 'Claude Code', login_found: false, login_command: 'fixture' })])
    vi.mocked(api.agentLoginState).mockResolvedValue({ ...listed([{ ...two[0]!, kind: undefined }, two[1]!]), added_refused: 'unsupported' })
    mount()
    await flush()
    expect(screen.queryByText('1 ready to run')).toBeNull()
    expect(within(claudeRow()).queryByText('Ready')).toBeNull()
    expect(claudeRow().textContent).not.toContain('Uses work')
    expect(screen.getByRole('heading', { name: '1 needs sign-in' })).toBeDefined()
    expect(within(claudeRow()).queryByRole('button', { name: 'Run Claude Code' })).toBeNull()
    expect(within(claudeRow()).getByRole('button', { name: 'Sign in to Claude Code' })).toBeDefined()
    manageLogins()
    const detail = within(screen.getByRole('region', { name: 'Claude Code logins' }))
    expect(detail.queryByRole('button', { name: 'Run Claude Code' })).toBeNull()
    expect(detail.getByRole('button', { name: 'Sign in to default' })).toHaveProperty('disabled', false)
  })

  it('keeps Run on both surfaces when added logins are refused but the default works', async () => {
    vi.mocked(api.agentList).mockResolvedValue([agentInfo({ display_name: 'Claude Code', login_found: true })])
    vi.mocked(api.agentLoginState).mockResolvedValue({ ...listed(two), added_refused: 'unsupported' })
    mount()
    await flush()
    expect(within(claudeRow()).getByRole('button', { name: 'Run Claude Code' })).toBeDefined()
    manageLogins()
    const detail = within(screen.getByRole('region', { name: 'Claude Code logins' }))
    expect(detail.getByRole('button', { name: 'Run Claude Code' })).toBeDefined()
  })

  it('shares current usage between the list and detail and returns to the selected agent', async () => {
    vi.mocked(api.agentLoginState).mockResolvedValue(listed(two))
    const read = vi.mocked(api.accountUsage).mockClear()
    read.mockImplementation(async ({ login } = {}) => ({
      account_member_id: serverInfo.member.id, login,
      providers: [{ provider: 'claude', status: 'ok', checked_at: '2026-11-26T10:00:00Z',
        windows: [{ id: 'five_hour', label: '5 hours', used_percent: login ? 95 : 42 }] }],
    }))
    onTestFinished(() => { read.mockResolvedValue({ account_member_id: serverInfo.member.id, providers: [] }) })
    mount()
    await flush()
    expect(claudeRow().textContent).toContain('Uses default')
    expect(claudeRow().textContent).toContain('work: At its limit (5 hours)')
    expect(within(claudeRow()).getByText('Needs attention')).toBeDefined()
    expect(within(claudeRow()).queryByText('Ready')).toBeNull()
    expect(screen.getByRole('meter', { name: 'Claude Code 5 hours used', value: { now: 42 } })).toBeDefined()
    manageLogins()
    expect(screen.getByRole('meter', { name: 'Login default 5 hours used', value: { now: 42 } })).toBeDefined()
    expect(read).toHaveBeenCalledTimes(2)
    fireEvent.click(screen.getByRole('button', { name: 'All agents' }))
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Manage logins, 2 logins' }))
  })

  it.each([
    ['below the limit', 60, undefined, true],
    ['at the plan limit', 97, undefined, false],
    ['beside a signed-out one', 60, 'it holds no sign-in right now', false],
  ])('shows readiness when a login is %s', async (_, used, problem, ready) => {
    vi.mocked(api.agentLoginState).mockResolvedValue(listed([two[0]!, { ...two[1]!, problem }]))
    const read = vi.mocked(api.accountUsage)
    read.mockImplementation(async ({ login } = {}) => ({
      account_member_id: serverInfo.member.id, login,
      providers: [{ provider: 'claude', status: 'ok', checked_at: '2026-11-26T10:00:00Z', windows: [{ id: 'five_hour', label: '5 hours', used_percent: login ? 20 : used }] }],
    }))
    onTestFinished(() => { read.mockResolvedValue({ account_member_id: serverInfo.member.id, providers: [] }) })
    mount()
    await flush()
    expect(!!within(claudeRow()).queryByText('default: At its limit (5 hours)')).toBe(used >= 95)
    expect(!!within(claudeRow()).queryByText('Ready')).toBe(ready)
    expect(!!within(claudeRow()).queryByText('Needs attention')).toBe(!ready)
    expect(!!screen.queryByText(/needs? attention/)).toBe(!ready)
  })

  it('keeps a failed agent list read in view while the logins are open', async () => {
    useStore.getState().setAgentList(useStore.getState().identityKey, [agentInfo({ display_name: 'Claude Code', glyph: 'claude', login_found: true })])
    vi.mocked(api.agentList).mockRejectedValue(new Error('agent.list: connection refused'))
    vi.mocked(api.agentLoginState).mockResolvedValue(listed(two))
    mount()
    await flush()
    manageLogins()
    const [alert, ...more] = screen.getAllByRole('alert')
    expect(more).toHaveLength(0)
    expect(alert.textContent).toContain('agent.list: connection refused')
    expect(alert.closest('.hidden')).toBeNull()
  })

  it('shows a Codex subscription window by its server label, never for an API key', async () => {
    const codex = agentInfo({ name: 'codex', display_name: 'Codex', login_found: true, saved_login_kind: 'ChatGPT sign-in' })
    vi.mocked(api.agentList).mockResolvedValue([codex])
    vi.mocked(api.accountUsage).mockResolvedValueOnce({
      account_member_id: serverInfo.member.id,
      providers: [{ provider: 'codex', status: 'ok', checked_at: '2026-11-26T10:00:00Z',
        windows: [{ id: 'primary', label: '5 hours', used_percent: 24 }] }],
    })
    mount()
    await flush()
    expect(screen.getByRole('meter', { name: 'Codex 5 hours used', value: { now: 24 } })).toBeDefined()
    act(() => useStore.getState().setAgentList(useStore.getState().identityKey, [{ ...codex, saved_login_kind: 'API key' }]))
    expect(screen.queryByRole('meter')).toBeNull()
  })

  it("shows nothing of the member the gateway was bound to before once it is bound to another", async () => {
    useStore.setState({ identityKey: 'member:alice' })
    vi.mocked(api.agentLoginState).mockResolvedValue(listed(two))
    mount()
    await flush()
    manageLogins()
    expect(screen.getByRole('region', { name: 'Claude Code logins' }).textContent).toContain('alice@work.example.test')

    vi.mocked(api.agentLoginState).mockReturnValue(new Promise(() => {}))
    act(() => useStore.setState({ identityKey: 'member:bob' }))
    await flush()
    expect(screen.queryByRole('region', { name: 'Claude Code logins' })).toBeNull()
    expect(screen.queryByText(/alice@work/)).toBeNull()
  })

  it('offers Run when an added login is found though the default one is not', async () => {
    vi.mocked(api.agentList).mockResolvedValue([agentInfo({ display_name: 'Claude Code', glyph: 'claude', login_found: false, login_command: 'fixture', enhanced: 'adapter' })])
    vi.mocked(api.agentLoginState).mockResolvedValue(listed([{ ...two[0]!, kind: undefined }, two[1]!]))
    const view = mount()
    await flush()
    expect(within(claudeRow()).getByRole('button', { name: 'Run Claude Code' })).toBeDefined()
    expect(within(claudeRow()).queryByRole('button', { name: 'Log in Claude Code' })).toBeNull()
    expect(within(claudeRow()).queryByRole('button', { name: /Sign in/ })).toBeNull()
    manageLogins()
    expect(screen.getByRole('button', { name: 'Sign in to default' })).toBeDefined()
    view.unmount()

    vi.mocked(api.agentList).mockResolvedValue([agentInfo({ display_name: 'Claude Code', glyph: 'claude', login_found: true, login_problem: 'OAuth token has expired', login_blocks_launch: true, login_command: 'fixture', enhanced: 'adapter' })])
    useStore.setState({ agentList: null })
    mount()
    await flush()
    expect(claudeRow().textContent).toContain('default login signed out')
    expect(claudeRow().textContent).toContain('2 logins')
    expect(within(claudeRow()).getByRole('button', { name: 'Run Claude Code' }).className).not.toContain('bg-action')
    expect(within(claudeRow()).getByRole('button', { name: 'Sign in again to Claude Code' }).className).not.toContain('bg-action')

    act(() => useStore.setState({ capabilities: { gateway: 'local', methods: ['*'], ws: ['events'] } }))
    expect(screen.queryByRole('button', { name: agentLabels.addLogin })).toBeNull()
    expect(screen.queryByRole('button', { name: /Sign in again/ })).toBeNull()
    expect(within(claudeRow()).getByRole('button', { name: 'Run Claude Code' })).toBeDefined()
  })

  it('shows Add login and an added login\'s Sign in again disabled with the server\'s reason, and keeps the default login\'s Sign in', async () => {
    vi.mocked(api.agentList).mockResolvedValue([agentInfo({ display_name: 'Claude Code', glyph: 'claude', login_command: 'claude auth login', login_found: false, enhanced: 'adapter' })])
    vi.mocked(api.agentLoginState).mockResolvedValue({ ...listed([{ ...two[0]!, kind: undefined }, { ...two[1]!, problem: 'it holds no sign-in right now' }]), added_refused: "only Claude Code keeps added logins: this server runs claude from its --agent-definitions entry, whose executable leaves no place for an added login" })
    mount()
    await flush()
    manageLogins()
    const add = screen.getAllByRole('button', { name: agentLabels.addLogin })
    expect(add).toHaveLength(2)
    for (const button of add) expect(button).toHaveProperty('disabled', true)
    const again = screen.getByRole('button', { name: 'Sign in again to work' })
    expect(again).toHaveProperty('disabled', true)
    for (const button of add) expect(button.getAttribute('aria-describedby')).toBe(again.getAttribute('aria-describedby'))
    expect(document.getElementById(again.getAttribute('aria-describedby')!)!.textContent).toBe("Added logins cannot run on this server: only Claude Code keeps added logins: this server runs claude from its --agent-definitions entry, whose executable leaves no place for an added login")
    expect(screen.getAllByText("only Claude Code keeps added logins: this server runs claude from its --agent-definitions entry, whose executable leaves no place for an added login").length).toBe(1)
    expect(screen.getByRole('button', { name: 'Sign in to default' })).toHaveProperty('disabled', false)
  })

  it('offers Sign in again on a healthy added login, as the vendor may reject a login whose files look fine', async () => {
    vi.mocked(api.agentList).mockResolvedValue([agentInfo({ display_name: 'Claude Code', glyph: 'claude', login_command: 'claude auth login', console_login_command: 'claude auth login --console', login_found: true, enhanced: 'adapter' })])
    vi.mocked(api.agentLoginState).mockResolvedValue(listed(two))
    mount()
    await flush()
    manageLogins()
    const work = screen.getByRole('listitem', { name: 'Login work' })
    fireEvent.click(within(work).getByRole('button', { name: 'Sign in again to work' }))
    expect(useSignInDialog.getState().target).toEqual({ agent: 'claude', mode: 'again', login: 'lgn-work0000001', name: 'work' })
    const fallback = screen.getByRole('listitem', { name: 'Login default' })
    expect(within(fallback).queryByRole('button', { name: /^Sign in/ })).toBeNull()
    fireEvent.click(within(fallback).getByRole('button', { name: 'Switch the account of default' }))
    expect(useSignInDialog.getState().target).toEqual({ agent: 'claude', mode: 'again', switching: true })
    expect(within(claudeRow()).queryByRole('button', { name: 'Switch the account of Claude Code' })).toBeNull()
  })

  it('offers no Switch account where the server has no console_login_command, as the dialog then offers no choice of kind', async () => {
    vi.mocked(api.agentList).mockResolvedValue([agentInfo({ display_name: 'Claude Code', glyph: 'claude', login_command: 'claude auth login', login_found: true, enhanced: 'adapter' })])
    vi.mocked(api.agentLoginState).mockResolvedValue(listed(two))
    const view = mount()
    await flush()
    manageLogins()
    expect(screen.getByRole('listitem', { name: 'Login default' })).toBeDefined()
    expect(within(claudeRow()).queryByRole('button', { name: /^Switch the account/ })).toBeNull()
    view.unmount()

    vi.mocked(api.agentLoginState).mockResolvedValue(listed([two[0]!]))
    mount()
    await flush()
    expect(within(claudeRow()).getByRole('button', { name: 'Run Claude Code' })).toBeDefined()
    expect(within(claudeRow()).queryByRole('button', { name: /^Switch the account/ })).toBeNull()
  })

  it.each([undefined, true])('keeps Switch account beside Run for a signed-in lone default with use_at_limit %s', async (use_at_limit) => {
    vi.mocked(api.agentList).mockResolvedValue([agentInfo({ display_name: 'Claude Code', glyph: 'claude', login_command: 'claude auth login', console_login_command: 'claude auth login --console', login_found: true, enhanced: 'adapter' })])
    vi.mocked(api.agentLoginState).mockResolvedValue(listed([{ ...two[0]!, use_at_limit }]))
    const view = mount()
    await flush()
    expect(screen.queryByRole('region', { name: 'Claude Code logins' })).toBeNull()
    expect(within(claudeRow()).getByRole('button', { name: 'Run Claude Code' })).toBeDefined()
    fireEvent.click(within(claudeRow()).getByRole('button', { name: 'Switch the account of Claude Code' }))
    expect(useSignInDialog.getState().target).toEqual({ agent: 'claude', mode: 'again', switching: true })
    view.unmount()

    vi.mocked(api.agentList).mockResolvedValue([agentInfo({ display_name: 'Claude Code', glyph: 'claude', login_command: 'claude auth login', console_login_command: 'claude auth login --console', login_found: true, login_problem: 'OAuth token has expired', enhanced: 'adapter' })])
    mount()
    await flush()
    expect(within(claudeRow()).queryByRole('button', { name: 'Switch the account of Claude Code' })).toBeNull()
  })

  it('offers a Codex switch even when Claude shows its list of logins', async () => {
    vi.mocked(api.agentList).mockResolvedValue([
      agentInfo({ display_name: 'Claude Code', login_found: true }),
      agentInfo({ name: 'codex', display_name: 'Codex', login_found: true, api_key_login: true, saved_login_kind: 'API key', login_command: 'codex login --device-auth' }),
    ])
    vi.mocked(api.agentLoginState).mockResolvedValue(listed(two))
    mount()
    await flush()
    manageLogins()
    expect(screen.getByRole('listitem', { name: 'Login work' })).toBeDefined()
    expect(screen.getByText('Default login / API key')).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Switch the account of Codex' }))
    expect(useSignInDialog.getState().target).toEqual({ agent: 'codex', mode: 'again', switching: true })
  })

  it('offers Sign in again, not Run, when the default and every added login are signed out', async () => {
    vi.mocked(api.agentList).mockResolvedValue([agentInfo({ display_name: 'Claude Code', glyph: 'claude', login_command: 'claude auth login', login_found: true, login_problem: 'OAuth token has expired', login_blocks_launch: true, enhanced: 'adapter' })])
    vi.mocked(api.agentLoginState).mockResolvedValue(listed([two[0]!, { ...two[1]!, problem: 'it holds no sign-in right now' }]))
    mount()
    await flush()
    expect(within(claudeRow()).getAllByRole('button', { name: 'Sign in again to Claude Code' }).length).toBeGreaterThan(0)
    expect(within(claudeRow()).queryByRole('button', { name: 'Run Claude Code' })).toBeNull()
  })

  it('offers Sign in on an installed agent with no login, Sign in again beside a signed-out one, and opens the sign-in dialog', async () => {
    vi.mocked(api.agentList).mockResolvedValue([
      agentInfo({ display_name: 'Claude Code', glyph: 'claude', login_command: 'claude auth login', login_found: true, login_problem: 'OAuth token has expired', login_blocks_launch: true }),
      agentInfo({ name: 'codex', display_name: 'Codex', glyph: 'codex', login_command: 'codex login --device-auth', login_found: false }),
    ])
    mount()
    await flush()
    const [claude, codex] = within(screen.getByRole('list', { name: 'Agents' })).getAllByRole('listitem')
    expect(claude!.textContent).toContain('OAuth token has expired')
    fireEvent.click(within(claude!).getByRole('button', { name: 'Sign in again to Claude Code' }))
    expect(useSignInDialog.getState().target).toEqual({ agent: 'claude', mode: 'again' })
    expect(within(codex!).getByRole('button', { name: 'Sign in to Codex' }).className).not.toContain('bg-action')
    expect(within(codex!).getByText(agentLabels.codexLogin)).toBeDefined()
    fireEvent.click(within(codex!).getByRole('button', { name: 'Sign in to Codex' }))
    expect(useSignInDialog.getState().target).toEqual({ agent: 'codex', mode: 'first' })
  })

  it('opens Add login in the sign-in dialog, and puts Sign in again beside a signed-out login', async () => {
    vi.mocked(api.agentLoginState).mockResolvedValue(listed([two[0]!, { ...two[1]!, problem: 'it holds no sign-in right now' }]))
    mount()
    await flush()
    manageLogins()
    const work = screen.getByRole('listitem', { name: 'Login work' })
    expect(work.textContent).toContain('it holds no sign-in right now')
    fireEvent.click(within(work).getByRole('button', { name: 'Sign in again to work' }))
    expect(useSignInDialog.getState().target).toEqual({ agent: 'claude', mode: 'again', login: 'lgn-work0000001', name: 'work' })
    expect(screen.getByRole('listitem', { name: 'Login default' }).textContent).toContain('Your default login, kept in your home.')
    fireEvent.click(within(claudeRow()).getByRole('button', { name: agentLabels.addLogin }))
    expect(useSignInDialog.getState().target).toEqual({ agent: 'claude', mode: 'add' })
  })

  it('shows the sign-in the server lists as running on the Claude Code row, returns to it and cancels it', async () => {
    const signIn = { login_id: 'lgn-spare000001', name: 'spare', ends_at: new Date(Date.now() + 9 * 60_000).toISOString() }
    vi.mocked(api.agentLoginState).mockResolvedValue({ ...listed(two), sign_in: signIn })
    vi.mocked(api.agentLoginResult).mockReturnValue(new Promise<never>(() => {}))
    vi.mocked(api.agentLoginCancel).mockResolvedValue({})
    mount()
    await flush()
    expect(claudeRow().textContent).toContain('Sign-in for spare is still running')
    expect(claudeRow().textContent).toContain('If you do not finish, it stops in about 9 minutes and adds nothing.')
    expect(api.agentLoginResult).toHaveBeenCalledWith('claude', 'lgn-spare000001', expect.any(AbortSignal))
    fireEvent.click(within(claudeRow()).getByRole('button', { name: 'Return to the sign-in' }))
    expect(useSignInDialog.getState().target).toEqual({ agent: 'claude', mode: 'add', login: 'lgn-spare000001', name: 'spare', replaces: null, console: false })
    act(() => useSignInDialog.setState({ target: null }))
    vi.mocked(api.agentLoginState).mockResolvedValue(listed(two))
    fireEvent.click(within(claudeRow()).getByRole('button', { name: 'Cancel sign-in' }))
    expect(api.agentLoginCancel).toHaveBeenCalledWith('claude', 'lgn-spare000001')
    await waitFor(() => expect(claudeRow().textContent).not.toContain('still running'))
  })

  describe('order', () => {
    const three = [
      { id: 'default', name: 'default', kind: 'subscription' as const, automatic: true, position: 0 },
      { id: 'lgn-work0000001', name: 'work', kind: 'subscription' as const, automatic: true, position: 1 },
      { id: 'lgn-console0001', name: 'console', kind: 'console' as const, per_use: true, automatic: false, position: 2 },
    ]
    let served = three
    // Each read answers when the test says, with the logins the server keeps then.
    let reads: ((error?: Error) => void)[] = []
    const answer = (index: number, error?: Error) => act(async () => reads[index]!(error))
    const row = (name: string) => screen.getByRole('listitem', { name: `Login ${name}` })
    const arrows = () => within(screen.getByRole('list', { name: 'Claude Code logins in priority order' })).getAllByRole('button', { name: /^Move / })
    const shownOrder = () => within(screen.getByRole('list', { name: 'Claude Code logins in priority order' })).getAllByRole('listitem').map((item) => item.getAttribute('aria-label'))

    beforeEach(() => {
      served = three
      reads = []
      vi.mocked(api.agentLoginState).mockImplementation(() => new Promise((resolve, reject) => {
        reads.push((error) => (error ? reject(error) : resolve(listed(served.map((login, position) => ({ ...login, position }))))))
      }))
      onTestFinished(() => { vi.mocked(api.agentLoginState).mockResolvedValue(listed(two)) })
    })

    it('keeps the arrows off until a list read after the move lands, and builds the next move on it', async () => {
      let ordered = () => {}
      let switched = () => {}
      vi.mocked(api.agentLoginOrder).mockImplementation((_agent, ids) => new Promise((resolve) => {
        ordered = () => {
          served = ids.map((id) => served.find((login) => login.id === id)!)
          resolve({})
        }
      }))
      vi.mocked(api.agentLoginAutomatic).mockImplementation((_agent, id, on) => new Promise((resolve) => {
        switched = () => {
          served = served.map((login) => (login.id === id ? { ...login, automatic: on } : login))
          resolve({})
        }
      }))
      mount()
      await flush()
      await answer(0)
      manageLogins()
      fireEvent.click(within(row('default')).getByRole('button', { name: 'Move default down' }))
      fireEvent.click(screen.getByRole('switch', { name: 'Automatic, console' }))
      await act(async () => ordered())
      await act(async () => switched())
      expect(reads).toHaveLength(3)
      // The move's read answers last but one, and is dropped for the switch's newer read.
      await answer(1)
      manageLogins()
      expect(shownOrder()).toEqual(['Login default', 'Login work', 'Login console'])
      expect(arrows().every((arrow) => arrow.hasAttribute('disabled'))).toBe(true)
      await answer(2)
      expect(shownOrder()).toEqual(['Login work', 'Login default', 'Login console'])
      expect(within(row('default')).getByRole('button', { name: 'Move default down' })).toHaveProperty('disabled', false)

      fireEvent.click(within(row('default')).getByRole('button', { name: 'Move default down' }))
      expect(api.agentLoginOrder).toHaveBeenLastCalledWith('claude', ['lgn-work0000001', 'lgn-console0001', 'default'])
    })

    it('keeps the read error on the agent when the first login read fails', async () => {
      mount()
      await flush()
      await answer(0, new Error('agent.login.list: connection refused'))
      const alert = within(claudeRow()).getByRole('alert')
      expect(alert.textContent).toContain('agent.login.list: connection refused')
      fireEvent.click(within(alert).getByRole('button', { name: 'Retry' }))
      await answer(1)
      manageLogins()
      expect(shownOrder()).toEqual(['Login default', 'Login work', 'Login console'])
    })

    it('keeps the arrows off with the read error and Retry when the read after a committed move fails', async () => {
      vi.mocked(api.agentLoginOrder).mockImplementation(async (_agent, ids) => {
        served = ids.map((id) => served.find((login) => login.id === id)!)
        return {}
      })
      vi.mocked(api.agentList).mockResolvedValue(['claude', 'pi', 'cursor', 'codex', 'omp'].map((name) => agentInfo({ name })))
      mount()
      await flush()
      await answer(0)
      fireEvent.click(within(claudeRow()).getByRole('button', { name: /^Manage logins, / }))
      const region = screen.getByRole('region', { name: 'Claude Code logins' })
      fireEvent.click(within(row('default')).getByRole('button', { name: 'Move default down' }))
      await waitFor(() => expect(reads).toHaveLength(2))
      await answer(1, new Error('agent.login.list: server unreachable: dial tcp: connection refused'))
      const failed = within(region).getByRole('alert')
      expect(within(claudeRow()).queryByRole('alert')).toBeNull()
      expect(failed.textContent).toContain('Logins not read')
      expect(failed.textContent).toContain('agent.login.list: server unreachable: dial tcp: connection refused')
      expect(shownOrder()).toEqual(['Login default', 'Login work', 'Login console'])
      expect(within(row('default')).queryByRole('status')).toBeNull()
      expect(arrows().every((arrow) => arrow.hasAttribute('disabled'))).toBe(true)

      fireEvent.click(screen.getByRole('button', { name: 'All agents' }))
      manageLogins()
      expect(arrows().every((arrow) => arrow.hasAttribute('disabled'))).toBe(true)
      fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
      await answer(2)
      expect(shownOrder()).toEqual(['Login work', 'Login default', 'Login console'])
      expect(within(row('default')).getByRole('button', { name: 'Move default down' })).toHaveProperty('disabled', false)
    })
  })
})

describe('agent config files', () => {
  const writeText = vi.fn<(text: string) => Promise<void>>()

  beforeEach(() => {
    vi.stubEnv('NEXT_PUBLIC_CLOUDFIELD_AGENT_GUIDES', undefined)
    writeText.mockReset().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
  })

  afterEach(() => {
    vi.unstubAllEnvs()
    Reflect.deleteProperty(navigator, 'clipboard')
    vi.restoreAllMocks()
  })

  async function open() {
    mount()
    await flush()
    fireEvent.click(screen.getByRole('button', { name: /^Agent config files/ }))
    return within(screen.getByRole('region', { name: 'Agent config files' }))
  }

  it('shows the prompt and copies exactly it', async () => {
    const section = await open()
    expect(section.getByLabelText('Prompt').textContent).toBe(configPrompt)
    await act(async () => fireEvent.click(section.getByRole('button', { name: 'Copy prompt' })))
    expect(writeText.mock.calls).toEqual([[configPrompt]])
  })

  it('copies the linked settings prompt in a guide preview', async () => {
    vi.stubEnv('NEXT_PUBLIC_CLOUDFIELD_AGENT_GUIDES', '1')
    const section = await open()
    expect(section.getByLabelText('Prompt').textContent).toBe(settingsPrompt)
    await act(async () => fireEvent.click(section.getByRole('button', { name: 'Copy prompt' })))
    expect(writeText).toHaveBeenCalledExactlyOnceWith(settingsPrompt)
  })

  it('selects the prompt and says so when the clipboard refuses', async () => {
    writeText.mockRejectedValue(new DOMException('Clipboard denied', 'NotAllowedError'))
    const info = vi.spyOn(toast, 'info')
    const section = await open()
    await act(async () => fireEvent.click(section.getByRole('button', { name: 'Copy prompt' })))
    expect(info).toHaveBeenCalledWith('Selected. Press Ctrl+C to copy.')
    expect(window.getSelection()?.toString()).toBe(configPrompt)
  })

  it('opens remote files', async () => {
    const section = await open()
    fireEvent.click(section.getByRole('button', { name: 'Open remote files' }))
    expect(useStore.getState().route).toEqual({ name: 'files', params: { home: 'open' } })
  })
})

describe('named Codex logins', () => {
  const work = { id: 'lgn-work', name: 'work', kind: 'subscription', automatic: false, position: 1 } as const
  const project = { ...work, id: 'lgn-project', name: 'project', kind: 'api_key', per_use: true, position: 2 } as const
  const logins = [{ ...work, id: 'default', name: 'default', kind: undefined }, work, project]

  beforeEach(() => {
    useStore.setState({ identityKey: 'member-a', info: { ...serverInfo, features: ['codex-logins'] }, capabilities: { gateway: 'server', methods: ['*'], ws: ['terminal'] } })
    vi.mocked(api.agentList).mockResolvedValue([agentInfo({ name: 'codex', display_name: 'Codex', login_command: 'codex login --device-auth', api_key_login: true, login_found: false })])
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'codex', logins })
    vi.mocked(api.accountUsage).mockClear().mockResolvedValue({ login: work.id, account_member_id: serverInfo.member.id, providers: [] })
  })

  it('offers Add private login beside Codex and keeps Run with a missing default', async () => {
    mount()
    await flush()
    const add = screen.queryByRole('button', { name: /Add private login/ })
    expect(!!add).toBe(true)
    fireEvent.click(add!)
    expect(useSignInDialog.getState().target).toMatchObject({ agent: 'codex', mode: 'add' })
    expect(screen.getByRole('button', { name: 'Run Codex' })).toBeDefined()
  })

  it('groups Switch account with the default and Add private login with the private count', async () => {
    vi.mocked(api.agentList).mockResolvedValue([agentInfo({
      name: 'codex', display_name: 'Codex', login_found: true, saved_login_kind: 'API key', api_key_login: true,
    })])
    mount()
    const actions = within(await screen.findByRole('group', { name: 'Private Codex logins' }))
    expect(actions.getByRole('button', { name: 'Add private login for Codex' })).toBeDefined()
    expect(actions.getByRole('button', { name: 'Manage private Codex logins, 2' })).toBeDefined()
    const primary = within(screen.getByRole('group', { name: 'Default Codex login' }))
    expect(primary.getByText('Default login / API key')).toBeDefined()
    fireEvent.click(primary.getByRole('button', { name: 'Switch the account of Codex' }))
    expect(useSignInDialog.getState().target).toEqual({ agent: 'codex', mode: 'again', switching: true })
  })

  it('shows private methods, reads only the named ChatGPT meter by ID and confirms removal', async () => {
    vi.mocked(api.accountUsage).mockResolvedValue({
      login: work.id, account_member_id: serverInfo.member.id,
      providers: [{ provider: 'codex', status: 'ok', checked_at: '2026-11-26T10:00:00Z', windows: [{ id: 'primary', label: 'Primary', used_percent: 30 }] }],
    })
    vi.mocked(api.agentLoginRemove).mockClear().mockRejectedValue(new Error('login "work" is in use by your sessions'))
    mount()
    const manage = await screen.findByRole('button', { name: /Manage private Codex logins/ })
    fireEvent.click(manage)
    const panel = within(screen.getByRole('region', { name: 'Private Codex logins' }))
    expect(document.activeElement).toBe(panel.getByRole('heading', { name: 'Private Codex logins' }))
    expect(await panel.findByRole('meter', { name: 'Login work Primary used' })).toHaveProperty('textContent', expect.any(String))
    expect(api.accountUsage).toHaveBeenCalledExactlyOnceWith({ login: work.id })
    expect(panel.getByRole('button', { name: 'New session' })).toBeDefined()
    expect(panel.getByText('API key')).toBeDefined()
    expect(panel.getByText('Billed per use')).toBeDefined()
    expect(panel.queryByRole('switch')).toBeNull()
    expect(panel.queryByRole('button', { name: /Move/ })).toBeNull()
    fireEvent.click(panel.getByRole('button', { name: 'Remove work' }))
    expect(api.agentLoginRemove).not.toHaveBeenCalled()
    const dialog = within(screen.getByRole('alertdialog'))
    expect(dialog.getByText(/does not revoke access at OpenAI/)).toBeDefined()
    fireEvent.click(dialog.getByRole('button', { name: 'Remove' }))
    const warning = await dialog.findByRole('alert')
    expect(warning.textContent).toContain('in use by your sessions')
    expect(warning.textContent).toContain('wait for their sandboxes to be removed')
    expect(api.agentLoginRemove).toHaveBeenCalledWith('codex', work.id)
  })

  it('keeps the default sign-in when a runtime refuses named logins', async () => {
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'codex', logins, added_refused: 'Docker required' })
    mount()
    expect(await screen.findByText('Docker required')).toBeDefined()
    expect(screen.getByRole('button', { name: /Add private login/ })).toHaveProperty('disabled', true)
    expect(screen.queryByRole('button', { name: 'Run Codex' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Sign in to Codex' })).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: /Manage private Codex logins/ }))
    expect(screen.getByRole('button', { name: 'Sign in again to work' })).toHaveProperty('disabled', true)
  })

  it.each(['viewer', 'legacy', 'restricted', 'custom'])('hides private controls for %s', async (reason) => {
    if (reason === 'legacy') useStore.setState({ info: { ...serverInfo, features: ['logins'] } })
    if (reason === 'viewer') useStore.setState({ info: { ...serverInfo, features: ['codex-logins'], member: { ...serverInfo.member, role: 'viewer' } } })
    if (reason === 'restricted') useStore.setState({ capabilities: { gateway: 'remote', methods: ['agent.list'], ws: [] } })
    if (reason === 'custom') vi.mocked(api.agentList).mockResolvedValue([agentInfo({ name: 'codex', source: 'member' })])
    vi.mocked(api.agentLoginState).mockClear()
    mount()
    await flush()
    expect(api.agentLoginState).not.toHaveBeenCalled()
    expect(screen.queryByRole('button', { name: /Add private login|Manage private Codex/ })).toBeNull()
  })
})
