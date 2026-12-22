import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { SignInDialog } from '@/components/agents/sign-in-dialog'
import { type Api, ApiError } from '@/lib/api'
import type { AgentLogin, AgentLoginListResult } from '@/lib/types'
import { useStore } from '@/store'
import { closeSignIn, openSignIn, useSignInDialog } from '@/store/sign-in-dialog'
import { agentInfo, bob, fakeApi, serverInfo } from '@/test/fixtures'
import { StubSocket } from '@/test/stub-socket'
import type * as xtermHostModule from '@/components/xterm-host'

// Passes every terminal through, keeping the link handler a sign-in gives it.
const xterm = vi.hoisted(() => ({ onLink: undefined as ((uri: string) => boolean) | undefined }))
vi.mock('@/components/xterm-host', async (importOriginal) => {
  const actual = await importOriginal<typeof xtermHostModule>()
  return {
    ...actual,
    useXterm: (options: Parameters<typeof actual.useXterm>[0]) => {
      xterm.onLink = options?.onLink
      return actual.useXterm(options)
    },
  }
})

const fallback: AgentLogin = { id: 'default', name: 'default', kind: 'subscription', plan: 'max', automatic: true, shared: true, position: 0 }
const work: AgentLogin = { id: 'lgn-work0000001', name: 'work', kind: 'subscription', plan: 'pro', email: 'ada@example.test', automatic: true, shared: false, position: 1, problem: 'it holds no sign-in right now' }

function state(over: Partial<AgentLoginListResult> = {}): AgentLoginListResult {
  return { agent: 'claude', logins: [fallback, work], share_new: true, ...over }
}

const signInSockets = () => StubSocket.opened.filter((socket) => socket.url.includes('agent_login='))
const tabSockets = () => StubSocket.opened.filter((socket) => socket.url.includes('tab=login-'))
const accept = (socket: StubSocket) => act(() => {
  socket.onopen?.()
  socket.onmessage?.({ data: JSON.stringify({ ok: true, has_control: true, cols: 80, rows: 24, replay: 0 }) })
})
const inputs = (socket: StubSocket) => socket.frames().filter((frame) => (frame as { type?: string }).type === 'input').map((frame) => (frame as { data: string }).data)

beforeEach(() => {
  StubSocket.install()
  closeSignIn()
  useStore.setState({ capabilities: { gateway: 'server', methods: ['*'], ws: ['terminal'] }, hydrated: true, agentList: null, info: { ...serverInfo, features: ['logins', 'logins-per-use-unshared', 'logins-share-choice'] } })
  onTestFinished(() => { useStore.setState({ capabilities: null, hydrated: false, agentList: null, info: null }) })
})

function show(over: Parameters<typeof fakeApi>[0] = {}) {
  const client = fakeApi({ agentLoginState: vi.fn(async () => state()), ...over })
  render(<SignInDialog client={client} />)
  return client
}

