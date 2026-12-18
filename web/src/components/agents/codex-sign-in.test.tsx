import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { StubSocket } from '@/test/stub-socket'
import { SignInDialog } from '@/components/agents/sign-in-dialog'
import { ApiError, type Api } from '@/lib/api'
import type { AgentInfo } from '@/lib/types'
import { useStore } from '@/store'
import { closeSignIn, openSignIn, useSignInDialog } from '@/store/sign-in-dialog'
import { agentInfo, bob, fakeApi, serverInfo } from '@/test/fixtures'

const codex = agentInfo({ name: 'codex', display_name: 'Codex', login_command: 'codex login --device-auth', api_key_login: true, login_found: false })
const caps = { gateway: 'server', methods: ['*'], ws: ['terminal'] }

beforeEach(() => {
  closeSignIn()
  useStore.setState(useStore.getInitialState(), true)
  useStore.setState({ capabilities: caps, hydrated: true, info: serverInfo, identityKey: 'member-a' })
})

function show(agent = codex, switching = false, over: Partial<Api> = {}) {
  const client = fakeApi({ agentList: vi.fn(async () => [agent]), ...over })
  openSignIn({ agent: 'codex', mode: switching || agent.login_problem || !agent.installed ? 'again' : 'first', switching })
  const view = render(<SignInDialog client={client} />)
  return { client, view }
}

async function selectKey() {
  fireEvent.click(await screen.findByRole('radio', { name: 'OpenAI API key' }))
}

function fillKey() {
  const input = screen.getByLabelText('OpenAI API key', { selector: 'input' }) as HTMLInputElement
  fireEvent.change(input, { target: { value: ' fabricated ' } })
  return input
}

const save = () => screen.getByRole('button', { name: 'Save API key' })

it('sends a trimmed key once to the default login and distinguishes saving from vendor acceptance', async () => {
  const { client } = show()
  await selectKey()
  const input = fillKey()
  expect(input.type).toBe('password')
  expect(input.name).toBe('')
  expect(JSON.stringify(useSignInDialog.getState())).not.toContain('fabricated')
  vi.mocked(client.agentList).mockResolvedValueOnce([codex]).mockResolvedValue([{ ...codex, login_found: true }])
  fireEvent.click(save())
  expect(input.value).toBe('')
  expect(await screen.findByText('API key saved')).toBeDefined()
  expect(screen.getByText(/OpenAI checks it on use/)).toBeDefined()
  expect(client.agentLoginApiKey).toHaveBeenCalledExactlyOnceWith('fabricated', false, undefined)
  expect(client.agentLoginCheck).not.toHaveBeenCalled()
  expect(client.terminalSocket).not.toHaveBeenCalled()
  expect(client.localLinkStatus).not.toHaveBeenCalled()
})

it.each(['change', 'cancel', 'identity', 'unmount'])('clears the input on %s', async (action) => {
  const { client, view } = show()
  await selectKey()
  const input = fillKey()
  if (action === 'change') fireEvent.click(screen.getByRole('radio', { name: 'ChatGPT device code' }))
  if (action === 'cancel') fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  if (action === 'identity') act(() => useStore.setState({ identityKey: 'other' }))
  if (action === 'unmount') view.unmount()
  expect(input.value).toBe('')
  expect(client.agentLoginApiKey).not.toHaveBeenCalled()
  expect(client.terminalSocket).not.toHaveBeenCalled()
})

it('clears malformed input and lets the owner retry without starting either method', async () => {
  const { client } = show()
  await selectKey()
  const input = fillKey()
  fireEvent.change(input, { target: { value: 'two words' } })
  fireEvent.click(save())
  expect(input.value).toBe('')
  expect(screen.getByRole('alert').textContent).toContain('without spaces')
  expect(client.agentLoginApiKey).not.toHaveBeenCalled()
  expect(client.terminalSocket).not.toHaveBeenCalled()
})

it('never accepts a key for a member agent even when its name and flags match', async () => {
  const { client } = show({ ...codex, source: 'member', login_command: undefined })
  expect(await screen.findByRole('alert')).toBeDefined()
  expect(screen.queryByRole('radio', { name: 'OpenAI API key' })).toBeNull()
  expect(client.agentLoginApiKey).not.toHaveBeenCalled()
})

