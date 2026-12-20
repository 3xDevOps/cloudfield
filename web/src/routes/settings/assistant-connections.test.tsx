import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { connectionRequest } from '@/lib/api'
import { type Connection, type ConnectionRequest, ConnectionError } from '@/lib/connection'
import { useStore } from '@/store'
import { fakeApi } from '@/test/fixtures'
import type { ConnectionTarget } from '@/lib/connection'
import { AssistantConnections } from './assistant-connections'

const tracker: Connection = {
  id: 'tracker', label: 'Tracker', endpoint: 'https://tracker.example/mcp', transport: 'http', generation: 2,
  auth_kind: 'bearer', signed_in: false, disabled: false, reviewed: 0, awaiting_review: 0, requests: 0, list_revision: 0,
}
const catalog: Connection = {
  ...tracker, id: 'catalog', label: 'Catalog', endpoint: 'https://catalog.example/mcp',
  auth_kind: 'none', signed_in: true, epoch: 'lee', awaiting_review: 1, list_revision: 3,
}
const tool = { name: 'find_book', description: '<a href="https://catalog.example">Find</a>', input_schema_text: '{"type":"object"}',
  pin: 'book-edition', class: 'write', reviewed: false, review_revision: 0, tool_revision: 1 }

function fixture(admin = false, row = tracker) {
  return vi.fn(async (method: string, params: Record<string, unknown>): Promise<object> => {
    if (method === 'connection.catalog') {
      if (params.id) return { tools: [admin ? { ...tool, request_id: 'share', shared: true } : tool] }
      return { admin, connections: [row, catalog], tab: 'tab' }
    }
    if (method === 'connection.review.request') throw new ConnectionError('No super admin is available to review this tool.', -32002, 'alternative')
    return {}
  })
}

function page(request: ReturnType<typeof fixture>, target?: ConnectionTarget) {
  const send = request as unknown as ConnectionRequest
  const read: ConnectionRequest = async <T,>(method: string, params: object, options: Parameters<ConnectionRequest>[2]) => {
    const response = await send<T>(method, params, options)
    return method === 'connection.catalog' ? { ...response, target } : response
  }
  return { client: fakeApi({}), request: target ? read : send, enabled: true, participating: true, entry: target ? 'item' : undefined }
}

beforeEach(() => useStore.setState({ identityKey: 'lee', capabilities: { gateway: 'remote', methods: ['*'], ws: [] } }))

it('requires deliberate Assistant use and a server switch before reading tools', async () => {
  const request = fixture()
  const props = page(request)
  const view = render(<AssistantConnections {...props} enabled={false} />)
  view.rerender(<AssistantConnections {...props} participating={false} />)
  expect(request).not.toHaveBeenCalled()
  view.rerender(<AssistantConnections {...props} participating={false} removalOnly />)
  fireEvent.click(await screen.findByText('Sign out'))
  expect(screen.queryByText(/Tracker/)).toBeNull()
  expect(screen.queryByText('Refresh tools')).toBeNull()
  expect(request).toHaveBeenCalledWith('connection.catalog', expect.objectContaining({ removal_only: true }), expect.anything())
  fireEvent.click(screen.getByText('Sign out'))
  expect(request).toHaveBeenCalledWith('connection.signout', expect.objectContaining({ connection_id: 'catalog', epoch: 'lee' }), expect.anything())
  await waitFor(() => expect(request.mock.calls.length).toBe(3))
})

it('opens the affected sign-in from a personal item and clears secret input on failure and identity change', async () => {
  const request = fixture()
  const view = render(<AssistantConnections {...page(request, { connection_id: 'tracker', action: 'sign_in', settled: false })} />)
  fireEvent.click(await screen.findByText('Sign in'))
  const secret = screen.getByLabelText('Bearer token') as HTMLInputElement
  fireEvent.change(secret, { target: { value: 'synthetic' } })
  request.mockRejectedValueOnce(new Error('synthetic'))
  fireEvent.click(screen.getByText('Connect'))
  await screen.findByRole('alert')
  expect(secret.value).toBe('')
  expect(view.container.textContent).not.toContain('synthetic')
  fireEvent.change(secret, { target: { value: 'next' } })
  await act(async () => useStore.setState({ identityKey: 'other' }))
  expect(screen.queryByLabelText('Bearer token')).toBeNull()
})

