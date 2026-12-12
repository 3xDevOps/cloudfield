import { act, fireEvent, render, screen } from '@testing-library/react'
import { SignInDialog } from '@/components/agents/sign-in-dialog'
import { ApiError, type Api } from '@/lib/api'
import type { AgentInfo } from '@/lib/types'
import { useStore } from '@/store'
import { closeSignIn, openSignIn, useSignInDialog } from '@/store/sign-in-dialog'
import { agentInfo, fakeApi } from '@/test/fixtures'

const codex = agentInfo({ name: 'codex', display_name: 'Codex', login_command: 'codex login --device-auth', api_key_login: true, login_found: false })
const caps = { gateway: 'server', methods: ['*'], ws: ['terminal'] }

beforeEach(() => {
  closeSignIn()
  useStore.setState(useStore.getInitialState(), true)
  useStore.setState({ capabilities: caps, hydrated: true })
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
  vi.mocked(client.agentList).mockResolvedValue([{ ...codex, login_found: true }])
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
  expect(client.agentLoginCheck).toHaveBeenCalledTimes(2)
  expect(client.agentLoginApiKey).toHaveBeenCalledExactlyOnceWith('fabricated', true, undefined)
  expect(document.body.textContent).not.toContain('fabrica')
  expect(screen.queryByText('API key saved')).toBeNull()
  expect(client.terminalSocket).not.toHaveBeenCalled()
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
