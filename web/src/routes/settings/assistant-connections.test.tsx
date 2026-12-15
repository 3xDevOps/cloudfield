import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { type Connection, type ConnectionRequest, ConnectionError } from '@/lib/connection'
import { useStore } from '@/store'
import { fakeApi } from '@/test/fixtures'
import { AssistantConnections, type ConnectionTarget } from './assistant-connections'

const tracker: Connection = {
  id: 'tracker', label: 'Tracker', endpoint: 'https://tracker.example/mcp', transport: 'http', generation: 2,
  auth_kind: 'bearer', signed_in: false, disabled: false, reviewed: 0, awaiting_review: 0, requests: 0, list_revision: 0,
}
const catalog: Connection = {
  ...tracker, id: 'catalog', label: 'Catalog', endpoint: 'https://catalog.example/mcp',
  auth_kind: 'none', signed_in: true, epoch: 'lee', awaiting_review: 1, list_revision: 3,
}
const tool = { name: 'find_book', description: '<a href="https://catalog.example">Find</a>', input_schema: { type: 'object' },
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
  return { client: fakeApi({}), request: request as unknown as ConnectionRequest, enabled: true, participating: true, target }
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
  expect(screen.queryByLabelText('Client secret')).toBeNull()
  request.mockResolvedValueOnce({ issuer: 'https://issuer.example', scopes: ['catalog.read'], digest: 'edition' })
  fireEvent.click(screen.getByText('Review destination'))
  await screen.findByText('https://issuer.example')
  expect(screen.getByText('catalog.read')).toBeTruthy()
  expect(request.mock.calls[1][1]).toEqual({ endpoint: 'https://books.example/mcp', oauth_mode: 'registered', tab: 'tab' })
  fireEvent.change(screen.getByLabelText('Client ID'), { target: { value: 'example' } })
  fireEvent.change(screen.getByLabelText('Client secret'), { target: { value: 'synthetic' } })
  request.mockRejectedValueOnce(new ConnectionError('Review changes', -32002, 'review_changes'))
  fireEvent.click(screen.getByText('Save'))
  await screen.findByRole('alert')
  expect(request.mock.calls[2][1]).toMatchObject({ digest: 'edition', client_secret: 'synthetic', client_id: 'example' })
  expect(screen.queryByLabelText('Client secret')).toBeNull()
  expect(screen.queryByText('Save')).toBeNull()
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
  request.mockResolvedValueOnce({ admin: true, connections: [tracker], tab: 'here', image_error: 'Check image approval.' })
  await act(async () => { render(<AssistantConnections {...page(request)} />) })
  expect(screen.getByText('Sign in')).toBeTruthy()
  fireEvent.click(screen.getByText('Add connection'))
  expect(screen.queryByText('Check image approval.')).toBeNull()
  fireEvent.change(screen.getByLabelText('Sign-in method'), { target: { value: 'stdio' } })
  expect(screen.getByText('Check image approval.')).toBeTruthy()
  fireEvent.change(screen.getByLabelText('Sign-in method'), { target: { value: 'bearer' } })
  expect(screen.queryByText('Check image approval.')).toBeNull()
})
