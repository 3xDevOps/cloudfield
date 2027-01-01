import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemorySection } from '@/routes/settings/memory'
import { useStore } from '@/store'
import { fakeApi, serverInfo } from '@/test/fixtures'
import { listEntries, reviewKey, unusedDays } from '@/routes/settings/memory-folders'
import { memoryEntry, memoryServer } from '@/test/memory-fake'

// Dates of another year show it, and entries unused for 60 days get a row, so the clock stays in the fixtures' year.
beforeEach(() => {
  vi.setSystemTime('2026-12-16T12:00:00Z')
})
afterEach(() => {
  vi.useRealTimers()
})

function show(entry: string) {
  useStore.setState({
    ...useStore.getInitialState(),
    info: { ...serverInfo, features: ['assistant-memory'] },
    hydrated: true,
    identityKey: 'member-a',
    capabilities: { gateway: 'remote', methods: ['*'], ws: [] },
    route: { name: 'settings', params: { section: 'memory', entry } },
  }, true)
  const server = memoryServer()
  render(<MemorySection client={fakeApi({ ...server.api })} />)
  return server
}

describe('Quarantined and Keep or remove', () => {
  it('a quarantined entry opens in the reader as plain text with its source and one Keep and Drop', async () => {
    show(':quarantined')
    expect(await screen.findByRole('heading', { name: 'Quarantined: 1 of 50' })).toBeDefined()
    const list = screen.getByRole('list', { name: 'Quarantined' })
    expect(within(list).queryByRole('button', { name: 'Keep' })).toBeNull()
    fireEvent.click(within(list).getByRole('button', { name: /context\/payment-api-upgrade\.md/ }))
    const reader = await screen.findByRole('article', { name: 'context/payment-api-upgrade.md' })
    expect(within(reader).getByText('Read in: the session run-7d3f55')).toBeDefined()
    const text = reader.querySelector('pre')!
    expect(text.textContent).toContain('**migration**')
    expect(reader.querySelector('a, img, strong')).toBeNull()
    expect(within(reader).getAllByRole('button', { name: 'Keep' })).toHaveLength(1)
    expect(within(reader).getAllByRole('button', { name: 'Drop' })).toHaveLength(1)
    expect(within(reader).queryByRole('radiogroup')).toBeNull()
    expect(within(reader).queryByRole('button', { name: 'Edit' })).toBeNull()
  })

  it('a quarantined entry says it is not used and that nothing waits on it', async () => {
    show(':quarantined')
    fireEvent.click(await screen.findByRole('button', { name: /context\/payment-api-upgrade\.md/ }))
    expect(await screen.findByText('Not used and not shared until you keep it. No work waits on it.')).toBeDefined()
  })

  it('Keep moves a quarantined entry into its folder', async () => {
    const server = show(':quarantined')
    fireEvent.click(await screen.findByRole('button', { name: /context\/payment-api-upgrade\.md/ }))
    fireEvent.click(await screen.findByRole('button', { name: 'Keep' }))
    await waitFor(() => expect(server.api.assistantMemoryQuarantineKeep).toHaveBeenCalledWith({ id: 'mem-quar', expected_version: 1 }))
    await waitFor(() => expect(server.entries().find((e) => e.id === 'mem-quar')?.state).toBe('active'))
  })

  it("Keep that the server refuses shows the server's error and keeps the entry open", async () => {
    const server = show(':quarantined')
    fireEvent.click(await screen.findByRole('button', { name: /context\/payment-api-upgrade\.md/ }))
    const reader = await screen.findByRole('article', { name: 'context/payment-api-upgrade.md' })
    server.entries().find((e) => e.id === 'mem-quar')!.version = 2
    fireEvent.click(within(reader).getByRole('button', { name: 'Keep' }))
    expect((await within(reader).findByRole('alert')).textContent).toBe('entry mem-quar changed since you saw it, so nothing was changed; reload it')
    expect(screen.getByRole('article', { name: 'context/payment-api-upgrade.md' })).toBeDefined()
  })

  it('lists each entry to review with its reason, Keep and Remove', async () => {
    const server = show(':review')
    const list = await screen.findByRole('list', { name: 'Keep or remove' })
    expect(screen.getByText('Unused for 60 days.')).toBeDefined()
    expect(list.textContent).toMatch(/Not used for \d+ days/)
    fireEvent.click(within(list).getByRole('button', { name: 'Remove' }))
    await waitFor(() => expect(server.api.assistantMemoryReview).toHaveBeenCalledWith({ id: 'mem-tech', action: 'retire', expected_version: 1 }))
  })

  it('lists active entries neither used nor kept for 60 days, with the days unused', async () => {
    const server = memoryServer([
      memoryEntry({ path: 'context/old.md', id: 'mem-old', created_at: '2026-09-01T10:00:00Z', last_used_at: '2026-10-01T10:00:00Z' }),
      memoryEntry({ path: 'context/used.md', id: 'mem-used', created_at: '2026-09-01T10:00:00Z', last_used_at: '2026-12-01T10:00:00Z' }),
      memoryEntry({ path: 'procedures/never.md', id: 'mem-never', created_at: '2026-08-01T10:00:00Z' }),
    ])
    const listed = await listEntries(fakeApi({ ...server.api }), reviewKey, Date.parse('2026-12-14T10:00:00Z'))
    expect(listed.map((e) => [e.id, unusedDays(e, Date.parse('2026-12-14T10:00:00Z'))])).toEqual([['mem-never', 135], ['mem-old', 74]])
    expect(server.api.assistantMemoryList).toHaveBeenCalledWith({ folder: 'context', state: 'active', page: undefined })
  })

  it('never offers a rule or a decision to keep or remove', async () => {
    const old = { created_at: '2026-08-01T10:00:00Z' }
    const server = memoryServer([
      memoryEntry({ path: 'rules/ask-before-migrations.md', id: 'mem-rule', rule_id: 'rul-1', ...old }),
      memoryEntry({ path: 'decisions/checkout-cookie-name.md', id: 'mem-dec', written_by: 'server', trust: 'server', ...old }),
      memoryEntry({ path: 'context/rule-shaped.md', id: 'mem-ctx-rule', kind: 'rule', ...old }),
      memoryEntry({ path: 'procedures/never.md', id: 'mem-never', ...old }),
    ])
    const listed = await listEntries(fakeApi({ ...server.api }), reviewKey, Date.parse('2026-12-14T10:00:00Z'))
    expect(listed.map((e) => e.id)).toEqual(['mem-never'])
  })
})