it('shows the exact definition before consent and offers another connection when nobody can review', async () => {
  const request = fixture()
  render(<AssistantConnections {...page(request, { connection_id: 'catalog', action: 'review', tool: 'find_book', settled: false })} />)
  expect((await screen.findByText(tool.description)).tagName).not.toBe('A')
  fireEvent.click(screen.getByText('Request review'))
  expect(request).toHaveBeenCalledTimes(2)
  fireEvent.click(screen.getByText('Share definition'))
  expect(request).toHaveBeenCalledWith('connection.review.request', expect.objectContaining({ pin: tool.pin, consent: true, epoch: 'lee', tool_revision: 1 }), expect.anything())
  fireEvent.click(await screen.findByText('Choose another connection'))
  expect(screen.getByText('Tracker · Open connection')).toBeTruthy()
})

it('shows sign-in status beside each server and puts the tools before account actions', async () => {
  render(<AssistantConnections {...page(fixture(true))} />)
  expect(await screen.findByText('Each server receives requests under your own sign-in.')).toBeTruthy()
  const row = within(document.getElementById('connection-catalog')!)
  expect(row.getByText('Signed in').dataset.tone).toBe('done')
  expect(screen.getByText('Signed out').dataset.tone).toBe('neutral')
  expect(row.getAllByRole('button').map((button) => button.textContent)).toEqual([
    'Review tools', 'Refresh tools', 'Edit', 'Sign out', 'Disable',
  ])
})

it.each([true, false])('keeps the approved class visible while reviewing a change (pending request %s)', async (pending) => {
  const request = fixture(true)
  request.mockResolvedValueOnce({ admin: true, connections: [catalog], tab: 'tab' })
    .mockResolvedValueOnce({ tools: [{ ...tool, reviewed: true, review_revision: 1, ...(pending && { request_id: 'share', shared: true }) }] })
  render(<AssistantConnections {...page(request)} />)
  fireEvent.click(await screen.findByText('Review tools'))
  const save = await screen.findByText('Save review')
  expect(save).toHaveProperty('disabled', !pending)
  expect(screen.getByText('Definition fingerprint')).toBeTruthy()
  expect(screen.getByText(tool.pin)).toBeTruthy()
  const choice = screen.getByLabelText('Classification')
  fireEvent.change(choice, { target: { value: 'read' } })
  expect(screen.getByRole('heading', { name: 'find_book · Write' })).toBeTruthy()
  expect(save).toHaveProperty('disabled', false)
  fireEvent.change(choice, { target: { value: 'write' } })
  expect(save).toHaveProperty('disabled', !pending)
})

it('opens the current shared decision for a super admin with its own review revision', async () => {
  const request = fixture(true)
  await act(async () => {
    render(<AssistantConnections {...page(request, { connection_id: 'catalog', action: 'review', request_id: 'share', settled: false })} />)
  })
  const decision = screen.getByLabelText('Classification')
  expect((decision as HTMLSelectElement).value).toBe('write')
  fireEvent.change(decision, { target: { value: 'read' } })
  fireEvent.click(screen.getByText('Save review'))
  await waitFor(() => expect(request).toHaveBeenCalledWith('connection.review', expect.objectContaining({ class: 'read', review_revision: 0, request_id: 'share', pin: tool.pin }), expect.anything()))
})

it('arms the local listener before opening, polls with the original handle and cancels on navigation', async () => {
  useStore.setState({ capabilities: { gateway: 'local', methods: ['*'], ws: [] } })
  const row = { ...tracker, auth_kind: 'oauth' as const }
  const request = fixture(false, row)
  const props = page(request)
  props.client.localLinkStatus = vi.fn().mockResolvedValue({ link_key: 'lee' })
  const popup = vi.spyOn(window, 'open').mockReturnValue(null)
  try {
    const view = render(<AssistantConnections {...props} />)
    fireEvent.click(await screen.findByText('Sign in'))
    request.mockResolvedValueOnce({ handle: 'listener', port: 8000 })
      .mockResolvedValueOnce({ handle: 'finish', state: 'state', expires_at: new Date(Date.now() + 60000).toISOString(), authorization_url: 'https://tracker.example/authorize' })
      .mockResolvedValueOnce({ pending: true })
      .mockResolvedValueOnce({ code: 'example', state: 'state' })
      .mockResolvedValueOnce({ pending: true })
    fireEvent.click(screen.getByText('Continue in browser'))
    const link = await screen.findByRole('link', { name: 'Continue in browser' })
    expect(link.getAttribute('href')).toBe('https://tracker.example/authorize')
    expect(request.mock.calls[3][1]).toMatchObject({ handle: 'listener', state: 'state' })
    expect(request.mock.invocationCallOrder[3]).toBeLessThan(popup.mock.invocationCallOrder[0])
    fireEvent.focus(window)
    await waitFor(() => expect(request).toHaveBeenCalledWith('connection.signin.finish', expect.objectContaining({ handle: 'finish', code: 'example' }), expect.anything()))
    view.unmount()
    expect(request).toHaveBeenCalledWith('connection.signin.cancel', expect.objectContaining({ handle: 'finish' }), expect.objectContaining({ keepalive: true }))
    expect(request).toHaveBeenCalledWith('connection.signin.collect', expect.objectContaining({ handle: 'listener', cancel: true }), expect.objectContaining({ local: true }))
  } finally {
    popup.mockRestore()
  }
})