it('checks a switch twice, requires confirmation and never shows an echoed error fragment', async () => {
  const { client } = show({ ...codex, login_found: true }, true, {
    agentLoginApiKey: vi.fn(async () => { throw new ApiError(409, 'your account is shared: fabrica', -32003) }),
  })
  await selectKey()
  expect(client.agentLoginCheck).toHaveBeenCalledExactlyOnceWith('codex')
  const input = fillKey()
  expect(save()).toHaveProperty('disabled', true)
  fireEvent.click(screen.getByRole('checkbox', { name: 'Replace my existing Codex login' }))
  fireEvent.click(save())
  expect(input.value).toBe('')
  expect((await screen.findByRole('alert')).textContent).toContain('account is shared')
  expect(screen.getByText('API key save unconfirmed')).toBeDefined()
  expect(client.agentLoginCheck).toHaveBeenCalledTimes(2)
  expect(client.agentLoginApiKey).toHaveBeenCalledExactlyOnceWith('fabricated', true, undefined)
  expect(document.body.textContent).not.toContain('fabrica')
  expect(screen.queryByText('API key saved')).toBeNull()
  expect(client.terminalSocket).not.toHaveBeenCalled()
})

it.each([
  'your Codex login path is in use by your sessions run-test000001 (they hold it until they end and their sandboxes are removed). This includes sessions using your home on another account.',
  'your default login is in use by your sessions run-test000001',
])('explains a busy Codex login at Save without repeating the response (%#)', async (reason) => {
  const { client } = show(codex, false, {
    agentLoginApiKey: vi.fn(async () => { throw new ApiError(409, `agent.login.api_key: ${reason}`, -32003) }),
  })
  await selectKey()
  fillKey()
  fireEvent.click(save())
  const warning = (await screen.findByRole('alert')).textContent
  expect(warning).toMatch(/end sessions using your codex login files/i)
  expect(warning).toMatch(/your home.*another account/i)
  expect(document.body.textContent).not.toContain('run-test000001')
  expect(client.agentLoginApiKey).toHaveBeenCalledOnce()
})

it('does not submit a pending switch after closing during the second check', async () => {
  const check = Promise.withResolvers<unknown>()
  const { client } = show({ ...codex, login_found: true }, true, {
    agentLoginCheck: vi.fn().mockResolvedValueOnce({}).mockReturnValueOnce(check.promise),
  })
  await selectKey()
  fillKey()
  fireEvent.click(screen.getByRole('checkbox'))
  fireEvent.click(save())
  await waitFor(() => expect(client.agentLoginCheck).toHaveBeenCalledTimes(2))
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  await act(async () => check.resolve({}))
  expect(client.agentLoginApiKey).not.toHaveBeenCalled()
})

it('keeps device recovery available and requires confirmation for a signed-out file', async () => {
  const { client } = show({ ...codex, login_found: true, login_problem: 'Expired' })
  expect(await screen.findByRole('button', { name: 'Start device sign-in' })).toBeDefined()
  await selectKey()
  fillKey()
  fireEvent.click(screen.getByRole('checkbox'))
  fireEvent.click(save())
  expect(await screen.findByRole('alert')).toBeDefined()
  expect(client.agentLoginCheck).not.toHaveBeenCalled()
  expect(client.agentLoginApiKey).toHaveBeenCalledExactlyOnceWith('fabricated', true, undefined)
  expect(screen.queryByText('API key saved')).toBeNull()
})

it.each([
  ['old server', { api_key_login: undefined }, /does not offer API key sign-in/],
  ['insecure page', {}, /HTTPS or on localhost/],
  ['missing link', {}, /no link_key/],
  ['missing method', {}, /cloudfield agent login codex --with-api-key/],
] as const)('offers no key field on %s', async (scenario, agent: Partial<AgentInfo>, explanation) => {
  if (scenario === 'insecure page') {
    Object.defineProperty(window, 'isSecureContext', { value: false, configurable: true })
    onTestFinished(() => { Reflect.deleteProperty(window, 'isSecureContext') })
  }
  if (scenario === 'missing link') useStore.setState({ capabilities: { ...caps, gateway: 'local' } })
  if (scenario === 'missing method') useStore.setState({ capabilities: { ...caps, methods: ['agent.list'] } })
  const { client } = show({ ...codex, ...agent })
  await selectKey()
  expect(await screen.findByText(explanation)).toBeDefined()
  expect(document.querySelector('input[type=password]')).toBeNull()
  if (scenario === 'old server') expect(document.body.textContent).not.toContain('--with-api-key')
  expect(client.agentLoginApiKey).not.toHaveBeenCalled()
  expect(client.terminalSocket).not.toHaveBeenCalled()
})

