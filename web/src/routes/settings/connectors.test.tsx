import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { ApiError, type Api } from '@/lib/api'
import type { Connector, ServerEdge, SignedOutConnector } from '@/lib/types'
import { ConnectorsSection } from '@/routes/settings/connectors'
import { useStore } from '@/store'
import { fakeApi } from '@/test/fixtures'

vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

const chatgpt: Connector = {
  id: 'con-7k2m9q4xbd',
  member_id: 'mem_1',
  client_id: 'https://chatgpt.com/oauth/client.json',
  client_name: 'ChatGPT',
  redirect_host: 'chatgpt.com',
  scopes: ['read', 'write'],
  created_at: '2026-10-18T10:00:00Z',
}

const claude: Connector = { ...chatgpt, id: 'con-claude00001', client_id: 'https://claude.ai/oauth/mcp-oauth-client-metadata', client_name: 'Claude', redirect_host: 'claude.ai', scopes: ['read'] }

function show(over: Partial<Api> = {}, params: Record<string, string> = {}) {
  useStore.setState({
    ...useStore.getInitialState(),
    route: { name: 'settings', params },
    capabilities: { gateway: 'remote', methods: ['*'], ws: [] },
    identityKey: 'alice',
    hydrated: true,
  }, true)
  const client = fakeApi(over)
  render(<ConnectorsSection client={client} />)
  return client
}

it('waits for hydration while a saved identity is set, so a refused hydration cannot open Settings under the old key', async () => {
  const client = show({ connectorList: vi.fn().mockResolvedValue({ connectors: [claude] }) })
  act(() => useStore.setState({ hydrated: false, hydrationError: 'device approval required' }))
  expect(screen.getByText('Loading…')).toBeTruthy()
  expect(screen.queryByRole('button', { name: /^(Move|Reconnect) / })).toBeNull()
  act(() => useStore.setState({ hydrated: true, hydrationError: null, identityKey: 'bob' }))
  await screen.findByRole('button', { name: /^Reconnect Claude/ })
  expect(client.connectorList).toHaveBeenCalled()
})

afterEach(() => {
  vi.restoreAllMocks()
  localStorage.clear()
  vi.useRealTimers()
  vi.clearAllMocks()
})

it('names the actions covered by Stop and approve on a new connection', async () => {
  show({ connectorList: vi.fn().mockResolvedValue({ connectors: [] }) })
  const label = await screen.findByText('Stop and approve, unchecked by default')
  const notice = label.nextElementSibling?.querySelector('strong')
  expect(notice?.textContent).toBe('This includes pushing session branches, creating and merging pull requests, and turning on automatic tool approvals for up to 8 hours in your open and new sessions.')
})

it('lists connectors and drops a revoked one even when the list then fails', async () => {
  const client = show({
    connectorList: vi.fn().mockResolvedValueOnce({ connectors: [chatgpt] }).mockRejectedValue(new ApiError(500, 'connector.list: store is closed')),
  })
  expect(await screen.findByText('ChatGPT (chatgpt.com)')).toBeTruthy()
  expect(screen.getByText('Read, Launch and message')).toBeTruthy()
  expect(screen.getByText(/never used/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Revoke ChatGPT (chatgpt.com)' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Revoke' }))
  await waitFor(() => expect(client.connectorRevoke).toHaveBeenCalledWith('con-7k2m9q4xbd'))
  expect((await screen.findByRole('alert')).textContent).toContain('store is closed')
  expect(screen.getByText('No MCP connectors yet')).toBeTruthy()
  expect(screen.queryByText('ChatGPT (chatgpt.com)')).toBeNull()
})

it('shows the URL and code from connector.code with the code’s expiry, then the new connector', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  show({
    connectorList: vi.fn().mockResolvedValueOnce({ connectors: [] }).mockResolvedValueOnce({ connectors: [] }).mockResolvedValue({ connectors: [chatgpt] }),
  })
  expect(await screen.findByText('The URL appears with the code.')).toBeTruthy()
  expect(screen.getByRole('link', { name: 'ChatGPT Plugins' }).getAttribute('href')).toBe('https://chatgpt.com/plugins')
  expect(screen.getByRole('link', { name: 'Claude Code' }).getAttribute('href')).toContain('docs/connectors.md#claude-code')
  fireEvent.click(screen.getByRole('button', { name: 'Get a code' }))
  expect(await screen.findByText('ABCD-EFGH')).toBeTruthy()
  expect(screen.getByText('https://edge.example/mcp/srv')).toBeTruthy()
  expect(screen.getByRole('timer').textContent).toMatch(/^One use, expires in (10:00|9:59)\.$/)
  expect(screen.getByText('Waiting for ChatGPT to connect…')).toBeTruthy()
  await vi.advanceTimersByTimeAsync(3000)
  const done = await screen.findByText('ChatGPT (chatgpt.com) connected')
  expect(done.closest('[data-slot=callout]')?.textContent).toContain('With Read, Launch and message.')
  expect(screen.queryByText('ABCD-EFGH')).toBeNull()
})

it('counts a connector added before the code as already there, and says when the code expired', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  show({
    connectorList: vi.fn().mockResolvedValueOnce({ connectors: [] }).mockResolvedValue({ connectors: [chatgpt] }),
  })
  await screen.findByText('No MCP connectors yet')
  fireEvent.click(screen.getByRole('button', { name: 'Get a code' }))
  expect(await screen.findByText('ABCD-EFGH')).toBeTruthy()
  expect(screen.getByText('ChatGPT (chatgpt.com)')).toBeTruthy()
  await vi.advanceTimersByTimeAsync(6000)
  expect(screen.queryByText(/connected$/)).toBeNull()
  await vi.advanceTimersByTimeAsync(600_000)
  expect(await screen.findByText(/The last code expired\./)).toBeTruthy()
  expect(screen.queryByText('ABCD-EFGH')).toBeNull()
})