it('presents the approved issuer and permissions before accepting client credentials', async () => {
  const request = fixture(true)
  render(<AssistantConnections {...page(request)} />)
  fireEvent.click(await screen.findByText('Add connection'))
  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Books' } })
  fireEvent.change(screen.getByLabelText('Sign-in method'), { target: { value: 'registered' } })
  fireEvent.change(screen.getByLabelText('Server URL'), { target: { value: 'https://books.example/mcp' } })
  fireEvent.change(screen.getByLabelText('Client ID'), { target: { value: 'example' } })
  fireEvent.change(screen.getByLabelText('Send client secret'), { target: { value: 'client_secret_basic' } })
  fireEvent.change(screen.getByLabelText('Scopes'), { target: { value: 'catalog.read' } })
  expect(screen.queryByLabelText('Client secret')).toBeNull()
  request.mockResolvedValueOnce({ issuer: 'https://issuer.example', scopes: ['catalog.read'], digest: 'edition' })
  fireEvent.click(screen.getByText('Review destination'))
  await screen.findByText('https://issuer.example')
  expect(screen.getByText('catalog.read')).toBeTruthy()
  const preview = { endpoint: 'https://books.example/mcp', oauth_mode: 'registered', scopes: ['catalog.read'], client_id: 'example', auth_method: 'client_secret_basic', tab: 'tab' }
  expect(request.mock.calls[1][1]).toEqual(preview)
  expect(screen.getByText('Save')).toHaveProperty('disabled', true)
  fireEvent.change(screen.getByLabelText('Client secret'), { target: { value: 'synthetic' } })
  request.mockRejectedValueOnce(new ConnectionError('Review changes', -32002, 'review_changes'))
  fireEvent.click(screen.getByText('Save'))
  await screen.findByRole('alert')
  expect(request.mock.calls[2][1]).toMatchObject({ ...preview, digest: 'edition', client_secret: 'synthetic' })
  expect(screen.queryByLabelText('Client secret')).toBeNull()
  expect(screen.queryByText('Save')).toBeNull()
})

it.each(['dynamic', 'registered'])('saves the selected scopes for a public %s client', async (oauth_mode) => {
  const request = fixture(true)
  render(<AssistantConnections {...page(request)} />)
  fireEvent.click(await screen.findByText('Add connection'))
  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Books' } })
  fireEvent.change(screen.getByLabelText('Sign-in method'), { target: { value: oauth_mode } })
  const endpoint = 'https://books.example/mcp'
  fireEvent.change(screen.getByLabelText('Server URL'), { target: { value: endpoint } })
  if (oauth_mode === 'registered') fireEvent.change(screen.getByLabelText('Client ID'), { target: { value: 'public' } })
  const scopes = ['catalog.read', 'books.read']
  fireEvent.change(screen.getByLabelText('Scopes'), { target: { value: scopes.join(' ') } })
  request.mockResolvedValueOnce({ issuer: 'https://issuer.example', scopes, digest: 'edition' })
  fireEvent.click(screen.getByText('Review destination'))
  await screen.findByText('https://issuer.example')
  const preview = { endpoint, oauth_mode, scopes, tab: 'tab', ...(oauth_mode === 'registered' && { client_id: 'public', auth_method: 'none' }) }
  expect(request.mock.calls[1][1]).toEqual(preview)
  expect(screen.queryByLabelText('Client secret')).toBeNull()
  await act(async () => { fireEvent.click(screen.getByText('Save')) })
  expect(request.mock.calls[2][1]).toMatchObject({ ...preview, digest: 'edition' })
  expect(request.mock.calls[2][1]).not.toHaveProperty('client_secret')
})