it('routes an uninstalled Codex to setup without opening a terminal or asking for a key', async () => {
  const { client } = show({ ...codex, installed: false })
  fireEvent.click(await screen.findByRole('button', { name: 'Open Agents' }))
  expect(useStore.getState().route.name).toBe('agents')
  expect(client.terminalSocket).not.toHaveBeenCalled()
  expect(client.agentLoginApiKey).not.toHaveBeenCalled()
})

const link = { server_configured: true, linked: true, addr: 'host', user: 'alice', repo: '', link_key: 'link-a' }

function localPage() {
  useStore.setState({
    capabilities: { ...caps, gateway: 'local' },
    info: serverInfo,
    identityKey: 'member-a',
    linkStatus: link,
    agentList: { identity: 'member-a', agents: [codex] },
  })
}

it('offers Retry without upgrade advice when link.status keeps failing without an opening link', async () => {
  useStore.setState({ capabilities: { ...caps, gateway: 'local' }, linkStatus: null })
  const { client } = show(codex, false, {
    localLinkStatus: vi.fn(async () => { throw new Error('private status detail') }),
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Retry' }))
  await screen.findByRole('button', { name: 'Retry' })
  expect(client.localLinkStatus).toHaveBeenCalledTimes(2)
  expect(document.body.textContent).not.toMatch(/update|upgrade|no link_key|private status detail/i)
  expect(document.querySelector('input[type=password]')).toBeNull()
  expect(client.agentLoginApiKey).not.toHaveBeenCalled()
})

it('requires reload without claiming a change when only the new link.status succeeds', async () => {
  useStore.setState({ capabilities: { ...caps, gateway: 'local' }, linkStatus: null })
  const { client } = show(codex, false, { localLinkStatus: vi.fn(async () => link) })
  const warning = (await screen.findByRole('alert')).textContent
  expect(warning).toMatch(/confirm the same server and account.*reload/i)
  expect(warning).not.toMatch(/changed|update|upgrade/i)
  expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
  expect(document.querySelector('input[type=password]')).toBeNull()
  expect(client.agentLoginApiKey).not.toHaveBeenCalled()
})

it('requires the displayed server and a fresh choice after a local relink', async () => {
  localPage()
  const next = { ...link, link_key: 'link-b' }
  const { client } = show(codex, false, { localLinkStatus: vi.fn(async () => next) })
  expect((await screen.findByRole('alert')).textContent).toMatch(/confirm the same server and account.*reload/i)
  expect(document.querySelector('input[type=password]')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Save API key' })).toBeNull()
  act(() => useStore.setState({ linkStatus: next, identityKey: 'member-b', info: { ...serverInfo, member: bob } }))
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(client.agentLoginApiKey).not.toHaveBeenCalled()
  vi.mocked(client.serverInfo).mockResolvedValue({ ...serverInfo, member: bob })
  act(() => openSignIn({ agent: 'codex', mode: 'first' }))
  await selectKey()
  expect(await screen.findByLabelText('OpenAI API key', { selector: 'input' })).toHaveProperty('value', '')
  expect(client.agentLoginApiKey).not.toHaveBeenCalled()
})

it.each([true, false])('rejects a pending switch when the link alone changes (restored: %s)', async (restore) => {
  localPage()
  const check = Promise.withResolvers<unknown>()
  useStore.getState().setAgentList('member-a', [{ ...codex, login_found: true }])
  const { client } = show({ ...codex, login_found: true }, true, {
    localLinkStatus: vi.fn(async () => link),
    agentLoginCheck: vi.fn().mockResolvedValueOnce({}).mockReturnValueOnce(check.promise),
  })
  await selectKey()
  fillKey()
  fireEvent.click(screen.getByRole('checkbox'))
  fireEvent.click(save())
  await waitFor(() => expect(client.agentLoginCheck).toHaveBeenCalledTimes(2))
  act(() => {
    useStore.setState({ linkStatus: { ...link, link_key: 'link-b' } })
    if (restore) useStore.setState({ linkStatus: link })
  })
  await act(async () => check.resolve({}))
  expect(client.agentLoginApiKey).not.toHaveBeenCalled()
  expect(document.querySelector('input[type=password]')).toBeNull()
  expect((await screen.findByRole('alert')).textContent).toMatch(/confirm the same server and account.*reload/i)
})

it('shows only a fixed changed-server warning if the gateway refuses the submitted link', async () => {
  localPage()
  const { client } = show(codex, false, {
    localLinkStatus: vi.fn(async () => link),
    agentLoginApiKey: vi.fn(async () => { throw new ApiError(409, 'echoed fabrica', -32002) }),
  })
  await selectKey()
  fillKey()
  fireEvent.click(save())
  expect((await screen.findByRole('alert')).textContent).toMatch(/confirm the same server and account.*reload/i)
  expect(document.body.textContent).not.toContain('fabrica')
  expect(screen.queryByRole('button', { name: 'Start again' })).toBeNull()
  expect(client.agentLoginApiKey).toHaveBeenCalledTimes(1)
})

it('explains which key pays for Background exec and how to test the saved login', async () => {
  show()
  await selectKey()
  expect(document.body.textContent).toMatch(/Background codex exec.*CODEX_API_KEY overrides the saved (key|login)/)
  expect(document.body.textContent).toMatch(/request (that uses|using) the saved (key|login)/)
})

it('discards a key and asks again if a login appears before Save', async () => {
  const { client } = show()
  await selectKey()
  const field = fillKey()
  vi.mocked(client.agentList).mockResolvedValue([{ ...codex, login_found: true }])
  fireEvent.click(save())
  const confirm = await screen.findByRole('checkbox')
  expect(screen.getByRole('alert').textContent).toMatch(/login or sign-in options changed.*no key was sent.*review.*enter your key again/i)
  expect(save()).toHaveProperty('disabled', true)
  expect(field.value).toBe('')
  expect(client.agentLoginApiKey).not.toHaveBeenCalled()
  expect(client.agentLoginCheck).toHaveBeenCalledOnce()
  fireEvent.click(confirm)
  expect(save()).toHaveProperty('disabled', true)
  fillKey()
  fireEvent.click(save())
  await screen.findByText('API key saved')
  expect(client.agentLoginApiKey).toHaveBeenCalledExactlyOnceWith('fabricated', true, undefined)
  expect(client.agentLoginCheck).toHaveBeenCalledTimes(2)
})

it('requires the current member to match even if a reconnect already updated link.status', async () => {
  localPage()
  const { client } = show(codex, false, {
    localLinkStatus: vi.fn(async () => link),
    serverInfo: vi.fn(async () => ({ ...serverInfo, member: bob })),
  })
  expect((await screen.findByRole('alert')).textContent).toMatch(/confirm the same server and account.*reload/i)
  expect(client.agentLoginApiKey).not.toHaveBeenCalled()
})

it('never renders a failed key readback response', async () => {
  const { client } = show()
  await selectKey()
  fillKey()
  vi.mocked(client.agentLoginApiKey).mockImplementation(async () => {
    vi.mocked(client.agentList).mockRejectedValue(new Error('echoed fabrica'))
    return {}
  })
  fireEvent.click(save())
  expect((await screen.findByRole('alert')).textContent).toMatch(/could not confirm/i)
  expect(document.body.textContent).not.toContain('fabrica')
})

it('keeps Save disabled until the masked field has a value and disables it after clearing', async () => {
  show()
  await selectKey()
  expect(save()).toHaveProperty('disabled', true)
  const field = fillKey()
  expect(field.placeholder).toMatch(/key/i)
  expect(document.body.textContent).toMatch(/masked/i)
  expect(save()).toHaveProperty('disabled', false)
  fireEvent.change(field, { target: { value: '' } })
  expect(save()).toHaveProperty('disabled', true)
})

it('names the saved sign-in next to replacement and discards consent if the kind changes', async () => {
  const { client } = show({ ...codex, login_found: true, saved_login_kind: 'ChatGPT sign-in' })
  await selectKey()
  fireEvent.click(screen.getByRole('checkbox', { name: 'Replace my existing Codex login' }))
  expect(document.body.textContent).toContain('ChatGPT sign-in')
  fillKey()
  vi.mocked(client.agentList).mockResolvedValue([{ ...codex, login_found: true, saved_login_kind: 'API key' }])
  fireEvent.click(save())
  await waitFor(() => expect(screen.getByRole('checkbox').getAttribute('aria-checked')).toBe('false'))
  expect(client.agentLoginApiKey).not.toHaveBeenCalled()
})

it('omits storage and billing instructions when the server lacks key sign-in', async () => {
  show({ ...codex, api_key_login: undefined })
  await selectKey()
  expect(document.body.textContent).not.toContain('CODEX_API_KEY')
  expect(document.body.textContent).not.toContain('access to your home')
})

it('checks the current link after the switch check even without a store update', async () => {
  localPage()
  const { client } = show({ ...codex, login_found: true }, true, { localLinkStatus: vi.fn(async () => link) })
  await selectKey()
  fillKey()
  fireEvent.click(screen.getByRole('checkbox'))
  vi.mocked(client.agentLoginCheck).mockImplementationOnce(async () => {
    vi.mocked(client.localLinkStatus).mockResolvedValue({ ...link, link_key: 'link-b' })
    return {}
  })
  fireEvent.click(save())
  expect((await screen.findByRole('alert')).textContent).toMatch(/confirm the same server and account.*reload/i)
  expect(client.agentLoginApiKey).not.toHaveBeenCalled()
})

it('checks the member again on Save even without a local gateway', async () => {
  const { client } = show()
  await selectKey()
  fillKey()
  vi.mocked(client.serverInfo).mockResolvedValue({ ...serverInfo, member: bob })
  fireEvent.click(save())
  expect((await screen.findByRole('alert')).textContent).toMatch(/confirm the same server and account.*reload/i)
  expect(client.agentLoginApiKey).not.toHaveBeenCalled()
})

it('does not confirm a saved key when the fresh list reports a ChatGPT login', async () => {
  const { client } = show()
  await selectKey()
  fillKey()
  vi.mocked(client.agentLoginApiKey).mockImplementation(async () => {
    vi.mocked(client.agentList).mockResolvedValue([{ ...codex, login_found: true, saved_login_kind: 'ChatGPT sign-in' }])
    return {}
  })
  fireEvent.click(save())
  expect((await screen.findByRole('alert')).textContent).toMatch(/could not confirm/i)
  expect(screen.queryByText('API key saved')).toBeNull()
})

describe('named Codex sign-in', () => {
  const info = { ...serverInfo, features: ['codex-logins'] }
  const work = { id: 'lgn-work', name: 'work', kind: 'api_key', per_use: true, automatic: false, shared: false, position: 1 } as const
  function named(replace = false, over: Partial<Api> = {}) {
    useStore.setState({ info })
    const client = fakeApi({
      agentList: vi.fn(async () => [codex]),
      serverInfo: vi.fn(async () => info),
      agentLoginState: vi.fn(async () => ({ agent: 'codex', logins: [work] })),
      ...over,
    })
    openSignIn(replace ? { agent: 'codex', mode: 'again', login: work.id, name: work.name } : { agent: 'codex', mode: 'add' })
    render(<SignInDialog client={client} />)
    return client
  }

  it('requires a name instead of offering to change the default', async () => {
    named()
    await act(async () => {})
    expect(!!screen.queryByLabelText('Name')).toBe(true)
    const purpose = screen.getByText(/Only you can choose it in New session/)
    expect(purpose.compareDocumentPosition(screen.getByLabelText('Name')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(screen.getByRole('dialog', { name: 'Add a private Codex login' })).toBeDefined()
    expect(document.body.textContent).not.toContain('becomes your default')
    await chooseName()
    expect(screen.getByRole('dialog', { name: 'Sign in to private login “project”' })).toBeDefined()
    expect(screen.getAllByText(/device code login/i)).toHaveLength(1)
  })

  async function chooseName() {
    const field = await screen.findByLabelText('Name')
    const next = screen.getByRole('button', { name: 'Continue' })
    for (const name of ['work', 'default', 'lgn-test']) {
      fireEvent.change(field, { target: { value: name } })
      expect(next).toHaveProperty('disabled', true)
    }
    fireEvent.change(field, { target: { value: 'project' } })
    fireEvent.click(next)
  }

  it.each([false, true])('binds a private key to its target and the original local link (replace %s)', async (replace) => {
    localPage()
    const calls: unknown[] = []
    const client = named(replace, {
      localLinkStatus: vi.fn(async () => link),
      codexNamedKey: async (_, target, binding) => {
        calls.push([target, binding])
        return replace ? work : { ...work, id: 'lgn-project', name: 'project' }
      },
    })
    if (!replace) {
      await chooseName()
      await selectKey()
    } else {
      await screen.findByRole('checkbox', { name: 'Replace work' })
      expect(screen.queryByRole('radio')).toBeNull()
    }
    const input = fillKey()
    expect(input.type).toBe('password')
    if (replace) {
      expect(save()).toHaveProperty('disabled', true)
      fireEvent.click(screen.getByRole('checkbox'))
    }
    fireEvent.click(save())
    expect(input.value.length).toBe(0)
    await screen.findByRole('button', { name: 'Done' })
    expect(calls).toEqual([[replace ? { login_id: work.id } : { name: 'project' }, link.link_key]])
    expect(client.agentLoginApiKey).not.toHaveBeenCalled()
    expect(client.agentLoginCheck).not.toHaveBeenCalled()
    expect(client.terminalSocket).not.toHaveBeenCalled()
    expect(screen.queryByRole('switch')).toBeNull()
  })

  it.each(['feature', 'member', 'link', 'stale', 'reconnect', 'removed', 'method', 'closed'])('blocks a pending key replacement after a change to %s', async (change) => {
    localPage()
    const check = Promise.withResolvers<Awaited<ReturnType<Api['agentLoginState']>>>()
    let sent = false
    const client = named(true, {
      localLinkStatus: vi.fn(async () => link),
      codexNamedKey: async () => { sent = true; return work },
    })
    fireEvent.click(await screen.findByRole('checkbox'))
    vi.mocked(client.agentLoginState).mockReturnValueOnce(check.promise)
    const input = fillKey()
    fireEvent.click(save())
    expect(input.value.length).toBe(0)
    if (change === 'link') vi.mocked(client.localLinkStatus).mockResolvedValue({ ...link, link_key: 'link-b' })
    if (change === 'member') vi.mocked(client.serverInfo).mockResolvedValue({ ...info, member: bob })
    if (change === 'feature') vi.mocked(client.serverInfo).mockResolvedValue(serverInfo)
    if (change === 'closed') act(closeSignIn)
    if (change === 'reconnect') act(() => useStore.getState().reconnect())
    if (change === 'stale') act(() => {
      useStore.setState({ staleSince: Date.now() })
      useStore.setState({ staleSince: null })
    })
    await act(async () => check.resolve({
      agent: 'codex', logins: change === 'removed' ? [] : change === 'method' ? [{ ...work, kind: 'subscription' }] : [work],
    }))
    expect(sent).toBe(false)
    expect(client.agentLoginApiKey).not.toHaveBeenCalled()
    if (change !== 'closed') expect(!!screen.queryByRole('alert')).toBe(true)
  })

  it('shows recovery for a busy login without displaying an echoed key', async () => {
    const value = crypto.randomUUID()
    named(true, { codexNamedKey: async (input) => {
      throw new ApiError(409, `Codex login lgn-work is in use by a session. End those sessions before replacing it. ${input}`, -32003)
    } })
    fireEvent.click(await screen.findByRole('checkbox'))
    const input = screen.getByLabelText('OpenAI API key', { selector: 'input' }) as HTMLInputElement
    fireEvent.change(input, { target: { value } })
    fireEvent.click(save())
    await act(async () => {})
    expect(document.body.textContent?.includes(value)).toBe(false)
    expect(JSON.stringify(useSignInDialog.getState()).includes(value)).toBe(false)
    expect(screen.queryByRole('alert')?.textContent?.includes('wait for their sandboxes to be removed')).toBe(true)
  })

  it.each([false, true])('starts a private ChatGPT device sign-in and cancels its reservation (replace %s)', async (replace) => {
    StubSocket.install()
    const client = named(replace, {
      agentLoginState: vi.fn(async () => ({ agent: 'codex', logins: [{ ...work, kind: 'subscription' as const }] })),
      agentLoginAdd: vi.fn(async () => ({ login_id: 'lgn-device' })),
      agentLoginResult: vi.fn(() => new Promise<never>(() => {})),
      agentLoginCancel: vi.fn(async () => ({})),
    })
    if (replace) {
      const confirm = await screen.findByRole('checkbox', { name: 'Replace work' })
      expect(screen.queryByRole('radio')).toBeNull()
      expect(screen.getByRole('button', { name: 'Start device sign-in' })).toHaveProperty('disabled', true)
      fireEvent.click(confirm)
    } else await chooseName()
    fireEvent.click(screen.getByRole('button', { name: 'Start device sign-in' }))
    await waitFor(() => expect(client.agentLoginSocket).toHaveBeenCalledWith('lgn-device'))
    expect(client.agentLoginAdd).toHaveBeenCalledExactlyOnceWith('codex', replace ? '' : 'project', replace ? { replace: work.id } : {})
    expect(client.agentLoginResult).toHaveBeenCalledWith('codex', 'lgn-device', expect.any(AbortSignal))
    expect(screen.queryByText('Paste code')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Cancel sign-in' }))
    await waitFor(() => expect(client.agentLoginCancel).toHaveBeenCalledWith('codex', 'lgn-device'))
  })

  it('reattaches the listed device sign-in by ID without starting another one', async () => {
    StubSocket.install()
    const sign_in = { login_id: 'lgn-device', name: 'project', ends_at: new Date(Date.now() + 60_000).toISOString() }
    const client = named(false, {
      agentLoginState: vi.fn(async () => ({ agent: 'codex', logins: [work], sign_in })),
      agentLoginResult: vi.fn(() => new Promise<never>(() => {})),
    })
    fireEvent.click(await screen.findByRole('button', { name: 'Return to the sign-in' }))
    await waitFor(() => expect(client.agentLoginSocket).toHaveBeenCalledWith('lgn-device'))
    expect(client.agentLoginAdd).not.toHaveBeenCalled()
  })

  it.each([
    { name: 'returned to from Agents', target: { agent: 'codex', mode: 'add' as const, login: 'lgn-default', name: 'default', replaces: 'default' } },
    { name: 'met by Add private login', target: { agent: 'codex', mode: 'add' as const } },
  ])('gives the CLI command for a sign-in of the default login $name, and attaches to nothing', async ({ target }) => {
    StubSocket.install()
    const sign_in = { login_id: 'lgn-default', name: 'default', replaces: 'default', ends_at: new Date(Date.now() + 60_000).toISOString() }
    const client = named(false, {
      agentLoginState: vi.fn(async () => ({ agent: 'codex', logins: [work], sign_in })),
      agentLoginResult: vi.fn(() => new Promise<never>(() => {})),
    })
    act(() => openSignIn(target))
    const dialog = await screen.findByRole('dialog')
    await waitFor(() => expect(dialog.textContent).toContain('Sign in from the CLI with cloudfield agent login codex. This server runs sign-in in a separate sandbox.'))
    expect(screen.queryByRole('button', { name: /Return to the sign-in|Start|Save API key|Cancel sign-in/ })).toBeNull()
    expect(screen.queryByRole('textbox')).toBeNull()
    expect(client.agentLoginSocket).not.toHaveBeenCalled()
    expect(client.agentLoginAdd).not.toHaveBeenCalled()
    expect(client.agentLoginApiKey).not.toHaveBeenCalled()
    expect(client.codexNamedKey).not.toHaveBeenCalled()
    expect(client.agentLoginResult).not.toHaveBeenCalled()
  })

  it('returns from Agents to the device reservation and confirms the original login ID', async () => {
    StubSocket.install()
    const chat = { ...work, kind: 'subscription' as const, per_use: false }
    const sign_in = { login_id: 'lgn-device', name: chat.name, replaces: chat.id, ends_at: new Date(Date.now() + 60_000).toISOString() }
    const result = Promise.withResolvers<typeof chat>()
    const client = named(false, {
      agentLoginState: vi.fn(async () => ({ agent: 'codex', logins: [chat], sign_in })),
      agentLoginResult: vi.fn(() => result.promise),
    })
    act(() => openSignIn({ agent: 'codex', mode: 'add', login: sign_in.login_id, name: chat.name, replaces: chat.id }))
    await waitFor(() => expect(client.agentLoginSocket).toHaveBeenCalledWith(sign_in.login_id))
    await act(async () => result.resolve(chat))
    expect(await screen.findByText('Signed in again')).toBeDefined()
    expect(client.agentLoginAdd).not.toHaveBeenCalled()
  })

  it.each(['Escape', 'Close'])('holds a dispatched key save through %s until its answer', async (action) => {
    const result = Promise.withResolvers<typeof work>()
    let sent = false
    named(true, { codexNamedKey: async () => { sent = true; return result.promise } })
    fireEvent.click(await screen.findByRole('checkbox'))
    fillKey()
    fireEvent.click(save())
    await waitFor(() => expect(sent).toBe(true))
    if (action === 'Escape') fireEvent.keyDown(document, { key: 'Escape' })
    else {
      const close = screen.queryByRole('button', { name: 'Close' })
      if (close) fireEvent.click(close)
    }
    await act(async () => {})
    expect(!!useSignInDialog.getState().target).toBe(true)
    await act(async () => {
      if (action === 'Escape') result.resolve(work)
      else result.reject(new Error('fixture failure'))
    })
    if (action === 'Escape') expect(screen.getByText('Signed in again')).toBeDefined()
    else expect(screen.getByRole('alert').textContent).toContain('API key save unconfirmed')
  })

  it('explains a pending Claude sign-in without repeating an echoed key', async () => {
    const value = crypto.randomUUID()
    named(false, { codexNamedKey: async (input) => {
      throw new ApiError(409, 'finish the pending sign-in with cloudfield agent login claude --attach lgn-pending ' + input, -32003)
    } })
    await chooseName()
    await selectKey()
    fireEvent.change(screen.getByLabelText('OpenAI API key', { selector: 'input' }), { target: { value } })
    fireEvent.click(save())
    await act(async () => {})
    expect(document.body.textContent?.includes(value)).toBe(false)
    expect(screen.queryByRole('alert')?.textContent?.includes('Finish or cancel')).toBe(true)
  })

  const reservation = { login_id: 'lgn-device', name: 'project', ends_at: new Date(Date.now() + 60_000).toISOString() }
  const project = { ...work, id: reservation.login_id, name: reservation.name, kind: 'subscription' as const, per_use: false }
  function resume(over: Partial<Api>) {
    StubSocket.install()
    const client = named(false, {
      agentLoginState: vi.fn(async () => ({ agent: 'codex', logins: [work], sign_in: reservation })),
      agentLoginResult: vi.fn(() => new Promise<never>(() => {})),
      ...over,
    })
    act(() => openSignIn({ agent: 'codex', mode: 'add', login: reservation.login_id, name: reservation.name, replaces: null }))
    return client
  }

  it('keeps the attached terminal, cancellation and result after a failed list refresh', async () => {
    const result = Promise.withResolvers<typeof project>()
    const client = resume({ agentLoginResult: vi.fn(() => result.promise) })
    await waitFor(() => expect(client.agentLoginSocket).toHaveBeenCalledWith(reservation.login_id))
    vi.mocked(client.agentLoginState).mockRejectedValue(new Error('refresh failed'))
    const socket = StubSocket.last()
    await act(async () => {
      socket.onopen?.()
      socket.onmessage?.({ data: JSON.stringify({ ok: true, has_control: true, cols: 80, rows: 24, replay: 0 }) })
    })
    expect(socket.closed).toBe(false)
    expect(screen.getByRole('button', { name: 'Cancel sign-in' })).toBeDefined()
    await act(async () => result.resolve(project))
    expect(screen.getByText('Login added')).toBeDefined()
  })

  it.each([true, false])('reads the retained device outcome on return even after completion (success %s)', async (success) => {
    const client = resume({
      agentLoginState: vi.fn(async () => ({ agent: 'codex', logins: [work], sign_in: success ? undefined : { ...reservation, login_id: 'lgn-other' } })),
      agentLoginResult: vi.fn(async () => {
        if (!success) throw new ApiError(409, 'Device sign-in refused', -32003)
        return project
      }),
    })
    await act(async () => {})
    expect(client.agentLoginResult).toHaveBeenCalledWith('codex', reservation.login_id, expect.any(AbortSignal))
    expect(client.agentLoginSocket).not.toHaveBeenCalled()
    expect(screen.getByText(success ? 'Login added' : 'Device sign-in refused')).toBeDefined()
  })

  it.each(['stale', 'other member'])('never resumes a device result on a %s connection', async (why) => {
    if (why === 'stale') useStore.setState({ staleSince: Date.now() })
    const client = resume(why === 'stale' ? {} : { serverInfo: vi.fn(async () => ({ ...info, member: bob })) })
    await act(async () => {})
    expect(client.agentLoginResult).not.toHaveBeenCalled()
    expect(client.agentLoginSocket).not.toHaveBeenCalled()
    expect(screen.getByRole('alert').textContent).toContain('same server and account')
  })

  it('leaves a later dialog open when cancellation settles after Close', async () => {
    const cancel = Promise.withResolvers<unknown>()
    const client = resume({ agentLoginCancel: vi.fn(() => cancel.promise) })
    fireEvent.click(await screen.findByRole('button', { name: 'Cancel sign-in' }))
    expect(client.agentLoginCancel).toHaveBeenCalledWith('codex', reservation.login_id)
    fireEvent.click(screen.getAllByRole('button', { name: 'Close' })[0]!)
    const next = { agent: 'codex', mode: 'first' as const }
    act(() => openSignIn(next))
    await act(async () => cancel.resolve({}))
    expect(useSignInDialog.getState().target).toBe(next)
  })
})