it('shows only the edge explanation on a server with no edge, and keeps its connectors', async () => {
  show({
    serverEdge: vi.fn(async (): Promise<ServerEdge> => ({ edge_url: '', server_id: 'srv', owner: null, connected: false, claimed: false })),
    connectorList: vi.fn().mockResolvedValue({ connectors: [chatgpt] }),
  })
  expect((await screen.findByText(/This server has no edge/)).closest('[data-slot=callout]')).not.toBeNull()
  expect(screen.getByRole('link', { name: 'Edge guide' }).getAttribute('href')).toContain('docs/edge.md#turning-it-on')
  expect(screen.queryByRole('button', { name: 'Get a code' })).toBeNull()
  expect(screen.queryByRole('tab', { name: 'Claude' })).toBeNull()
  expect(screen.queryByRole('link', { name: 'ChatGPT Plugins' })).toBeNull()
  expect(screen.getByRole('button', { name: 'Reconnect ChatGPT (chatgpt.com)' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Revoke ChatGPT (chatgpt.com)' })).toBeTruthy()
})

it('hides the empty list on a server with no edge and no connectors', async () => {
  const client = show({
    serverEdge: vi.fn(async (): Promise<ServerEdge> => ({ edge_url: '', server_id: 'srv', owner: null, connected: false, claimed: false })),
  })
  expect(await screen.findByText(/This server has no edge/)).toBeTruthy()
  await waitFor(() => expect(client.connectorList).toHaveBeenCalled())
  await act(async () => {})
  expect(screen.queryByText('No MCP connectors yet')).toBeNull()
})

it('shows the server error and the edge fix when no code can be minted and the edge is unknown', async () => {
  const msg = 'connector.code: this server has no edge (edge-url is empty)'
  show({
    serverEdge: vi.fn().mockRejectedValue(new ApiError(502, 'server.edge: gateway: server unreachable')),
    connectorCode: vi.fn().mockRejectedValue(new ApiError(500, msg)),
  })
  expect(await screen.findByText(/Reading the server's edge failed/)).toBeTruthy()
  expect(await screen.findByText('No MCP connectors yet')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Get a code' }))
  const alert = await screen.findByRole('alert')
  expect(alert.textContent).toContain('this server has no edge (edge-url is empty)')
  expect(within(alert).getByRole('link', { name: 'Edge guide' }).getAttribute('href')).toContain('docs/edge.md#turning-it-on')
})

it('tells an admin to update a server too old for connectors', async () => {
  show({ connectorList: vi.fn().mockRejectedValue(new ApiError(200, 'method not found: connector.list', -32601)) })
  const alert = await screen.findByRole('alert')
  expect(alert.textContent).toContain('method not found: connector.list')
  expect(alert.textContent).toContain('sudo cloudfield-server update')
  expect(screen.queryByRole('button', { name: 'Get a code' })).toBeNull()
})

it('reconnects on the connector’s own tab with a code, revoking it only once its replacement calls Cloudfield, from a server that lists no client_id', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  const older = { ...claude, client_id: undefined }
  const replacement = { ...older, id: 'con-claude00002', last_used_at: '2026-10-25T12:00:05Z' }
  const client = show({
    connectorList: vi.fn().mockResolvedValueOnce({ connectors: [older] }).mockResolvedValueOnce({ connectors: [older] })
      .mockResolvedValue({ connectors: [older, replacement] }),
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Reconnect Claude (claude.ai)' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Reconnect' }))
  expect(await screen.findByText('ABCD-EFGH')).toBeTruthy()
  expect(screen.getByRole('tab', { name: 'Claude' }).getAttribute('aria-selected')).toBe('true')
  expect(screen.getByText('Waiting for Claude to connect…')).toBeTruthy()
  expect(client.connectorRevoke).not.toHaveBeenCalled()
  await vi.advanceTimersByTimeAsync(3000)
  await waitFor(() => expect(client.connectorRevoke).toHaveBeenCalledWith('con-claude00001'))
  expect(await screen.findByText('Claude (claude.ai) connected')).toBeTruthy()
})

it('keeps the connector when reconnecting cannot get a code', async () => {
  const client = show({
    connectorList: vi.fn().mockResolvedValue({ connectors: [claude] }),
    connectorCode: vi.fn().mockRejectedValue(new ApiError(503, 'connector.code: edge https://edge.example speaks edge protocol 1 and cannot forward connectors; its operator upgrades it')),
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Reconnect Claude (claude.ai)' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Reconnect' }))
  expect(await within(screen.getByRole('alertdialog')).findByText(/speaks edge protocol 1/)).toBeTruthy()
  expect(client.connectorRevoke).not.toHaveBeenCalled()
  expect(screen.getByText('Claude (claude.ai)')).toBeTruthy()
})

it('shows a failed check while waiting, and forgets the code when the member changes', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  show({
    connectorList: vi.fn().mockResolvedValueOnce({ connectors: [] }).mockResolvedValueOnce({ connectors: [] }).mockRejectedValue(new ApiError(502, 'gateway: server unreachable')),
  })
  await screen.findByText('No MCP connectors yet')
  fireEvent.click(screen.getByRole('button', { name: 'Get a code' }))
  expect(await screen.findByText('ABCD-EFGH')).toBeTruthy()
  await vi.advanceTimersByTimeAsync(3000)
  expect((await screen.findByRole('alert')).textContent).toContain('server unreachable')
  act(() => useStore.setState({ identityKey: 'someone-else' }))
  expect(screen.queryByText('ABCD-EFGH')).toBeNull()
})

const universal = 'https://edge.example/mcp'
const own = 'https://edge.example/mcp/srv'
const signedIn = { url: universal, universal_url: universal, sign_in: true }

const signedOut: SignedOutConnector = {
  id: 'signed-out-con-old',
  client_name: 'Claude',
  redirect_host: 'claude.ai',
  signed_out_at: '2026-10-24T12:00:00Z',
  reason: 'expired',
}

it('warns at seven days to the refresh deadline and checks for sign-out when it passes', async () => {
  vi.useFakeTimers({ now: Date.parse('2026-10-17T12:00:00Z') })
  const soon = { ...claude, expires_at: signedOut.signed_out_at }
  const ordinary = { ...chatgpt, expires_at: '2026-10-24T12:00:01Z' }
  const client = show({
    connectorList: vi.fn().mockResolvedValueOnce({ connectors: [ordinary, soon] })
      .mockResolvedValue({ connectors: [], signed_out: [signedOut] }),
  })
  await act(async () => {})
  const day = new Date(signedOut.signed_out_at).toLocaleDateString(undefined, { dateStyle: 'medium' })
  const warning = screen.getByText(`MCP connector sign-in expires on ${day}.`)
  expect(warning.closest('[data-slot=callout]')?.getAttribute('data-tone')).toBe('warning')
  expect(screen.getByText(/Ask Claude “What needs me in Cloudfield\?” before then. Using this connection renews your sign-in and clears this warning/)).toBeTruthy()
  expect(screen.getByText(/If you connected this app again, revoke the old connection/)).toBeTruthy()
  const setup = screen.getByText('Connect an MCP client')
  expect(warning.compareDocumentPosition(setup) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  expect(setup.compareDocumentPosition(screen.getByText('ChatGPT (chatgpt.com)')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

  vi.setSystemTime(Date.parse(signedOut.signed_out_at))
  await act(async () => vi.advanceTimersByTimeAsync(30_000).then(() => {}))
  expect(screen.getByText('Signed out.')).toBeTruthy()
  expect(screen.queryByText(/^MCP connector sign-in expires/)).toBeNull()
  expect(client.connectorRevoke).not.toHaveBeenCalled()
})

it('refreshes the sign-in deadline when the member returns from the client', async () => {
  const until = (days: number) => ({ ...claude, expires_at: new Date(Date.now() + days * 86_400_000).toISOString() })
  show({ connectorList: vi.fn().mockResolvedValueOnce({ connectors: [until(2)] }).mockResolvedValue({ connectors: [until(30)] }) })
  await screen.findByText(/^MCP connector sign-in expires/)
  fireEvent.focus(window)
  await waitFor(() => expect(screen.queryByText(/^MCP connector sign-in expires/)).toBeNull())
  expect(screen.getByText('Claude (claude.ai)')).toBeTruthy()
})

it('does not infer an expiry from old, invalid or missing fields', async () => {
  const connectors = [chatgpt, { ...claude, expires_at: 'invalid' }, { ...claude, id: 'con-before', expires_at: '2001-12-10T12:00:00Z' }]
  show({ connectorList: vi.fn().mockResolvedValue({ connectors }) })
  await screen.findByText('ChatGPT (chatgpt.com)')
  expect(screen.queryByText(/^MCP connector sign-in expires/)).toBeNull()
  expect(screen.queryByText('Signed out.')).toBeNull()
})

it('opens the client setup using the current URL, without creating a code or revoking anything', async () => {
  const client = show({ connectorList: vi.fn().mockResolvedValue({ connectors: [], signed_out: [signedOut], ...signedIn }) })
  const title = await screen.findByText('Signed out.')
  const notice = title.closest<HTMLElement>('[data-slot=callout]')!
  expect(notice.textContent).toContain('after 30 days without a refresh')
  expect(within(notice).getAllByRole('button').map((button) => button.textContent)).toEqual(['Sign in again', 'Dismiss'])
  expect(screen.queryByText('No MCP connectors yet')).toBeNull()
  expect(screen.queryByRole('button', { name: /^(Revoke|Reconnect|Move) / })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Sign in again to Claude (claude.ai)' }))
  expect(document.activeElement).toBe(screen.getByRole('tab', { name: 'Claude' }))
  const setup = within(screen.getByRole('tabpanel', { name: 'Claude' }))
  expect(setup.getByRole('heading', { name: 'Sign in again to Claude' })).toBeTruthy()
  expect(setup.getByText(universal)).toBeTruthy()
  expect(setup.getByRole('link', { name: 'Claude connectors' }).closest('p')?.textContent).toContain('select Connect for Cloudfield to start sign-in')
  expect(setup.queryByText('Add custom connector')).toBeNull()
  expect(client.connectorCode).not.toHaveBeenCalled()
  expect(client.connectorRevoke).not.toHaveBeenCalled()
  expect(client.connectorDismiss).not.toHaveBeenCalled()
})

it('opens recovery on the already selected ChatGPT tab and leaves it when the member changes tabs', async () => {
  const record = { ...signedOut, client_name: 'ChatGPT', redirect_host: 'chatgpt.com' }
  const client = show({ connectorList: vi.fn().mockResolvedValue({ connectors: [], signed_out: [record], url: own }) })
  const signIn = await screen.findByRole('button', { name: /^Sign in again to ChatGPT/ })
  const tab = screen.getByRole('tab', { name: 'ChatGPT' })
  expect(tab.getAttribute('aria-selected')).toBe('true')
  expect(screen.getByText('Add custom MCP server')).toBeTruthy()
  fireEvent.click(signIn)
  expect(document.activeElement).toBe(tab)
  expect(vi.mocked(Element.prototype.scrollIntoView).mock.contexts.at(-1)).toBe(tab)
  const setup = within(screen.getByRole('tabpanel', { name: 'ChatGPT' }))
  expect(setup.getByRole('heading', { name: 'Sign in again to ChatGPT' })).toBeTruthy()
  expect(setup.getByRole('link', { name: 'ChatGPT Plugins' }).closest('p')?.textContent).toContain('open Cloudfield and start sign-in')
  expect(setup.getByText(own)).toBeTruthy()
  expect(setup.getByRole('button', { name: 'Get a code' })).toBeTruthy()
  expect(setup.queryByText('Add custom MCP server')).toBeNull()
  fireEvent.mouseDown(screen.getByRole('tab', { name: 'Claude' }))
  expect(screen.getByText('Add custom connector')).toBeTruthy()
  fireEvent.mouseDown(tab)
  expect(screen.queryByRole('heading', { name: /Sign in again/ })).toBeNull()
  expect(screen.getByText('Add custom MCP server')).toBeTruthy()
  expect(client.connectorCode).not.toHaveBeenCalled()
  expect(client.connectorDismiss).not.toHaveBeenCalled()
})

it('stops a setup watch when the member chooses another app to sign in again', async () => {
  const client = show({ connectorList: vi.fn().mockResolvedValue({ connectors: [], signed_out: [signedOut], ...signedIn }) })
  fireEvent.click(await screen.findByRole('button', { name: 'Watch for the connection' }))
  await screen.findByText('Waiting for ChatGPT to connect…')
  fireEvent.click(screen.getByRole('button', { name: 'Sign in again to Claude (claude.ai)' }))
  expect(screen.queryByText('Waiting for ChatGPT to connect…')).toBeNull()
  expect(screen.getByRole('heading', { name: 'Sign in again to Claude' })).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Watch for the connection' }))
  await screen.findByText('Waiting for Claude to connect…')
  expect(client.connectorRevoke).not.toHaveBeenCalled()
})

it('offers the terminal steps for a signed-out loopback client and waits for Claude Code only', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  const record = { ...signedOut, client_name: 'Claude Code', redirect_host: 'localhost:53111', reason: 'reused' }
  const list = { connectors: [], signed_out: [record], ...signedIn }
  const code = { ...claude, id: 'con-code', client_name: 'Claude Code', client_id: 'https://claude.ai/oauth/claude-code-client-metadata', redirect_host: 'localhost:53112' }
  const client = show({ connectorList: vi.fn().mockResolvedValueOnce(list).mockResolvedValueOnce(list)
    .mockResolvedValueOnce({ ...list, connectors: [claude] }).mockResolvedValue({ ...list, connectors: [claude, code] }) })
  fireEvent.click(await screen.findByRole('button', { name: /^Sign in again to Claude Code/ }))
  expect(document.activeElement).toBe(screen.getByRole('tab', { name: 'Claude' }))
  expect(screen.getByRole('heading', { name: 'Sign in again to Claude Code' })).toBeTruthy()
  expect(screen.getByText(/refresh token was used again/)).toBeTruthy()
  expect(screen.getByText('/mcp')).toBeTruthy()
  expect(screen.queryByText(/Add custom connector/)).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Watch for the connection' }))
  await screen.findByText('Waiting for Claude Code to connect…')
  await act(async () => { await vi.advanceTimersByTimeAsync(3000) })
  expect(screen.queryByText('Claude (claude.ai) connected')).toBeNull()
  await act(async () => { await vi.advanceTimersByTimeAsync(3000) })
  expect(screen.getByText('Claude Code (localhost:53112) connected')).toBeTruthy()
  expect(screen.queryByRole('heading', { name: /Sign in again/ })).toBeNull()
  expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Done' }))
  expect(client.connectorRevoke).not.toHaveBeenCalled()
})

it('keeps a failed dismissal visible and dismisses only the stale record on retry', async () => {
  const client = show({
    connectorList: vi.fn().mockResolvedValue({ connectors: [claude], signed_out: [{ ...signedOut, reason: undefined }] }),
    connectorDismiss: vi.fn().mockRejectedValueOnce(new ApiError(500, 'connector.revoke: store is closed')).mockResolvedValue({}),
  })
  const dismiss = await screen.findByRole('button', { name: /^Dismiss Claude/ })
  expect(screen.queryByText(/without a refresh|refresh token/)).toBeNull()
  fireEvent.click(dismiss)
  expect((await screen.findByRole('alert')).textContent).toBe('store is closed')
  fireEvent.click(dismiss)
  await waitFor(() => expect(screen.queryByText('Signed out.')).toBeNull())
  expect(client.connectorDismiss).toHaveBeenCalledWith(signedOut.id)
  expect(client.connectorRevoke).not.toHaveBeenCalled()
  expect(screen.getByRole('button', { name: 'Reconnect Claude (claude.ai)' })).toBeTruthy()
})

it('isolates the signed-out history and recovery steps when the member changes', async () => {
  const record = { ...signedOut, client_name: 'Claude Code', redirect_host: '127.0.0.1' }
  show({ connectorList: vi.fn().mockResolvedValueOnce({ connectors: [], signed_out: [record], url: own }).mockResolvedValue({ connectors: [] }) })
  fireEvent.click(await screen.findByRole('button', { name: /^Sign in again to Claude Code/ }))
  expect(screen.getByText('/mcp')).toBeTruthy()
  act(() => useStore.setState({ identityKey: 'bob' }))
  expect(screen.queryByText('Signed out.')).toBeNull()
  expect(screen.queryByText('/mcp')).toBeNull()
  await screen.findByText('No MCP connectors yet')
})

it('shows the universal URL without minting a code when signing in replaces it, and watches for the connection', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  const client = show({
    connectorList: vi.fn().mockResolvedValueOnce({ connectors: [], ...signedIn }).mockResolvedValueOnce({ connectors: [], ...signedIn })
      .mockResolvedValue({ connectors: [{ ...chatgpt, resource: universal }], ...signedIn }),
  })
  expect(await screen.findByText(universal)).toBeTruthy()
  expect(screen.getByText(/Install Cloudfield from the ChatGPT directory where it is listed, or add it as a custom connector/)).toBeTruthy()
  expect(screen.getByText(/No code is needed/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Get a code' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Watch for the connection' }))
  expect(await screen.findByText('Waiting for ChatGPT to connect…')).toBeTruthy()
  await vi.advanceTimersByTimeAsync(3000)
  expect(await screen.findByText('ChatGPT (chatgpt.com) connected')).toBeTruthy()
  expect(screen.getByText('Universal URL')).toBeTruthy()
  expect(client.connectorCode).not.toHaveBeenCalled()
})

it('shows the server’s own URL with how to link GitHub, and still asks for a code', async () => {
  show({ connectorList: vi.fn().mockResolvedValue({ connectors: [], url: own, universal_url: universal }) })
  expect(await screen.findByText(own)).toBeTruthy()
  expect(screen.getByText(/Profile > Sign-ins > Link a GitHub account/)).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Get a code' })).toBeTruthy()
})

it('watches for a sign-in that finished before Watch for the connection, even after returning to Settings', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  show({
    connectorList: vi.fn().mockResolvedValueOnce({ connectors: [], ...signedIn }).mockResolvedValue({ connectors: [{ ...chatgpt, resource: universal }], ...signedIn }),
  })
  await screen.findByText('No MCP connectors yet')
  fireEvent.focus(window)
  await screen.findByText('ChatGPT (chatgpt.com)')
  await act(async () => { fireEvent.focus(window) })
  fireEvent.click(screen.getByRole('button', { name: 'Watch for the connection' }))
  expect(await screen.findByText('Waiting for ChatGPT to connect…')).toBeTruthy()
  await act(async () => vi.advanceTimersByTimeAsync(3000).then(() => {}))
  expect(await screen.findByText('ChatGPT (chatgpt.com) connected')).toBeTruthy()
})

it('recognizes a recovered sign-in after focus without counting an earlier connection to the same app', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  const list = { connectors: [], signed_out: [signedOut], ...signedIn }
  const earlier = { ...claude, resource: universal }
  const added = { ...earlier, id: 'con-another', scopes: ['read', 'write'] }
  const client = show({ connectorList: vi.fn().mockResolvedValueOnce(list)
    .mockResolvedValueOnce({ ...list, connectors: [earlier] })
    .mockResolvedValue({ ...list, connectors: [earlier, added] }) })
  await screen.findByRole('button', { name: /^Sign in again to Claude/ })
  fireEvent.focus(window)
  await screen.findByText('Claude (claude.ai)')
  fireEvent.click(screen.getByRole('button', { name: /^Sign in again to Claude/ }))
  fireEvent.focus(window)
  await waitFor(() => expect(screen.getAllByText('Claude (claude.ai)')).toHaveLength(2))
  fireEvent.click(screen.getByRole('button', { name: 'Watch for the connection' }))
  await screen.findByText('Waiting for Claude to connect…')
  await act(async () => vi.advanceTimersByTimeAsync(3000).then(() => {}))
  expect(await screen.findByText('Claude (claude.ai) connected')).toBeTruthy()
  expect(screen.getByText(/With Read, Launch and message\. Ask it/)).toBeTruthy()
  expect(screen.queryByRole('heading', { name: 'Sign in again to Claude' })).toBeNull()
  expect(client.connectorRevoke).not.toHaveBeenCalled()
})

it('reconnects a connector on the server’s own URL there with a code, even when the universal URL takes the sign-in', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  const old = { ...claude, resource: own }
  const client = show({
    connectorList: vi.fn().mockResolvedValue({ connectors: [old], url: universal, universal_url: universal, sign_in: true }),
    connectorCode: vi.fn(async () => ({ url: universal, code: 'ABCD-EFGH', expires_at: '2026-10-25T12:10:00Z' })),
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Reconnect Claude (claude.ai)' }))
  const dialog = await screen.findByRole('alertdialog')
  expect(dialog.textContent).toContain('This gets a new code. Connect it again in Claude and paste the code; you can choose other scopes. Once the new connection calls Cloudfield, this connector is revoked.')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Reconnect' }))
  expect(await screen.findByText('ABCD-EFGH')).toBeTruthy()
  const panel = screen.getByRole('tabpanel', { name: 'Claude' })
  expect(within(panel).getByText(own)).toBeTruthy()
  expect(within(panel).getByText(/where the connector you are reconnecting was added/)).toBeTruthy()
  expect(within(panel).queryByText(/No code is needed/)).toBeNull()

  // The code expires: the connector is still there, and a new code is for its own URL.
  await vi.advanceTimersByTimeAsync(600_000)
  expect(await screen.findByText(/The last code expired\./)).toBeTruthy()
  expect(client.connectorRevoke).not.toHaveBeenCalled()
  expect(within(panel).getByText(own)).toBeTruthy()
  expect(within(panel).queryByText(/No code is needed/)).toBeNull()
  expect(screen.getByText(/Reconnecting Claude \(claude\.ai\): get a new code to continue\./)).toBeTruthy()
  fireEvent.click(within(panel).getByRole('button', { name: 'Get a code' }))
  await waitFor(() => expect(client.connectorCode).toHaveBeenCalledTimes(2))
  expect(await screen.findByText('Waiting for Claude to connect…')).toBeTruthy()
  expect(within(panel).getByText(own)).toBeTruthy()
})

const other = 'https://edge.other.example/mcp'
const twoAddresses = { ...signedIn, universal_urls: [universal, other] }

it('treats a connector at the edge’s other address as on the universal URL: no move, and a reconnect signs in there', async () => {
  const client = show({ connectorList: vi.fn().mockResolvedValue({ connectors: [{ ...claude, resource: other }], ...twoAddresses }) })
  expect(await screen.findByText('Universal URL')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Move Claude (claude.ai) to the universal URL' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Reconnect Claude (claude.ai)' }))
  const dialog = await screen.findByRole('alertdialog')
  expect(dialog.textContent).toContain('Connect it again in Claude and sign in')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Reconnect' }))
  const panel = await screen.findByRole('tabpanel', { name: 'Claude' })
  expect(await within(panel).findByText(other)).toBeTruthy()
  expect(within(panel).getByText(/No code is needed/)).toBeTruthy()
  expect(within(panel).queryByText(/This is this server’s own URL/)).toBeNull()
  expect(client.connectorCode).not.toHaveBeenCalled()
})

