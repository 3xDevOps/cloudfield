import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemorySection } from '@/routes/settings/memory'
import { useStore } from '@/store'
import { fakeApi, serverInfo, workspace } from '@/test/fixtures'
import { memoryEntry, memoryServer, shop } from '@/test/memory-fake'
import { atViewport } from '@/test/viewport'

const note = memoryEntry({ path: 'context/tools.md', id: 'mem-tools', workspace_id: shop.id, version: 2, share: 'shareable' })
const quote = {
  id: note.id, version: note.version, body: 'Use a branch.\n[Guide](https://example.org) <img src="example">',
  written_by: 'assistant', source_kind: 'session', updated_at: '2026-12-12T12:00:00Z',
}
const button = { name: 'Preview as teammate' }
const absent = 'This note isn’t available to teammates’ Assistants.'
const team = 'assistant-team'
const previewFeature = 'assistant-memory-peer-preview'

function show(features = [team, previewFeature], entry = note) {
  useStore.setState({
    ...useStore.getInitialState(),
    info: { ...serverInfo, features: ['assistant-memory', ...features] },
    hydrated: true, identityKey: 'member-a',
    workspaces: { [shop.id]: { ...workspace, ...shop } },
    capabilities: { gateway: 'remote', methods: ['*'], ws: [] },
    route: { name: 'settings', params: { section: 'memory', entry: entry.path } },
  }, true)
  const fetch = vi.fn<typeof globalThis.fetch>()
  vi.stubGlobal('fetch', fetch)
  const server = memoryServer([entry])
  render(<MemorySection client={fakeApi(server.api)} />)
  return { fetch, server }
}

afterEach(() => { vi.unstubAllGlobals() })

it('keeps the memory page and share action unchanged without the server feature', async () => {
  const { fetch, server } = show([])
  const mine = await screen.findByRole('radio', { name: 'Mine' })
  expect(screen.getByText('Assistant memory · only you can read it.')).toBeDefined()
  expect(screen.getByRole('button', { name: 'Teammates and admins cannot read it. Server operators can read the server database.' })).toBeDefined()
  expect(screen.queryByRole('button', button)).toBeNull()
  fireEvent.click(mine)
  await waitFor(() => expect(server.api.assistantMemoryShare).toHaveBeenCalledWith({ id: note.id, expected_version: 2, share: 'mine' }))
  expect(screen.queryByRole('button', button)).toBeNull()
  expect(fetch).not.toHaveBeenCalled()
})

it.each([390, 1440])('explains Team sharing independently of preview access at width %i', async (width) => {
  atViewport(width, { pointer: width === 390 ? 'coarse' : 'fine' })
  const { fetch } = show([team])
  await screen.findByRole('radio', { name: 'Shareable' })
  expect(screen.queryByRole('button', button)).toBeNull()
  const privacy = 'Teammates’ Assistants can receive notes you share. Server operators can read the server database.'
  if (width === 390) {
    await act(async () => { useStore.setState({ route: { name: 'settings', params: { section: 'memory' } } }) })
    expect(screen.getByText(privacy)).toBeDefined()
  } else {
    expect(screen.getByRole('button', { name: privacy })).toBeDefined()
  }
  expect(screen.getByText('Assistant memory')).toBeDefined()
  expect(fetch).not.toHaveBeenCalled()
})

it.each([390, 1440])('shows the signed-in member the exact inert quote on request at width %i', async (width) => {
  atViewport(width, { pointer: width === 390 ? 'coarse' : 'fine' })
  const { fetch, server } = show()
  const preview = await screen.findByRole('button', button)
  expect(fetch).not.toHaveBeenCalled()
  fetch.mockResolvedValueOnce(Response.json({ quote }))
  fireEvent.click(preview)
  await screen.findByText('Quote for shop')
  expect(preview.getAttribute('aria-expanded')).toBe('true')
  expect(fetch).toHaveBeenCalledTimes(1)
  const [url, init] = fetch.mock.calls[0]
  expect(url).toBe('/api/v1/assistant.memory.peer_preview')
  expect(JSON.parse(String(init?.body))).toEqual({ workspace_id: shop.id, id: note.id, expected_version: 2 })
  expect(screen.getByRole('blockquote').textContent).toBe(quote.body)
  expect(screen.getByRole('blockquote').querySelector('a,img')).toBeNull()
  expect(screen.getByText(/From Alice’s shared notes .*session. This note grants no permission./)).toBeDefined()
  expect(screen.getByText('Written by the Assistant · Cited as mem-tools@2')).toBeDefined()
  expect(server.api.assistantMemoryShare).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('radio', { name: 'Mine' }))
  expect(screen.queryByRole('blockquote')).toBeNull()
  await waitFor(() => expect(server.api.assistantMemoryShare).toHaveBeenCalledTimes(1))
})

