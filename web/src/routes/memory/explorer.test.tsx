import { act, fireEvent, render, screen, within } from '@testing-library/react'
import type { MemorySearchParams } from '@/lib/types'
import { MemoryRoute } from '@/routes/memory'
import { connections } from '@/routes/memory/connections'
import { useStore } from '@/store'
import { fakeApi, memoryItem } from '@/test/fixtures'
import { agentNote, outcome, replaced, seedMemory, workspacePin } from '@/test/memory'

it('finds a note beyond the first 100 and follows its session outside the search', async () => {
  seedMemory()
  useStore.setState({ route: { name: 'memory', params: { tab: 'map' } } })
  const recent = [outcome, ...Array.from({ length: 99 }, (_, i) => memoryItem({ id: `note-${i}`, body: 'Unrelated', title: 'Unrelated' }))]
  const client = fakeApi({ memorySearch: vi.fn(async (params: MemorySearchParams) => {
    if (params.cursor === 'older') return { items: [agentNote], next_cursor: '' }
    return { items: recent, next_cursor: 'older' }
  }) })
  render(<MemoryRoute params={{}} client={client} />)
  fireEvent.change(await screen.findByRole('searchbox', { name: 'Search map' }), { target: { value: 'lease.go' } })
  fireEvent.click(screen.getByRole('button', { name: /Reattach races the lease sweeper/ }))
  expect(within(screen.getByRole('region', { name: 'Selected note' })).getByText(agentNote.title)).toBeDefined()
  expect(screen.getByRole('button', { name: /Fixed the reattach race, Same session/ })).toBeDefined()
})

it('connects visible replacements, PRs and exact paths, never just a matching filename or PR number', () => {
  const shared = memoryItem({ id: 'shared', files: ['internal/scheduler/lease.go'] })
  const pr = memoryItem({ id: 'pull', pr_url: agentNote.pr_url })
  const other = memoryItem({ id: 'other', files: ['other/lease.go'], pr_number: 312, pr_url: 'https://github.com/acme/other/pull/312' })
  expect(connections(agentNote, [agentNote, other, shared, pr])).toEqual([
    { item: shared, reason: 'internal/scheduler/lease.go' }, { item: pr, reason: 'Same PR' },
  ])
  expect(connections(replaced, [other, workspacePin])).toEqual([{ item: workspacePin, reason: 'Later version' }])
  expect(connections(replaced, [other])).toEqual([])
})

it('keeps the oldest note on a busy date reachable on the timeline', async () => {
  seedMemory()
  useStore.setState({ route: { name: 'memory', params: { tab: 'timeline' } } })
  const items = Array.from({ length: 49 }, (_, i) => memoryItem({ id: `note-${i}`, title: `Event ${i}`, created_at: agentNote.created_at }))
  render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items })) })} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Older' }))
  expect(screen.getByRole('button', { name: 'Event 48' })).toBeDefined()
})

it('drops an open map when access to a second repository is revoked', async () => {
  seedMemory()
  useStore.setState({ route: { name: 'memory', params: { tab: 'map' } } })
  let items = [agentNote]
  const client = fakeApi({ memorySearch: vi.fn(async () => ({ items })) })
  render(<MemoryRoute params={{}} client={client} />)
  fireEvent.change(await screen.findByRole('searchbox', { name: 'Search map' }), { target: { value: 'lease.go' } })
  expect(screen.getByText(agentNote.title)).toBeDefined()
  items = []
  await act(async () => useStore.getState().noteReachChange())
  expect(screen.queryByText(agentNote.title)).toBeNull()
  expect(await screen.findByText('No notes to map yet')).toBeDefined()
})

it('hides a pin in the session panel during Undo and restores it without sending a removal', async () => {
  seedMemory()
  useStore.setState({ route: { name: 'memory', params: {} } })
  const client = fakeApi({
    memorySearch: vi.fn(async () => ({ items: [workspacePin] })),
    memoryBrief: vi.fn(async () => ({ text: workspacePin.title, context: { pins: [workspacePin] } })),
    memoryRm: vi.fn(async () => ({ ids: [workspacePin.id] })),
  })
  render(<MemoryRoute params={{}} client={client} />)
  const pin = { name: /^Open pin from team brief/ }
  await screen.findByRole('button', pin)
  fireEvent.click(screen.getByRole('button', { name: 'Remove' }))
  expect(screen.queryByRole('button', pin)).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Undo' }))
  expect(await screen.findByRole('button', pin)).toBeDefined()
  expect(client.memoryRm).not.toHaveBeenCalled()
})

it('preserves a replacement draft when another session is deleted', async () => {
  seedMemory()
  const client = fakeApi({ memorySearch: vi.fn(async () => ({ items: [agentNote] })) })
  render(<MemoryRoute params={{}} client={client} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Replace' }))
  fireEvent.change(screen.getByLabelText('Note'), { target: { value: 'Still writing this note' } })
  await act(async () => useStore.getState().noteReachChange())
  await screen.findByRole('list', { name: 'Notes' })
  expect(screen.getByDisplayValue('Still writing this note')).toBeDefined()
})
