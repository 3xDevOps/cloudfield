import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { toast } from 'sonner'
import { api, ApiError } from '@/lib/api'
import { SessionFailureCallout } from '@/routes/run/session-failure'
import type { RunShells } from '@/routes/run/shells'
import { useStore } from '@/store'
import { useSignInDialog } from '@/store/sign-in-dialog'
import type { AcpSession } from '@/store/sessions'
import { agentInfo, run, runRecords, serverInfo } from '@/test/fixtures'
import { atViewport } from '@/test/viewport'

const namedCodex = { harness: 'codex', account_login: 'lgn-work0000001', account_login_name: 'work' }

beforeEach(() => {
  useStore.setState({ capabilities: { gateway: 'local', methods: ['*'], ws: ['terminal'] } })
  useSignInDialog.setState({ target: null })
})

afterEach(() => {
  vi.restoreAllMocks()
})

function signedOutSession(agentCommand?: string): AcpSession {
  return {
    turns: [],
    live: true,
    control: { has_control: true, control_session_id: 'session-1', control_generation: 2 },
    state: {
      auth: { authStatus: { kind: 'none' } },
      auth_methods: [{ id: 'login', name: 'Log in', type: 'terminal', args: ['--cli'] }],
      ...(agentCommand ? { agent_command: agentCommand } : {}),
    },
  } as unknown as AcpSession
}

function renderCallout(session: AcpSession, over: Parameters<typeof run>[0] = {}, switchable = false) {
  const record = runRecords(run({ id: 'run_1', harness: 'claude', status: 'running', ...over })).run_1!
  useStore.setState({ acpSessions: { run_1: session } })
  const shells = {
    canAdd: true,
    open: vi.fn(async () => ({ terminal_id: 'tab-1', incarnation: 'shell-1' })),
  } as unknown as RunShells
  const nav = { go: vi.fn(), reveal: vi.fn(), focusComposer: vi.fn(), focusRequest: vi.fn() }
  return render(<SessionFailureCallout run={record} session={session} switchable={switchable} shells={shells} nav={nav} />)
}

describe('terminal login', () => {
  it('types the ACP server command with the method args, not the agent name', async () => {
    const input = vi.spyOn(api, 'devTerminalInput').mockResolvedValue({ accepted: true })
    renderCallout(signedOutSession('claude-agent-acp'))
    fireEvent.click(screen.getByRole('button', { name: 'Log in' }))
    await waitFor(() => expect(input).toHaveBeenCalledWith(expect.objectContaining({ text: 'claude-agent-acp --cli' })))
  })

  it('types nothing when the server names no ACP command', async () => {
    const input = vi.spyOn(api, 'devTerminalInput').mockResolvedValue({ accepted: true })
    renderCallout(signedOutSession())
    fireEvent.click(screen.getByRole('button', { name: 'Log in' }))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Log in' })).toBeDefined())
    expect(input).not.toHaveBeenCalled()
  })
})

