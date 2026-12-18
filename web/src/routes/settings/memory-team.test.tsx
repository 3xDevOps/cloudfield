import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { SettingsRoute } from '@/routes/settings'
import { useStore } from '@/store'
import { assistantOn, fakeApi, serverInfo, workspace } from '@/test/fixtures'
import { memoryEntry, memoryServer, shop } from '@/test/memory-fake'
import { atViewport } from '@/test/viewport'

const features = ['assistant-memory', 'assistant-team', 'assistant-memory-peer-suggestion', 'assistant-memory-peer-preview']
const review = { name: 'Review share suggestions' }
const decision = memoryEntry({
  path: 'decisions/release.md', workspace_id: shop.id, share: 'shareable', version: 4,
  written_by: 'server', source: 'question:q-release', trust: 'server', body: 'Release on Friday.',
})
const quote = {
  id: decision.id, version: decision.version, body: decision.body, written_by: decision.written_by,
  updated_at: decision.updated_at, source_kind: 'question',
}
const suggestion = { workspace_id: shop.id, topic: 'release', quote: { ...quote, version: 3 } }
const request = vi.fn<typeof globalThis.fetch>()

beforeEach(() => {
  vi.stubGlobal('fetch', request.mockReset())
  useStore.setState({
    ...useStore.getInitialState(),
    info: { ...serverInfo, features }, identityKey: 'member-a', hydrated: true, connection: 'live',
    assistantStatus: assistantOn, activeWorkspace: shop.id,
    workspaces: {
      [workspace.id]: { ...workspace, role: 'admin' },
      [shop.id]: { ...workspace, ...shop, role: 'collaborator' },
    },
    capabilities: { gateway: 'remote', methods: ['*'], ws: [] },
  }, true)
})

afterEach(() => vi.unstubAllGlobals())

function openMemory(entry?: string) {
  const params: Record<string, string> = { section: 'memory', ...(entry ? { entry } : {}) }
  useStore.setState({ route: { name: 'settings', params } })
  const server = memoryServer([entry ? decision : { ...decision, share: 'mine', version: 3 }])
  render(<SettingsRoute params={params} client={fakeApi(server.api)} />)
  return server
}

it.each([390, 1440])('reviews a suggestion in the selected workspace at width %i', async (width) => {
  atViewport(width)
  request.mockImplementation(async () => Response.json({ suggestions: [suggestion] }))
  const server = openMemory()
  const button = await screen.findByRole('button', review)
  expect(screen.queryByRole('blockquote')).toBeNull()
  fireEvent.click(button)
  const share = await screen.findByRole('button', { name: 'Share it' })
  expect(screen.getByRole('blockquote').textContent).toBe(decision.body)
  expect(screen.getByText(shop.name)).toBeDefined()
  expect(request).toHaveBeenCalledTimes(2)
  for (const [url, init] of request.mock.calls) {
    expect(url).toBe('/api/v1/assistant.memory.peer_suggestions')
    expect(JSON.parse(String(init?.body))).toEqual({ workspace_id: shop.id })
  }
  request.mockImplementationOnce(async () => {
    Object.assign(server.entries()[0], decision)
    return Response.json({})
  })
  fireEvent.click(share)
  await screen.findByText('Shared')
  expect(request).toHaveBeenLastCalledWith('/api/v1/assistant.memory.peer_resolve_suggestion', expect.objectContaining({
    body: JSON.stringify({ workspace_id: shop.id, id: decision.id, expected_version: 3, action: 'share' }),
  }))
  if (width === 1440) expect(await screen.findByText('Shareable')).toBeDefined()
})

it('offers review only for a current suggestion in the selected workspace', async () => {
  const pending = Promise.withResolvers<Response>()
  request.mockReturnValueOnce(pending.promise).mockResolvedValueOnce(Response.json({ suggestions: [] }))
  openMemory()
  await waitFor(() => expect(request).toHaveBeenCalledTimes(1))
  act(() => useStore.setState({ activeWorkspace: workspace.id }))
  expect(request.mock.calls[0][1]?.signal?.aborted).toBe(true)
  await act(async () => pending.resolve(Response.json({ suggestions: [suggestion] })))
  expect(request).toHaveBeenCalledTimes(2)
  expect(screen.queryByRole('button', review)).toBeNull()
  expect(screen.queryByRole('blockquote')).toBeNull()
})