it('reviews registered settings again after changes to the client, secret method or scopes', async () => {
  const destination = { endpoint: tracker.endpoint!, issuer: 'https://issuer.example', authorization_endpoint: '', token_endpoint: '', scopes: ['catalog.read'], callback: '', digest: 'edition' }
  const request = fixture(true, { ...tracker, auth_kind: 'oauth', oauth_mode: 'registered', client_id: 'books',
    auth_method: 'client_secret_post', has_client_secret: true, destination })
  render(<AssistantConnections {...page(request)} />)
  fireEvent.click((await screen.findAllByText('Edit'))[0])
  expect(screen.getByLabelText('Client ID')).toHaveProperty('value', 'books')
  expect(screen.getByLabelText('Send client secret')).toHaveProperty('value', 'client_secret_post')
  expect(screen.getByLabelText('Scopes')).toHaveProperty('value', 'catalog.read')
  for (const [label, value] of [['Client ID', 'books2'], ['Send client secret', 'client_secret_basic'], ['Scopes', 'books.read']]) {
    request.mockResolvedValueOnce(destination)
    fireEvent.click(screen.getByText('Review destination'))
    const secret = await screen.findByLabelText('Client secret')
    expect(screen.getByText('Review changes')).toHaveProperty('disabled', true)
    fireEvent.change(secret, { target: { value: 'synthetic' } })
    fireEvent.change(screen.getByLabelText(label), { target: { value } })
    expect(screen.queryByLabelText('Client secret')).toBeNull()
    expect(screen.getByText('Review destination')).toBeTruthy()
  }
})

it('resolves a settled item with a fresh prompt and no automatic tool call', async () => {
  const request = fixture()
  render(<AssistantConnections {...page(request, { connection_id: 'catalog', action: 'open', settled: true })} />)
  fireEvent.click(await screen.findByText('Try again'))
  expect(useStore.getState().assistantOpen).toBe(true)
  expect(request).toHaveBeenCalledTimes(1)
})

it('offers sign-in again and personal removal after the server expires a sign-in', async () => {
  const request = fixture(false, { ...tracker, epoch: 'first' })
  await act(async () => {
    render(<AssistantConnections {...page(request)} />)
  })
  expect(screen.getByText('Sign in again')).toBeTruthy()
  expect(screen.getAllByText('Sign out')).toHaveLength(2)
})

it('cancels an expired attempt and reads the personal row again', async () => {
  const request = fixture(false, { ...tracker, auth_kind: 'oauth' })
  await act(async () => {
    render(<AssistantConnections {...page(request)} />)
  })
  fireEvent.click(screen.getByText('Sign in'))
  request.mockResolvedValueOnce({ handle: 'expired', expires_at: '2000-01-01T00:00:00Z' })
  await act(async () => { fireEvent.click(screen.getByText('Continue in browser')) })
  expect(screen.getByText('Sign-in expired.')).toBeTruthy()
  expect(screen.getByText('Sign in again')).toBeTruthy()
  expect(request.mock.calls.map(([method]) => method)).toEqual(['connection.catalog', 'connection.signin.start', 'connection.signin.cancel', 'connection.catalog'])
})

it('withdraws the displayed personal request without sending its definition', async () => {
  const request = fixture()
  request.mockResolvedValueOnce({ admin: false, connections: [catalog], tab: 'here' })
    .mockResolvedValueOnce({ tools: [{ ...tool, request_id: 'edition' }] })
  await act(async () => {
    render(<AssistantConnections {...page(request, { connection_id: catalog.id, action: 'review', tool: tool.name, settled: false })} />)
  })
  await act(async () => { fireEvent.click(screen.getByText('Withdraw request')) })
  const [method, params] = request.mock.calls[2]
  expect(method).toBe('connection.review.withdraw')
  expect(params).toMatchObject({ request_id: 'edition', pin: tool.pin, epoch: 'lee' })
  expect(params).not.toHaveProperty('description')
})

