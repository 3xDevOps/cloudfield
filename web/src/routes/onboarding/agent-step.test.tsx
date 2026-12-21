import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { ApiError, type Api } from '@/lib/api'
import { StubSocket } from '@/test/stub-socket'
import { configPrompt } from '@/lib/config-prompt'
import type { GatewayCapabilities } from '@/lib/types'
import { OnboardingRoute } from '@/routes/onboarding'
import { AgentStep } from '@/routes/onboarding/agent-step'
import { FirstRunStep } from '@/routes/onboarding/first-run-step'
import { useStore } from '@/store'
import { closeSignIn, useSignInDialog } from '@/store/sign-in-dialog'
import { capability } from '@/lib/capability'
import {
  agentInfo,
  alice,
  fakeApi,
  serverInfo,
  workspace,
} from '@/test/fixtures'

const localCaps: GatewayCapabilities = {
  gateway: 'local',
  methods: ['*'],
  ws: ['events', 'attach', 'terminal'],
  local: ['link.status', 'link.repo'],
}

function seed(caps: GatewayCapabilities = localCaps) {
  useStore.setState({
    workspaces: { [workspace.id]: workspace },
    activeWorkspace: workspace.id,
    members: { [alice.id]: alice },
    info: serverInfo,
    identityKey: `${window.location.origin}\u0000${serverInfo.tailnet_hostname ?? ''}\u0000${alice.id}`,
    capabilities: caps,
    hydrated: true,
    hydrationError: null,
    route: { name: 'onboarding', params: {} },
    onboardingStep: 'Repository',
    onboardingFurthest: 'Repository',
    onboardingWorkspace: '',
    onboardingRepo: null,
    onboardingFirstRun: { harness: '', task: '' },
  })
}

function renderStep(client: Api, caps: GatewayCapabilities = localCaps) {
  seed(caps)
  const onNext = vi.fn()
  function Host() {
    const [setup, onSetup] = useState('')
    return (
      <AgentStep
        client={client}
        caps={capability(caps)}
        setup={setup}
        onSetup={onSetup}
        onNext={onNext}
        back={setup ? <button type="button" onClick={() => onSetup('')}>Back</button> : null}
      />
    )
  }
  const view = render(<Host />)
  expandConfiguration()
  return { onNext, view }
}

/** The prompt sits behind the step's Agent config files disclosure. */
function expandConfiguration() {
  const trigger = screen.queryByRole('button', { name: /^Agent config files/ })
  if (trigger && trigger.getAttribute('aria-expanded') !== 'true') fireEvent.click(trigger)
}

beforeEach(() => {
  vi.restoreAllMocks()
  useStore.setState(useStore.getInitialState(), true)
  seed()
})

describe('agents step', () => {
  it('keeps setup and agent config files independent of local gateway capabilities', async () => {
    const client = fakeApi({
      agentList: vi.fn(async () => [agentInfo({ display_name: 'Claude Code', installed: false })]),
    })
    renderStep(client, {
      gateway: 'remote',
      methods: ['*'],
      ws: ['events', 'attach'],
      local: ['link.status'],
    })

    expect(await screen.findByText('Claude Code')).toBeDefined()
    expect(screen.getByLabelText('Prompt').textContent).toBe(configPrompt)
    expect(screen.getByRole('button', { name: 'Copy prompt' })).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Set up Claude Code' }))
    expect(await screen.findByRole('button', { name: 'Install Claude Code' })).toBeDefined()
  })

  it('leaves agent config files optional when skipping agent setup', async () => {
    const client = fakeApi()
    const { onNext } = renderStep(client)
    fireEvent.click(screen.getByRole('button', { name: 'Skip for now' }))
    expect(onNext).toHaveBeenCalledTimes(1)
  })
})