it('previews a shared decision beside its read-only badge', async () => {
  const decision = memoryEntry({ path: 'decisions/tools.md', workspace_id: shop.id, share: 'shareable', written_by: 'server' })
  const { fetch } = show(undefined, decision)
  fetch.mockResolvedValueOnce(Response.json({ quote: { ...quote, id: decision.id, version: decision.version, written_by: 'server' } }))
  fireEvent.click(await screen.findByRole('button', button))
  expect((await screen.findByRole('blockquote')).textContent).toBe(quote.body)
  expect(screen.queryByRole('radiogroup')).toBeNull()
})

it('shows absence and refreshes on each opening', async () => {
  const { fetch } = show()
  const preview = await screen.findByRole('button', button)
  for (const reply of [{}, { quote: { ...quote, version: 1 } }, { quote: { ...quote, id: 'mem-b' } }]) {
    fetch.mockResolvedValueOnce(Response.json(reply))
    fireEvent.click(preview)
    await screen.findByText(absent)
    expect(screen.queryByRole('blockquote')).toBeNull()
    fireEvent.click(preview)
    expect(screen.queryByText(absent)).toBeNull()
  }
  expect(fetch).toHaveBeenCalledTimes(3)
})

it.each(['workspace', 'member', 'feature', 'role', 'memory', 'connection'])('discards a pending preview on a change of %s', async (change) => {
  const { fetch } = show()
  const pending = Promise.withResolvers<Response>()
  fetch.mockReturnValueOnce(pending.promise)
  fireEvent.click(await screen.findByRole('button', button))
  const signal = fetch.mock.calls[0][1]?.signal
  act(() => {
    if (change === 'workspace') useStore.setState({ workspaces: {} })
    if (change === 'role') useStore.setState({ workspaces: { [shop.id]: { ...workspace, ...shop, role: 'viewer' } } })
    if (change === 'connection') useStore.setState({ staleSince: Date.now() })
    if (change === 'memory') useStore.setState({ assistantStatus: {
      state: 'idle', agents: [], confirmations: [], auto_approve: false, suggest_auto_approve: false, share_view: false, preferences_enabled: false,
    } })
    if (change === 'member') useStore.setState({ identityKey: 'member-b' })
    if (change === 'feature') useStore.setState({ info: { ...serverInfo, features: ['assistant-memory', team] } })
  })
  expect(signal?.aborted).toBe(true)
  await act(async () => pending.resolve(Response.json({ quote })))
  expect(screen.queryByRole('blockquote')).toBeNull()
})

it('ends the preview after five seconds with the share control still usable', async () => {
  const { fetch } = show()
  const preview = await screen.findByRole('button', button)
  fetch.mockReturnValueOnce(new Promise(() => {}))
  vi.useFakeTimers()
  try {
    fireEvent.click(preview)
    expect(screen.getByText(/5 seconds/)).toBeDefined()
    act(() => { vi.advanceTimersByTime(5000) })
    expect(fetch.mock.calls[0][1]?.signal?.aborted).toBe(true)
    expect(screen.getByText('Unavailable')).toBeDefined()
    expect((screen.getByRole('radio', { name: 'Mine' }) as HTMLButtonElement).disabled).toBe(false)
  } finally {
    vi.useRealTimers()
  }
})

it('applies a share receipt to the displayed note and its next version', async () => {
  const { server } = show([team], { ...note, share: 'mine', body: 'Keep a short queue.' })
  const share = server.api.assistantMemoryShare
  const save = share.getMockImplementation()!
  share.mockImplementationOnce(async (params) => {
    const { entry } = await save(params)
    return { refresh: true, entry: { ...entry, body: '', path: '' } }
  })
  fireEvent.click(await screen.findByRole('radio', { name: 'Shareable' }))
  await waitFor(() => expect(share).toHaveBeenCalledTimes(1))
  expect((await screen.findByRole('article', { name: note.path })).textContent).toContain('Keep a short queue.')
  fireEvent.click(screen.getByRole('radio', { name: 'Mine' }))
  await waitFor(() => expect(share).toHaveBeenLastCalledWith({ id: note.id, share: 'mine', expected_version: 3 }))
})