it('finds a new connector that connected at the edge’s other address', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  show({
    connectorList: vi.fn().mockResolvedValueOnce({ connectors: [], ...twoAddresses }).mockResolvedValueOnce({ connectors: [], ...twoAddresses })
      .mockResolvedValue({ connectors: [{ ...chatgpt, resource: other }], ...twoAddresses }),
  })
  await screen.findByText('No MCP connectors yet')
  fireEvent.click(screen.getByRole('button', { name: 'Watch for the connection' }))
  expect(await screen.findByText('Waiting for ChatGPT to connect…')).toBeTruthy()
  await vi.advanceTimersByTimeAsync(3000)
  expect(await screen.findByText('ChatGPT (chatgpt.com) connected')).toBeTruthy()
})

const ownOld = { ...chatgpt, resource: own }
const atOtherBefore = { ...chatgpt, id: 'con-otherbefore', resource: other, last_used_at: '2026-10-25T11:00:00Z' }
const atOtherAdded = { ...chatgpt, id: 'con-otheradded1', resource: other, last_used_at: '2026-10-25T12:00:05Z' }
const appearsAtOther = () => vi.fn().mockResolvedValueOnce({ connectors: [ownOld, atOtherBefore], ...twoAddresses }).mockResolvedValueOnce({ connectors: [ownOld, atOtherBefore], ...twoAddresses })
  .mockResolvedValue({ connectors: [ownOld, atOtherBefore, atOtherAdded], ...twoAddresses })

