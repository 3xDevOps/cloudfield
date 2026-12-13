import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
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