it('keeps Memory personal with Team off and requires both suggestion methods and workspace access', async () => {
  const initial = useStore.getState()
  useStore.setState({ info: { ...serverInfo, features: ['assistant-memory'] } })
  openMemory()
  await screen.findByText('release')
  expect(screen.getByText('Assistant memory · only you can read it.')).toBeDefined()
  expect(screen.queryByRole('button', review)).toBeNull()
  const methods = ['assistant.status', 'assistant.settings', 'run.launch']
  for (const state of [
    { info: { ...serverInfo, features: features.filter((f) => f !== 'assistant-team') } },
    { info: { ...serverInfo, features: features.filter((f) => f !== 'assistant-memory-peer-suggestion') } },
    { assistantStatus: { ...assistantOn, use_assistant: false } },
    { activeWorkspace: '' }, { staleSince: 1 },
    { workspaces: { [shop.id]: { ...workspace, ...shop, role: 'viewer' as const } } },
    ...['assistant.memory.peer_suggestions', 'assistant.memory.peer_resolve_suggestion'].map((method) => ({
      capabilities: { gateway: 'remote' as const, methods: [...methods, method], ws: [] },
    })),
  ]) {
    act(() => useStore.setState({ ...initial, ...state, route: useStore.getState().route }, true))
    expect(screen.queryByRole('button', review)).toBeNull()
  }
  expect(request).not.toHaveBeenCalled()
})

it.each([390, 1440])('returns a shared decision to Mine and preserves its server text at width %i', async (width) => {
  atViewport(width)
  useStore.setState({ activeWorkspace: workspace.id })
  const server = openMemory(decision.path)
  const doc = within(await screen.findByRole('article', { name: decision.path }))
  const mine = await doc.findByRole('button', { name: 'Mine' })
  expect(request).not.toHaveBeenCalled()
  expect(doc.queryByRole('button', { name: 'Edit' })).toBeNull()
  expect(doc.queryByRole('radiogroup')).toBeNull()
  fireEvent.click(mine)
  await waitFor(() => expect(doc.queryByRole('button', { name: 'Mine' })).toBeNull())
  expect(doc.getByText('Mine')).toBeDefined()
  expect(server.api.assistantMemoryShare).toHaveBeenCalledExactlyOnceWith({ id: decision.id, expected_version: decision.version, share: 'mine' })
  expect(server.api.assistantMemoryEdit).not.toHaveBeenCalled()
  expect(doc.getByText(decision.body)).toBeDefined()
})

it('uses the owner’s share access to withdraw a decision without fetching a quote', async () => {
  useStore.setState({ info: { ...serverInfo, features: ['assistant-memory'] } })
  const server = openMemory(decision.path)
  await screen.findByRole('article', { name: decision.path })
  expect(screen.queryByRole('button', { name: 'Mine' })).toBeNull()
  expect(request).not.toHaveBeenCalled()
  const capabilities = useStore.getState().capabilities
  act(() => useStore.setState({
    info: { ...serverInfo, features },
    capabilities: { gateway: 'remote', methods: ['assistant.status', 'run.launch', 'assistant.memory.peer_preview'], ws: [] },
  }))
  expect(screen.queryByRole('button', { name: 'Mine' })).toBeNull()
  expect(request).not.toHaveBeenCalled()
  await act(async () => useStore.setState({ capabilities }))
  expect(await screen.findByRole('button', { name: 'Mine' })).toBeDefined()
  expect(request).not.toHaveBeenCalled()
  expect(server.api.assistantMemoryShare).not.toHaveBeenCalled()
})

it('returns a decision to Mine with share access alone', async () => {
  useStore.setState({
    info: { ...serverInfo, features: ['assistant-memory', 'assistant-team'] },
    capabilities: { gateway: 'remote', methods: ['assistant.status', 'run.launch', 'assistant.memory.share'], ws: [] },
  })
  const server = openMemory(decision.path)
  const doc = within(await screen.findByRole('article', { name: decision.path }))
  fireEvent.click(doc.getByRole('button', { name: 'Mine' }))
  await waitFor(() => expect(server.api.assistantMemoryShare).toHaveBeenCalledExactlyOnceWith({
    id: decision.id, expected_version: decision.version, share: 'mine',
  }))
  expect(request).not.toHaveBeenCalled()
  expect(server.api.assistantMemoryEdit).not.toHaveBeenCalled()
})
