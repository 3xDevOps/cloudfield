import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { MemorySearchBox, SearchResults } from '@/routes/settings/memory-search'
import { fakeApi } from '@/test/fixtures'
import { memoryEntry } from '@/test/memory-fake'

const hits = [
  memoryEntry({ path: 'procedures/migration-numbering.md', id: 'mem-mig', share: 'shareable', updated_at: '2026-12-01T10:00:00Z', body: 'Number a new migration only when rebased.' }),
  memoryEntry({ path: 'context/payment-api-upgrade.md', id: 'mem-quar', state: 'quarantined', trust: 'outside', written_by: 'assistant', body: 'Update the migration notes.' }),
]

describe('memory search', () => {
  it('groups quarantined results under Untrusted with state and trust', async () => {
    const client = fakeApi({ assistantMemorySearch: vi.fn(async () => ({ entries: hits })) })
    const onOpen = vi.fn()
    render(<SearchResults client={client} query="migration" onOpen={onOpen} />)
    expect((await screen.findByRole('status')).textContent).toBe('2 results')
    const region = screen.getByRole('region', { name: 'Search results' })
    expect(region.textContent).toContain('Active · from you')
    const untrusted = screen.getByRole('heading', { name: 'Untrusted · 1' })
    const list = untrusted.nextElementSibling as HTMLElement
    expect(list.textContent).toContain('context/payment-api-upgrade.md')
    expect(list.textContent).toContain('Quarantined · from outside your team')
    expect(within(region).getAllByText('migration').every((match) => match.className.includes('font-medium'))).toBe(true)
    fireEvent.click(screen.getByRole('button', { name: /procedures\/migration-numbering\.md/ }))
    expect(onOpen).toHaveBeenCalledWith(hits[0])
    expect(client.assistantMemorySearch).toHaveBeenCalledWith({ query: 'migration', limit: 20 })
  })

  it('says when nothing matches', async () => {
    render(<SearchResults client={fakeApi({ assistantMemorySearch: vi.fn(async () => ({ entries: [] })) })} query="cents" onOpen={vi.fn()} />)
    expect((await screen.findByRole('status')).textContent).toBe('No matches for "cents"')
  })

  it('sends the query 250 ms after typing and clears on Escape', () => {
    vi.useFakeTimers()
    const onQuery = vi.fn()
    render(<MemorySearchBox onQuery={onQuery} />)
    const box = screen.getByRole('searchbox', { name: 'Search memory, the log and earlier conversations' })
    fireEvent.change(box, { target: { value: 'migration' } })
    act(() => vi.advanceTimersByTime(249))
    expect(onQuery).not.toHaveBeenCalledWith('migration')
    act(() => vi.advanceTimersByTime(1))
    expect(onQuery).toHaveBeenLastCalledWith('migration')
    fireEvent.keyDown(box, { key: 'Escape' })
    expect(onQuery).toHaveBeenLastCalledWith('')
    vi.useRealTimers()
  })
})
