import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { SignInDialog } from '@/components/agents/sign-in-dialog'
import { SettingsRoute } from '@/routes/settings'
import { search, visibleEntries } from '@/routes/settings/registry'
import { useStore } from '@/store'
import { useSignInDialog } from '@/store/sign-in-dialog'
import { fakeApi, serverInfo, updateStatus } from '@/test/fixtures'
import { atViewport } from '@/test/viewport'

function seed(methods = ['agent.list', 'agent.install'], ws = ['terminal']) {
  useStore.setState({
    ...useStore.getInitialState(),
    info: serverInfo,
    capabilities: { gateway: 'remote', methods, ws },
    hydrated: true,
    identityKey: 'alice',
    route: { name: 'settings', params: {} },
  }, true)
}

const copilot = { source: 'shipped' as const, name: 'copilot', display_name: 'GitHub Copilot CLI', installed: false, install_script: 'fixture-install' }
const codex = { source: 'shipped' as const, name: 'codex', display_name: 'Codex', installed: true, login_found: false, login_command: 'fixture-login' }
const claude = { source: 'shipped' as const, name: 'claude', display_name: 'Claude Code', installed: true, login_found: true, login_command: 'fixture-login' }

describe('agents settings', () => {
  it('shows each agent with its sign-in state and opens the Agents page', async () => {
    const user = userEvent.setup()
    const client = fakeApi()
    vi.mocked(client.agentList).mockResolvedValue([copilot, codex, claude])
    seed(['agent.list'])
    render(<SettingsRoute params={{ section: 'agents' }} client={client} />)

    const list = await screen.findByRole('list', { name: 'Agents' })
    expect(within(list).getByText('Installed / No default login found')).toBeDefined()
    expect(within(list).getByText('Installed / Login found')).toBeDefined()
    const [missing, signedOut, ready] = within(list).getAllByRole('listitem')
    expect(within(missing).getByRole('button', { name: 'Set up GitHub Copilot CLI' })).toBeDefined()
    expect(within(signedOut).getByRole('button', { name: 'Sign in to Codex' })).toBeDefined()
    expect(within(ready).queryByRole('button')).toBeNull()
    await user.click(screen.getByRole('button', { name: 'Open Agents' }))
    await waitFor(() => expect(useStore.getState().route.name).toBe('agents'))
  })

  it('returns to the setup button on Back and to the refreshed row on Done', async () => {
    const user = userEvent.setup()
    seed(['agent.list', 'agent.install'], [])
    const client = fakeApi()
    vi.mocked(client.agentList).mockResolvedValue([copilot])
    render(<SettingsRoute params={{ section: 'agents' }} client={client} />)

    const setup = { name: 'Set up GitHub Copilot CLI' }
    const button = await screen.findByRole('button', setup)
    button.focus()
    await user.keyboard('{Enter}')
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'All agents' }))
    expect(client.agentInstall).not.toHaveBeenCalled()
    await user.keyboard('{Enter}')
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', setup)))

    await user.keyboard('{Enter}')
    await user.tab()
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Go to installation' }))
    await user.keyboard('{Enter}')
    expect(document.activeElement).toBe(screen.getByRole('heading', { name: 'Install and log in' }))
    expect(client.agentInstall).not.toHaveBeenCalled()
    await user.tab()
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Install GitHub Copilot CLI' }))
    vi.mocked(client.agentList).mockResolvedValue([{ ...copilot, installed: true, login_found: true }])
    await user.keyboard('{Enter}')
    expect(client.agentInstall).toHaveBeenCalledWith('copilot', false)
    await user.click(await screen.findByRole('button', { name: 'Done' }))
    const row = (await screen.findByText('Installed / Login found')).closest('li')!
    expect(within(row).queryByRole('button')).toBeNull()
    expect(document.activeElement).toBe(row)
  })

  it('opens only the requested default login and restores focus after an updated result or a cancellation', async () => {
    const user = userEvent.setup()
    atViewport(320, { pointer: 'coarse' })
    seed()
    const client = fakeApi()
    const problem = { ...claude, login_problem: 'Login expired', login_blocks_launch: true }
    vi.mocked(client.agentList).mockResolvedValue([problem, codex])
    render(<><SettingsRoute params={{ section: 'agents-list' }} client={client} /><SignInDialog client={client} /></>)

    await screen.findByText('Login expired')
    expect(useSignInDialog.getState().target).toBeNull()
    const again = { name: 'Sign in again to Claude Code' }
    await user.click(screen.getByRole('button', again))
    expect(useSignInDialog.getState().target).toEqual({ agent: 'claude', mode: 'again' })
    await user.click(await screen.findByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', again)))

    await user.click(screen.getByRole('button', { name: 'Sign in to Codex' }))
    expect(useSignInDialog.getState().target).toEqual({ agent: 'codex', mode: 'first' })
    await screen.findByRole('button', { name: 'Start device sign-in' })
    vi.mocked(client.agentList).mockResolvedValue([problem, { ...codex, login_found: true }])
    await user.keyboard('{Escape}')
    const row = (await screen.findByText('Installed / Login found')).closest('li')!
    expect(document.activeElement).toBe(row)
    expect(within(row).queryByRole('button')).toBeNull()
    expect(vi.mocked(client.agentList).mock.calls.every((args) => args.length === 0)).toBe(true)
    expect(client.agentLoginAdd).not.toHaveBeenCalled()
    expect(client.agentLoginApiKey).not.toHaveBeenCalled()
  })

  it('keeps the Codex key method available without a terminal when both sides offer it', async () => {
    const user = userEvent.setup()
    seed(['agent.list', 'agent.login.api_key'], [])
    const client = fakeApi()
    vi.mocked(client.agentList).mockResolvedValue([{ ...codex, api_key_login: true, login_command: undefined }])
    render(<><SettingsRoute params={{ section: 'agents' }} client={client} /><SignInDialog client={client} /></>)
    await user.click(await screen.findByRole('button', { name: 'Sign in to Codex' }))
    expect(await screen.findByText('cloudfield agent login codex')).toBeDefined()
    await user.click(screen.getByRole('radio', { name: 'OpenAI API key' }))
    expect(screen.getByRole('button', { name: 'Save API key' })).toBeDefined()
    await user.keyboard('{Escape}')
    expect(client.agentLoginApiKey).not.toHaveBeenCalled()
  })

  it('gives CLI recovery on a list-only gateway and never invents an agent command for a custom agent', async () => {
    const user = userEvent.setup()
    seed(['agent.list'], [])
    useStore.setState({ update: updateStatus({ update_command: 'cfd update' }) })
    const client = fakeApi()
    vi.mocked(client.agentList).mockResolvedValue([
      copilot, { ...codex, api_key_login: true }, { source: 'member', name: 'custom', installed: false },
    ])
    render(<SettingsRoute params={{ section: 'agents' }} client={client} />)
    const list = within(await screen.findByRole('list', { name: 'Agents' }))
    expect(list.getByText('cfd agent add copilot')).toBeDefined()
    expect(list.queryByText(/agent add custom/)).toBeNull()
    expect(list.getByText('cfd terminal')).toBeDefined()
    expect(list.queryByRole('button', { name: /Set up|Sign in/ })).toBeNull()
    await user.click(list.getByRole('button', { name: /Sign-in options.*Codex/ }))
    await user.click(screen.getByRole('button', { name: 'Go to sign-in' }))
    expect(document.activeElement).toBe(screen.getByRole('heading', { name: 'Codex sign-in' }))
    expect(screen.getByText('cfd agent login codex')).toBeDefined()
    expect(screen.getByText('cfd agent login codex --with-api-key')).toBeDefined()
    expect(useSignInDialog.getState().target).toBeNull()
  })

  it('keeps older login instructions reachable without assuming an absent status needs action', async () => {
    const user = userEvent.setup()
    seed(['agent.list'], [])
    const client = fakeApi()
    vi.mocked(client.agentList).mockResolvedValue([
      { ...claude, login_found: false, login_command: undefined },
      { ...codex, login_found: undefined },
      { ...copilot, installed: undefined },
    ])
    render(<SettingsRoute params={{ section: 'agents' }} client={client} />)
    const list = within(await screen.findByRole('list', { name: 'Agents' }))
    expect(list.getByText('Installed / No default login found')).toBeDefined()
    expect(list.getAllByRole('button')).toHaveLength(1)
    expect(list.getByText('Installed')).toBeDefined()
    expect(list.getByText('Installation unknown')).toBeDefined()
    await user.click(list.getByRole('button', { name: /Sign-in options.*Claude Code/ }))
    await user.click(screen.getByRole('button', { name: 'Go to sign-in' }))
    expect(document.activeElement).toBe(screen.getByRole('heading', { name: 'Install and log in in your environment' }))
    expect(screen.getByText(/cloudfield terminal claude/)).toBeDefined()
    expect(useSignInDialog.getState().target).toBeNull()
    await act(async () => useStore.setState({ identityKey: 'bob' }))
    expect(screen.queryByRole('button', { name: 'All agents' })).toBeNull()
  })

  it('draws the cached list at once but waits for current status before offering a recovery, including after a failed read', async () => {
    const user = userEvent.setup()
    seed()
    useStore.getState().setAgentList('alice', [codex])
    const client = fakeApi()
    vi.mocked(client.agentList).mockRejectedValueOnce(new Error('agent.list failed')).mockResolvedValue([
      { ...codex, login_found: true }, { ...claude, login_problem: 'Authentication required' },
    ])
    render(<SettingsRoute params={{ section: 'agents' }} client={client} />)
    // The list read last time shows at once, without its actions.
    expect(screen.getByText('Codex')).toBeDefined()
    expect(screen.queryByText('Loading agents…')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Sign in to Codex' })).toBeNull()
    expect((await screen.findByRole('alert')).textContent).toContain('agent.list failed')
    await user.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('Sign-in refused')).toBeDefined()
    expect(screen.getByRole('button', { name: 'Sign in again to Claude Code' })).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Sign in to Codex' })).toBeNull()
  })

  it('is found by searching for sign in, login or Claude, and absent without agent.list', () => {
    const gates = (methods: string[]) => ({
      cap: { hasMethod: (m: string) => methods.includes(m), hasLocal: () => false, hasWS: () => false },
      admin: false, assistant: false, onboarding: false, member: true, workspace: true,
    }) as unknown as Parameters<typeof visibleEntries>[0]
    const shown = visibleEntries(gates(['agent.list']))
    for (const query of ['sign in', 'login', 'claude', 'agents', 'install', 'set up', 'setup', 'GitHub Copilot CLI', 'signed out', 'sign in again']) {
      expect(search(query, shown).map((entry) => entry.id), query).toContain('agents-list')
    }
    expect(visibleEntries(gates([])).some((entry) => entry.category === 'agents')).toBe(false)
  })
})