describe('sign-in dialog: add', () => {
  it('checks the name as typed against the server rule and the names you have, before anything is sent', async () => {
    const user = userEvent.setup()
    const client = show()
    act(() => openSignIn({ agent: 'claude', mode: 'add' }))
    const dialog = await screen.findByRole('dialog', { name: 'Add a Claude Code login' })
    const rule = within(dialog).getByText((_, element) => element?.tagName === 'P' && element.textContent === '1 to 32 lowercase letters, digits and -, starting with a letter or digit')
    expect(rule.querySelector('code')!.textContent).toBe('-')
    expect(within(dialog).getByRole('list', { name: 'Steps' }).textContent).toBe('Name2Sign in3Done')
    const name = within(dialog).getByRole('textbox', { name: 'Name' })
    await user.type(name, 'my_work')
    expect(within(dialog).getByText(`login name "my_work": use lowercase letters, digits and '-', starting with a letter or digit`)).toBeDefined()
    expect(within(dialog).getByRole('button', { name: 'Start sign-in' })).toHaveProperty('disabled', true)
    await user.clear(name)
    await waitFor(() => expect(client.agentLoginState).toHaveBeenCalled())
    await user.type(name, 'work')
    expect(await within(dialog).findByText('you already have a login named "work"')).toBeDefined()
    expect(name.getAttribute('aria-invalid')).toBe('true')
    await user.type(name, '2')
    expect(within(dialog).getByRole('button', { name: 'Start sign-in' })).toHaveProperty('disabled', false)
    expect(client.agentLoginAdd).not.toHaveBeenCalled()
  })

  it('corrects spaces and capitals in the name as typed', async () => {
    const user = userEvent.setup()
    show()
    act(() => openSignIn({ agent: 'claude', mode: 'add' }))
    const name = await screen.findByRole<HTMLInputElement>('textbox', { name: 'Name' })
    for (const [typed, corrected] of [['My Work', 'my-work'], [' personal', 'personal'], ['Personal', 'personal']]) {
      await user.clear(name)
      await user.type(name, typed)
      expect(name.value).toBe(corrected)
    }
  })

  it('presets Use for shares from the remembered choice, names whom it serves, and sends the choice', async () => {
    const user = userEvent.setup()
    const client = show({
      agentLoginState: vi.fn(async () => state({ share_new: false })),
      accountList: vi.fn(async () => ({ accounts: [], shared_with: [bob] })),
      agentLoginAdd: vi.fn(async () => ({ login_id: 'lgn-new00000001' })),
      agentLoginResult: vi.fn(() => new Promise<never>(() => {})),
    })
    act(() => openSignIn({ agent: 'claude', mode: 'add' }))
    const dialog = await screen.findByRole('dialog')
    const share = within(dialog).getByRole('switch', { name: 'Use for shares' })
    await waitFor(() => expect(share.getAttribute('aria-checked')).toBe('false'))
    expect(await within(dialog).findByText(`Sessions of the teammates you share your account with (${bob.display_name}) can run on this login too. A Console account is added unshared, as it is billed per use.`)).toBeDefined()
    await user.click(share)
    await user.type(within(dialog).getByRole('textbox', { name: 'Name' }), 'spare')
    await user.click(within(dialog).getByRole('button', { name: 'Start sign-in' }))
    expect(client.agentLoginAdd).toHaveBeenCalledWith('claude', 'spare', { shared: true })
    expect(await within(dialog).findByRole('heading', { name: 'Sign in to spare' })).toBeDefined()
    await waitFor(() => expect(signInSockets()).toHaveLength(1))
  })

  it('shows Use for shares disabled with the reason when the account is shared with nobody, and still sends its value', async () => {
    const user = userEvent.setup()
    const client = show({ agentLoginAdd: vi.fn(async () => ({ login_id: 'lgn-new00000002' })), agentLoginResult: vi.fn(() => new Promise<never>(() => {})) })
    act(() => openSignIn({ agent: 'claude', mode: 'add' }))
    const dialog = await screen.findByRole('dialog')
    const share = within(dialog).getByRole('switch', { name: 'Use for shares' })
    await waitFor(() => expect(share).toHaveProperty('disabled', true))
    expect(share.getAttribute('aria-checked')).toBe('true')
    expect(within(dialog).getByText('Your account is not shared with anyone, so this has no effect until you share it.')).toBeDefined()
    await user.type(within(dialog).getByRole('textbox', { name: 'Name' }), 'spare')
    await user.click(within(dialog).getByRole('button', { name: 'Start sign-in' }))
    expect(client.agentLoginAdd).toHaveBeenCalledWith('claude', 'spare', { shared: true })
  })

  it('on a server that adds every login shared, says a Console login is charged per use to a teammate', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['logins'] } })
    show()
    act(() => openSignIn({ agent: 'claude', mode: 'add' }))
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByText("This server adds every login, a Console one too, on for shares, and a teammate's session on a Console login is charged per use; turn sharing off on the last step.")).toBeDefined()
    expect(within(dialog).queryByText(/A Console account is added unshared/)).toBeNull()
  })

  it('on a server that does not take the choice, shows Use for shares on as the server adds it, says why, and sends none', async () => {
    const user = userEvent.setup()
    useStore.setState({ info: { ...serverInfo, features: ['logins', 'logins-per-use-unshared'] } })
    const client = show({
      agentLoginState: vi.fn(async () => state({ share_new: false })),
      accountList: vi.fn(async () => ({ accounts: [], shared_with: [bob] })),
      agentLoginAdd: vi.fn(async () => ({ login_id: 'lgn-new00000007' })),
      agentLoginResult: vi.fn(() => new Promise<never>(() => {})),
    })
    act(() => openSignIn({ agent: 'claude', mode: 'add' }))
    const dialog = await screen.findByRole('dialog')
    await waitFor(() => expect(client.agentLoginState).toHaveBeenCalled())
    const share = within(dialog).getByRole('switch', { name: 'Use for shares' })
    expect(share).toHaveProperty('disabled', true)
    expect(share.getAttribute('aria-checked')).toBe('true')
    expect(within(dialog).getByText('This server always adds a subscription login for shares; turn sharing off on the last step.')).toBeDefined()
    await user.type(within(dialog).getByRole('textbox', { name: 'Name' }), 'spare')
    await user.click(within(dialog).getByRole('button', { name: 'Start sign-in' }))
    expect(client.agentLoginAdd).toHaveBeenCalledWith('claude', 'spare', {})
  })

  it('types a pasted code into the terminal and keeps none of it, then shows what was added with its switches', async () => {
    const user = userEvent.setup()
    let end = (_: AgentLogin) => {}
    const added: AgentLogin = { id: 'lgn-new00000003', name: 'spare', kind: 'console', per_use: true, email: 'ada@example.test', organization_name: 'Test Org', automatic: true, shared: false, position: 2 }
    const client = show({
      agentLoginAdd: vi.fn(async () => ({ login_id: added.id })),
      agentLoginResult: vi.fn(() => new Promise<AgentLogin>((resolve) => { end = resolve })),
    })
    const onAdded = vi.fn()
    act(() => openSignIn({ agent: 'claude', mode: 'add', onAdded }))
    const dialog = await screen.findByRole('dialog')
    await user.type(within(dialog).getByRole('textbox', { name: 'Name' }), 'spare')
    await user.click(within(dialog).getByRole('button', { name: 'Start sign-in' }))
    await waitFor(() => expect(signInSockets()).toHaveLength(1))
    const socket = signInSockets()[0]!
    accept(socket)
    const code = within(dialog).getByRole('textbox', { name: 'Paste code' })
    expect((code as HTMLInputElement).disabled).toBe(true)
    act(() => socket.onmessage?.({ data: new TextEncoder().encode('Paste code here if prompted > ').buffer }))
    expect((code as HTMLInputElement).disabled).toBe(false)
    await user.type(code, 'console-sentinel')
    await user.click(within(dialog).getByRole('button', { name: 'Send' }))
    expect(inputs(socket)).toEqual(['console-sentinel', '\r'])
    expect(within(dialog).getByText('Finishing the sign-in…')).toBeDefined()
    expect(within(dialog).getByRole('button', { name: 'Cancel sign-in' })).toHaveProperty('disabled', true)
    expect(within(dialog).queryByText(/If you do not finish/)).toBeNull()
    expect((code as HTMLInputElement).value).toBe('')
    expect(JSON.stringify(useSignInDialog.getState())).not.toContain('sentinel')
    expect(JSON.stringify(useStore.getState(), (_, value: unknown) => typeof value === 'function' ? undefined : value)).not.toContain('sentinel')

    vi.mocked(client.agentLoginState).mockResolvedValue(state({ logins: [fallback, work, added] }))
    await act(async () => end(added))
    expect(await within(dialog).findByRole('heading', { name: 'Added spare' })).toBeDefined()
    expect(onAdded).toHaveBeenCalledExactlyOnceWith(added)
    expect(await within(dialog).findByText('Added third in your Claude Code login order.')).toBeDefined()
    expect(within(dialog).getByRole('list', { name: 'Steps' }).textContent).toBe('Name, doneSign in, doneDone, done')
    expect(within(dialog).getByRole('switch', { name: 'Use for shares' }).getAttribute('aria-checked')).toBe('false')
    expect(within(dialog).getByText(/^Off, because a teammate's session here would be charged per use to Test Org\./)).toBeDefined()
    await user.click(within(dialog).getByRole('button', { name: 'Done' }))
    expect(useSignInDialog.getState().target).toBeNull()
  })

  it('shows a refusal in the dialog verbatim and says nothing was added', async () => {
    const user = userEvent.setup()
    const refusal = 'the sign-in saved an Anthropic Console API key, which Cloudfield does not keep as an added login: Claude Code copies it into backups in your home, where it would outlive the login. Keep the key as your default login or as a workspace secret (docs/harnesses.md#use-an-api-key); nothing was added'
    show({
      agentLoginAdd: vi.fn(async () => ({ login_id: 'lgn-new00000004' })),
      agentLoginResult: vi.fn(async () => { throw new ApiError(200, refusal, -32002) }),
    })
    act(() => openSignIn({ agent: 'claude', mode: 'add' }))
    const dialog = await screen.findByRole('dialog')
    await user.type(within(dialog).getByRole('textbox', { name: 'Name' }), 'spare')
    await user.click(within(dialog).getByRole('button', { name: 'Start sign-in' }))
    const alert = await within(dialog).findByRole('alert')
    expect(alert.textContent).toBe(refusal)
    expect(within(alert).getByRole('link', { name: 'docs/harnesses.md#use-an-api-key' }).getAttribute('href')).toBe('https://github.com/3xDevOps/cloudfield/blob/main/docs/harnesses.md#use-an-api-key')
    const steps = within(dialog).getByRole('list', { name: 'Steps' })
    expect(steps.textContent).not.toContain('Done')
    expect(steps.querySelector('[aria-current="step"]')!.textContent).toBe('Not added, failed')
    await user.click(await within(dialog).findByRole('button', { name: 'Start again' }))
    expect(within(dialog).getByRole('textbox', { name: 'Name' })).toBeDefined()
  })

  it('shows the server\'s refusal of added logins instead of the Name step', async () => {
    const user = userEvent.setup()
    show({ agentLoginState: vi.fn(async () => state({ added_refused: "only Claude Code keeps added logins: this server runs claude from its --agent-definitions entry, whose executable leaves no place for an added login" })) })
    act(() => openSignIn({ agent: 'claude', mode: 'add' }))
    const dialog = await screen.findByRole('dialog')
    expect((await within(dialog).findByRole('alert')).textContent).toBe("only Claude Code keeps added logins: this server runs claude from its --agent-definitions entry, whose executable leaves no place for an added login")
    expect(within(dialog).queryByRole('textbox', { name: 'Name' })).toBeNull()
    expect(within(dialog).getByRole('heading', { name: 'Added logins cannot run on this server' })).toBeDefined()
    expect(within(dialog).queryByRole('list', { name: 'Steps' })).toBeNull()
    expect(within(dialog).queryByText(/beside your default login/)).toBeNull()
    await user.click(within(dialog).getAllByRole('button', { name: 'Close' }).find((button) => button.textContent === 'Close')!)
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('offers no Start again for a Sign in again whose login was removed meanwhile', async () => {
    const user = userEvent.setup()
    const removed = 'login work was removed while you signed in; nothing was added'
    const client = show({
      agentLoginAdd: vi.fn(async () => ({ login_id: 'lgn-new00000010' })),
      agentLoginResult: vi.fn(async () => {
        vi.mocked(client.agentLoginState).mockResolvedValue(state({ logins: [fallback] }))
        throw new ApiError(200, removed, -32603)
      }),
    })
    act(() => openSignIn({ agent: 'claude', mode: 'again', login: work.id, name: 'work' }))
    const dialog = await screen.findByRole('dialog')
    await user.click(await within(dialog).findByRole('button', { name: 'Start sign-in' }))
    await within(dialog).findByRole('heading', { name: 'Not signed in again: work' })
    await waitFor(() => expect(client.agentLoginState).toHaveBeenCalledTimes(2))
    await act(async () => {})
    expect(within(dialog).queryByRole('button', { name: 'Start again' })).toBeNull()
    expect(within(dialog).getByRole('alert').textContent).toBe(removed)
  })

  it('offers Start again after a refusal only once the list is read again, and shows a failed read with Retry', async () => {
    const user = userEvent.setup()
    const refusal = 'the sign-in ended before Claude Code saved a login; nothing was added'
    let fail = (_: Error) => {}
    const client = show({
      agentLoginAdd: vi.fn(async () => ({ login_id: 'lgn-new00000011' })),
      agentLoginResult: vi.fn(async () => {
        vi.mocked(client.agentLoginState).mockImplementation(() => new Promise((_, reject) => { fail = reject }))
        throw new ApiError(200, refusal, -32603)
      }),
    })
    act(() => openSignIn({ agent: 'claude', mode: 'add' }))
    const dialog = await screen.findByRole('dialog')
    await user.type(await within(dialog).findByRole('textbox', { name: 'Name' }), 'spare')
    await user.click(within(dialog).getByRole('button', { name: 'Start sign-in' }))
    expect((await within(dialog).findByRole('alert')).textContent).toBe(refusal)
    expect(within(dialog).queryByRole('button', { name: 'Start again' })).toBeNull()
    await act(async () => fail(new Error('agent.login.list: the server is restarting')))
    const readFailure = await within(dialog).findByText('agent.login.list: the server is restarting')
    expect(within(dialog).queryByRole('button', { name: 'Start again' })).toBeNull()
    const refused = within(dialog).getByText(refusal)
    expect(refused.compareDocumentPosition(readFailure) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    vi.mocked(client.agentLoginState).mockResolvedValue(state())
    await user.click(within(dialog).getByRole('button', { name: 'Read logins again' }))
    expect(await within(dialog).findByRole('button', { name: 'Start again' })).toBeDefined()
  })

  it('offers no Start again once the server refuses added logins', async () => {
    const user = userEvent.setup()
    const client = show({
      agentLoginAdd: vi.fn(async () => ({ login_id: 'lgn-new00000009' })),
      agentLoginResult: vi.fn(async () => {
        vi.mocked(client.agentLoginState).mockResolvedValue(state({ added_refused: "only Claude Code keeps added logins: this server runs claude from its --agent-definitions entry, whose executable leaves no place for an added login" }))
        throw new ApiError(200, "only Claude Code keeps added logins: this server runs claude from its --agent-definitions entry, whose executable leaves no place for an added login", -32603)
      }),
    })
    act(() => openSignIn({ agent: 'claude', mode: 'add' }))
    const dialog = await screen.findByRole('dialog')
    await user.type(await within(dialog).findByRole('textbox', { name: 'Name' }), 'spare')
    await user.click(within(dialog).getByRole('button', { name: 'Start sign-in' }))
    await within(dialog).findByRole('heading', { name: 'Not added: spare' })
    await waitFor(() => expect(client.agentLoginState).toHaveBeenCalledTimes(2))
    await waitFor(() => expect(within(dialog).queryByRole('button', { name: 'Start again' })).toBeNull())
    expect(within(dialog).getByRole('alert').textContent).toBe("only Claude Code keeps added logins: this server runs claude from its --agent-definitions entry, whose executable leaves no place for an added login")
  })

  it('cancels through the server, shows its refusal verbatim, and closes once it is cancelled', async () => {
    const user = userEvent.setup()
    const client = show({
      agentLoginAdd: vi.fn(async () => ({ login_id: 'lgn-new00000005' })),
      agentLoginResult: vi.fn(() => new Promise<never>(() => {})),
      agentLoginCancel: vi.fn(async () => { throw new Error('the sign-in of login lgn-new00000005 finished first and added login "spare"; remove that login to undo it') }),
    })
    act(() => openSignIn({ agent: 'claude', mode: 'add' }))
    const dialog = await screen.findByRole('dialog')
    await user.type(within(dialog).getByRole('textbox', { name: 'Name' }), 'spare')
    await user.click(within(dialog).getByRole('button', { name: 'Start sign-in' }))
    await user.click(await within(dialog).findByRole('button', { name: 'Cancel sign-in' }))
    expect(client.agentLoginCancel).toHaveBeenCalledWith('claude', 'lgn-new00000005')
    expect((await within(dialog).findByRole('alert')).textContent).toContain('finished first and added login "spare"')
    vi.mocked(client.agentLoginCancel).mockResolvedValue({})
    await user.click(within(dialog).getByRole('button', { name: 'Cancel sign-in' }))
    await waitFor(() => expect(useSignInDialog.getState().target).toBeNull())
  })

  it('counts down the time the server gives the sign-in, and leaves it running on Close without picking what it adds', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    onTestFinished(() => { vi.useRealTimers() })
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime })
    const endsAt = new Date(Date.now() + 14 * 60_000 - 1000).toISOString()
    let end = (_: AgentLogin) => {}
    const client = show({
      agentLoginState: vi.fn(async () => state({ sign_in: { login_id: 'lgn-run00000001', name: 'spare', ends_at: endsAt } })),
      agentLoginResult: vi.fn(() => new Promise<AgentLogin>((resolve) => { end = resolve })),
    })
    const onAdded = vi.fn()
    act(() => openSignIn({ agent: 'claude', mode: 'add', login: 'lgn-run00000001', onAdded }))
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByText('Close keeps it running. If you do not finish, it stops in about 14 minutes and adds nothing.')).toBeDefined()
    act(() => { vi.advanceTimersByTime(60_000) })
    expect(within(dialog).getByText('Close keeps it running. If you do not finish, it stops in about 13 minutes and adds nothing.')).toBeDefined()
    await user.click(within(dialog).getAllByRole('button', { name: 'Close' }).at(-1)!)
    expect(client.agentLoginCancel).not.toHaveBeenCalled()
    expect(useSignInDialog.getState().target).toBeNull()
    await act(async () => end({ ...work, id: 'lgn-run00000001', name: 'spare' }))
    expect(onAdded).not.toHaveBeenCalled()
  })
})