it('confines image configuration errors to the local image picker', async () => {
  const request = fixture(true)
  request.mockResolvedValueOnce({ admin: true, connections: [tracker], tab: 'here', image_error: { message: 'Check image approval.', code: -32002 } })
  await act(async () => { render(<AssistantConnections {...page(request)} />) })
  expect(screen.getByText('Sign in')).toBeTruthy()
  fireEvent.click(screen.getByText('Add connection'))
  expect(screen.queryByText('Request failed. Check image approval.')).toBeNull()
  fireEvent.change(screen.getByLabelText('Sign-in method'), { target: { value: 'stdio' } })
  expect(screen.getByText('Request failed. Check image approval.')).toBeTruthy()
  fireEvent.change(screen.getByLabelText('Sign-in method'), { target: { value: 'bearer' } })
  expect(screen.queryByText('Request failed. Check image approval.')).toBeNull()
})

it.each([true, false])('reserves OAuth setup for admins and keeps personal sign-out available (admin %s)', async (admin) => {
  const request = fixture(admin, { ...tracker, auth_kind: 'oauth', configuration_required: true, epoch: 'old' })
  render(<AssistantConnections {...page(request)} />)
  const row = within((await screen.findByText('Tracker')).closest('#connection-tracker') as HTMLElement)
  expect(row.getByText(/OAuth/)).toBeTruthy()
  expect(row.queryByText('Sign in again')).toBeNull()
  expect(row.getByText('Sign out')).toBeTruthy()
  expect(Boolean(row.queryByText('Edit'))).toBe(admin)
  expect(Boolean(row.queryByText('Disable'))).toBe(admin)
  expect(within(document.getElementById('connection-catalog')!).getByText('Signed in')).toBeTruthy()
  if (admin) {
    fireEvent.click(row.getByText('Edit'))
    expect(row.getByLabelText('Sign-in method')).toHaveProperty('value', 'dynamic')
    expect(row.getByText('Review destination')).toBeTruthy()
  }
})

it('reads one local definition after refresh and serializes expanded local rows', async () => {
  const first = { ...catalog, transport: 'stdio' as const }
  const second = { ...first, id: 'other', label: 'Other' }
  const summary = Promise.withResolvers<object>()
  const detail = Promise.withResolvers<object>()
  const request = fixture()
  request.mockResolvedValueOnce({ connections: [first, second], tab: 'tab' })
    .mockResolvedValueOnce({}).mockReturnValueOnce(summary.promise).mockReturnValueOnce(detail.promise)
  render(<AssistantConnections {...page(request)} />)
  const refresh = (await screen.findAllByText('Refresh tools'))[0]
  await act(async () => { fireEvent.click(refresh) })
  expect(request.mock.calls.map(([method]) => method)).toEqual(['connection.catalog', 'connection.refresh', 'connection.catalog'])
  await act(async () => { summary.resolve({ connections: [{ ...first, list_revision: 4 }, second], tab: 'tab' }) })
  expect(request.mock.calls[3][1].id).toBe(first.id)
  await act(async () => { fireEvent.click(screen.getAllByText('Tools')[1]) })
  expect(request).toHaveBeenCalledTimes(4)
  await act(async () => { detail.resolve({ tools: [tool] }) })
  expect(screen.getAllByText(tool.description)).toHaveLength(2)
  expect(request.mock.calls.slice(3).map(([, params]) => params.id)).toEqual([first.id, second.id])
  request.mockResolvedValueOnce({}).mockResolvedValueOnce({ connections: [{ ...first, list_revision: 5 }, second], tab: 'tab' })
  await act(async () => { fireEvent.click(screen.getAllByText('Refresh tools')[0]) })
  expect(request.mock.calls.slice(5).filter(([method]) => method === 'connection.catalog').map(([, params]) => params.id)).toEqual([undefined, first.id])
  expect(screen.getAllByText(tool.description)).toHaveLength(2)
})

it.each([true, false])('shows exact schema numbers from the wire at the review decision (admin %s)', async (admin) => {
  const exact = { input_schema_text: '{"const":9007199254740993}', output_schema_text: '{"enum":[9007199254740995]}', annotations_text: '{"rank":1.234567890123456789}' }
  const fetched = vi.fn(async (_url: string, init: RequestInit) => Response.json(JSON.parse(String(init.body)).id
    ? { tools: [{ ...tool, ...exact, ...(admin && { request_id: 'share', shared: true }) }] }
    : { connections: [catalog], admin, tab: 'tab' }))
  vi.stubGlobal('fetch', fetched)
  onTestFinished(() => { vi.unstubAllGlobals() })
  render(<AssistantConnections client={fakeApi()} enabled participating request={connectionRequest} />)
  fireEvent.click(await screen.findByText(admin ? 'Review tools' : 'Tools'))
  if (!admin) fireEvent.click(await screen.findByText('Request review'))
  const choice = await screen.findByText(admin ? 'Save review' : 'Share definition')
  const text = choice.closest('article')?.querySelector('pre')?.textContent
  for (const field of Object.values(exact)) expect(text).toContain(field)
  expect(fetched).toHaveBeenCalledTimes(2)
})