describe('the agent the step set up', () => {
  it('opens the setup for one agent and comes back to the list when it is done', async () => {
    const client = fakeApi({
      agentList: vi.fn(async () => [agentInfo({ display_name: 'Claude Code', installed: false, enhanced: 'adapter' })]),
    })
    renderStep(client)
    fireEvent.click(await screen.findByRole('button', { name: 'Set up Claude Code' }))
    expect(await screen.findByRole('radiogroup', { name: 'How sessions show Claude Code' })).toBeDefined()

    vi.mocked(client.agentList).mockResolvedValue([agentInfo({ display_name: 'Claude Code', login_found: true, enhanced: 'adapter' })])
    fireEvent.click(screen.getByRole('button', { name: 'Install Claude Code' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Done' }))

    expect(await screen.findByText('Installed / Login found')).toBeDefined()
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Run Claude Code' }))
    expect(useStore.getState().launchDefaults.claude?.mode).toBe('tui')
  })

  const codex = agentInfo({ name: 'codex', display_name: 'Codex', login_found: false, api_key_login: true, login_command: 'codex login --device-auth' })
  const link = { server_configured: true, linked: true, addr: 'host', user: 'alice', repo: '', link_key: 'link-a' }

  it('blocks key entry from setup after a local relink', async () => {
    useStore.setState({ linkStatus: link })
    const client = fakeApi({
      agentList: vi.fn(async () => [codex]),
      localLinkStatus: vi.fn(async () => ({ ...link, link_key: 'link-b' })),
    })
    renderStep(client)
    fireEvent.click(await screen.findByRole('button', { name: 'Log in Codex' }))
    fireEvent.click(screen.getByRole('button', { name: 'OpenAI API key' }))
    await waitFor(() => expect(client.localLinkStatus).toHaveBeenCalled())
    expect(document.querySelector('input[type=password]')).toBeNull()
    expect((await screen.findByRole('alert')).textContent).toMatch(/confirm the same server and account.*reload/i)
    expect(client.agentLoginApiKey).not.toHaveBeenCalled()
    vi.mocked(client.agentList).mockResolvedValue([{ ...codex, login_found: true }])
    fireEvent.click(screen.getByText('Close', { selector: 'button' }))
    expect((await screen.findByRole('alert')).textContent).toMatch(/confirm the same server and account.*reload/i)
    expect(screen.queryByText('Login found')).toBeNull()
  })

  it('checks a device login finished after Close before replacing it from the same setup', async () => {
    StubSocket.install()
    // An Environment terminal an earlier test left open can reconnect here; only sign-in sockets count.
    const logins = () => StubSocket.opened.filter((socket) => socket.url.includes('tab=login-'))
    useStore.setState({ linkStatus: link })
    const client = fakeApi({
      agentList: vi.fn(async () => [codex]),
      localLinkStatus: vi.fn(async () => link),
      agentLoginCheck: vi.fn().mockResolvedValueOnce({}).mockRejectedValueOnce(new ApiError(409, 'agent.login.check: your Codex login path is in use by your sessions run-test000001 (they hold it until they end and their sandboxes are removed). This includes sessions using your home on another account.', -32003)),
    })
    renderStep(client)
    fireEvent.click(await screen.findByRole('button', { name: 'Log in Codex' }))
    const device = screen.getByRole('button', { name: 'ChatGPT device code' })
    fireEvent.click(device)
    fireEvent.click(await screen.findByRole('button', { name: 'Start device sign-in' }))
    await waitFor(() => expect(logins()).toHaveLength(1))
    fireEvent.click(screen.getByText('Close', { selector: 'button' }))
    await screen.findByText('No login found')
    vi.mocked(client.agentList).mockResolvedValue([{ ...codex, login_found: true }])
    fireEvent.click(device)
    const dialog = within(await screen.findByRole('dialog'))
    const start = await dialog.findByRole('button', { name: 'Start device sign-in' })
    expect(start).toHaveProperty('disabled', true)
    fireEvent.click(dialog.getByRole('checkbox', { name: 'Replace my existing Codex login' }))
    fireEvent.click(start)
    const warning = (await dialog.findByRole('alert')).textContent
    expect(warning).toMatch(/end sessions using your codex login files/i)
    expect(warning).toMatch(/your home.*another account/i)
    expect(warning).not.toContain('run-test000001')
    expect(client.agentLoginCheck).toHaveBeenCalledTimes(2)
    expect(logins()).toHaveLength(1)
  })

  it('saves the Codex key through the opening local link and finishes without the app shell or a terminal', async () => {
    useStore.setState({ linkStatus: link })
    const client = fakeApi({
      agentList: vi.fn(async () => [codex]),
      localLinkStatus: vi.fn(async () => link),
    })
    renderStep(client, { ...localCaps, ws: [] })
    fireEvent.click(await screen.findByRole('button', { name: 'Log in Codex' }))
    expect(screen.getByText('cloudfield agent login codex')).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'OpenAI API key' }))
    const input = await screen.findByLabelText('OpenAI API key', { selector: 'input' })
    fireEvent.change(input, { target: { value: 'fabricated' } })
    vi.mocked(client.agentList).mockResolvedValueOnce([codex]).mockResolvedValue([{ ...codex, login_found: true }])
    fireEvent.click(screen.getByRole('button', { name: 'Save API key' }))
    expect(await screen.findByText('API key saved')).toBeDefined()
    expect(client.agentLoginApiKey).toHaveBeenCalledExactlyOnceWith('fabricated', false, 'link-a')
    expect(client.terminalSocket).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Done' }))
    expect(await screen.findByText('Login found')).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Done' }))
    expect(await screen.findByRole('button', { name: 'Run Codex' })).toBeDefined()
  })

  it('opens the sign-in dialog from a signed-out Claude Code row, leaves Codex on Log in, and reads the list again on close', async () => {
    const signedOut = agentInfo({ display_name: 'Claude Code', login_found: false, login_command: 'claude auth login' })
    const client = fakeApi({ agentList: vi.fn(async () => [signedOut, codex]) })
    renderStep(client)
    expect(await screen.findByRole('button', { name: 'Log in Codex' })).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Sign in to Claude Code' }))
    expect(useSignInDialog.getState().target).toEqual({ agent: 'claude', mode: 'first' })

    vi.mocked(client.agentList).mockResolvedValue([{ ...signedOut, login_found: true }, codex])
    act(() => closeSignIn())
    expect(await screen.findByRole('button', { name: 'Run Claude Code' })).toBeDefined()
  })

  it('keeps Log in for Claude Code on a gateway without a terminal', async () => {
    const client = fakeApi({ agentList: vi.fn(async () => [agentInfo({ display_name: 'Claude Code', login_found: false, login_command: 'claude auth login' })]) })
    renderStep(client, { ...localCaps, ws: ['events', 'attach'] })
    fireEvent.click(await screen.findByRole('button', { name: 'Log in Claude Code' }))
    expect(useSignInDialog.getState().target).toBeNull()
    expect(await screen.findByRole('region', { name: 'Set up Claude Code' })).toBeDefined()
  })

  it('remembers Run as the agent the first run starts on and moves on', async () => {
    const client = fakeApi({
      agentList: vi.fn(async () => [agentInfo({ display_name: 'Claude Code', login_found: true })]),
    })
    const { onNext } = renderStep(client)
    fireEvent.click(await screen.findByRole('button', { name: 'Run Claude Code' }))
    expect(onNext).toHaveBeenCalledTimes(1)
    expect(useStore.getState().launchDefaults.claude).toBeDefined()
  })

  it('starts the first run on the default the server reports when nothing was chosen', async () => {
    const client = fakeApi({
      agentList: vi.fn(async () => [agentInfo({ name: 'codex', display_name: 'Codex', login_found: true, enhanced: 'adapter', enhanced_installed: true, default_mode: 'acp' })]),
    })
    renderStep(client)
    fireEvent.click(await screen.findByRole('button', { name: 'Run Codex' }))
    expect(useStore.getState().launchDefaults.codex?.mode).toBe('acp')
  })

  it('adds a custom agent and opens its setup', async () => {
    const client = fakeApi()
    renderStep(client)
    fireEvent.click(await screen.findByRole('button', { name: 'Add agent…' }))
    vi.mocked(client.agentList).mockResolvedValue([
      agentInfo({ name: 'mycli', display_name: 'mycli', source: 'member', glyph: 'custom', installed: false, install_script: undefined, enhanced: 'native' }),
    ])
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'mycli' } })
    fireEvent.change(screen.getByLabelText('Enhanced command'), { target: { value: 'mycli acp' } })
    fireEvent.click(screen.getByRole('button', { name: 'Add agent' }))

    expect(await screen.findByRole('heading', { name: 'Set up mycli' })).toBeDefined()
    expect(client.agentRegister).toHaveBeenCalledWith({
      name: 'mycli',
      executable: 'mycli',
      tui_args: ['mycli', '{task}'],
      headless_args: ['mycli', '-p', '{task}'],
      acp_args: ['mycli', 'acp'],
    })
  })
})