it('moves an own-URL connector to a replacement at the edge’s other address, leaving the one already there', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  const client = show({ connectorList: appearsAtOther() })
  fireEvent.click(await screen.findByRole('button', { name: 'Move ChatGPT (chatgpt.com) to the universal URL' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Move' }))
  expect(await screen.findByText('Waiting for ChatGPT to connect…')).toBeTruthy()
  await vi.advanceTimersByTimeAsync(6000)
  await waitFor(() => expect(client.connectorRevoke).toHaveBeenCalledWith(ownOld.id))
  expect(client.connectorRevoke).toHaveBeenCalledTimes(1)
})

it('does not take a connector at the edge’s other address for the reconnect of an own-URL one', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  const client = show({
    connectorList: appearsAtOther(),
    connectorCode: vi.fn(async () => ({ url: universal, code: 'ABCD-EFGH', expires_at: '2026-10-25T12:10:00Z' })),
  })
  fireEvent.click((await screen.findAllByRole('button', { name: 'Reconnect ChatGPT (chatgpt.com)' }))[0])
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Reconnect' }))
  expect(await screen.findByText('ABCD-EFGH')).toBeTruthy()
  await vi.advanceTimersByTimeAsync(9000)
  expect(screen.getByText('Waiting for ChatGPT to connect…')).toBeTruthy()
  expect(client.connectorRevoke).not.toHaveBeenCalled()
})

it('does not call the universal URL of another address the server’s own URL when it needs a code', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  show({
    connectorList: vi.fn().mockResolvedValue({ connectors: [{ ...claude, resource: other }], url: own, universal_url: universal, universal_urls: [universal, other] }),
    connectorCode: vi.fn(async () => ({ url: own, code: 'ABCD-EFGH', expires_at: '2026-10-25T12:10:00Z' })),
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Reconnect Claude (claude.ai)' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Reconnect' }))
  expect(await screen.findByText('ABCD-EFGH')).toBeTruthy()
  const panel = screen.getByRole('tabpanel', { name: 'Claude' })
  expect(within(panel).getByText(other)).toBeTruthy()
  expect(within(panel).queryByText(/This is this server’s own URL/)).toBeNull()
})

