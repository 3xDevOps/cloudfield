import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { AgentSetup } from '@/components/agents/agent-setup'
import { api, type Api } from '@/lib/api'
import type { AgentInfo, AgentInstallResult } from '@/lib/types'
import { useStore } from '@/store'
import { useLaunchDefaults } from '@/store/launch-defaults'
import { agentInfo, fakeApi, serverInfo } from '@/test/fixtures'
import { StubSocket } from '@/test/stub-socket'

beforeEach(() => {
  StubSocket.install()
  useStore.setState(useStore.getInitialState(), true)
  useStore.setState({ capabilities: { gateway: 'local', methods: ['*'], ws: ['terminal'] }, info: serverInfo, hydrated: true })
  useLaunchDefaults.setState({ result: null, error: null })
  vi.spyOn(api, 'launchDefaultsGet').mockResolvedValue({ revision: 0, defaults: {} })
  vi.spyOn(api, 'launchDefaultsSet').mockImplementation(async ({ revision, defaults }) => ({ revision: revision + 1, defaults: defaults ?? {} }))
})

function setUp(agent: AgentInfo, client: Api = fakeApi()) {
  const onDone = vi.fn()
  render(<AgentSetup agent={agent} client={client} onDone={onDone} />)
  return { client, onDone }
}

const press = (name: string) => fireEvent.click(screen.getByRole('button', { name }))
const heading = (name: string | RegExp) => screen.getByRole('heading', { name })
const socket = (kind: 'login' | 'install') => StubSocket.opened.filter((opened) => opened.url.includes(`tab=${kind}-`)).at(-1)!
const opened = async (kind: 'login' | 'install') => {
  await waitFor(() => expect(socket(kind)).toBeDefined())
  const tab = socket(kind)
  act(() => {
    tab.onopen?.()
    tab.onmessage?.({ data: JSON.stringify({ ok: true, has_control: true, cols: 80, rows: 24, replay: 0 }) })
  })
  return tab
}
const print = (tab: StubSocket, text: string) => act(() => tab.onmessage?.({ data: new TextEncoder().encode(text).buffer }))
const exit = (tab: StubSocket) => act(async () => tab.onclose?.({ code: 1000 }))
const typed = (tab: StubSocket) => (tab.frames() as { type?: string; data: string }[]).filter((frame) => frame.type === 'input').map((frame) => frame.data)