describe('add agent form', () => {
  it('registers an agent whose command differs from its name, with its mode and login', async () => {
    const client = fakeApi()
    renderStep(client)
    fireEvent.click(await screen.findByRole('button', { name: 'Add agent…' }))
    vi.mocked(client.agentList).mockResolvedValue([
      agentInfo({ name: 'mycursor', display_name: 'mycursor', source: 'member', glyph: 'custom', executable: 'agent' }),
    ])
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'mycursor' } })
    fireEvent.change(screen.getByLabelText('Standard command'), { target: { value: 'agent {task}' } })
    expect((screen.getByLabelText('Background command') as HTMLInputElement).value).toBe('agent -p {task}')
    fireEvent.change(screen.getByLabelText('Enhanced command'), { target: { value: 'agent acp' } })
    fireEvent.change(screen.getByLabelText('Enhanced start mode'), { target: { value: 'agent' } })
    fireEvent.change(screen.getByLabelText('Login file'), { target: { value: '~/.cursor/auth.json' } })
    fireEvent.click(screen.getByRole('button', { name: 'Add agent' }))

    expect(await screen.findByRole('heading', { name: 'Set up mycursor' })).toBeDefined()
    expect(client.agentRegister).toHaveBeenCalledWith({
      name: 'mycursor',
      executable: 'agent',
      tui_args: ['agent', '{task}'],
      headless_args: ['agent', '-p', '{task}'],
      acp_args: ['agent', 'acp'],
      acp_mode: 'agent',
      credential_paths: ['~/.cursor/auth.json'],
    })
  })
})