describe('sign-in dialog: links', () => {
  it("opens only the vendor's sign-in pages, from the button or the terminal, and shows any other link as text", async () => {
    show({ agentLoginState: vi.fn(async () => state({ sign_in: { login_id: 'lgn-run00000009', name: 'spare', ends_at: new Date(Date.now() + 60_000).toISOString() } })), agentLoginResult: vi.fn(() => new Promise<never>(() => {})) })
    act(() => openSignIn({ agent: 'claude', mode: 'add', login: 'lgn-run00000009' }))
    const dialog = await screen.findByRole('dialog')
    await waitFor(() => expect(signInSockets()).toHaveLength(1))
    const socket = signInSockets()[0]!
    accept(socket)
    const vendor = 'https://claude.ai/oauth/authorize?code=true&state=s'
    act(() => socket.onmessage?.({ data: new TextEncoder().encode(`visit: https://claude.ai.example.test/x and ${vendor}\r\n> `).buffer }))
    expect((await within(dialog).findByRole('link', { name: 'Open sign-in page' })).getAttribute('href')).toBe(vendor)
    expect(within(dialog).getByRole('button', { name: 'Copy link' })).toBeDefined()
    const open = vi.spyOn(window, 'open').mockReturnValue(null)
    onTestFinished(() => open.mockRestore())
    expect(xterm.onLink!(vendor)).toBe(false)
    act(() => { expect(xterm.onLink!('https://claude.ai.example.test/x')).toBe(true) })
    expect(within(dialog).getByText('https://claude.ai.example.test/x').closest('p')!.textContent).toBe('Not opened, as it is not a Claude sign-in page: https://claude.ai.example.test/x')
    expect(open).not.toHaveBeenCalled()
  })
})