describe('signing in on a terminal under the step', () => {
  const pi = agentInfo({ name: 'pi', display_name: 'pi', login_command: 'pi', login_found: false })
  afterEach(() => vi.useRealTimers())

  it('runs the command by itself, with the hint beside it, and waits for no link', async () => {
    setUp(pi)
    expect(document.activeElement).toBe(heading('Sign in'))
    expect(StubSocket.opened).toHaveLength(0)
    press('Sign in to pi')
    const tab = await opened('login')
    expect(typed(tab)).toEqual(['pi; exit\r'])
    const step = screen.getByRole('region', { name: 'Sign in' })
    print(tab, 'pi v1')
    expect(step.textContent).toContain('Use /login in pi to choose a provider.')
    expect(step.textContent).not.toMatch(/Starting the sign-in|Opening a terminal/)
    expect(within(step).getByRole('separator', { name: 'Resize terminal' }).getAttribute('aria-valuenow')).toBe('360')
  })

  it('goes on once a login shows and the terminal is quiet, stopping the agent', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const client = fakeApi({ agentList: vi.fn(async () => [pi]) })
    setUp(pi, client)
    press('Sign in to pi')
    const tab = await opened('login')
    await act(() => vi.advanceTimersByTimeAsync(4000))
    expect(client.agentList).toHaveBeenCalledOnce()
    expect(screen.getByText(/Waiting for your login/)).toBeDefined()

    vi.mocked(client.agentList).mockResolvedValue([{ ...pi, login_found: true }])
    await act(() => vi.advanceTimersByTimeAsync(4000))
    expect(screen.getByText(/The terminal closes once pi is quiet/)).toBeDefined()
    print(tab, 'saving')
    await act(() => vi.advanceTimersByTimeAsync(4000))
    expect(typed(tab)).toEqual(['pi; exit\r'])
    await act(() => vi.advanceTimersByTimeAsync(2000))
    expect(typed(tab).slice(0, 3)).toEqual(['pi; exit\r', '\x03', '\x03'])
    await exit(tab)
    await waitFor(() => expect(document.activeElement).toBe(heading(/^Finish/)))
    expect(screen.queryByRole('separator', { name: 'Resize terminal' })).toBeNull()
  })

  it('says what a check found and how a sign-in without a login ended, then tries again', async () => {
    setUp(pi, fakeApi({ agentList: vi.fn(async () => [pi]) }))
    press('Sign in to pi')
    const first = await opened('login')
    press('Check now')
    expect(await screen.findByText(/No login found yet/)).toBeDefined()
    await exit(first)
    expect((await screen.findByRole('alert')).textContent).toBe('pi ended, but no login was found in your home.')
    press('Try again')
    await waitFor(() => expect(socket('login')).not.toBe(first))
  })

  it('asks the person about omp, whose login directory fills when it starts', async () => {
    const omp = { ...pi, name: 'omp', display_name: 'oh-my-pi', login_command: 'omp' }
    setUp(omp, fakeApi({ agentList: vi.fn(async () => [{ ...omp, login_found: true }]) }))
    press('Sign in to oh-my-pi')
    const tab = await opened('login')
    expect(screen.queryByRole('button', { name: 'Check now' })).toBeNull()
    press('Check again')
    await screen.findByText('Login found')
    expect(screen.queryByRole('heading', { name: 'Sign in , done' })).toBeNull()
    press('I signed in')
    await exit(tab)
    await waitFor(() => expect(document.activeElement).toBe(heading(/^Finish/)))
  })

  it('keeps the keyboard in the terminal when an install ends meanwhile', async () => {
    let answer: (result: AgentInstallResult) => void = () => {}
    const client = fakeApi({
      agentList: vi.fn(async () => [pi]),
      agentInstall: vi.fn(() => new Promise<AgentInstallResult>((resolve) => { answer = resolve })),
    })
    setUp(pi, client)
    press('Install again')
    press('Sign in to pi')
    await opened('login')
    const check = screen.getByRole('button', { name: 'Check now' })
    check.focus()
    await act(async () => answer({ log_tail: '', installed: true, enhanced_installed: false }))
    await waitFor(() => expect(client.agentList).toHaveBeenCalled())
    await act(() => new Promise<void>((resolve) => setTimeout(resolve, 0)))
    expect(document.activeElement).toBe(check)
  })

  it('does not make an agent left without a login the one New session starts with', async () => {
    const { onDone } = setUp(pi)
    await waitFor(() => expect(useLaunchDefaults.getState().result).not.toBeNull())
    press('Finish without signing in')
    expect(onDone).toHaveBeenCalledOnce()
    await waitFor(() => expect(api.launchDefaultsSet).toHaveBeenCalledOnce())
    expect(vi.mocked(api.launchDefaultsSet).mock.calls[0]![0].defaults).toEqual({ agents: { pi: { mode: 'tui' } } })
  })

  it('stops the agent before Cancel closes its terminal', async () => {
    setUp(pi)
    press('Sign in to pi')
    const tab = await opened('login')
    press('Cancel')
    expect(typed(tab)).toEqual(['pi; exit\r', '\x03'])
    expect(screen.getByRole('separator', { name: 'Resize terminal' })).toBeDefined()
    await exit(tab)
    expect(screen.getByRole('button', { name: 'Sign in to pi' })).toBeDefined()
  })

  it('resizes the terminal from the keyboard and remembers the height', async () => {
    setUp(pi)
    press('Sign in to pi')
    await opened('login')
    const grip = screen.getByRole('separator', { name: 'Resize terminal' })
    fireEvent.keyDown(grip, { key: 'ArrowDown' })
    const height = Number(grip.getAttribute('aria-valuenow'))
    expect(height).toBeGreaterThan(360)
    expect(useStore.getState().setupTerminalHeight).toBe(height)
    fireEvent.keyDown(grip, { key: 'Home' })
    expect(grip.getAttribute('aria-valuenow')).toBe(grip.getAttribute('aria-valuemin'))
  })
})