async function move(name: string) {
  fireEvent.click(await screen.findByRole('button', { name: `Move ${name} to the universal URL` }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Move' }))
}

it('leaves a connection seen on focus out of a later move', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  const client = show({ connectorList: vi.fn().mockResolvedValueOnce({ connectors: [ownOld], ...twoAddresses })
    .mockResolvedValue({ connectors: [ownOld, atOtherBefore], ...twoAddresses }) })
  await screen.findByText('ChatGPT (chatgpt.com)')
  fireEvent.focus(window)
  await waitFor(() => expect(screen.getAllByText('ChatGPT (chatgpt.com)')).toHaveLength(2))
  await move('ChatGPT (chatgpt.com)')
  await screen.findByText('Waiting for ChatGPT to connect…')
  await act(async () => vi.advanceTimersByTimeAsync(3000).then(() => {}))
  expect(screen.getByText('Waiting for ChatGPT to connect…')).toBeTruthy()
  expect(client.connectorRevoke).not.toHaveBeenCalled()
})

it('moves a connector on the server’s own URL to the universal URL, revoking it only once its replacement calls Cloudfield', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  const old = { ...chatgpt, resource: own }
  const added = { ...chatgpt, id: 'con-universal01', resource: universal }
  const unrelated = { ...claude, id: 'con-claudeuni01', resource: universal, last_used_at: '2026-10-25T12:00:01Z' }
  const client = show({
    connectorList: vi.fn().mockResolvedValueOnce({ connectors: [old], ...signedIn }).mockResolvedValueOnce({ connectors: [old], ...signedIn })
      .mockResolvedValueOnce({ connectors: [old, unrelated], ...signedIn }).mockResolvedValueOnce({ connectors: [old, unrelated, added], ...signedIn })
      .mockResolvedValue({ connectors: [old, unrelated, { ...added, last_used_at: '2026-10-25T12:00:09Z' }], ...signedIn }),
  })
  expect(await screen.findByText(own)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Move ChatGPT (chatgpt.com) to the universal URL' }))
  const dialog = await screen.findByRole('alertdialog')
  expect(dialog.textContent).toContain(`Add Cloudfield again in ChatGPT with ${universal} and sign in. Once the new connection calls Cloudfield, this connector is revoked`)
  fireEvent.click(within(dialog).getByRole('button', { name: 'Move' }))
  expect(await screen.findByText('Waiting for ChatGPT to connect…')).toBeTruthy()
  await vi.advanceTimersByTimeAsync(6000)
  expect(await screen.findByText('Waiting for ChatGPT (chatgpt.com) to call Cloudfield, then revoking ChatGPT (chatgpt.com)…')).toBeTruthy()
  expect(client.connectorRevoke).not.toHaveBeenCalled()
  await vi.advanceTimersByTimeAsync(3000)
  await waitFor(() => expect(client.connectorRevoke).toHaveBeenCalledWith('con-7k2m9q4xbd'))
  expect(client.connectorCode).not.toHaveBeenCalled()
})

it('leaves a connector another tab’s move took to that move', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  const old = { ...chatgpt, resource: own }
  const theirs = { ...chatgpt, id: 'con-universal01', resource: universal, last_used_at: '2026-10-25T12:00:01Z' }
  const ours = { ...chatgpt, id: 'con-universal02', resource: universal, last_used_at: '2026-10-25T12:00:05Z' }
  const client = show({
    connectorList: vi.fn().mockResolvedValueOnce({ connectors: [old], ...signedIn }).mockResolvedValueOnce({ connectors: [old], ...signedIn })
      .mockResolvedValueOnce({ connectors: [old, theirs], ...signedIn }).mockResolvedValue({ connectors: [old, theirs, ours], ...signedIn }),
  })
  await move('ChatGPT (chatgpt.com)')
  expect(await screen.findByText('Waiting for ChatGPT to connect…')).toBeTruthy()
  localStorage.setItem('cloudfield:connector-move-claims', JSON.stringify({ 'con-universal01': 'another-tab' }))
  await vi.advanceTimersByTimeAsync(3000)
  expect(client.connectorRevoke).not.toHaveBeenCalled()
  await vi.advanceTimersByTimeAsync(3000)
  await waitFor(() => expect(client.connectorRevoke).toHaveBeenCalledWith('con-7k2m9q4xbd'))
  expect(await screen.findByText('ChatGPT (chatgpt.com) connected')).toBeTruthy()
  expect(JSON.parse(localStorage.getItem('cloudfield:connector-move-claims') ?? '{}')).toEqual({ 'con-universal01': 'another-tab', 'con-universal02': expect.any(String) })
})

it('moves a Claude Code connector by its client, whatever loopback port it returns to', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  const code = { ...claude, client_id: 'https://claude.ai/oauth/claude-code-client-metadata', client_name: 'Claude Code' }
  const old = { ...code, redirect_host: '127.0.0.1:53111', resource: own }
  const desktop = { ...claude, id: 'con-claudeuni01', resource: universal, last_used_at: '2026-10-25T12:00:01Z' }
  const added = { ...code, id: 'con-universal01', redirect_host: '127.0.0.1:60222', resource: universal, last_used_at: '2026-10-25T12:00:05Z' }
  const client = show({
    connectorList: vi.fn().mockResolvedValueOnce({ connectors: [old], ...signedIn }).mockResolvedValueOnce({ connectors: [old], ...signedIn })
      .mockResolvedValueOnce({ connectors: [old, desktop], ...signedIn }).mockResolvedValue({ connectors: [old, desktop, added], ...signedIn }),
  })
  await move('Claude Code (127.0.0.1:53111)')
  expect(await screen.findByText('Waiting for Claude Code to connect…')).toBeTruthy()
  const panel = screen.getByRole('tabpanel', { name: 'Claude' })
  expect(within(panel).getByText(`claude mcp add --transport http cloudfield-con-claude00001 ${universal}`)).toBeTruthy()
  expect(within(panel).getByText('claude mcp remove cloudfield-con-claude00001')).toBeTruthy()
  expect(within(panel).queryByText(/Add custom connector/)).toBeNull()
  expect(within(panel).queryByText(/directory where it is listed/)).toBeNull()
  await vi.advanceTimersByTimeAsync(3000)
  expect(client.connectorRevoke).not.toHaveBeenCalled()
  await vi.advanceTimersByTimeAsync(3000)
  await waitFor(() => expect(client.connectorRevoke).toHaveBeenCalledWith('con-claude00001'))
  expect((await screen.findByText('Claude Code (127.0.0.1:60222) connected')).closest('[role="status"]')?.textContent).toContain('Then remove your old entry with claude mcp remove <old name>.')
})

it('reconnects a Claude Code connector on the server’s own URL with the terminal steps there', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  const old = { ...claude, client_id: 'https://claude.ai/oauth/claude-code-client-metadata', client_name: 'Claude Code', redirect_host: '127.0.0.1:53111', resource: own }
  show({
    connectorList: vi.fn().mockResolvedValue({ connectors: [old], ...signedIn }),
    connectorCode: vi.fn(async () => ({ url: universal, code: 'ABCD-EFGH', expires_at: '2026-10-25T12:10:00Z' })),
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Reconnect Claude Code (127.0.0.1:53111)' }))
  const dialog = await screen.findByRole('alertdialog')
  expect(dialog.textContent).toContain('Connect it again in Claude Code and paste the code')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Reconnect' }))
  expect(await screen.findByText('Waiting for Claude Code to connect…')).toBeTruthy()
  const panel = screen.getByRole('tabpanel', { name: 'Claude' })
  expect(within(panel).getByText(`claude mcp add --transport http cloudfield-con-claude00001 ${own}`)).toBeTruthy()
  expect(within(panel).getByText(/where the connector you are reconnecting was added/)).toBeTruthy()
  expect(within(panel).getByText('ABCD-EFGH')).toBeTruthy()
  expect(within(panel).queryByText(/Add custom connector/)).toBeNull()
})

it('takes a replacement that called Cloudfield over an earlier one that never did', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  const old = { ...chatgpt, resource: own }
  const lost = { ...chatgpt, id: 'con-universal01', resource: universal }
  const working = { ...chatgpt, id: 'con-universal02', resource: universal, last_used_at: '2026-10-25T12:00:05Z' }
  const client = show({
    connectorList: vi.fn().mockResolvedValueOnce({ connectors: [old], ...signedIn }).mockResolvedValueOnce({ connectors: [old], ...signedIn })
      .mockResolvedValueOnce({ connectors: [old, lost], ...signedIn }).mockResolvedValue({ connectors: [old, lost, working], ...signedIn }),
  })
  await move('ChatGPT (chatgpt.com)')
  expect(await screen.findByText('Waiting for ChatGPT to connect…')).toBeTruthy()
  await vi.advanceTimersByTimeAsync(3000)
  expect(client.connectorRevoke).not.toHaveBeenCalled()
  await vi.advanceTimersByTimeAsync(3000)
  await waitFor(() => expect(client.connectorRevoke).toHaveBeenCalledWith('con-7k2m9q4xbd'))
  expect(JSON.parse(localStorage.getItem('cloudfield:connector-move-claims') ?? '{}')).toEqual({ 'con-universal02': expect.any(String) })
})