describe('sign-in dialog: reading the logins', () => {
  it('starts nothing until the logins are read, so no share choice is sent from a guess', async () => {
    const user = userEvent.setup()
    show({ agentLoginState: vi.fn(() => new Promise<never>(() => {})) })
    act(() => openSignIn({ agent: 'claude', mode: 'add' }))
    const dialog = await screen.findByRole('dialog')
    await user.type(within(dialog).getByRole('textbox', { name: 'Name' }), 'spare')
    expect(within(dialog).getByRole('button', { name: 'Start sign-in' })).toHaveProperty('disabled', true)
    expect(within(dialog).getByRole('switch', { name: 'Use for shares' })).toHaveProperty('disabled', true)
  })

  it('shows the refusal of a Start on a login removed elsewhere verbatim', async () => {
    const user = userEvent.setup()
    const client = show({ agentLoginAdd: vi.fn(async () => { throw new Error('agent.login.add: no login lgn-work0000001') }) })
    act(() => openSignIn({ agent: 'claude', mode: 'again', login: work.id, name: 'work' }))
    const dialog = await screen.findByRole('dialog')
    vi.mocked(client.agentLoginState).mockResolvedValue(state({ logins: [fallback] }))
    await user.click(await within(dialog).findByRole('button', { name: 'Start sign-in' }))
    await waitFor(() => expect(within(dialog).getByText(/no longer in your logins/)).toBeDefined())
    expect(within(dialog).getByText('agent.login.add: no login lgn-work0000001')).toBeDefined()
  })

  it('says a login removed elsewhere is gone, instead of reading forever', async () => {
    const user = userEvent.setup()
    show({ agentLoginState: vi.fn(async () => state({ logins: [fallback] })) })
    act(() => openSignIn({ agent: 'claude', mode: 'again', login: work.id, name: 'work' }))
    const dialog = await screen.findByRole('dialog')
    expect((await within(dialog).findByRole('alert')).textContent).toBe('Login work is no longer in your logins.')
    expect(within(dialog).queryByText(/beside your default login/)).toBeNull()
    await user.click(within(dialog).getAllByRole('button', { name: 'Close' }).find((button) => button.textContent === 'Close')!)
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('shows a failed read of the logins verbatim, with Retry and Cancel', async () => {
    const user = userEvent.setup()
    const client = show({ agentLoginState: vi.fn(async () => { throw new Error('agent.login.list: the server is restarting') }) })
    act(() => openSignIn({ agent: 'claude', mode: 'again', login: work.id }))
    const dialog = await screen.findByRole('dialog')
    expect((await within(dialog).findByRole('alert')).textContent).toContain('agent.login.list: the server is restarting')
    vi.mocked(client.agentLoginState).mockResolvedValue(state())
    await user.click(within(dialog).getByRole('button', { name: 'Retry' }))
    expect(await within(dialog).findByRole('heading', { name: 'Sign in to work again' })).toBeDefined()
    expect(within(dialog).getByRole('button', { name: 'Cancel' })).toBeDefined()
  })
})

describe('sign-in dialog: returning', () => {
  it('returns from Sign in again to the running add the server lists, and ends it as an add', async () => {
    const user = userEvent.setup()
    let end = (_: AgentLogin) => {}
    const signIn = { login_id: 'lgn-run00000004', name: 'work2', ends_at: new Date(Date.now() + 5 * 60_000).toISOString() }
    const client = show({
      agentLoginState: vi.fn(async () => state({ sign_in: signIn })),
      agentLoginResult: vi.fn(() => new Promise<AgentLogin>((resolve) => { end = resolve })),
    })
    act(() => openSignIn({ agent: 'claude', mode: 'again', login: work.id }))
    const dialog = await screen.findByRole('dialog')
    await user.click(await within(dialog).findByRole('button', { name: 'Return to the sign-in' }))
    expect(within(dialog).getByRole('heading', { name: 'Sign in to work2' })).toBeDefined()
    const added: AgentLogin = { id: signIn.login_id, name: 'work2', kind: 'subscription', automatic: true, shared: true, position: 2 }
    vi.mocked(client.agentLoginState).mockResolvedValue(state({ logins: [fallback, work, added] }))
    await act(async () => end(added))
    expect(await within(dialog).findByRole('heading', { name: 'Added work2' })).toBeDefined()
  })

  it('drops the offered sign-in on its result before the list is read again, and shows a failed reread with Retry', async () => {
    const user = userEvent.setup()
    let end = (_: AgentLogin) => {}
    let fail = (_: Error) => {}
    const signIn = { login_id: 'lgn-run00000006', name: 'elsewhere', ends_at: new Date(Date.now() + 5 * 60_000).toISOString() }
    const client = show({
      agentLoginState: vi.fn(async () => state({ sign_in: signIn })),
      agentLoginResult: vi.fn(() => new Promise<AgentLogin>((resolve) => { end = resolve })),
    })
    act(() => openSignIn({ agent: 'claude', mode: 'add' }))
    const dialog = await screen.findByRole('dialog')
    await within(dialog).findByRole('button', { name: 'Return to the sign-in' })
    vi.mocked(client.agentLoginState).mockImplementation(() => new Promise((_, reject) => { fail = reject }))
    await act(async () => end({ id: signIn.login_id, name: 'elsewhere', kind: 'subscription', automatic: true, shared: true, position: 2 }))
    expect(within(dialog).queryByRole('button', { name: 'Return to the sign-in' })).toBeNull()
    await act(async () => fail(new Error('agent.login.list: the server is restarting')))
    expect((await within(dialog).findByRole('alert')).textContent).toContain('agent.login.list: the server is restarting')
    vi.mocked(client.agentLoginState).mockResolvedValue(state())
    await user.click(within(dialog).getByRole('button', { name: 'Retry' }))
    expect(await within(dialog).findByRole('textbox', { name: 'Name' })).toBeDefined()
  })

  it('keeps offering a running sign-in when a proxy times out the wait on its result, and waits again', async () => {
    const signIn = { login_id: 'lgn-run00000007', name: 'elsewhere', ends_at: new Date(Date.now() + 5 * 60_000).toISOString() }
    const result = vi.fn<Api['agentLoginResult']>()
      .mockRejectedValueOnce(new ApiError(504, 'agent.login.result: 504 Gateway Timeout'))
      .mockImplementation(() => new Promise<never>(() => {}))
    const client = show({ agentLoginState: vi.fn(async () => state({ sign_in: signIn })), agentLoginResult: result })
    act(() => openSignIn({ agent: 'claude', mode: 'add' }))
    const dialog = await screen.findByRole('dialog')
    await within(dialog).findByRole('button', { name: 'Return to the sign-in' })
    await waitFor(() => expect(result).toHaveBeenCalledTimes(2), { timeout: 3000 })
    expect(client.agentLoginState).toHaveBeenCalled()
    expect(within(dialog).getByRole('button', { name: 'Return to the sign-in' })).toBeDefined()
    expect(within(dialog).getByRole('button', { name: 'Cancel sign-in' })).toBeDefined()
  })

  it('drops the running sign-in it offers once another device ends it', async () => {
    let end = (_: AgentLogin) => {}
    const signIn = { login_id: 'lgn-run00000005', name: 'elsewhere', ends_at: new Date(Date.now() + 5 * 60_000).toISOString() }
    const client = show({
      agentLoginState: vi.fn(async () => state({ sign_in: signIn })),
      agentLoginResult: vi.fn(() => new Promise<AgentLogin>((resolve) => { end = resolve })),
    })
    act(() => openSignIn({ agent: 'claude', mode: 'add' }))
    const dialog = await screen.findByRole('dialog')
    expect((await within(dialog).findByRole('status')).textContent).toContain('Sign-in for elsewhere is still running')
    vi.mocked(client.agentLoginState).mockResolvedValue(state())
    await act(async () => end({ id: signIn.login_id, name: 'elsewhere', kind: 'subscription', automatic: true, shared: true, position: 2 }))
    expect(await within(dialog).findByRole('textbox', { name: 'Name' })).toBeDefined()
  })


  it('offers the running sign-in the server lists, at every entry point, with Return and Cancel sign-in', async () => {
    const user = userEvent.setup()
    show({
      agentLoginState: vi.fn(async () => state({ sign_in: { login_id: 'lgn-run00000002', name: 'team-max', ends_at: new Date(Date.now() + 5 * 60_000).toISOString() } })),
      agentLoginResult: vi.fn(() => new Promise<never>(() => {})),
    })
    act(() => openSignIn({ agent: 'claude', mode: 'add' }))
    const dialog = await screen.findByRole('dialog')
    const running = await within(dialog).findByRole('status')
    expect(running.textContent).toContain('Sign-in for team-max is still running')
    expect(running.textContent).toContain('If you do not finish, it stops in about 5 minutes and adds nothing.')
    expect(within(dialog).queryByRole('textbox', { name: 'Name' })).toBeNull()
    expect(within(dialog).getByRole('button', { name: 'Cancel sign-in' })).toBeDefined()
    await user.click(within(dialog).getByRole('button', { name: 'Return to the sign-in' }))
    expect(within(dialog).getByRole('heading', { name: 'Sign in to team-max' })).toBeDefined()
    await waitFor(() => expect(signInSockets()[0]!.url).toContain('agent_login=lgn-run00000002'))
  })

  it('signs an added login in again in its place, sending replace', async () => {
    const user = userEvent.setup()
    const client = show({ agentLoginAdd: vi.fn(async () => ({ login_id: 'lgn-new00000006' })), agentLoginResult: vi.fn(() => new Promise<never>(() => {})) })
    act(() => openSignIn({ agent: 'claude', mode: 'again', login: work.id }))
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByRole('heading', { name: 'Sign in to work again' })).toBeDefined()
    await user.click(within(dialog).getByRole('button', { name: 'Start sign-in' }))
    expect(client.agentLoginAdd).toHaveBeenCalledWith('claude', 'work', { replace: work.id })
  })

  it('returns to a running sign-in again as one, and ends with the login kept in its place', async () => {
    let end = (_: AgentLogin) => {}
    const signIn = { login_id: 'lgn-run00000003', name: 'work', replaces: work.id, ends_at: new Date(Date.now() + 5 * 60_000).toISOString() }
    show({
      agentLoginState: vi.fn(async () => state({ sign_in: signIn })),
      agentLoginResult: vi.fn(() => new Promise<AgentLogin>((resolve) => { end = resolve })),
    })
    const onAdded = vi.fn()
    act(() => openSignIn({ agent: 'claude', mode: 'add', login: signIn.login_id, onAdded }))
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByRole('heading', { name: 'Sign in to work again' })).toBeDefined()
    expect(within(dialog).getByRole('list', { name: 'Steps' }).textContent).toBe('Sign in2Done')
    await act(async () => end({ ...work, problem: undefined }))
    expect(await within(dialog).findByRole('heading', { name: 'Signed in again: work' })).toBeDefined()
    expect(await within(dialog).findByText('Kept second in your Claude Code login order.')).toBeDefined()
    expect(onAdded).not.toHaveBeenCalled()
  })

  it("shows a refused sign-in again in the server's words, and that the login was not signed in again", async () => {
    const user = userEvent.setup()
    const refusal = 'this sign-in is the account and organisation your login "default" is signed in to, so your login "work" was not signed in again; sign in to the account it holds'
    show({
      agentLoginAdd: vi.fn(async () => ({ login_id: 'lgn-new00000008' })),
      agentLoginResult: vi.fn(async () => { throw new ApiError(200, refusal, -32002) }),
    })
    act(() => openSignIn({ agent: 'claude', mode: 'again', login: work.id }))
    const dialog = await screen.findByRole('dialog')
    await user.click(await within(dialog).findByRole('button', { name: 'Start sign-in' }))
    expect((await within(dialog).findByRole('alert')).textContent).toBe(refusal)
    expect(within(dialog).getByRole('heading', { name: 'Not signed in again: work' })).toBeDefined()
    expect(within(dialog).getByRole('list', { name: 'Steps' }).querySelector('[aria-current="step"]')!.textContent).toBe('Not signed in, failed')
  })
})

