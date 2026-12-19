import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { PeerSuggestion } from '@/components/assistant/peer-suggestion'
import { call } from '@/lib/api'
import { useStore } from '@/store'
import { assistantOn, otherWorkspace, serverInfo, workspace } from '@/test/fixtures'

vi.mock('@/lib/api', async (importOriginal) => ({
  ...await importOriginal<typeof import('@/lib/api')>(),
  call: vi.fn(),
}))

const item = {
  workspace_id: workspace.id, topic: 'release',
  quote: {
    id: 'mem-a', version: 3, source_kind: 'message', written_by: 'person', updated_at: '2026-12-14T09:41:00Z',
    body: '## Release\n[guide](https://example.com) <img src="example.png">',
  },
}
const info = { ...serverInfo, features: ['assistant-memory', 'assistant-team', 'assistant-memory-peer-suggestion'] }
const view = <PeerSuggestion workspaceID={workspace.id} workspaceName={workspace.name} />
const review = () => fireEvent.click(screen.getByRole('button', { name: 'Review share suggestions' }))

beforeEach(() => {
  vi.mocked(call).mockReset()
  useStore.setState({
    ...useStore.getInitialState(),
    info, assistantStatus: assistantOn, identityKey: 'member-a', hydrated: true, connection: 'live',
    workspaces: { [workspace.id]: { ...workspace, role: 'collaborator' }, [otherWorkspace.id]: { ...otherWorkspace, role: 'admin' } },
    capabilities: { gateway: 'local', methods: ['*'], ws: [] },
  }, true)
})

afterEach(() => vi.useRealTimers())

it('matches the brief without suggestions until the signed-in workspace is eligible', () => {
  const baseline = <p>Brief</p>
  const { container, rerender } = render(baseline)
  const before = container.innerHTML
  const initial = useStore.getState()
  for (const state of [
    ...info.features.map((feature) => ({ info: { ...info, features: info.features.filter((f) => f !== feature) } })),
    { assistantStatus: null },
    { info: serverInfo }, { identityKey: null }, { hydrated: false }, { staleSince: 1 },
    { connection: 'reconnecting' as const }, { unreachable: 'device-revoked' as const },
    { workspaces: {} }, { workspaces: { [workspace.id]: { ...workspace, role: 'viewer' as const } } },
    { capabilities: null }, { assistantStatus: { ...assistantOn, temporary: true } },
    { assistantStatus: { ...assistantOn, preferences_enabled: false } },
    { assistantStatus: { ...assistantOn, use_assistant: false } },
  ]) {
    act(() => useStore.setState({ ...initial, ...state }, true))
    rerender(<>{baseline}{view}</>)
    expect(container.innerHTML).toBe(before)
  }
  expect(call).not.toHaveBeenCalled()
})

it.each([['Share it', 'share'], ['Not this one', 'dismiss']])('sends only the displayed version for %s', async (label, action) => {
  vi.mocked(call).mockResolvedValueOnce({ suggestions: [item] }).mockResolvedValueOnce({})
  const { container } = render(view)
  expect(call).not.toHaveBeenCalled()
  review()
  const button = await screen.findByRole('button', { name: label })
  expect(call).toHaveBeenCalledExactlyOnceWith('assistant.memory.peer_suggestions', { workspace_id: workspace.id }, expect.any(AbortSignal))
  expect(container.textContent).toContain('A teammate’s Assistant asked about release. Share this note with teammates’ Assistants in main-repo for future requests?')
  expect(container.querySelector('blockquote')?.textContent).toBe(item.quote.body)
  expect(container.querySelector('img, a, h2')).toBeNull()
  expect(container.textContent).toContain('message · person · mem-a@3')
  fireEvent.click(button)
  await waitFor(() => expect(container.querySelector('blockquote')).toBeNull())
  expect(call).toHaveBeenCalledTimes(2)
  expect(call).toHaveBeenLastCalledWith('assistant.memory.peer_resolve_suggestion', {
    workspace_id: workspace.id, id: 'mem-a', expected_version: 3, action,
  }, expect.any(AbortSignal))
})

it('renders only suggestions for this workspace', async () => {
  vi.mocked(call).mockResolvedValueOnce({ suggestions: [{ ...item, workspace_id: otherWorkspace.id }] })
  const { container } = render(view)
  review()
  expect((await screen.findByRole('alert')).textContent).toBe('Unavailable')
  expect(container.querySelector('blockquote')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Share it' })).toBeNull()
})

it('discards loaded and in-flight notes on scope changes', async () => {
  const pending = Promise.withResolvers<unknown>()
  vi.mocked(call).mockResolvedValueOnce({ suggestions: [item] }).mockReturnValueOnce(pending.promise)
  const { container, rerender } = render(view)
  review()
  await screen.findByRole('button', { name: 'Share it' })
  act(() => useStore.setState({ identityKey: 'member-b' }))
  expect(container.querySelector('blockquote')).toBeNull()
  review()
  rerender(<PeerSuggestion workspaceID={otherWorkspace.id} workspaceName={otherWorkspace.name} />)
  expect(vi.mocked(call).mock.calls[1][2]?.aborted).toBe(true)
  await act(async () => pending.resolve({ suggestions: [item] }))
  expect(container.querySelector('blockquote')).toBeNull()
  expect(call).toHaveBeenCalledTimes(2)
})

it('discards a read that arrives after five seconds', async () => {
  vi.useFakeTimers()
  const pending = Promise.withResolvers<unknown>()
  vi.mocked(call).mockReturnValueOnce(pending.promise)
  const { container } = render(view)
  review()
  expect(screen.getByRole('status').textContent).toContain('5 seconds')
  act(() => { vi.advanceTimersByTime(5000) })
  await act(async () => pending.resolve({ suggestions: [item] }))
  expect(screen.getByRole('alert').textContent).toBe('Unavailable')
  expect(container.querySelector('blockquote')).toBeNull()
  expect(call).toHaveBeenCalledTimes(1)
})

it('closes a choice after five seconds without repeating it', async () => {
  vi.mocked(call).mockResolvedValueOnce({ suggestions: [item] }).mockReturnValueOnce(new Promise(() => {}))
  render(view)
  review()
  const share = await screen.findByRole('button', { name: 'Share it' })
  vi.useFakeTimers()
  fireEvent.click(share)
  expect(screen.getByRole('status').textContent).toContain('5 seconds')
  fireEvent.click(screen.getByRole('button', { name: 'Not this one' }))
  act(() => { vi.advanceTimersByTime(5000) })
  expect(vi.mocked(call).mock.calls[1][2]?.aborted).toBe(true)
  expect(screen.getByRole('alert').textContent).toBe('Unavailable')
  expect(screen.queryByRole('button', { name: 'Share it' })).toBeNull()
  expect(call).toHaveBeenCalledTimes(2)
})