it.each(['bearer', 'none'] as const)('keeps a submitted %s connection visible until the probe settles', async (auth_kind) => {
  const row = { ...tracker, auth_kind }
  const request = fixture(false, row)
  const probe = Promise.withResolvers<object>()
  render(<AssistantConnections {...page(request)} />)
  fireEvent.click(await screen.findByText(auth_kind === 'none' ? 'Connect' : 'Sign in'))
  if (auth_kind === 'bearer') fireEvent.change(screen.getByLabelText('Bearer token'), { target: { value: 'synthetic' } })
  request.mockReturnValueOnce(probe.promise).mockResolvedValueOnce({ connections: [{ ...row, epoch: 'fresh', signed_in: true }], tab: 'tab' })
  fireEvent.click(screen.getByText('Connect'))
  expect(screen.queryByText('Cancel')).toBeNull()
  fireEvent(window, new Event('pagehide'))
  expect(screen.getByText('Connecting…')).toBeTruthy()
  expect(request).toHaveBeenCalledTimes(2)
  await act(async () => { probe.resolve({}) })
  expect(within(document.getElementById('connection-tracker')!).getByText('Signed in')).toBeTruthy()
  expect(request).toHaveBeenCalledTimes(3)
})

it('asks for a fresh sign-out decision on a changed account', async () => {
  const request = fixture()
  render(<AssistantConnections {...page(request)} />)
  fireEvent.click(await screen.findByText('Sign out'))
  request.mockRejectedValueOnce(new ConnectionError('Account changed.', -32002, 'View details'))
    .mockResolvedValueOnce({ tab: 'tab', connections: [{ ...catalog, epoch: 'fresh' }] })
  await act(async () => { fireEvent.click(screen.getByText('Sign out')) })
  expect(screen.queryByText(/Sign out of Catalog/)).toBeNull()
  expect(request).toHaveBeenCalledTimes(3)
  expect(screen.getByText('Account changed.')).toBeTruthy()
  fireEvent.click(screen.getByText('Sign out'))
  await act(async () => { fireEvent.click(screen.getByText('Sign out')) })
  expect(request.mock.calls.filter(([method]) => method === 'connection.signout').map(([, p]) => p.epoch)).toEqual(['lee', 'fresh'])
})

it('offers sign-in again when a review needs a new login and sends the decision once', async () => {
  const request = fixture()
  render(<AssistantConnections {...page(request)} />)
  fireEvent.click(await screen.findByText('Tools'))
  fireEvent.click(await screen.findByText('Request review'))
  request.mockRejectedValueOnce(new ConnectionError('Sign in again.', -32002, 'sign_in'))
    .mockResolvedValueOnce({ connections: [{ ...catalog, signed_in: false }], tab: 'tab' })
  await act(async () => { fireEvent.click(screen.getByText('Share definition')) })
  expect(screen.getByText('Sign in again')).toBeTruthy()
  expect(screen.queryByText('Request review')).toBeNull()
  expect(request.mock.calls.map(([method]) => method)).toEqual(['connection.catalog', 'connection.catalog', 'connection.review.request', 'connection.catalog'])
})