it('says when a move or a watch saw nothing connect in 10 minutes, and keeps the old connector', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  const old = { ...chatgpt, resource: own }
  const client = show({ connectorList: vi.fn().mockResolvedValue({ connectors: [old], ...signedIn }) })
  await move('ChatGPT (chatgpt.com)')
  expect(await screen.findByText('Waiting for ChatGPT to connect…')).toBeTruthy()
  await vi.advanceTimersByTimeAsync(600_000)
  expect((await screen.findByRole('alert')).textContent).toContain(`No new ChatGPT connection appeared at ${universal}, so ChatGPT (chatgpt.com) was kept.`)
  expect(screen.getByText(/Nothing connected in the last 10 minutes\./)).toBeTruthy()
  expect(client.connectorRevoke).not.toHaveBeenCalled()
})

it('keeps the old connector and says why when the browser cannot record the move', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  const old = { ...chatgpt, resource: own }
  const added = { ...chatgpt, id: 'con-universal01', resource: universal, last_used_at: '2026-10-25T12:00:05Z' }
  const client = show({
    connectorList: vi.fn().mockResolvedValueOnce({ connectors: [old], ...signedIn }).mockResolvedValueOnce({ connectors: [old], ...signedIn })
      .mockResolvedValue({ connectors: [old, added], ...signedIn }),
  })
  await move('ChatGPT (chatgpt.com)')
  expect(await screen.findByText('Waiting for ChatGPT to connect…')).toBeTruthy()
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
    throw new DOMException('The quota has been exceeded.', 'QuotaExceededError')
  })
  await vi.advanceTimersByTimeAsync(3000)
  expect((await screen.findByRole('alert')).textContent).toContain('This browser cannot record which connection replaces ChatGPT (chatgpt.com) (QuotaExceededError: The quota has been exceeded.), so it was kept.')
  expect(screen.queryByText('Waiting for ChatGPT to connect…')).toBeNull()
  expect(client.connectorRevoke).not.toHaveBeenCalled()
})

it('starts a move where crypto.randomUUID is missing, as on plain HTTP', async () => {
  vi.stubGlobal('crypto', {})
  try {
    show({ connectorList: vi.fn().mockResolvedValue({ connectors: [{ ...chatgpt, resource: own }], ...signedIn }) })
    await move('ChatGPT (chatgpt.com)')
    expect(await screen.findByText('Waiting for ChatGPT to connect…')).toBeTruthy()
  } finally {
    vi.unstubAllGlobals()
  }
})

it('watches only for the app it was started for', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  const other = { ...claude, id: 'con-claudeuni01', resource: universal }
  const wanted = { ...chatgpt, id: 'con-chatgptu01', resource: universal }
  show({
    connectorList: vi.fn().mockResolvedValueOnce({ connectors: [], ...signedIn }).mockResolvedValueOnce({ connectors: [], ...signedIn })
      .mockResolvedValueOnce({ connectors: [other], ...signedIn }).mockResolvedValue({ connectors: [other, wanted], ...signedIn }),
  })
  await screen.findByText('No MCP connectors yet')
  fireEvent.click(screen.getByRole('button', { name: 'Watch for the connection' }))
  expect(await screen.findByText('Waiting for ChatGPT to connect…')).toBeTruthy()
  await vi.advanceTimersByTimeAsync(3000)
  expect(screen.queryByText(/connected$/)).toBeNull()
  expect(screen.getByText('Waiting for ChatGPT to connect…')).toBeTruthy()
  await vi.advanceTimersByTimeAsync(3000)
  expect(await screen.findByText('ChatGPT (chatgpt.com) connected')).toBeTruthy()
})

it('holds off another move or reconnect while one is in progress, until it is stopped', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  const first = { ...chatgpt, resource: own }
  const second = { ...claude, resource: own }
  show({ connectorList: vi.fn().mockResolvedValue({ connectors: [first, second], signed_out: [signedOut], ...signedIn }) })
  await move('ChatGPT (chatgpt.com)')
  expect(await screen.findByText('Waiting for ChatGPT to connect…')).toBeTruthy()
  expect(screen.getByText(/Moving ChatGPT \(chatgpt\.com\)\. .*another move or reconnect waits until this one ends\./)).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Move Claude (claude.ai) to the universal URL' }).hasAttribute('disabled')).toBe(true)
  expect(screen.getByRole('button', { name: 'Reconnect Claude (claude.ai)' }).hasAttribute('disabled')).toBe(true)
  const signIn = screen.getByRole('button', { name: /^Sign in again to Claude/ })
  expect(signIn).toHaveProperty('disabled', true)
  fireEvent.click(screen.getByRole('button', { name: 'Stop' }))
  expect(signIn).toHaveProperty('disabled', false)
  expect(screen.queryByText('Waiting for ChatGPT to connect…')).toBeNull()
  expect(screen.getByRole('button', { name: 'Move Claude (claude.ai) to the universal URL' }).hasAttribute('disabled')).toBe(false)
})

it('does not resume a move stopped while its retry waits for the server', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  const old = { ...chatgpt, resource: own }
  const added = { ...chatgpt, id: 'con-universal01', resource: universal, last_used_at: '2026-10-25T12:11:00Z' }
  const list = vi.fn().mockResolvedValue({ connectors: [old], ...signedIn })
  const client = show({ connectorList: list })
  await move('ChatGPT (chatgpt.com)')
  expect(await screen.findByText('Waiting for ChatGPT to connect…')).toBeTruthy()
  await vi.advanceTimersByTimeAsync(600_000)
  await screen.findByRole('alert')
  let release = () => {}
  list.mockImplementationOnce(() => new Promise((resolve) => {
    release = () => resolve({ connectors: [old], ...signedIn })
  })).mockResolvedValue({ connectors: [old, added], ...signedIn })
  fireEvent.click(screen.getByRole('button', { name: 'Watch for the connection' }))
  fireEvent.click(screen.getByRole('button', { name: 'Stop' }))
  await act(async () => release())
  await vi.advanceTimersByTimeAsync(6000)
  expect(screen.queryByText('Waiting for ChatGPT to connect…')).toBeNull()
  expect(screen.queryByText(/^Moving /)).toBeNull()
  expect(client.connectorRevoke).not.toHaveBeenCalled()
})

it('retries a move for its own app and still takes a replacement that appeared before the retry', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  const old = { ...chatgpt, resource: own }
  const added = { ...chatgpt, id: 'con-universal01', resource: universal }
  let connectors = [old]
  const client = show({ connectorList: vi.fn(async () => ({ connectors, ...signedIn })) })
  await move('ChatGPT (chatgpt.com)')
  expect(await screen.findByText('Waiting for ChatGPT to connect…')).toBeTruthy()
  connectors = [old, added]
  await vi.advanceTimersByTimeAsync(600_000)
  expect((await screen.findByRole('alert')).textContent).toContain('ChatGPT (chatgpt.com) has not called Cloudfield yet')
  fireEvent.mouseDown(screen.getByRole('tab', { name: 'Claude' }))
  expect(screen.getByRole('tab', { name: 'Claude' }).getAttribute('aria-selected')).toBe('true')
  fireEvent.click(screen.getByRole('button', { name: 'Watch for the connection' }))
  expect(await screen.findByText(/^Waiting for ChatGPT/)).toBeTruthy()
  expect(screen.getByRole('tab', { name: 'ChatGPT' }).getAttribute('aria-selected')).toBe('true')
  connectors = [old, { ...added, last_used_at: '2026-10-25T12:11:00Z' }]
  await vi.advanceTimersByTimeAsync(3000)
  await waitFor(() => expect(client.connectorRevoke).toHaveBeenCalledWith('con-7k2m9q4xbd'))
})