describe('sign-in dialog: default login', () => {
  it("runs the agent's login command in a fresh Environment tab as `<command>; exit`, without a paste field for a device sign-in", async () => {
    const codex = agentInfo({ name: 'codex', display_name: 'Codex', login_command: 'codex login --device-auth', login_found: false })
    show({ agentList: vi.fn(async () => [codex]) })
    act(() => openSignIn({ agent: 'codex', mode: 'first' }))
    const dialog = await screen.findByRole('dialog', { name: 'Sign in to Codex' })
    fireEvent.click(await within(dialog).findByRole('button', { name: 'Start device sign-in' }))
    await waitFor(() => expect(tabSockets()).toHaveLength(1))
    expect(tabSockets()[0]!.url).toMatch(/tab=login-codex-[a-z0-9]{6}(&|$)/)
    accept(tabSockets()[0]!)
    expect(inputs(tabSockets()[0]!)).toEqual(['codex login --device-auth; exit\r'])
    expect(within(dialog).queryByRole('textbox', { name: 'Paste code' })).toBeNull()
  })

  it('checks again at Start when an earlier device sign-in finishes after reopening', async () => {
    const codex = agentInfo({ name: 'codex', display_name: 'Codex', login_command: 'codex login --device-auth', login_found: false, api_key_login: true })
    const client = show({ agentList: vi.fn(async () => [codex]) })
    const start = async () => fireEvent.click(await screen.findByRole('button', { name: 'Start device sign-in' }))
    act(() => openSignIn({ agent: 'codex', mode: 'first' }))
    await start()
    await waitFor(() => expect(tabSockets()).toHaveLength(1))
    accept(tabSockets()[0]!)
    fireEvent.click(screen.getByText('Close', { selector: 'button' }))
    act(() => openSignIn({ agent: 'codex', mode: 'first' }))
    await screen.findByRole('button', { name: 'Start device sign-in' })
    vi.mocked(client.agentList).mockResolvedValue([{ ...codex, login_found: true }])
    await start()
    const warning = (await screen.findByRole('alert')).textContent
    expect(warning).toMatch(/login or sign-in options changed.*device sign-in did not start.*review/i)
    expect(warning).not.toMatch(/key/i)
    fireEvent.click(screen.getByRole('checkbox', { name: 'Replace my existing Codex login' }))
    expect(tabSockets()).toHaveLength(1)
    await start()
    await waitFor(() => expect(tabSockets()).toHaveLength(2))
    expect(client.agentLoginCheck).toHaveBeenCalledTimes(2)
    accept(tabSockets()[1]!)
    act(() => tabSockets()[1]!.onclose?.({ code: 1000 }))
    expect(await screen.findByText('Account change unconfirmed')).toBeDefined()
  })

  it('cannot confirm a Codex account changed just because a login still exists', async () => {
    const codex = agentInfo({ name: 'codex', display_name: 'Codex', login_command: 'codex login --device-auth', login_found: true, api_key_login: true })
    const client = show({ agentList: vi.fn(async () => [codex]) })
    act(() => openSignIn({ agent: 'codex', mode: 'again', switching: true }))
    fireEvent.click(await screen.findByRole('checkbox', { name: 'Replace my existing Codex login' }))
    fireEvent.click(screen.getByRole('button', { name: 'Start device sign-in' }))
    await waitFor(() => expect(tabSockets()).toHaveLength(1))
    expect(client.agentLoginCheck).toHaveBeenCalledTimes(2)
    accept(tabSockets()[0]!)
    act(() => tabSockets()[0]!.onclose?.({ code: 1000 }))
    expect(await screen.findByText('Account change unconfirmed')).toBeDefined()
    expect(screen.queryByText('Login found')).toBeNull()
    expect(screen.getByRole('button', { name: 'Start again' })).toBeDefined()
  })

  it('offers Cancel sign-in only once the terminal attached, so the command is not started after a cancel', async () => {
    const codex = agentInfo({ name: 'codex', display_name: 'Codex', login_command: 'codex login --device-auth', login_found: false })
    show({ agentList: vi.fn(async () => [codex]) })
    act(() => openSignIn({ agent: 'codex', mode: 'first' }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.click(await within(dialog).findByRole('button', { name: 'Start device sign-in' }))
    await waitFor(() => expect(tabSockets()).toHaveLength(1))
    expect(within(dialog).getByRole('button', { name: 'Cancel sign-in' })).toHaveProperty('disabled', true)
    accept(tabSockets()[0]!)
    expect(within(dialog).getByRole('button', { name: 'Cancel sign-in' })).toHaveProperty('disabled', false)
  })

  it('says plainly that it opens no link for an agent whose sign-in pages it does not know', async () => {
    const copilot = agentInfo({ name: 'copilot', display_name: 'Copilot', login_command: 'copilot login', login_found: false })
    show({ agentList: vi.fn(async () => [copilot]) })
    act(() => openSignIn({ agent: 'copilot', mode: 'first' }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.click(await within(dialog).findByRole('button', { name: 'Start sign-in' }))
    await waitFor(() => expect(tabSockets()).toHaveLength(1))
    act(() => { expect(xterm.onLink!('https://github.com/login/device')).toBe(true) })
    expect(within(dialog).getByText('https://github.com/login/device').closest('p')!.textContent).toBe('Not opened: Cloudfield opens only the sign-in pages it knows, and it knows none for Copilot. Copy the link from the terminal: https://github.com/login/device')
  })

  it("shows the default login's own sharing rule on Done", async () => {
    const claude = agentInfo({ display_name: 'Claude Code', login_command: 'claude auth login', login_found: false })
    const client = show({ agentList: vi.fn(async () => [claude]) })
    useStore.setState({ info: { ...serverInfo, features: ['logins', 'logins-per-use-unshared', 'logins-share-choice'] } })
    act(() => openSignIn({ agent: 'claude', mode: 'first' }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.click(await within(dialog).findByRole('button', { name: 'Start sign-in' }))
    await waitFor(() => expect(tabSockets()).toHaveLength(1))
    accept(tabSockets()[0]!)
    vi.mocked(client.agentList).mockResolvedValue([{ ...claude, login_found: true }])
    vi.mocked(client.agentLoginState).mockResolvedValue(state({ logins: [{ ...fallback, kind: 'console', per_use: true }] }))
    act(() => tabSockets()[0]!.onclose?.({ code: 1000 }))
    await within(dialog).findByRole('button', { name: 'Done' })
    expect(within(dialog).getByRole('list', { name: 'Steps' }).textContent).toBe('Sign in, doneDone, done')
    const share = within(dialog).getByRole('switch', { name: 'Use for shares' })
    expect(document.getElementById(share.getAttribute('aria-describedby')!)!.textContent).toBe('A share cannot use this kind of login.')
  })

  it('shows Done for a default login only from the list read after the exit, with a failed read verbatim and Retry', async () => {
    const user = userEvent.setup()
    const claude = agentInfo({ display_name: 'Claude Code', login_command: 'claude auth login', login_found: false })
    let fail = (_: Error) => {}
    const client = show({ agentList: vi.fn(async () => [claude]) })
    act(() => openSignIn({ agent: 'claude', mode: 'first' }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.click(await within(dialog).findByRole('button', { name: 'Start sign-in' }))
    await waitFor(() => expect(tabSockets()).toHaveLength(1))
    accept(tabSockets()[0]!)
    vi.mocked(client.agentList).mockResolvedValue([{ ...claude, login_found: true }])
    vi.mocked(client.agentLoginState).mockImplementation(() => new Promise((_, reject) => { fail = reject }))
    act(() => tabSockets()[0]!.onclose?.({ code: 1000 }))
    expect(await within(dialog).findByText('Reading your logins…')).toBeDefined()
    expect(within(dialog).queryByRole('switch', { name: 'Use for shares' })).toBeNull()
    await act(async () => fail(new Error('agent.login.list: the server is restarting')))
    expect((await within(dialog).findByRole('alert')).textContent).toContain('agent.login.list: the server is restarting')
    expect(within(dialog).queryByRole('switch', { name: 'Use for shares' })).toBeNull()
    vi.mocked(client.agentLoginState).mockResolvedValue(state({ logins: [{ ...fallback, kind: 'console', per_use: true }] }))
    await user.click(within(dialog).getByRole('button', { name: 'Retry' }))
    expect(await within(dialog).findByRole('switch', { name: 'Use for shares' })).toBeDefined()
  })

  it('reads the login back once the command exits, and says when the agent is still signed out', async () => {
    const codex = agentInfo({ name: 'codex', display_name: 'Codex', login_command: 'codex login --device-auth', login_found: false })
    const client = show({ agentList: vi.fn(async () => [codex]) })
    act(() => openSignIn({ agent: 'codex', mode: 'first' }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.click(await within(dialog).findByRole('button', { name: 'Start device sign-in' }))
    await waitFor(() => expect(tabSockets()).toHaveLength(1))
    accept(tabSockets()[0]!)
    vi.mocked(client.agentList).mockResolvedValue([{ ...codex, login_found: true, login_problem: '~/.codex/auth.json: no token' }])
    act(() => tabSockets()[0]!.onclose?.({ code: 1000 }))
    expect((await within(dialog).findByRole('alert')).textContent).toBe('Codex is still signed out: ~/.codex/auth.json: no token')
  })
})

describe('sign-in dialog: Claude subscription or Anthropic Console', () => {
  const claude = agentInfo({ display_name: 'Claude Code', login_command: 'claude auth login', console_login_command: 'claude auth login --console', login_found: false })
  const consoleDetail = (dialog: HTMLElement) => document.getElementById(within(dialog).getByRole('radiogroup', { name: 'Sign in with' }).getAttribute('aria-describedby')!)!.textContent
  const apiKeyRefusal = 'the sign-in saved an Anthropic Console API key, which Cloudfield does not keep as an added login; nothing was added'

  it('asks which account before the default login opens its terminal, then runs the chosen command', async () => {
    const user = userEvent.setup()
    show({ agentList: vi.fn(async () => [claude]) })
    act(() => openSignIn({ agent: 'claude', mode: 'first' }))
    const dialog = await screen.findByRole('dialog', { name: 'Sign in to Claude Code' })
    const subscription = await within(dialog).findByRole('radio', { name: 'Claude subscription' })
    expect(subscription.getAttribute('aria-checked')).toBe('true')
    expect(within(dialog).getByText('Pro, Max, Ultra, Team or Enterprise, signed in at claude.ai')).toBeDefined()
    expect(within(dialog).getByText('claude auth login', { selector: 'span' })).toBeDefined()
    expect(tabSockets()).toHaveLength(0)
    await user.click(within(dialog).getByRole('radio', { name: 'Anthropic Console' }))
    expect(within(dialog).getByText('claude auth login --console', { selector: 'span' })).toBeDefined()
    expect(consoleDetail(dialog)).toBe("If Claude Code asks how to sign in, choose Sign in with your Console account, which creates no API key. A sign-in that saves an API key instead, as Create an API key does, keeps that key as your default login, in Claude Code's configuration in your home. Either way the API bills each request.")
    await user.click(within(dialog).getByRole('button', { name: 'Start sign-in' }))
    await waitFor(() => expect(tabSockets()).toHaveLength(1))
    accept(tabSockets()[0]!)
    expect(inputs(tabSockets()[0]!)).toEqual(['claude auth login --console; exit\r'])
  })

  it('starts the default login at the Console only once its kind is read', async () => {
    let answer = (_: AgentLoginListResult) => {}
    show({ agentList: vi.fn(async () => [claude]), agentLoginState: vi.fn(() => new Promise<AgentLoginListResult>((resolve) => { answer = resolve })) })
    act(() => openSignIn({ agent: 'claude', mode: 'again' }))
    const dialog = await screen.findByRole('dialog', { name: 'Sign in to Claude Code again' })
    expect(await within(dialog).findByText('Reading your logins…')).toBeDefined()
    expect(within(dialog).getByRole('button', { name: 'Start sign-in' })).toHaveProperty('disabled', true)
    await act(async () => answer(state({ logins: [{ ...fallback, kind: 'api_key', per_use: true }] })))
    expect((await within(dialog).findByRole('radio', { name: 'Anthropic Console' })).getAttribute('aria-checked')).toBe('true')
  })

  it("shows a failed read of the default login's kind with Retry, checks nothing until picked, and a read landing after Start changes nothing", async () => {
    const user = userEvent.setup()
    let answer = (_: AgentLoginListResult) => {}
    const agentLoginState = vi.fn<Api['agentLoginState']>()
      .mockRejectedValueOnce(new Error('agent.login.list: the server is restarting'))
      .mockImplementationOnce(() => new Promise<AgentLoginListResult>((resolve) => { answer = resolve }))
    show({ agentList: vi.fn(async () => [claude]), agentLoginState })
    act(() => openSignIn({ agent: 'claude', mode: 'again' }))
    const dialog = await screen.findByRole('dialog', { name: 'Sign in to Claude Code again' })
    expect((await within(dialog).findByRole('alert')).textContent).toContain('agent.login.list: the server is restarting')
    for (const name of ['Claude subscription', 'Anthropic Console']) expect(within(dialog).getByRole('radio', { name }).getAttribute('aria-checked')).toBe('false')
    expect(within(dialog).getByRole('button', { name: 'Start sign-in' })).toHaveProperty('disabled', true)
    await user.click(within(dialog).getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(agentLoginState).toHaveBeenCalledTimes(2))
    await user.click(within(dialog).getByRole('radio', { name: 'Claude subscription' }))
    await user.click(within(dialog).getByRole('button', { name: 'Start sign-in' }))
    await waitFor(() => expect(tabSockets()).toHaveLength(1))
    await act(async () => answer(state({ logins: [{ ...fallback, kind: 'api_key', per_use: true }] })))
    accept(tabSockets()[0]!)
    expect(inputs(tabSockets()[0]!)).toEqual(['claude auth login; exit\r'])
    expect(within(dialog).getByText('claude auth login', { selector: 'span' })).toBeDefined()
  })

  it('adds a login through the Console when chosen on the Name step, and says what an API key leads to', async () => {
    const user = userEvent.setup()
    const client = show({
      agentList: vi.fn(async () => [claude]),
      agentLoginAdd: vi.fn(async () => ({ login_id: 'lgn-new00000009' })),
      agentLoginResult: vi.fn(() => new Promise<never>(() => {})),
    })
    act(() => openSignIn({ agent: 'claude', mode: 'add' }))
    const dialog = await screen.findByRole('dialog', { name: 'Add a Claude Code login' })
    await user.type(within(dialog).getByRole('textbox', { name: 'Name' }), 'api')
    await user.click(await within(dialog).findByRole('radio', { name: 'Anthropic Console' }))
    expect(within(dialog).getByText('Sign in to another Claude subscription or Anthropic Console account beside your default login.')).toBeDefined()
    expect(consoleDetail(dialog)).toBe('If Claude Code asks how to sign in, choose Sign in with your Console account, which creates no API key. A sign-in that saves an API key instead, as Create an API key does, adds nothing: Cloudfield does not keep an added login holding an API key.')
    await user.click(within(dialog).getByRole('button', { name: 'Start sign-in' }))
    expect(client.agentLoginAdd).toHaveBeenCalledWith('claude', 'api', { shared: true, console: true })
    expect(await within(dialog).findByText('claude auth login --console', { selector: 'span' })).toBeDefined()
  })

  it('holds the choice while agent.login.add is pending', async () => {
    const user = userEvent.setup()
    show({ agentList: vi.fn(async () => [claude]), agentLoginAdd: vi.fn(() => new Promise<never>(() => {})) })
    act(() => openSignIn({ agent: 'claude', mode: 'add' }))
    const dialog = await screen.findByRole('dialog', { name: 'Add a Claude Code login' })
    await user.type(within(dialog).getByRole('textbox', { name: 'Name' }), 'api')
    await user.click(await within(dialog).findByRole('radio', { name: 'Anthropic Console' }))
    await user.click(within(dialog).getByRole('button', { name: 'Start sign-in' }))
    for (const name of ['Claude subscription', 'Anthropic Console']) expect(within(dialog).getByRole('radio', { name })).toHaveProperty('disabled', true)
  })

  it('waits for agent.list before offering Start, and shows its failure with Retry instead of starting a subscription sign-in', async () => {
    const user = userEvent.setup()
    const client = show({ agentList: vi.fn(async () => { throw new Error('agent.list: the server is restarting') }) })
    act(() => openSignIn({ agent: 'claude', mode: 'add' }))
    const dialog = await screen.findByRole('dialog', { name: 'Add a Claude Code login' })
    expect((await within(dialog).findByRole('alert')).textContent).toContain('agent.list: the server is restarting')
    expect(within(dialog).queryByRole('button', { name: 'Start sign-in' })).toBeNull()
    vi.mocked(client.agentList).mockResolvedValue([claude])
    await user.click(within(dialog).getByRole('button', { name: 'Retry' }))
    expect(await within(dialog).findByRole('radio', { name: 'Anthropic Console' })).toBeDefined()
  })

  it('keeps the Console chosen when Start again follows a refused sign-in', async () => {
    const user = userEvent.setup()
    show({
      agentList: vi.fn(async () => [claude]),
      agentLoginAdd: vi.fn(async () => ({ login_id: 'lgn-new00000011' })),
      agentLoginResult: vi.fn(async () => { throw new ApiError(200, apiKeyRefusal, -32603) }),
    })
    act(() => openSignIn({ agent: 'claude', mode: 'add' }))
    const dialog = await screen.findByRole('dialog', { name: 'Add a Claude Code login' })
    await user.type(within(dialog).getByRole('textbox', { name: 'Name' }), 'api')
    await user.click(await within(dialog).findByRole('radio', { name: 'Anthropic Console' }))
    await user.click(within(dialog).getByRole('button', { name: 'Start sign-in' }))
    await user.click(await within(dialog).findByRole('button', { name: 'Start again' }))
    expect((await within(dialog).findByRole('radio', { name: 'Anthropic Console' })).getAttribute('aria-checked')).toBe('true')
  })

  it("signs an added login in again as its own kind, says so, and offers no other", async () => {
    const user = userEvent.setup()
    const client = show({
      agentList: vi.fn(async () => [claude]),
      agentLoginState: vi.fn(async () => state({ logins: [fallback, { ...work, kind: 'console', per_use: true }] })),
      agentLoginAdd: vi.fn(async () => ({ login_id: 'lgn-new00000010' })),
      agentLoginResult: vi.fn(() => new Promise<never>(() => {})),
    })
    act(() => openSignIn({ agent: 'claude', mode: 'again', login: work.id }))
    const dialog = await screen.findByRole('dialog', { name: 'Sign in to work again' })
    expect(await within(dialog).findByText('Signs in with Anthropic Console, as this login does; to sign in with a Claude subscription, add a new login.')).toBeDefined()
    expect(within(dialog).getByText(/replaces nothing/).textContent).toBe('If Claude Code asks how to sign in, choose Sign in with your Console account, which creates no API key. A sign-in that saves an API key instead, as Create an API key does, replaces nothing: this login stays as it was.')
    expect(within(dialog).queryByRole('radiogroup', { name: 'Sign in with' })).toBeNull()
    await user.click(within(dialog).getByRole('button', { name: 'Start sign-in' }))
    expect(client.agentLoginAdd).toHaveBeenCalledWith('claude', 'work', { replace: work.id, console: true })
  })

  it('does not sign a Console login in again as a subscription on a server that lists no Console sign-in', async () => {
    const client = show({
      agentList: vi.fn(async () => [{ ...claude, console_login_command: undefined }]),
      agentLoginState: vi.fn(async () => state({ logins: [fallback, { ...work, kind: 'console', per_use: true }] })),
    })
    act(() => openSignIn({ agent: 'claude', mode: 'again', login: work.id }))
    const dialog = await screen.findByRole('dialog', { name: 'Sign in to work again' })
    expect((await within(dialog).findByRole('alert')).textContent).toBe('This login signs in with Anthropic Console, and this server cannot run an Anthropic Console sign-in: agent.list gives Claude Code no console_login_command. An admin updates the server with cloudfield server update.')
    expect(within(dialog).queryByRole('button', { name: 'Start sign-in' })).toBeNull()
    expect(within(dialog).getByText('Close', { selector: 'button' })).toBeDefined()
    expect(client.agentLoginAdd).not.toHaveBeenCalled()
  })

  it('keeps Sign in again and the Console for a sign-in returned to from its row that ends before the list is read', async () => {
    const user = userEvent.setup()
    let listed = (_: AgentLoginListResult) => {}
    const read = new Promise<AgentLoginListResult>((resolve) => { listed = resolve })
    const client = show({
      agentList: vi.fn(async () => [claude]),
      agentLoginState: vi.fn(() => read),
      agentLoginResult: vi.fn(async () => { throw new ApiError(200, 'the sign-in ended before Claude Code saved a login; nothing was added', -32603) }),
      agentLoginAdd: vi.fn(() => new Promise<never>(() => {})),
    })
    act(() => openSignIn({ agent: 'claude', mode: 'add', login: 'lgn-run00000009', name: 'work', replaces: work.id, console: true }))
    expect(await screen.findByRole('dialog', { name: 'Not signed in again: work' })).toBeDefined()
    await act(async () => listed(state({ logins: [fallback, { ...work, kind: 'console', per_use: true }] })))
    await user.click(await screen.findByRole('button', { name: 'Start again' }))
    const dialog = await screen.findByRole('dialog', { name: 'Sign in to work again' })
    await user.click(within(dialog).getByRole('button', { name: 'Start sign-in' }))
    expect(client.agentLoginAdd).toHaveBeenCalledWith('claude', 'work', { replace: work.id, console: true })
  })

  for (const [console, command] of [[true, 'claude auth login --console'], [undefined, 'claude auth login']] as const) {
    it(`names ${command} when it returns to a running sign-in the server lists${console ? ' as the Console' : ' without console'}`, async () => {
      const user = userEvent.setup()
      const signIn = { login_id: 'lgn-run00000004', name: 'api', console, ends_at: new Date(Date.now() + 5 * 60_000).toISOString() }
      show({
        agentList: vi.fn(async () => [claude]),
        agentLoginState: vi.fn(async () => state({ sign_in: signIn })),
        agentLoginResult: vi.fn(() => new Promise<never>(() => {})),
      })
      act(() => openSignIn({ agent: 'claude', mode: 'add', login: signIn.login_id }))
      const dialog = await screen.findByRole('dialog', { name: 'Sign in to api' })
      expect(await within(dialog).findByText(command, { selector: 'span' })).toBeDefined()
      act(() => closeSignIn())
      act(() => openSignIn({ agent: 'claude', mode: 'add' }))
      const again = await screen.findByRole('dialog', { name: 'Add a Claude Code login' })
      await user.click(await within(again).findByRole('button', { name: 'Return to the sign-in' }))
      expect(await within(again).findByText(command, { selector: 'span' })).toBeDefined()
    })
  }
})

describe('sign-in dialog: switching the default login', () => {
  const claude = agentInfo({ display_name: 'Claude Code', login_command: 'claude auth login', console_login_command: 'claude auth login --console', login_found: true })
  const refusal = 'agent.login.check: your default login is in use by your sessions run-test000001 (they hold it until they end and their sandboxes are removed), and signing it in again rewrites the files they sign in with; sign it in again once no session uses it'

  async function signInWith(client: Api, kind: string, after: AgentLogin) {
    const user = userEvent.setup()
    const dialog = await screen.findByRole('dialog', { name: 'Switch Claude Code account' })
    await user.click(await within(dialog).findByRole('radio', { name: kind }))
    await user.click(within(dialog).getByRole('button', { name: 'Start sign-in' }))
    await waitFor(() => expect(tabSockets()).toHaveLength(1))
    accept(tabSockets()[0]!)
    vi.mocked(client.agentLoginState).mockResolvedValue(state({ logins: [after] }))
    act(() => tabSockets()[0]!.onclose?.({ code: 1000 }))
    await within(dialog).findByRole('button', { name: 'Done' })
    return dialog
  }

  it("refuses in the server's words while sessions use the default login, opens no terminal, and starts once Retry passes", async () => {
    const user = userEvent.setup()
    const client = show({ agentList: vi.fn(async () => [claude]), agentLoginCheck: vi.fn<Api['agentLoginCheck']>().mockRejectedValueOnce(new Error(refusal)).mockResolvedValue({}) })
    act(() => openSignIn({ agent: 'claude', mode: 'again', switching: true }))
    const dialog = await screen.findByRole('dialog', { name: 'Switch Claude Code account' })
    expect((await within(dialog).findByRole('alert')).textContent).toBe(`${refusal}Retry`)
    expect(client.agentLoginCheck).toHaveBeenCalledWith('claude')
    expect(within(dialog).queryByRole('radiogroup', { name: 'Sign in with' })).toBeNull()
    expect(tabSockets()).toHaveLength(0)
    await user.click(within(dialog).getByRole('button', { name: 'Retry' }))
    expect(await within(dialog).findByRole('radiogroup', { name: 'Sign in with' })).toBeDefined()
    expect(client.agentLoginCheck).toHaveBeenCalledTimes(2)
  })

  it('checks again on Start sign-in, as a session may have started since the dialog opened, and opens the terminal only once that passes', async () => {
    const user = userEvent.setup()
    const client = show({ agentList: vi.fn(async () => [claude]), agentLoginCheck: vi.fn<Api['agentLoginCheck']>().mockResolvedValueOnce({}).mockRejectedValueOnce(new Error(refusal)).mockResolvedValue({}) })
    act(() => openSignIn({ agent: 'claude', mode: 'again', switching: true }))
    const dialog = await screen.findByRole('dialog', { name: 'Switch Claude Code account' })
    await user.click(await within(dialog).findByRole('radio', { name: 'Anthropic Console' }))
    await user.click(within(dialog).getByRole('button', { name: 'Start sign-in' }))
    expect((await within(dialog).findByRole('alert')).textContent).toBe(`${refusal}Retry`)
    expect(client.agentLoginCheck).toHaveBeenCalledTimes(2)
    expect(tabSockets()).toHaveLength(0)
    await user.click(within(dialog).getByRole('button', { name: 'Retry' }))
    await user.click(await within(dialog).findByRole('button', { name: 'Start sign-in' }))
    await waitFor(() => expect(tabSockets()).toHaveLength(1))
    expect(client.agentLoginCheck).toHaveBeenCalledTimes(4)
    accept(tabSockets()[0]!)
    expect(inputs(tabSockets()[0]!)).toEqual(['claude auth login --console; exit\r'])
  })

  it('checks nothing for a sign-in that is not switching, and runs on a server without agent.login.check', async () => {
    const client = show({ agentList: vi.fn(async () => [claude]), agentLoginCheck: vi.fn<Api['agentLoginCheck']>(async () => { throw new ApiError(200, 'unknown method agent.login.check', -32601) }) })
    act(() => openSignIn({ agent: 'claude', mode: 'again' }))
    let dialog = await screen.findByRole('dialog', { name: 'Sign in to Claude Code again' })
    expect(await within(dialog).findByRole('radiogroup', { name: 'Sign in with' })).toBeDefined()
    expect(client.agentLoginCheck).not.toHaveBeenCalled()
    act(() => closeSignIn())
    act(() => openSignIn({ agent: 'claude', mode: 'again', switching: true }))
    dialog = await screen.findByRole('dialog', { name: 'Switch Claude Code account' })
    expect(await within(dialog).findByRole('radiogroup', { name: 'Sign in with' })).toBeDefined()
    expect(within(dialog).queryByRole('alert')).toBeNull()
  })

  it('says which file still signs the default login in when the kind read back is not the one chosen', async () => {
    const client = show({ agentList: vi.fn(async () => [claude]) })
    act(() => openSignIn({ agent: 'claude', mode: 'again', switching: true }))
    const dialog = await signInWith(client, 'Anthropic Console', { ...fallback, email: 'ada@example.test' })
    expect(within(dialog).getByRole('alert').textContent).toBe('Claude Code may still use your Claude subscription: ~/.claude/.credentials.json still holds it, though you chose Anthropic Console. Anthropic ranks a claude.ai login that still works above the active Console profile (~/.config/anthropic/credentials/<profile>.json). Cloudfield left that file in place. If this sign-in saved an API key (primaryApiKey in ~/.claude.json, or in ~/.claude/.config.json where that exists), Cloudfield cannot tell which of the two Claude Code uses: Anthropic does not document it.')
    expect(within(dialog).getByRole('status').textContent).toBe('Subscription / max')
  })

  for (const [kind, words] of [
    ['console', 'You chose Claude subscription, but ~/.claude/.credentials.json holds no subscription sign-in, and the active Console profile (~/.config/anthropic/credentials/<profile>.json) is still signed in, so Claude Code in a session uses that profile unless ANTHROPIC_PROFILE names another or a variable or setting Anthropic ranks above it signs Claude Code in.'],
    ['api_key', 'You chose Claude subscription, but ~/.claude/.credentials.json holds no subscription sign-in, and an API key (primaryApiKey) is still saved in ~/.claude.json, or in ~/.claude/.config.json where that exists, so Claude Code in a session uses that key unless CI is set or a variable or setting Anthropic ranks above it signs Claude Code in.'],
  ] as const) {
    it(`says what Cloudfield found, then what Claude Code uses, when a subscription sign-in reads back as ${kind}`, async () => {
      const client = show({ agentList: vi.fn(async () => [claude]) })
      act(() => openSignIn({ agent: 'claude', mode: 'again', switching: true }))
      const dialog = await signInWith(client, 'Claude subscription', { ...fallback, kind, plan: undefined, per_use: true })
      expect(within(dialog).getByRole('alert').textContent).toBe(words)
    })
  }

  it('says the default login did not change, and offers Start again, when it reads back as it was listed at Start', async () => {
    const user = userEvent.setup()
    const ada = { ...fallback, email: 'ada@example.test' }
    const client = show({ agentList: vi.fn(async () => [claude]), agentLoginState: vi.fn(async () => state({ logins: [ada, work] })) })
    act(() => openSignIn({ agent: 'claude', mode: 'again', switching: true }))
    const dialog = await signInWith(client, 'Claude subscription', ada)
    expect(within(dialog).getByRole('alert').textContent).toBe('Your default login did not change: it is the same login and account as before this sign-in. The sign-in may have failed in the terminal, or signed in to the same account.')
    expect(within(dialog).getByRole('status').textContent).toBe('Subscription / max / ada@example.test')
    await user.click(within(dialog).getByRole('button', { name: 'Start again' }))
    expect(await within(dialog).findByRole('radiogroup', { name: 'Sign in with' })).toBeDefined()
    expect(client.agentLoginCheck).toHaveBeenCalledTimes(3)
  })

  it('does not call the login unchanged when the same email reads back in another organization', async () => {
    const ada = { ...fallback, email: 'ada@example.test', organization_id: 'org-personal' }
    const client = show({ agentList: vi.fn(async () => [claude]), agentLoginState: vi.fn(async () => state({ logins: [ada, work] })) })
    act(() => openSignIn({ agent: 'claude', mode: 'again', switching: true }))
    const dialog = await signInWith(client, 'Claude subscription', { ...ada, organization_id: 'org-team' })
    expect(within(dialog).queryByRole('alert')).toBeNull()
    expect(within(dialog).queryByRole('button', { name: 'Start again' })).toBeNull()
  })

  it('does not call the login unchanged when neither read recorded an account to compare', async () => {
    const client = show({ agentList: vi.fn(async () => [claude]) })
    act(() => openSignIn({ agent: 'claude', mode: 'again', switching: true }))
    const dialog = await signInWith(client, 'Claude subscription', fallback)
    expect(within(dialog).queryByRole('alert')).toBeNull()
    expect(within(dialog).queryByRole('button', { name: 'Start again' })).toBeNull()
  })

  it('says both that the kind is not the one chosen and that the login did not change, when a Console sign-in left the subscription as it was', async () => {
    const ada = { ...fallback, email: 'ada@example.test', organization_id: 'org-test0001', organization_name: 'Test Org' }
    const client = show({ agentList: vi.fn(async () => [claude]), agentLoginState: vi.fn(async () => state({ logins: [ada, work] })) })
    act(() => openSignIn({ agent: 'claude', mode: 'again', switching: true }))
    const dialog = await signInWith(client, 'Anthropic Console', ada)
    const alert = within(dialog).getByRole('alert').textContent
    expect(alert).toContain('Claude Code may still use your Claude subscription: ~/.claude/.credentials.json still holds it, though you chose Anthropic Console.')
    expect(alert).toContain('Your default login did not change')
    expect(within(dialog).getByRole('status').textContent).toBe('Subscription / max')
    expect(within(dialog).getByRole('button', { name: 'Start again' })).toBeDefined()
  })

  it('shows a plain success when the kind read back is the one chosen', async () => {
    const client = show({ agentList: vi.fn(async () => [claude]) })
    act(() => openSignIn({ agent: 'claude', mode: 'again', switching: true }))
    const dialog = await signInWith(client, 'Anthropic Console', { ...fallback, kind: 'console', plan: undefined, per_use: true, email: 'ivy@example.test' })
    expect(inputs(tabSockets()[0]!)).toEqual(['claude auth login --console; exit\r'])
    expect(within(dialog).queryByRole('alert')).toBeNull()
    expect(within(dialog).getByRole('status').textContent).toContain('Console / ivy@example.test')
  })
})

describe('sign-in dialog: a sign-in of the default login the CLI started', () => {
  const sentence = 'Run this command in your terminal to sign in.cloudfield agent login claude'
  const ends_at = new Date(Date.now() + 5 * 60_000).toISOString()
  const pending = { login_id: 'lgn-run00000011', name: 'default', replaces: 'default', ends_at }

  it.each([
    { name: 'returned to from Agents', target: { agent: 'claude', mode: 'add' as const, login: pending.login_id, name: pending.name, replaces: pending.replaces, console: false } },
    { name: 'met by Add login', target: { agent: 'claude', mode: 'add' as const } },
    { name: 'met by Sign in again of an added login', target: { agent: 'claude', mode: 'again' as const, login: work.id } },
  ])('gives the CLI command for one $name, and opens no sign-in socket and adds nothing', async ({ target }) => {
    const client = show({
      agentLoginState: vi.fn(async () => state({ sign_in: pending })),
      agentLoginResult: vi.fn(() => new Promise<never>(() => {})),
    })
    act(() => openSignIn(target))
    const dialog = await screen.findByRole('dialog')
    await waitFor(() => expect(dialog.textContent).toContain(sentence))
    expect(within(dialog).queryByRole('button', { name: /Return to the sign-in|Start sign-in|Start again|Cancel sign-in/ })).toBeNull()
    expect(within(dialog).queryByRole('textbox')).toBeNull()
    expect(within(dialog).getByText('Close', { selector: 'button' })).toBeDefined()
    expect(signInSockets()).toHaveLength(0)
    expect(tabSockets()).toHaveLength(0)
    expect(client.agentLoginSocket).not.toHaveBeenCalled()
    expect(client.terminalSocket).not.toHaveBeenCalled()
    expect(client.agentLoginAdd).not.toHaveBeenCalled()
    expect(client.agentLoginApiKey).not.toHaveBeenCalled()
    expect(client.agentLoginResult).not.toHaveBeenCalled()
  })

  it('still returns to a running sign-in again of an added login', async () => {
    const again = { login_id: 'lgn-run00000012', name: work.name, replaces: work.id, ends_at }
    const client = show({
      agentLoginState: vi.fn(async () => state({ sign_in: again })),
      agentLoginResult: vi.fn(() => new Promise<never>(() => {})),
    })
    act(() => openSignIn({ agent: 'claude', mode: 'add', login: again.login_id, name: again.name, replaces: again.replaces, console: false }))
    const dialog = await screen.findByRole('dialog')
    await waitFor(() => expect(signInSockets()).toHaveLength(1))
    expect(dialog.textContent).not.toContain(sentence)
    expect(client.agentLoginAdd).not.toHaveBeenCalled()
  })
})

describe('sign-in dialog: default login the server signs in outside the dashboard', () => {
  const sentence = (agent: string) => `Run this command in your terminal to sign in.cloudfield agent login ${agent}`
  const claude = agentInfo({ display_name: 'Claude Code', login_command: 'claude auth login', console_login_command: 'claude auth login --console', login_found: false, sign_in_sandbox: true })
  const started = /^Start (device )?sign-in$|^Save API key$/

  it.each([
    { name: 'Claude Code', agent: claude, target: { agent: 'claude', mode: 'first' as const } },
    { name: 'Claude Code switching accounts', agent: { ...claude, login_found: true }, target: { agent: 'claude', mode: 'again' as const, switching: true } },
    {
      name: 'Codex with an API key login',
      agent: agentInfo({ name: 'codex', display_name: 'Codex', login_command: 'codex login --device-auth', login_found: false, api_key_login: true, sign_in_sandbox: true }),
      target: { agent: 'codex', mode: 'first' as const },
    },
  ])('gives the CLI command for $name, and starts no terminal tab and sends no key', async ({ agent, target }) => {
    const client = show({ agentList: vi.fn(async () => [agent]) })
    act(() => openSignIn(target))
    const dialog = await screen.findByRole('dialog')
    await waitFor(() => expect(dialog.textContent).toContain(sentence(agent.name)))
    expect(within(dialog).queryByRole('button', { name: started })).toBeNull()
    expect(within(dialog).queryByRole('textbox')).toBeNull()
    expect(dialog.textContent).not.toContain('Environment terminal')
    expect(within(dialog).getByText('Close', { selector: 'button' })).toBeDefined()
    expect(tabSockets()).toHaveLength(0)
    expect(client.terminalSocket).not.toHaveBeenCalled()
    expect(client.agentLoginApiKey).not.toHaveBeenCalled()
    expect(client.agentLoginAdd).not.toHaveBeenCalled()
  })

  it('keeps the command on a line of its own that does not wrap, and copies exactly it', async () => {
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    show({ agentList: vi.fn(async () => [claude]) })
    act(() => openSignIn({ agent: 'claude', mode: 'first' }))
    const dialog = await screen.findByRole('dialog', { name: 'Sign in to Claude Code' })
    const command = await within(dialog).findByLabelText('Sign-in command')
    expect(command.textContent).toBe('cloudfield agent login claude')
    expect(command.className).toContain('whitespace-pre')
    expect(command.className).toContain('overflow-x-auto')
    expect(within(dialog).queryByRole('alert')).toBeNull()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Copy sign-in command' }))
    await waitFor(() => expect(copy).toHaveBeenCalledWith('cloudfield agent login claude'))
    expect(await within(dialog).findByRole('button', { name: 'Copied' })).toBeDefined()
  })

  it("shows the server's reason verbatim for an agent it signs in nowhere", async () => {
    const gemini = agentInfo({ name: 'gemini', display_name: 'Gemini CLI', login_command: 'NO_BROWSER=true gemini', login_found: false, sign_in_refused: 'test: this server signs gemini in nowhere' })
    const client = show({ agentList: vi.fn(async () => [gemini]) })
    act(() => openSignIn({ agent: 'gemini', mode: 'first' }))
    const dialog = await screen.findByRole('dialog', { name: 'Gemini CLI sign-in is unavailable' })
    const alert = await within(dialog).findByRole('alert')
    expect(alert.textContent).toBe('test: this server signs gemini in nowhere')
    expect(alert.dataset.tone).toBe('needs-you')
    expect(alert.querySelector('.font-code')).toBeNull()
    expect(dialog.textContent).not.toContain('Sign in to Gemini CLI')
    expect(within(dialog).queryByLabelText('Sign-in command')).toBeNull()
    expect(within(dialog).queryByRole('button', { name: 'Copy sign-in command' })).toBeNull()
    expect(within(dialog).queryByRole('button', { name: started })).toBeNull()
    expect(within(dialog).getByText('Close', { selector: 'button' })).toBeDefined()
    expect(tabSockets()).toHaveLength(0)
    expect(client.terminalSocket).not.toHaveBeenCalled()
    expect(client.agentLoginAdd).not.toHaveBeenCalled()
    expect(client.agentLoginApiKey).not.toHaveBeenCalled()
  })

  it('stays so for the open dialog when a later read of the agents no longer says it', async () => {
    const client = show({ agentList: vi.fn(async () => [claude]) })
    act(() => openSignIn({ agent: 'claude', mode: 'first' }))
    const dialog = await screen.findByRole('dialog')
    await waitFor(() => expect(dialog.textContent).toContain(sentence('claude')))
    act(() => useStore.getState().setAgentList(useStore.getState().identityKey, [{ ...claude, sign_in_sandbox: undefined }]))
    expect(dialog.textContent).toContain(sentence('claude'))
    expect(within(dialog).queryByRole('button', { name: started })).toBeNull()
    expect(client.terminalSocket).not.toHaveBeenCalled()
  })

  it('leaves an added login to its own sign-in', async () => {
    show({ agentList: vi.fn(async () => [claude]) })
    act(() => openSignIn({ agent: 'claude', mode: 'add' }))
    const dialog = await screen.findByRole('dialog', { name: 'Add a Claude Code login' })
    expect(within(dialog).getByRole('textbox', { name: 'Name' })).toBeDefined()
    expect(dialog.textContent).not.toContain('Run this command in your terminal to sign in.')
  })
})
