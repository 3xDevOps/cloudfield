import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { Toaster } from '@/components/ui/toast'
import type { MemorySearchParams } from '@/lib/types'
import { MemoryRoute } from '@/routes/memory'
import { connections, topic } from '@/routes/memory/connections'
import { useStore } from '@/store'
import { fakeApi, memoryItem } from '@/test/fixtures'
import { agentNote, notePanel, outcome, replaced, seedMemory, typeNote, workspacePin, composer } from '@/test/memory'

it('finds a note beyond the first 100 on the map and opens it with what it shares a session with', async () => {
  seedMemory()
  useStore.setState({ route: { name: 'memory', params: { tab: 'map' } } })
  const recent = [outcome, ...Array.from({ length: 99 }, (_, i) => memoryItem({ id: `note-${i}`, body: 'Unrelated', title: 'Unrelated' }))]
  const client = fakeApi({
    memorySearch: vi.fn(async (params: MemorySearchParams) => {
      if (params.cursor === 'older') return { items: [agentNote], next_cursor: '' }
      if (params.all) return { items: recent, next_cursor: 'older' }
      return { items: [] }
    }),
    memoryShow: vi.fn(async () => ({ item: agentNote })),
  })
  render(<MemoryRoute params={{}} client={client} />)
  fireEvent.change(await screen.findByRole('searchbox', { name: 'Search map' }), { target: { value: 'lease.go' } })
  expect(await screen.findByText(/ \/ 1 match$/)).toBeDefined()
  fireEvent.click(screen.getByRole('button', { name: /^Reattach races the lease sweeper/ }))
  const panel = within(await notePanel())
  await panel.findByRole('heading', { name: agentNote.title })
  const related = within(panel.getByRole('list', { name: 'Related notes' }))
  expect(related.getByRole('button', { name: outcome.title })).toBeDefined()
  expect(related.getByText('Same session')).toBeDefined()
})

it('stacks the map on a narrow screen with the sources first and no lines, and claims no place for a typed note', async () => {
  seedMemory()
  useStore.setState({ route: { name: 'memory', params: { tab: 'map' } } })
  const typed = memoryItem({ id: 'note-typed00001', title: 'Typed from a terminal' })
  render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [typed, agentNote] })) })} />)
  const source = await screen.findByRole('button', { name: /^Typed by you/ })
  expect(source.textContent).not.toContain('dashboard')
  expect(source.compareDocumentPosition(screen.getByRole('button', { name: /^Typed from a terminal/ })) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  // jsdom lays nothing out, so the map is as narrow as a phone.
  expect(document.querySelector('path[stroke-width="1"]')).toBeNull()
})

it('opens the map again with the notes it read last time while it reads them again', async () => {
  seedMemory()
  useStore.setState({ route: { name: 'memory', params: { tab: 'map' } } })
  const first = render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [agentNote] })) })} />)
  await screen.findByRole('button', { name: /^Reattach races the lease sweeper/ })
  first.unmount()
  const waiting = fakeApi({ memorySearch: vi.fn(async (params: MemorySearchParams) => (params.all ? new Promise<never>(() => {}) : { items: [agentNote] })) })
  render(<MemoryRoute params={{}} client={waiting} />)
  expect(await screen.findByRole('button', { name: /^Reattach races the lease sweeper/ })).toBeDefined()
  expect(screen.queryByRole('status', { name: 'Reading workspace notes' })).toBeNull()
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

it('clusters the map by the first two folders a note cites, or the file at the root', () => {
  expect(topic('src/api/middleware/rate-limit.ts')).toBe('src/api/')
  expect(topic('migrations/001_init.sql')).toBe('migrations/')
  expect(topic('CHANGELOG.md')).toBe('CHANGELOG.md')
})

it('opens an address that named the timeline on Notes, newest first', async () => {
  seedMemory()
  useStore.setState({ route: { name: 'memory', params: { tab: 'timeline' } } })
  render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [agentNote] })) })} />)
  expect(await screen.findByRole('button', { name: 'Group by Newest first' })).toBeDefined()
  expect(screen.getByRole('radio', { name: 'Notes' }).getAttribute('aria-checked')).toBe('true')
})

it('drops an open map when access to a second repository is revoked', async () => {
  seedMemory()
  useStore.setState({ route: { name: 'memory', params: { tab: 'map' } } })
  let items = [agentNote]
  const client = fakeApi({ memorySearch: vi.fn(async () => ({ items })) })
  render(<MemoryRoute params={{}} client={client} />)
  expect(await screen.findByRole('button', { name: /^Reattach races the lease sweeper/ })).toBeDefined()
  items = []
  await act(async () => useStore.getState().noteReachChange())
  expect(await screen.findByText('No notes to map yet')).toBeDefined()
  expect(screen.queryByRole('button', { name: /^Reattach races the lease sweeper/ })).toBeNull()
})

it('hides a pin in the side panel during Undo and restores it without sending a removal', async () => {
  seedMemory()
  useStore.setState({ route: { name: 'memory', params: {} } })
  const client = fakeApi({
    memorySearch: vi.fn(async () => ({ items: [workspacePin] })),
    memoryShow: vi.fn(async () => ({ item: workspacePin })),
    memoryBrief: vi.fn(async () => ({ text: workspacePin.title, context: { pins: [workspacePin] } })),
    memoryRm: vi.fn(async () => ({ ids: [workspacePin.id] })),
  })
  render(<><MemoryRoute params={{}} client={client} /><Toaster /></>)
  const pin = { name: /^Open pin from team brief/ }
  fireEvent.click(await screen.findByRole('button', pin))
  const panel = within(await notePanel())
  fireEvent.click(await panel.findByRole('button', { name: 'Remove' }))
  expect(await screen.findByRole('complementary', { name: 'Next session' })).toBeDefined()
  expect(screen.queryByRole('button', pin)).toBeNull()
  fireEvent.click(await screen.findByRole('button', { name: 'Undo' }))
  expect(await screen.findByRole('button', pin)).toBeDefined()
  expect(client.memoryRm).not.toHaveBeenCalled()
})

it('preserves a replacement draft when another session is deleted', async () => {
  seedMemory()
  const client = fakeApi({ memorySearch: vi.fn(async () => ({ items: [agentNote] })), memoryShow: vi.fn(async () => ({ item: agentNote })) })
  render(<MemoryRoute params={{}} client={client} />)
  fireEvent.click(await screen.findByRole('button', { name: agentNote.title }))
  fireEvent.click(await within(await notePanel()).findByRole('button', { name: 'Replace…' }))
  typeNote(composer('Replace note'), 'Still writing this note')
  const reads = vi.mocked(client.memorySearch).mock.calls.length
  await act(async () => useStore.getState().noteReachChange())
  await waitFor(() => expect(vi.mocked(client.memorySearch).mock.calls.length).toBeGreaterThan(reads))
  expect(screen.getByDisplayValue('Still writing this note')).toBeDefined()
})