describe('signed-out login', () => {
  const primaries = () => screen.getAllByRole('button').filter((button) => button.classList.contains('bg-action')).map((button) => button.textContent)
  const problem = '~/.claude/.credentials.json: Claude OAuth access token is missing or invalid'

  it("says the account's login is signed out, shows the problem and signs it in again in place", () => {
    useStore.setState({ info: serverInfo, agentList: { identity: null, agents: [agentInfo({ display_name: 'Claude Code', login_problem: problem, login_blocks_launch: true })] }, route: { name: 'run', params: { runId: 'run_1' } } })
    renderCallout(signedOutSession())
    expect(screen.getByText('Claude Code is signed out')).toBeDefined()
    expect(screen.getByText(/Sign in again, or log in from a terminal in this session/)).toBeDefined()
    expect(screen.getByText(problem)).toBeDefined()
    expect(screen.getByRole('button', { name: 'Log in' })).toBeDefined()
    expect(primaries()).toEqual(['Sign in again'])
    fireEvent.click(screen.getByRole('button', { name: 'Sign in again' }))
    expect(useSignInDialog.getState().target).toEqual({ agent: 'claude', mode: 'again' })
    expect(useStore.getState().route.name).toBe('run')
  })

  it("signs the added login the session runs on in again, for sessions started afterwards, without the default login's diagnosis", () => {
    useStore.setState({ info: serverInfo, agentList: { identity: null, agents: [agentInfo({ display_name: 'Claude Code', login_problem: problem, login_blocks_launch: true })] } })
    renderCallout(signedOutSession(), { account_login: 'lgn-work0000001', account_login_name: 'work' })
    expect(screen.getByText("Claude Code's sign-in to work was refused")).toBeDefined()
    expect(screen.queryByText('Claude Code is signed out')).toBeNull()
    expect(screen.queryByText(problem)).toBeNull()
    expect(screen.getByText(/^This session keeps its old sign-in until it ends\. Sign in to work again, then start a new session on work, or log in from a terminal in this session and send your message again\.$/)).toBeDefined()
    expect(primaries()).toEqual(['Sign in to work again'])
    fireEvent.click(screen.getByRole('button', { name: 'Sign in to work again' }))
    expect(useSignInDialog.getState().target).toEqual({ agent: 'claude', mode: 'again', login: 'lgn-work0000001', name: 'work' })
  })

  it('reads no login list for a healthy session on an added login', async () => {
    const state = vi.spyOn(api, 'agentLoginState')
    useStore.setState({ info: serverInfo, agentList: null })
    const healthy = { turns: [], live: true, control: { has_control: true, control_session_id: 'session-1', control_generation: 2 }, state: {} } as unknown as AcpSession
    renderCallout(healthy, { account_login: 'lgn-work0000001', account_login_name: 'work' })
    await act(async () => {})
    expect(state).not.toHaveBeenCalled()
  })

  it('offers no Sign in to <name> again where this server refuses added logins, and says why', async () => {
    const refused = "session VMs cannot verify an added login's mounts yet"
    const state = vi.spyOn(api, 'agentLoginState').mockResolvedValue({ agent: 'claude', logins: [], added_refused: refused })
    useStore.setState({ info: serverInfo, agentList: null })
    renderCallout(signedOutSession(), { account_login: 'lgn-work0000001', account_login_name: 'work' })
    expect(await screen.findByText(refused)).toBeDefined()
    expect(state).toHaveBeenCalledWith('claude')
    expect(screen.queryByRole('button', { name: 'Sign in to work again' })).toBeNull()
    expect(screen.getByText(/^Log the agent in from a terminal in this session, then send your message again\.$/)).toBeDefined()
    expect(primaries()).toEqual(['Log in'])
  })

  it("sends a refused session on a teammate's added login to its owner's Sign in again and a new session, not to the CLI", () => {
    useStore.setState({ info: serverInfo, agentList: { identity: null, agents: [agentInfo({ display_name: 'Claude Code', login_problem: problem })] } })
    renderCallout(signedOutSession(), { account_member_id: 'mem_bob', account_login: 'lgn-work0000001', account_login_name: 'work' })
    expect(screen.getByText("Claude Code's sign-in to work was refused")).toBeDefined()
    expect(screen.queryByRole('button', { name: /^Sign in/ })).toBeNull()
    expect(screen.getByText(/^This session signs in with another member's login work\. Its owner signs it in again with Sign in again on its row on their Agents page; this session keeps its old sign-in until it ends, so start a new session after that\.$/)).toBeDefined()
    expect(screen.queryByText(/cloudfield agent login/)).toBeNull()
  })

  it('offers no Sign in again where the gateway serves no terminal', () => {
    useStore.setState({ info: serverInfo, agentList: null, capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    renderCallout(signedOutSession())
    expect(screen.queryByRole('button', { name: 'Sign in again' })).toBeNull()
    expect(primaries()).toEqual(['Log in'])
  })

  it("offers no Sign in again for a run on another member's account", () => {
    useStore.setState({ info: serverInfo, agentList: { identity: null, agents: [agentInfo({ login_problem: problem })] } })
    const record = runRecords(run({ id: 'run_1', harness: 'claude', status: 'running', account_member_id: 'mem_bob' })).run_1!
    useStore.setState({ acpSessions: { run_1: signedOutSession() } })
    const shells = { canAdd: true, open: vi.fn() } as unknown as RunShells
    render(<SessionFailureCallout run={record} session={signedOutSession()} switchable={false} shells={shells} nav={{ go: vi.fn(), reveal: vi.fn(), focusComposer: vi.fn(), focusRequest: vi.fn() }} />)
    expect(screen.queryByRole('button', { name: 'Sign in again' })).toBeNull()
    expect(screen.getByText('The agent is not signed in')).toBeDefined()
    expect(screen.getByText(/This session signs in with another member's account\. They sign in again on their Agents page or with/).textContent).toContain('cloudfield agent login claude')
  })
})

describe('Codex sign-in recovery', () => {
  beforeEach(() => {
    useStore.setState({ info: serverInfo, agentList: null })
    vi.spyOn(api, 'agentLoginState').mockResolvedValue({ agent: 'codex', logins: [] })
    vi.spyOn(api, 'agentLoginList').mockResolvedValue([])
  })

  it.each([
    [undefined, 'cloudfield agent login codex --as work --replace'],
    [true, 'cloudfield agent login codex --as work --replace --with-api-key'],
  ] as const)('copies only the owner’s replacement command (per use %s)', async (perUse, command) => {
    atViewport(360, { pointer: 'coarse' })
    const user = userEvent.setup()
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    const session = signedOutSession('codex')
    session.state!.auth!.authStatus!.label = 'Authentication required'
    const view = renderCallout(session, { ...namedCodex, account_login_per_use: perUse })
    expect(api.agentLoginState).not.toHaveBeenCalled()
    expect(screen.queryByRole('button', { name: /Sign in|Log in|Open a terminal/ })).toBeNull()
    expect(view.container.textContent).not.toMatch(/Log in|terminal in this session/)
    const button = screen.getByRole('button', { name: 'Copy sign-in command' })
    expect(screen.getByRole('button', { name: /Codex sign-in failed for login work/ }).querySelector('code')?.textContent).toBe('work')
    expect(screen.getByLabelText('Sign-in command').textContent).toBe(command)
    button.focus()
    await user.keyboard('{Enter}')
    expect(copy).toHaveBeenCalledExactlyOnceWith(command)
    expect(screen.getByRole('button', { name: 'Copied' })).toBeDefined()
    expect(screen.getByText('Authentication required', { selector: 'pre' }).closest('[hidden]')).toBeNull()
    expect(view.container.textContent).toMatch(/End .*sessions.*free their sandboxes.*--replace.*[Ss]tart a new session.*--login work/)
  })

  it('selects only the command for manual copying with a maximum length name', async () => {
    const user = userEvent.setup()
    vi.spyOn(navigator.clipboard, 'writeText').mockRejectedValue(new Error('clipboard unavailable'))
    const name = 'a'.repeat(32)
    renderCallout(signedOutSession(), { ...namedCodex, account_login_name: name })
    await user.click(screen.getByRole('button', { name: 'Copy sign-in command' }))
    expect(window.getSelection()?.toString()).toBe(`cloudfield agent login codex --as ${name} --replace`)
  })

  it.each([undefined, 'work; echo bad', 'default', namedCodex.account_login])('avoids guessing a replacement command for name %s', (name) => {
    renderCallout(signedOutSession(), { ...namedCodex, account_login_name: name })
    expect(screen.getByText('cloudfield agent logins codex --json')).toBeDefined()
    expect(screen.queryByText(/--as |--login /)).toBeNull()
    expect(screen.queryByRole('button', { name: /copy/i })).toBeNull()
  })

  it('refers another member to the owner without a command or private lookup', () => {
    const view = renderCallout(signedOutSession(), { ...namedCodex, member_id: 'mem_bob', account_member_id: 'mem_bob' })
    expect(api.agentLoginState).not.toHaveBeenCalled()
    expect(api.agentLoginList).not.toHaveBeenCalled()
    expect(screen.queryByRole('button', { name: /copy/i })).toBeNull()
    expect(screen.getByText(/ask .*owner/i).closest('[hidden]')).toBeNull()
    expect(view.container.textContent).not.toMatch(/cloudfield agent|Log in|Sign in again|Open a terminal/)
  })

  it('still opens the default Codex dialog', () => {
    renderCallout(signedOutSession(), { harness: 'codex', account_login: 'default' })
    fireEvent.click(screen.getByRole('button', { name: 'Sign in again' }))
    expect(useSignInDialog.getState().target).toEqual({ agent: 'codex', mode: 'again' })
  })
})

describe('refused sign-in', () => {
  it("does not repeat the agent's refusal, which the failure already quotes", () => {
    const refusal = 'the agent refused: Authentication required'
    useStore.setState({ info: serverInfo, agentList: { identity: null, agents: [agentInfo({ display_name: 'Claude Code', login_problem: refusal })] } })
    renderCallout(signedOutSession())
    expect(screen.getByText("Claude Code's sign-in was refused")).toBeDefined()
    expect(screen.queryByText(refusal)).toBeNull()
  })
})

describe('a launched session whose agent failed to start', () => {
  const ack = { ok: true as const, seq: 0, replay: 0, epoch: 0, has_control: false }
  const failed = (description: string, title = 'Enhanced agent failed') => {
    useStore.setState({ acpSessions: {}, agentList: null, info: serverInfo })
    const store = useStore.getState()
    store.acpAck('run_1', { ...ack, live: false, starting: true })
    store.acpAck('run_1', { ...ack, seq: 1, replay: 1, live: false })
    store.acpFrames('run_1', [{ seq: 1, item: { seq: 1, epoch: 0, time: '2026-11-27T10:00:00Z', turn: 0, kind: 'notice', notice: { severity: 'error', title, description } } }])
    return useStore.getState().acpSessions.run_1!
  }

  it('offers a retry and Standard under the real error', () => {
    renderCallout(failed('start the agent: exec: "claude-agent-acp": executable file not found in $PATH'))
    expect(screen.getByText('Enhanced agent failed')).toBeDefined()
    expect(screen.getByText(/executable file not found in \$PATH/, { selector: 'pre' })).toBeDefined()
    for (const name of ['Retry Enhanced', 'Open in Standard']) expect(screen.getByRole('button', { name })).toBeDefined()
  })

  it('retries by pausing and resuming an awake session, and by waking a sleeping one', async () => {
    const pause = vi.spyOn(api, 'runPause').mockResolvedValue(undefined as never)
    const resume = vi.spyOn(api, 'runResume').mockResolvedValue(undefined as never)
    const session = failed('the agent exited: exit status 1', 'Enhanced agent exited')
    const awake = renderCallout(session)
    fireEvent.click(screen.getByRole('button', { name: 'Retry Enhanced' }))
    await waitFor(() => expect(resume).toHaveBeenCalledTimes(1))
    expect(pause).toHaveBeenCalledTimes(1)
    awake.unmount()
    renderCallout(session, { asleep_since: '2026-11-27T10:05:00Z' })
    fireEvent.click(screen.getByRole('button', { name: 'Retry Enhanced' }))
    await waitFor(() => expect(resume).toHaveBeenCalledTimes(2))
    expect(pause).toHaveBeenCalledTimes(1)
  })

  it('says in shown words what wakes a sleeping session, and nothing of it for one that is awake', () => {
    const session = failed('the agent exited: exit status 1', 'Enhanced agent exited')
    const both = 'Retry Enhanced and Resume both wake the session and start the agent again.'
    const one = 'Retry Enhanced wakes the session and starts the agent again.'
    useStore.setState({ info: { member: { id: 'mem_admin', role: 'admin' } } } as never)
    const awake = renderCallout(session)
    expect(screen.queryByText(/wakes? the session/)).toBeNull()
    awake.unmount()
    const asleep = renderCallout(session, { asleep_since: '2026-11-27T10:05:00Z' })
    expect(screen.getByText(both).hidden).toBe(false)
    asleep.unmount()
    // The sleep line offers no Resume to a member who cannot steer.
    useStore.setState({ info: { member: { id: 'mem_viewer', role: 'viewer' } } } as never)
    renderCallout(session, { asleep_since: '2026-11-27T10:05:00Z' })
    expect(screen.getByText(one)).toBeDefined()
    expect(screen.queryByText(both)).toBeNull()
  })

  it('offers Retry Enhanced for a lost connection even without an agent exit status', () => {
    renderCallout(failed('The keeper did not report an exit.', 'Agent connection lost'), { sandbox: { state: 'awake' } })
    expect(screen.getByRole('button', { name: 'Retry Enhanced' })).toBeDefined()
  })

  it('leaves a session with no sandbox, or one starting, to the sandbox line under it', () => {
    const session = failed('the agent exited: signal: killed', 'Enhanced agent exited')
    for (const sandbox of [{ state: 'none', error: 'setup script exited with code 1' }, { state: 'starting', step: 'Running setup' }] as const) {
      const view = renderCallout(session, { sandbox })
      expect(view.container.textContent).toBe('')
      view.unmount()
    }
    renderCallout(session, { sandbox: { state: 'awake' } })
    expect(screen.getByText('Enhanced agent exited')).toBeDefined()
  })

  it('leaves a conversation the agent did not restore to its own form, and keeps the sign-in steps there', () => {
    const lost = 'open the agent conversation: restore conversation sess-1: Session not found'
    const view = renderCallout(failed(lost, 'Conversation not restored'), { conversation_error: lost })
    expect(view.container.textContent).toBe('')
    view.unmount()
    const refused = 'open the agent conversation: restore conversation sess-1: Authentication required'
    renderCallout(failed(refused, 'Conversation not restored'), { conversation_error: refused })
    expect(screen.getByText('The agent is not signed in')).toBeDefined()
    expect(screen.getByText(/then choose Retry\./)).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Retry Enhanced' })).toBeNull()
  })

  it('offers the sign-in steps when the agent refused the login', () => {
    renderCallout(failed('the agent refused: Authentication required; sign in again on the Agents page'))
    expect(screen.getByText('The agent is not signed in')).toBeDefined()
    expect(screen.getByText(/Authentication required; sign in again on the Agents page/, { selector: 'pre' })).toBeDefined()
    expect(screen.getByText(/then choose Retry Enhanced/)).toBeDefined()
    for (const name of ['Sign in again', 'Open a terminal', 'Retry Enhanced']) expect(screen.getByRole('button', { name })).toBeDefined()
  })

  it('keeps the full Codex error without offering an in-session login', () => {
    const refusal = 'open the agent conversation: Authentication required'
    renderCallout(failed(refusal), namedCodex)
    expect(screen.getByText(refusal, { selector: 'pre' }).closest('[hidden]')).toBeNull()
    expect(screen.queryByRole('button', { name: /Sign in|Open a terminal/ })).toBeNull()
  })

  it("shows the title and the agent's error on one row, the steps behind its arrow, and opens the added-login steps", () => {
    const panel = (row: HTMLElement) => document.getElementById(row.getAttribute('aria-controls')!)!
    let view = renderCallout(failed('start the agent: exit status 1\nstderr: spawn claude-code-acp ENOENT'))
    let row = screen.getByRole('button', { name: /^Enhanced agent failed \/ start the agent: exit status 1\sstderr: spawn claude-code-acp ENOENT$/ })
    expect(row.getAttribute('aria-expanded')).toBe('false')
    expect(panel(row).hidden).toBe(true)
    fireEvent.click(row)
    expect(panel(row).hidden).toBe(false)
    expect(panel(row).querySelector('pre')!.textContent).toBe('start the agent: exit status 1\nstderr: spawn claude-code-acp ENOENT')
    expect(row.textContent).toBe('Enhanced agent failed')
    for (const name of ['Retry Enhanced', 'Open in Standard']) expect(screen.getByRole('button', { name })).toBeDefined()
    view.unmount()

    view = renderCallout(failed('the agent refused: Authentication required'))
    row = screen.getByRole('button', { name: 'The agent is not signed in / the agent refused: Authentication required' })
    expect(panel(row).hidden).toBe(true)
    expect(screen.getByRole('button', { name: 'More sign-in actions' })).toBeDefined()
    expect(panel(row).textContent).toContain('Log the agent in from a terminal in this session, then choose Retry Enhanced.')
    view.unmount()

    renderCallout(signedOutSession(), { account_login: 'lgn-work0000001', account_login_name: 'work' })
    row = screen.getByRole('button', { name: /'s sign-in to work was refused$/ })
    expect(row.getAttribute('aria-expanded')).toBe('true')
    expect(panel(row).hidden).toBe(false)
    expect(panel(row).textContent).toContain('This session keeps its old sign-in until it ends.')
  })

  it("quotes the error's Error: line on the row, else its start, and keeps the whole error behind the arrow", () => {
    const error = `start the agent: the agent's ACP server exited with code 1; stderr: node:internal/modules/cjs/loader:1228\n  throw err;\n  ^\n\nError: Cannot find module '/usr/local/lib/node_modules/@zed-industries/claude-code-acp/dist/index.js'\n    at Module._resolveFilename (node:internal/modules/cjs/loader:1225:15)`
    const view = renderCallout(failed(error))
    const row = screen.getByRole('button', { name: "Enhanced agent failed / Error: Cannot find module '/usr/local/lib/node_modules/@zed-industries/claude-code-acp/dist/index.js'" })
    expect(document.getElementById(row.getAttribute('aria-controls')!)!.querySelector('pre')!.textContent).toBe(error)
    view.unmount()

    renderCallout(failed('start the agent: exec: "claude-agent-acp": executable file not found in $PATH'))
    expect(screen.getByRole('button', { name: 'Enhanced agent failed / start the agent: exec: "claude-agent-acp": executable file not found in $PATH' })).toBeDefined()
  })

  it.each([{}, namedCodex])("quotes the agent's own words for a refused turn, not the error the call wrapped them in (%o)", (over) => {
    const view = renderCallout(failed('acphost: session/prompt: {"code":-32000,"message":"Authentication required"}', 'Prompt failed'), over)
    expect(screen.getByText('Authentication required', { selector: 'pre' })).toBeDefined()
    expect(view.container.textContent).not.toMatch(/acphost|session\/prompt|-32000|[{}"]/)
  })

  const advice = "; Ada's Claude Code login may be signed out. Sign in: cloudfield terminal, then claude's own sign-in."
  const shown = () => document.querySelector('pre')?.textContent

  it('quotes the agent and keeps the advice after it for a conversation the agent refused to open', () => {
    renderCallout(failed('open the agent conversation: acphost: session/new: {"code":-32000,"message":"Authentication required"}' + advice))
    expect(shown()).toBe('open the agent conversation: Authentication required' + advice)
  })

  it('reads both refusals of a conversation whose load failed before the agent refused a new one', () => {
    renderCallout(failed('open the agent conversation: acphost: session/load: {"code":-32603,"message":"load broke"}\nacphost: session/new: {"code":-32000,"message":"Authentication required"}' + advice))
    expect(shown()).toBe('open the agent conversation: load broke\nAuthentication required' + advice)
  })

  it("keeps an exit's code and everything the agent printed, JSON included", () => {
    const exit = `the agent's ACP server exited with code 1; stderr: not logged in\n{"message":"shutting down"}`
    renderCallout(failed(exit, 'Enhanced agent exited'))
    expect(shown()).toBe(exit)
  })

  it('keeps a refusal with no JSON in it as the server wrote it', () => {
    renderCallout(failed('open the agent conversation: not logged in'))
    expect(screen.getByText('open the agent conversation: not logged in', { selector: 'pre' })).toBeDefined()
  })

  it('keeps "send your message again" for a refused turn on an agent that is asleep', () => {
    useStore.setState({ acpSessions: {}, agentList: null, info: serverInfo })
    const store = useStore.getState()
    store.acpAck('run_1', { ...ack, seq: 1, replay: 1, live: false })
    store.acpFrames('run_1', [{ seq: 1, item: { seq: 1, epoch: 0, time: '2026-11-27T10:00:00Z', turn: 0, kind: 'notice', notice: { severity: 'error', title: 'Prompt failed', description: 'Authentication required' } } }])
    renderCallout(useStore.getState().acpSessions.run_1!)
    expect(screen.getByText(/then send your message again/)).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Retry Enhanced' })).toBeNull()
  })
})

// The dialog's button is there, disabled, until the close check answers.
async function startStandard() {
  const start = await screen.findByRole<HTMLButtonElement>('button', { name: 'Start a Standard session' })
  await waitFor(() => expect(start.disabled).toBe(false))
  fireEvent.click(start)
}

describe('open in Standard', () => {
  const adapterFailure = { turns: [{ items: [{ kind: 'notice', notice: { title: 'Enhanced agent failed', description: 'The adapter exited' } }] }], live: false } as unknown as AcpSession
  const namedKey = { ...namedCodex, account_login_per_use: true }

  beforeEach(() => {
    vi.spyOn(api, 'runCloseCheck').mockResolvedValue([{ run_id: 'run_1', warnings: [] }])
  })

  it.each([false, true])('shows Standard steps instead of launching a second named ChatGPT session (switchable %s)', async (switchable) => {
    atViewport(360, { pointer: 'coarse' })
    useStore.setState({ info: serverInfo })
    const user = userEvent.setup()
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    const change = vi.spyOn(api, 'runModeSwitch').mockRejectedValue(new ApiError(200, 'no conversation', -32002, { reason: 'session_not_reported' }))
    const launch = vi.spyOn(api, 'runLaunch')
    const close = vi.spyOn(api, 'runClose')
    renderCallout(adapterFailure, { ...namedCodex, account_login_per_use: switchable ? false : undefined }, switchable)
    if (switchable) {
      screen.getByRole('button', { name: 'Open in Standard' }).focus()
      await user.keyboard('{Enter}')
    }
    expect(change).toHaveBeenCalledTimes(switchable ? 1 : 0)
    expect(api.runCloseCheck).not.toHaveBeenCalled()
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Open in Standard' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Retry Enhanced' })).toBeDefined()
    expect(screen.getByText('The adapter exited', { selector: 'pre' })).toBeDefined()
    expect(screen.getByText(/End this session and free its sandbox/i)).toBeDefined()
    screen.getByRole('button', { name: 'Copy Standard command' }).focus()
    await user.keyboard('{Enter}')
    expect(copy).toHaveBeenCalledExactlyOnceWith('cloudfield session "review the tests" --agent codex --mode standard --login work --no-fallback')
    expect(launch).not.toHaveBeenCalled()
    expect(close).not.toHaveBeenCalled()
  })

  it.each([undefined, 'work; echo bad'])('only offers a lookup for a missing or invalid ChatGPT login name (%s)', (name) => {
    useStore.setState({ info: serverInfo })
    const view = renderCallout(adapterFailure, { ...namedCodex, account_login_name: name })
    expect(screen.getByText('cloudfield agent logins codex --json')).toBeDefined()
    expect(view.container.textContent).not.toMatch(/lgn-|echo bad|cloudfield session/)
    expect(screen.queryByRole('button', { name: /Copy|Open in Standard/ })).toBeNull()
    expect(api.runCloseCheck).not.toHaveBeenCalled()
  })

  it('switches a reported ChatGPT conversation in place on the same login', async () => {
    useStore.setState({ info: serverInfo })
    const change = vi.spyOn(api, 'runModeSwitch').mockResolvedValue(run({ ...namedCodex, mode: 'tui' }))
    const launch = vi.spyOn(api, 'runLaunch')
    renderCallout(adapterFailure, namedCodex, true)
    fireEvent.click(screen.getByRole('button', { name: 'Open in Standard' }))
    await waitFor(() => expect(useStore.getState().runs.run_1?.account_login).toBe(namedCodex.account_login))
    expect(change).toHaveBeenCalledWith('run_1', 'tui', undefined)
    expect(api.runCloseCheck).not.toHaveBeenCalled()
    expect(launch).not.toHaveBeenCalled()
  })

  it('keeps the named key session on cancel', async () => {
    useStore.setState({ info: serverInfo })
    const launch = vi.spyOn(api, 'runLaunch')
    const close = vi.spyOn(api, 'runClose')
    renderCallout(adapterFailure, namedKey)
    fireEvent.click(screen.getByRole('button', { name: 'Open in Standard' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Keep this session' }))
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(launch).not.toHaveBeenCalled()
    expect(close).not.toHaveBeenCalled()
  })

  it.each([false, true])('confirms and pins the named Codex key, keeping the session on refusal (switchable %s)', async (switchable) => {
    useStore.setState({ info: serverInfo })
    const user = userEvent.setup()
    vi.spyOn(api, 'runModeSwitch').mockRejectedValue(new ApiError(200, 'no conversation', -32002, { reason: 'session_not_reported' }))
    const launch = vi.spyOn(api, 'runLaunch').mockRejectedValue(new Error('private login unavailable'))
    const close = vi.spyOn(api, 'runClose')
    const error = vi.spyOn(toast, 'error')
    renderCallout(adapterFailure, { ...namedKey, fallback_account_member_ids: ['mem_bob'] }, switchable)
    screen.getByRole('button', { name: 'Open in Standard' }).focus()
    await user.keyboard('{Enter}')
    const dialog = await screen.findByRole('alertdialog')
    expect(dialog.textContent).toMatch(/private Codex login work.*no fallback.*this session stays open.*same task.*without merging.*history/i)
    expect(dialog.textContent).toContain('billed per use')
    const start = screen.getByRole<HTMLButtonElement>('button', { name: 'Start a Standard session' })
    await waitFor(() => expect(start.disabled).toBe(false))
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Keep this session' }))
    await user.tab()
    expect(document.activeElement).toBe(start)
    await user.keyboard('{Enter}')
    await waitFor(() => expect(error).toHaveBeenCalledWith(expect.stringContaining('private login unavailable')))
    expect(launch).toHaveBeenCalledExactlyOnceWith({ workspace_id: run().workspace_id, task: run().task, harness: 'codex', mode: 'tui', login: namedCodex.account_login, no_fallback: true })
    expect(close).not.toHaveBeenCalled()
  })

  it.each([namedCodex, namedKey])('does not offer a replacement on another member’s private Codex login %#', (login) => {
    useStore.setState({ info: serverInfo })
    const view = renderCallout(adapterFailure, { ...login, member_id: 'mem_bob', account_member_id: 'mem_bob' })
    expect(view.container.textContent).not.toMatch(/cloudfield (session|agent)/)
    expect(screen.queryByRole('button', { name: 'Open in Standard' })).toBeNull()
    expect(screen.getByText(/owner/i)).toBeDefined()
  })

  it('stops if the viewer changes while loading the full task for a private login', async () => {
    useStore.setState({ info: serverInfo })
    vi.spyOn(api, 'runGet').mockImplementation(async () => {
      useStore.setState({ info: null })
      return run(namedKey)
    })
    const launch = vi.spyOn(api, 'runLaunch').mockRejectedValue(new Error('unexpected launch'))
    renderCallout(adapterFailure, { ...namedKey, task_bytes: 1000 })
    fireEvent.click(screen.getByRole('button', { name: 'Open in Standard' }))
    await startStandard()
    await screen.findByText(/owner/i)
    expect(launch).not.toHaveBeenCalled()
  })

  it('relaunches on the account, fallback, child-run setting and repositories of the run it replaces', async () => {
    const launch = vi.spyOn(api, 'runLaunch').mockResolvedValue(run({ id: 'run_2', status: 'running' }))
    vi.spyOn(api, 'runClose').mockResolvedValue(run({ id: 'run_1', status: 'completed' }))
    const record = runRecords(run({
      id: 'run_1', harness: 'claude', status: 'running', member_id: 'mem-me', account_member_id: 'mem-me', requested_account_member_id: 'mem-ada',
      model: 'opus', fallback_account_member_ids: ['mem-me'], children: 'off',
      repos: [{ workspace_id: 'ws-1', name: 'api', path: '/repos/api', branch: 'b', primary: true }, { workspace_id: 'ws-2', name: 'web', path: '/repos/web', branch: 'b', primary: false }],
    })).run_1!
    const session = { turns: [{ items: [{ kind: 'notice', notice: { title: 'Enhanced agent failed' } }] }], live: false } as unknown as AcpSession
    useStore.setState({ acpSessions: { run_1: session }, info: { member: { id: 'mem-me' } } as never })
    const nav = { go: vi.fn(), reveal: vi.fn(), focusComposer: vi.fn(), focusRequest: vi.fn() }
    render(<SessionFailureCallout run={record} session={session} switchable={false} shells={{} as RunShells} nav={nav} />)
    fireEvent.click(screen.getByRole('button', { name: 'Open in Standard' }))
    await startStandard()
    await waitFor(() => expect(launch).toHaveBeenCalledWith({
      workspace_id: record.workspace_id, task: record.task, harness: 'claude', mode: 'tui', model: 'opus',
      account_member_id: 'mem-ada', fallback_account_member_ids: ['mem-me'], children: 'off', extra_workspace_ids: ['ws-2'],
    }))
  })

  it('names no login for the replacement, since the run does not say whether its login was named or chosen', async () => {
    const launch = vi.spyOn(api, 'runLaunch').mockResolvedValue(run({ id: 'run_2', status: 'running' }))
    vi.spyOn(api, 'runClose').mockResolvedValue(run({ id: 'run_1', status: 'completed' }))
    const session = { turns: [{ items: [{ kind: 'notice', notice: { title: 'Enhanced agent failed' } }] }], live: false } as unknown as AcpSession
    useStore.setState({ acpSessions: { run_1: session }, info: { member: { id: 'mem-me' } } as never })
    const nav = { go: vi.fn(), reveal: vi.fn(), focusComposer: vi.fn(), focusRequest: vi.fn() }
    const relaunch = async (over: Parameters<typeof run>[0]) => {
      launch.mockClear()
      const record = runRecords(run({ id: 'run_1', harness: 'claude', status: 'running', member_id: 'mem-me', ...over })).run_1!
      const view = render(<SessionFailureCallout run={record} session={session} switchable={false} shells={{} as RunShells} nav={nav} />)
      fireEvent.click(screen.getByRole('button', { name: 'Open in Standard' }))
      fireEvent.click(await screen.findByRole('button', { name: 'Start a Standard session' }))
      await waitFor(() => expect(launch).toHaveBeenCalled())
      view.unmount()
      return launch.mock.lastCall![0]
    }
    expect(await relaunch({ account_member_id: 'mem-me', account_login: 'lgn-work0000001', account_login_name: 'work' })).not.toHaveProperty('login')
    expect(await relaunch({ account_member_id: 'mem-me', account_login: 'lgn-console0001', account_login_name: 'console', account_login_per_use: true })).not.toHaveProperty('login')
    expect(await relaunch({ account_member_id: 'mem-me', account_login: 'lgn-gone0000001' })).not.toHaveProperty('login')
  })

  it('starts a new Standard session when a switchable agent has no conversation to move', async () => {
    const refusal = new ApiError(200, 'run.mode.switch: scheduler: invalid session state transition: the agent has not reported its conversation yet; it does on its first turn', -32002, { reason: 'session_not_reported' })
    vi.spyOn(api, 'runModeSwitch').mockRejectedValue(refusal)
    const launch = vi.spyOn(api, 'runLaunch').mockResolvedValue(run({ id: 'run_2', status: 'running' }))
    vi.spyOn(api, 'runClose').mockResolvedValue(run({ id: 'run_1', status: 'abandoned' }))
    const record = runRecords(run({ id: 'run_1', harness: 'claude', status: 'running' })).run_1!
    const session = { turns: [{ items: [{ kind: 'notice', notice: { title: 'Enhanced agent failed' } }] }], live: false } as unknown as AcpSession
    useStore.setState({ acpSessions: { run_1: session }, info: { member: { id: 'mem-me' } } as never })
    const nav = { go: vi.fn(), reveal: vi.fn(), focusComposer: vi.fn(), focusRequest: vi.fn() }
    render(<SessionFailureCallout run={record} session={session} switchable shells={{} as RunShells} nav={nav} />)
    fireEvent.click(screen.getByRole('button', { name: 'Open in Standard' }))
    await startStandard()
    await waitFor(() => expect(launch).toHaveBeenCalledWith(expect.objectContaining({ mode: 'tui', task: record.task })))
    expect(nav.go).not.toHaveBeenCalled()
  })

  it('lists close warnings before it closes the run it replaces', async () => {
    vi.spyOn(api, 'runCloseCheck').mockResolvedValue([{ run_id: 'run_1', warnings: [{ kind: 'messages', detail: '2 messages from other sessions unread or sent in the last 30 minutes', count: 2 }] }])
    const launch = vi.spyOn(api, 'runLaunch').mockResolvedValue(run({ id: 'run_2', status: 'running' }))
    vi.spyOn(api, 'runClose').mockResolvedValue(run({ id: 'run_1', status: 'abandoned' }))
    const record = runRecords(run({ id: 'run_1', harness: 'claude', status: 'running' })).run_1!
    const session = { turns: [{ items: [{ kind: 'notice', notice: { title: 'Enhanced agent failed' } }] }], live: false } as unknown as AcpSession
    useStore.setState({ acpSessions: { run_1: session }, info: { member: { id: 'mem-me' } } as never })
    const nav = { go: vi.fn(), reveal: vi.fn(), focusComposer: vi.fn(), focusRequest: vi.fn() }
    render(<SessionFailureCallout run={record} session={session} switchable={false} shells={{} as RunShells} nav={nav} />)
    fireEvent.click(screen.getByRole('button', { name: 'Open in Standard' }))
    const go = await screen.findByRole('button', { name: 'Close anyway and start Standard' })
    expect(screen.getByRole('list', { name: 'What closing affects' }).textContent).toBe('2 messages from other sessions unread or sent in the last 30 minutes.')
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Keep this session' }))
    expect(screen.getByRole('button', { name: 'Keep this session' }).className).toContain('focus:outline-accent')
    fireEvent.click(go)
    await waitFor(() => expect(api.runClose).toHaveBeenCalledWith('run_1', 'abandoned'))
    expect(launch).toHaveBeenCalled()
  })

  it("launches a teammate's run on the viewer's own account and settings", async () => {
    const launch = vi.spyOn(api, 'runLaunch').mockResolvedValue(run({ id: 'run_2', status: 'running' }))
    vi.spyOn(api, 'runClose').mockResolvedValue(run({ id: 'run_1', status: 'completed' }))
    const record = runRecords(run({ id: 'run_1', harness: 'claude', status: 'running', member_id: 'mem-ada', account_member_id: 'mem-carol', no_fallback: true, children: 'on' })).run_1!
    const session = { turns: [{ items: [{ kind: 'notice', notice: { title: 'Enhanced agent failed' } }] }], live: false } as unknown as AcpSession
    useStore.setState({ acpSessions: { run_1: session }, info: { member: { id: 'mem-me' } } as never })
    const nav = { go: vi.fn(), reveal: vi.fn(), focusComposer: vi.fn(), focusRequest: vi.fn() }
    render(<SessionFailureCallout run={record} session={session} switchable={false} shells={{} as RunShells} nav={nav} />)
    fireEvent.click(screen.getByRole('button', { name: 'Open in Standard' }))
    await startStandard()
    await waitFor(() => expect(launch).toHaveBeenCalledWith({ workspace_id: record.workspace_id, task: record.task, harness: 'claude', mode: 'tui' }))
  })
})