describe('first run', () => {
  it('points back to the Agent step when no agent is installed', async () => {
    seed()
    const onBackToAgent = vi.fn()
    render(
      <FirstRunStep
        client={fakeApi({ agentList: vi.fn(async () => []) })}
        workspace={workspace}
        onBackToRepository={vi.fn()}
        onBackToAgent={onBackToAgent}
      />,
    )
    expect(await screen.findByText('No agent is installed yet')).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Launch' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Set up an agent' }))
    expect(onBackToAgent).toHaveBeenCalledTimes(1)
  })
})

describe('onboarding route', () => {
  it('reaches the Agent step with the extras collapsed', async () => {
    seed()
    render(<OnboardingRoute params={{}} client={fakeApi()} />)
    fireEvent.click(await screen.findByRole('button', { name: `Use ${workspace.name}` }))
    fireEvent.click(await screen.findByRole('button', { name: 'Link local repository' }))
    fireEvent.change(await screen.findByLabelText('Repository path'), {
      target: { value: '/home/alice/code/myproject' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Add remote' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Continue' }))

    expect(await screen.findByRole('region', { name: 'Agent' })).toBeDefined()
    expect(screen.queryByRole('region', { name: 'Agent config files' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: /^Agent config files/ }))
    expect(screen.getByRole('region', { name: 'Agent config files' })).toBeDefined()
  })
})