describe('a custom agent', () => {
  const missing = agentInfo({ name: 'mycli', display_name: 'mycli', source: 'member', glyph: 'custom', enhanced: 'none', executable: 'mycli', install_script: undefined, installed: false, login_found: undefined })
  const installed = { ...missing, installed: true }
  const found = (stdout: string) => vi.fn(async () => ({ exit_code: 0, stdout, stderr: '' }))

  it('has no mode to choose, and runs the command given', async () => {
    const client = fakeApi({ agentList: vi.fn(async () => [installed]) })
    setUp(missing, client)
    expect(screen.queryByRole('radiogroup')).toBeNull()
    expect(screen.getByRole('button', { name: 'Run install' }).hasAttribute('disabled')).toBe(true)
    fireEvent.change(screen.getByLabelText('Install command'), { target: { value: ' npm install -g mycli ' } })
    press('Run install')
    const tab = await opened('install')
    expect(typed(tab)).toEqual(['(npm install -g mycli) && exit\r'])
    await exit(tab)
    await waitFor(() => expect(document.activeElement).toBe(heading('Sign in')))
    expect(client.terminalExec).not.toHaveBeenCalled()
  })

  it('keeps several lines, and a comment, apart from the exit', async () => {
    setUp(missing)
    fireEvent.change(screen.getByLabelText('Install command'), { target: { value: "cd '/tmp'\n\tmake install # it's slow!\u0015" } })
    press('Run install')
    expect(typed(await opened('install'))).toEqual([String.raw`(eval $'cd \x27/tmp\x27\n\tmake install # it\x27s slow\x21\x15') && exit` + '\r'])
  })

  it('links an executable that landed elsewhere in the home', async () => {
    const client = fakeApi({ agentList: vi.fn(async () => [missing]), terminalExec: found('home\t/root\t/root\nfound\t/root/go/bin/mycli\t/root/go/bin/mycli\n') })
    setUp(missing, client)
    press('Find installed command')
    const command = 'mkdir -p ~/.local/bin && ln -sf ~/go/bin/mycli ~/.local/bin/mycli'
    expect(await screen.findByText(command)).toBeDefined()
    vi.mocked(client.agentList).mockResolvedValue([installed])
    press('Link it')
    await waitFor(() => expect(document.activeElement).toBe(heading('Sign in')))
    expect(client.terminalExec).toHaveBeenLastCalledWith(command)
    expect(client.envSave).not.toHaveBeenCalled()
  })

  it('wraps one outside the home and saves the Environment with it', async () => {
    const client = fakeApi({ agentList: vi.fn(async () => [missing]), terminalExec: found('home\t/root\t/root\nhere\t/root/.local/bin/mycli\t/opt/mycli/bin/mycli\n') })
    setUp(missing, client)
    press('Find installed command')
    fireEvent.click(await screen.findByRole('button', { name: 'Add it and save' }))
    await waitFor(() => expect(client.envSave).toHaveBeenCalledOnce())
    expect(client.terminalExec).toHaveBeenCalledWith(`mkdir -p ~/.local/bin && rm -f ~/.local/bin/mycli && printf '#!/bin/sh\\nexec %s "$@"\\n' /opt/mycli/bin/mycli > ~/.local/bin/mycli && chmod +x ~/.local/bin/mycli`)
  })

  it('offers a command the install added under another name, and says so when there is nothing', async () => {
    const client = fakeApi({ agentList: vi.fn(async () => [missing]), terminalExec: found('home\t/root\t/root\nadded\t/root/.local/bin/my-cli\t/root/.local/bin/my-cli\n') })
    setUp(missing, client)
    press('Find installed command')
    expect(await screen.findByRole('button', { name: 'Use this one' })).toBeDefined()
    vi.mocked(client.terminalExec).mockResolvedValue({ exit_code: 0, stdout: 'home\t/root\t/root\n', stderr: '' })
    press('Find installed command')
    expect(await screen.findByText(/No command named mycli is on your Environment's PATH either/)).toBeDefined()
  })

  it('wraps one that a link in the home leads out of', async () => {
    const client = fakeApi({ agentList: vi.fn(async () => [missing]), terminalExec: found('home\t/root\t/root\nfound\t/root/.nix-profile/bin/mycli\t/nix/store/x/bin/mycli\n') })
    setUp(missing, client)
    press('Find installed command')
    expect((await screen.findByText(/exec %s/)).textContent).toContain('/root/.nix-profile/bin/mycli > ~/.local/bin/mycli')
  })

  it('ends the shell a failed install left once Check now finds the command', async () => {
    const client = fakeApi({ agentList: vi.fn(async () => [installed]) })
    setUp(missing, client)
    fireEvent.change(screen.getByLabelText('Install command'), { target: { value: 'false' } })
    press('Run install')
    const tab = await opened('install')
    press('Check now')
    await waitFor(() => expect(typed(tab)).toEqual(['(false) && exit\r', '\x15\x04']))
    expect(heading(/^Install/)).toBeDefined()
    expect(screen.getByRole('separator', { name: 'Resize terminal' })).toBeDefined()
    await exit(tab)
    await waitFor(() => expect(document.activeElement).toBe(heading('Sign in')))
  })

  it('asks for a missing Enhanced command instead of saving Standard', async () => {
    const acp = { ...installed, enhanced: 'native' as const, enhanced_installed: false }
    setUp(acp, fakeApi({ agentList: vi.fn(async () => [acp]) }))
    fireEvent.click(screen.getByRole('radio', { name: 'Enhanced' }))
    press('Find installed command')
    expect(await screen.findByText('mycli is installed, but its Enhanced command is not in ~/.local/bin.')).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Done' })).toBeNull()
  })

  it('runs a changed sign-in command as it was written', async () => {
    setUp(installed)
    fireEvent.change(screen.getByLabelText('Command'), { target: { value: 'mycli login "!echo"' } })
    press('Start mycli')
    expect(typed(await opened('login'))).toEqual([String.raw`eval $'mycli login "\x21echo"'; exit` + '\r'])
  })

  it('saves the Environment with a command the install linked from outside the home', async () => {
    const client = fakeApi({ agentList: vi.fn(async () => [missing]), terminalExec: found('home\t/root\t/root\nadded\t/root/.local/bin/my-cli\t/opt/my-cli/my-cli\n') })
    setUp(missing, client)
    press('Find installed command')
    fireEvent.click(await screen.findByRole('button', { name: 'Use this one and save' }))
    await waitFor(() => expect(client.envSave).toHaveBeenCalledOnce())
  })

  it('shows why a link could not be made', async () => {
    const client = fakeApi({ agentList: vi.fn(async () => [missing]), terminalExec: found('home\t/root\t/root\nfound\t/root/bin/mycli\t/root/bin/mycli\n') })
    setUp(missing, client)
    press('Find installed command')
    const link = await screen.findByRole('button', { name: 'Link it' })
    vi.mocked(client.terminalExec).mockResolvedValue({ exit_code: 1, stdout: '', stderr: 'ln: Read-only file system\n' })
    fireEvent.click(link)
    expect((await screen.findByRole('alert')).textContent).toBe('ln: Read-only file system')
  })

  it.each([{ login_found: undefined }, { login_found: false }])('needs no sign-in when the person says so ($login_found)', async ({ login_found }) => {
    const agent = { ...installed, login_found }
    const { onDone } = setUp(agent, fakeApi({ agentList: vi.fn(async () => [agent]) }))
    press('No sign-in needed')
    await waitFor(() => expect(document.activeElement).toBe(heading(/^Finish/)))
    press('Done')
    expect(onDone).toHaveBeenCalledOnce()
  })
})