const oldUniversal = 'https://relay-old.example.test/mcp'
const newUniversal = 'https://relay-new.example.test/mcp'
const oldOwn = 'https://relay-old.example.test/mcp/srv'
const newOwn = 'https://relay-new.example.test/mcp/srv'
const movedEdge = { url: newUniversal, universal_url: newUniversal, universal_urls: [oldUniversal, newUniversal], sign_in: true }
// notice is a connector notice as the server sends it: JSON leaves out an empty url and date.
const notice = (json: string) => JSON.parse(json) as Connector['notice']

it('shows no address notice for a connector the edge says nothing about', async () => {
  show({ connectorList: vi.fn().mockResolvedValue({ connectors: [{ ...claude, resource: newUniversal }], ...movedEdge }) })
  expect(await screen.findByText('Universal URL')).toBeTruthy()
  expect(screen.queryByText(/This address is retir/)).toBeNull()
})

it('shows where to add a connector at a retiring address again, and leaves the revoke to the member', async () => {
  const old: Connector = { ...claude, resource: oldUniversal, notice: notice(`{"state":"retiring","url":"${newUniversal}","date":"2027-03-01"}`) }
  const client = show({ connectorList: vi.fn().mockResolvedValue({ connectors: [old], ...movedEdge }) })
  const callout = (await screen.findByText('This address is retiring on 2027-03-01')).closest('[data-slot=callout]')
  expect(callout?.getAttribute('data-tone')).toBe('warning')
  expect(callout?.textContent).toContain('Add it again in Claude at this URL and check that it works, then remove the old connector in Claude and select Revoke on this row. Its consent page is where you choose its scopes.')
  expect(callout?.textContent).not.toContain('asks for a code')
  expect(within(callout as HTMLElement).getByText(newUniversal)).toBeTruthy()
  expect(screen.getByText(oldUniversal).closest('span')?.textContent).toBe(`Added at ${oldUniversal}`)
  expect(screen.queryByRole('button', { name: /^(Move|Reconnect) Claude/ })).toBeNull()
  expect(screen.getByRole('button', { name: 'Revoke Claude (claude.ai)' })).toBeTruthy()
  expect(client.connectorRevoke).not.toHaveBeenCalled()
})

it('says the new own URL asks for a code while the universal URL takes the sign-in', async () => {
  const old: Connector = { ...chatgpt, resource: oldOwn, notice: notice(`{"state":"retiring","url":"${newOwn}"}`) }
  show({ connectorList: vi.fn().mockResolvedValue({ connectors: [old], ...movedEdge }) })
  const callout = (await screen.findByText('This address is retiring')).closest('[data-slot=callout]')
  expect(callout?.textContent).toContain('select Revoke on this row. Its page asks for a code; run cloudfield mcp code to get one.')
  expect(within(callout as HTMLElement).getByText(newOwn)).toBeTruthy()
})

it('tells the member to add a connector at a retired address again and revoke it', async () => {
  const old: Connector = { ...claude, resource: oldUniversal, notice: notice(`{"state":"retired","url":"${newUniversal}"}`) }
  show({ connectorList: vi.fn().mockResolvedValue({ connectors: [old], ...movedEdge, universal_urls: [newUniversal] }) })
  const callout = (await screen.findByText('This address is retired')).closest('[data-slot=callout]')
  expect(callout?.textContent).toContain('This connector no longer works. Add it again in Claude at this URL, then remove the old connector in Claude and select Revoke on this row.')
  expect(within(callout as HTMLElement).getByText(newUniversal)).toBeTruthy()
  expect(screen.queryByRole('button', { name: /^(Move|Reconnect) Claude/ })).toBeNull()
  expect(screen.getByRole('button', { name: 'Revoke Claude (claude.ai)' })).toBeTruthy()
})

it('says to ask the admin while no new address is named', async () => {
  const old: Connector = { ...claude, resource: oldUniversal, notice: notice('{"state":"retiring","date":"2027-03-01"}') }
  show({ connectorList: vi.fn().mockResolvedValue({ connectors: [old], url: oldUniversal, universal_url: oldUniversal, universal_urls: [oldUniversal], sign_in: true }) })
  const callout = (await screen.findByText('This address is retiring on 2027-03-01')).closest('[data-slot=callout]')
  expect(callout?.textContent).toBe('This address is retiring on 2027-03-01 It keeps working until the address is retired. Ask this server’s admin where to add it again.')
  expect(screen.queryByRole('button', { name: /^(Move|Reconnect) Claude/ })).toBeNull()
})

it('keeps the code a revoke at the old own URL asks for, with no date', async () => {
  const old: Connector = { ...chatgpt, resource: oldOwn, notice: notice('{"state":"retiring"}') }
  show({ connectorList: vi.fn().mockResolvedValue({ connectors: [old], url: oldUniversal, universal_url: oldUniversal, universal_urls: [oldUniversal], sign_in: true }) })
  const callout = (await screen.findByText('This address is retiring')).closest('[data-slot=callout]')
  expect(callout?.textContent).toBe('This address is retiring It keeps working until the address is retired. Ask this server’s admin where to add it again.')
  fireEvent.click(screen.getByRole('button', { name: 'Revoke ChatGPT (chatgpt.com)' }))
  expect((await screen.findByRole('alertdialog')).textContent).toContain('ChatGPT asks you to connect again with a new code.')
})

it('leaves the code to the setup above when the server takes no sign-in', async () => {
  const old: Connector = { ...chatgpt, resource: oldOwn, notice: notice(`{"state":"retiring","url":"${newOwn}"}`) }
  show({ connectorList: vi.fn().mockResolvedValue({ connectors: [old], url: newOwn }) })
  const callout = (await screen.findByText('This address is retiring')).closest('[data-slot=callout]')
  expect(callout?.textContent).not.toContain('asks for a code')
})

it('stops a move without revoking when the old connector’s address becomes retiring', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-11-26T12:00:00Z') })
  const old: Connector = { ...chatgpt, resource: own }
  const added: Connector = { ...chatgpt, id: 'con-newone0001', resource: universal, last_used_at: '2026-11-26T12:00:05Z' }
  const client = show({
    connectorList: vi.fn().mockResolvedValueOnce({ connectors: [old], ...signedIn }).mockResolvedValueOnce({ connectors: [old], ...signedIn })
      .mockResolvedValue({ connectors: [{ ...old, notice: notice(`{"state":"retiring","url":"${universal}"}`) }, added], ...signedIn }),
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Move ChatGPT (chatgpt.com) to the universal URL' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Move' }))
  expect(await screen.findByText('Waiting for ChatGPT to connect…')).toBeTruthy()
  await vi.advanceTimersByTimeAsync(3000)
  expect((await screen.findByRole('alert')).textContent).toContain('The edge now says the address ChatGPT (chatgpt.com) was added at is retiring, so ChatGPT (chatgpt.com) was not revoked. Follow the steps on its row in this list.')
  await vi.advanceTimersByTimeAsync(6000)
  expect(client.connectorRevoke).not.toHaveBeenCalled()
})

it('stops a reconnect without revoking when its replacement is at a retiring address', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-11-26T12:00:00Z') })
  const replacement: Connector = { ...claude, id: 'con-claude00009', resource: universal, last_used_at: '2026-11-26T12:00:05Z',
    notice: notice(`{"state":"retiring","url":"${newUniversal}"}`) }
  const client = show({
    connectorList: vi.fn().mockResolvedValueOnce({ connectors: [{ ...claude, resource: universal }], ...signedIn })
      .mockResolvedValueOnce({ connectors: [{ ...claude, resource: universal }], ...signedIn })
      .mockResolvedValue({ connectors: [{ ...claude, resource: universal }, replacement], ...signedIn }),
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Reconnect Claude (claude.ai)' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Reconnect' }))
  expect(await screen.findByText('Waiting for Claude to connect…')).toBeTruthy()
  await vi.advanceTimersByTimeAsync(3000)
  expect((await screen.findByRole('alert')).textContent).toContain('The edge says the address the new Claude connector was added at is retiring, so Claude (claude.ai) was not revoked. Follow the steps on the new connector’s row in this list.')
  await vi.advanceTimersByTimeAsync(6000)
  expect(client.connectorRevoke).not.toHaveBeenCalled()
})