it('keeps a saved shared review resolved after the catalog retires its request', async () => {
  const row = { ...catalog, signed_in: false, epoch: undefined, requests: 1 }
  const refresh = Promise.withResolvers<object>()
  const request = fixture(true)
  request.mockResolvedValueOnce({ connections: [row], admin: true, tab: 'tab', target: {
    connection_id: row.id, action: 'review', request_id: 'share', settled: false,
  } }).mockResolvedValueOnce({ tools: [{ ...tool, shared: true, request_id: 'share' }] })
    .mockResolvedValueOnce({}).mockReturnValueOnce(refresh.promise)
  render(<AssistantConnections {...page(request)} entry="share" />)
  const save = await screen.findByText('Save review')
  await act(async () => { fireEvent.click(save) })
  expect(request).toHaveBeenLastCalledWith('connection.catalog', expect.objectContaining({ entry: 'share' }), expect.anything())
  expect(screen.getByText('Review tools')).toHaveProperty('disabled', true)
  await act(async () => { refresh.resolve({ admin: true, tab: 'tab', connections: [{ ...row, requests: 0 }] }) })
  expect(screen.queryByText('Review tools')).toBeNull()
  expect(screen.queryByText('Save review')).toBeNull()
  expect(screen.queryByText('This connection is unavailable.')).toBeNull()
  expect(screen.getByText('Try again')).toBeDefined()
  expect(request.mock.calls.map(([method]) => method)).toEqual(['connection.catalog', 'connection.catalog', 'connection.review', 'connection.catalog'])
})

it('waits for a local detail read before refreshing a collapsed row', async () => {
  const row = { ...catalog, transport: 'stdio' as const }
  const detail = Promise.withResolvers<object>()
  const request = fixture()
  request.mockResolvedValueOnce({ connections: [row], tab: 'tab' }).mockReturnValueOnce(detail.promise)
    .mockResolvedValueOnce({}).mockResolvedValueOnce({ connections: [{ ...row, list_revision: 4 }], tab: 'tab' })
  render(<AssistantConnections {...page(request)} />)
  const tools = await screen.findByText('Tools')
  await act(async () => { fireEvent.click(tools) })
  fireEvent.click(tools)
  await act(async () => { fireEvent.click(screen.getByText('Refresh tools')) })
  expect(request).toHaveBeenCalledTimes(2)
  await act(async () => { detail.resolve({ tools: [tool] }) })
  expect(request.mock.calls.map(([method]) => method)).toEqual(['connection.catalog', 'connection.catalog', 'connection.refresh', 'connection.catalog', 'connection.catalog'])
  expect(screen.getByText(tool.description)).toBeDefined()
})

it('shows the recovery action first and discloses the code and diagnostic together', async () => {
  const request = fixture()
  const message = 'Request failed. Could not read the connection. Try again.'
  request.mockRejectedValueOnce(new ConnectionError(message, -32002, 'refresh', 'list: invalid MCP tool list'))
  render(<AssistantConnections {...page(request)} />)
  const alert = await screen.findByRole('alert')
  expect(within(alert).getByText(message)).toBeTruthy()
  const summary = within(alert).getByText('View details')
  const details = summary.closest('details')!
  expect(details.open).toBe(false)
  expect(within(details).getByText('-32002')).toBeTruthy()
  expect(within(details).getByText('list: invalid MCP tool list')).toBeTruthy()
  fireEvent.click(summary)
  expect(details.open).toBe(true)
})

it('keeps the confirmed configuration on screen until saving finishes', async () => {
  const request = fixture(true)
  render(<AssistantConnections {...page(request)} />)
  await screen.findByText('Add connection')
  const row = within(document.getElementById('connection-tracker')!)
  fireEvent.click(row.getByText('Edit'))
  fireEvent.click(row.getByText('Review changes'))
  const update = Promise.withResolvers<object>()
  request.mockReturnValueOnce(update.promise)
  fireEvent.click(await row.findByText('Save'))
  expect(row.getByText('Cancel')).toHaveProperty('disabled', true)
  expect(row.getByText('Edit')).toHaveProperty('disabled', true)
  expect(row.getByText('Disable')).toHaveProperty('disabled', true)
  await act(async () => update.resolve({}))
  expect(row.queryByText('Cancel')).toBeNull()
})

it('keeps the disable confirmation visible until the server answers', async () => {
  const request = fixture(true)
  render(<AssistantConnections {...page(request)} />)
  await screen.findByText('Add connection')
  const row = within(document.getElementById('connection-tracker')!)
  fireEvent.click(row.getByText('Disable'))
  const update = Promise.withResolvers<object>()
  request.mockReturnValueOnce(update.promise)
  fireEvent.click(row.getByText('Disable connection'))
  expect(row.getByText('Cancel')).toHaveProperty('disabled', true)
  fireEvent.click(row.getByText('Cancel'))
  expect(row.getByText('Disable connection')).toBeTruthy()
  await act(async () => update.resolve({}))
  expect(row.queryByText('Disable connection')).toBeNull()
})