it('refuses to start a move of a connector whose address became retiring', async () => {
  const old: Connector = { ...chatgpt, resource: own }
  const client = show({
    connectorList: vi.fn().mockResolvedValueOnce({ connectors: [old], ...signedIn })
      .mockResolvedValue({ connectors: [{ ...old, notice: notice('{"state":"retiring"}') }], ...signedIn }),
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Move ChatGPT (chatgpt.com) to the universal URL' }))
  const dialog = await screen.findByRole('alertdialog')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Move' }))
  expect((await within(dialog).findByRole('alert')).textContent).toContain('was not revoked. Follow the steps on its row in this list.')
  expect(client.connectorCode).not.toHaveBeenCalled()
})

it('stops the running watch when a new code is refused because the old connector’s address became retiring', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  const old: Connector = { ...chatgpt, resource: own }
  const client = show({
    connectorList: vi.fn().mockResolvedValueOnce({ connectors: [old], url: own }).mockResolvedValueOnce({ connectors: [old], url: own })
      .mockResolvedValue({ connectors: [{ ...old, notice: notice('{"state":"retiring"}') }], url: own }),
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Reconnect ChatGPT (chatgpt.com)' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Reconnect' }))
  expect(await screen.findByText('Waiting for ChatGPT to connect…')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'New code' }))
  expect((await screen.findByRole('alert')).textContent).toContain('so ChatGPT (chatgpt.com) was not revoked.')
  expect(screen.queryByText('Waiting for ChatGPT to connect…')).toBeNull()
  expect(client.connectorCode).toHaveBeenCalledTimes(1)
  expect(client.connectorRevoke).not.toHaveBeenCalled()
})

it('refuses to start a move when a connector added meanwhile is at a retiring address', async () => {
  const old: Connector = { ...chatgpt, resource: own }
  const meanwhile: Connector = { ...chatgpt, id: 'con-meanwhile01', resource: universal, notice: notice(`{"state":"retiring","url":"${newUniversal}"}`) }
  const client = show({
    connectorList: vi.fn().mockResolvedValueOnce({ connectors: [old], ...signedIn })
      .mockResolvedValue({ connectors: [old, meanwhile], ...signedIn }),
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Move ChatGPT (chatgpt.com) to the universal URL' }))
  const dialog = await screen.findByRole('alertdialog')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Move' }))
  expect((await within(dialog).findByRole('alert')).textContent).toContain('the new ChatGPT connector was added at is retiring, so ChatGPT (chatgpt.com) was not revoked. Follow the steps on the new connector’s row')
  expect(client.connectorRevoke).not.toHaveBeenCalled()
})

it('checks the offered address after the last connector has signed out', async () => {
  show({ connectorList: vi.fn().mockResolvedValue({ connectors: [], signed_out: [signedOut], url: oldUniversal, url_retired: true }) })
  await screen.findByText('Signed out.')
  expect(screen.getByText(/Ask this server’s admin where to add Cloudfield again/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: /^(Sign in again|Copy )/ })).toBeNull()
  expect(screen.getByRole('button', { name: /^Dismiss Claude/ })).toBeTruthy()
})

it('tells the member to revoke a retired connector and never offers the old address for sign-in', async () => {
  const old: Connector = { ...claude, resource: oldUniversal, notice: notice('{"state":"retired"}'), expires_at: new Date(Date.now() + 60_000).toISOString() }
  show({ connectorList: vi.fn().mockResolvedValue({ connectors: [old], signed_out: [signedOut], url: oldUniversal, universal_url: oldUniversal, universal_urls: [oldUniversal], sign_in: true }) })
  const callout = (await screen.findByText('This address is retired')).closest('[data-slot=callout]')
  expect(callout?.textContent).toBe('This address is retired This connector no longer works. Revoke it, and remove the old connector in Claude.')
  expect(screen.queryByRole('button', { name: /^(Sign in again|Copy |Reconnect |Move )/ })).toBeNull()
  expect(screen.queryByText(/^MCP connector sign-in expires/)).toBeNull()
  expect(screen.getByText(/Ask this server’s admin where to add Cloudfield again/)).toBeTruthy()
})

it('does not restart a move whose watch stopped on a notice while its new code was on the way', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  const old: Connector = { ...chatgpt, resource: own }
  let reply: (code: { url: string; code: string; expires_at: string }) => void = () => {}
  const client = show({
    connectorList: vi.fn().mockResolvedValueOnce({ connectors: [old], url: own }).mockResolvedValueOnce({ connectors: [old], url: own })
      .mockResolvedValueOnce({ connectors: [old], url: own })
      .mockResolvedValue({ connectors: [{ ...old, notice: notice('{"state":"retiring"}') }], url: own }),
    connectorCode: vi.fn().mockResolvedValueOnce({ url: own, code: 'ABCD-EFGH', expires_at: '2026-10-25T12:10:00Z' })
      .mockImplementationOnce(() => new Promise((resolve) => { reply = resolve })),
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Reconnect ChatGPT (chatgpt.com)' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Reconnect' }))
  expect(await screen.findByText('Waiting for ChatGPT to connect…')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'New code' }))
  await waitFor(() => expect(client.connectorCode).toHaveBeenCalledTimes(2))
  await vi.advanceTimersByTimeAsync(3000)
  expect((await screen.findByRole('alert')).textContent).toContain('so ChatGPT (chatgpt.com) was not revoked.')
  await act(async () => reply({ url: own, code: 'WXYZ-WXYZ', expires_at: '2026-10-25T12:10:00Z' }))
  expect(screen.queryByText('WXYZ-WXYZ')).toBeNull()
  expect(screen.queryByText('Waiting for ChatGPT to connect…')).toBeNull()
  expect(client.connectorRevoke).not.toHaveBeenCalled()
})

it('keeps a running code watch when a move it does not belong to is refused', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse('2026-10-25T12:00:00Z') })
  const old: Connector = { ...claude, resource: own }
  show({
    connectorList: vi.fn().mockResolvedValueOnce({ connectors: [old], url: own }).mockResolvedValueOnce({ connectors: [old], url: own })
      .mockResolvedValue({ connectors: [{ ...old, notice: notice('{"state":"retiring"}') }], url: own }),
  })
  await screen.findByText('Claude (claude.ai)')
  fireEvent.click(screen.getByRole('button', { name: 'Get a code' }))
  expect(await screen.findByText('ABCD-EFGH')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Reconnect Claude (claude.ai)' }))
  const dialog = await screen.findByRole('alertdialog')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Reconnect' }))
  expect((await within(dialog).findByRole('alert')).textContent).toContain('was not revoked.')
  expect(screen.getByText('ABCD-EFGH')).toBeTruthy()
  expect(screen.getByText('Waiting for ChatGPT to connect…')).toBeTruthy()
})

it('starts a move when the only noticed connector was already listed, or belongs to another app', async () => {
  const old: Connector = { ...chatgpt, resource: own }
  const listed: Connector = { ...chatgpt, id: 'con-listedold01', resource: universal, notice: notice(`{"state":"retiring","url":"${newUniversal}"}`) }
  const otherApp: Connector = { ...claude, id: 'con-otherapp001', resource: universal, notice: notice(`{"state":"retiring","url":"${newUniversal}"}`) }
  const client = show({
    connectorList: vi.fn().mockResolvedValueOnce({ connectors: [old, listed], ...signedIn })
      .mockResolvedValue({ connectors: [old, listed, otherApp], ...signedIn }),
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Move ChatGPT (chatgpt.com) to the universal URL' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Move' }))
  expect(await screen.findByText('Waiting for ChatGPT to connect…')).toBeTruthy()
  expect(client.connectorRevoke).not.toHaveBeenCalled()
})

it('says a retired connector’s calls already fail when revoking it', async () => {
  const old: Connector = { ...claude, resource: oldUniversal, notice: notice('{"state":"retired"}') }
  show({ connectorList: vi.fn().mockResolvedValue({ connectors: [old], url: oldUniversal, universal_url: oldUniversal, universal_urls: [oldUniversal], sign_in: true }) })
  fireEvent.click(await screen.findByRole('button', { name: 'Revoke Claude (claude.ai)' }))
  expect((await screen.findByRole('alertdialog')).textContent).toContain('Its address is retired, so its calls already fail there. Removing it in Claude does not revoke it here.')
})
