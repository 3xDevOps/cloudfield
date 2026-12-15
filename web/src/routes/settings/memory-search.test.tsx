import { act, fireEvent, render, screen, within } from '@testing-library/react'
import type { MemorySearchHit } from '@/lib/memory-types'
import { MemorySearchBox, SearchResults } from '@/routes/settings/memory-search'
import { fakeApi } from '@/test/fixtures'

const hits: MemorySearchHit[] = [
  { kind: 'entry', id: 'mem-mig', path: 'procedures/migration-numbering.md', at: '2026-12-01T10:00:00Z', excerpt: 'Number a new migration only when rebased.', matches: [[13, 22]], state: 'active', trust: 'person', share: 'shareable' },
  { kind: 'conversation', id: 'msg-1', at: '2026-12-12T16:05:00Z', excerpt: 'You: can the refund table go in without a migration?', matches: [[42, 51]], state: 'active', trust: 'person' },
  { kind: 'entry', id: 'mem-quar', path: 'context/payment-api-upgrade.md', at: '2026-12-14T10:00:00Z', excerpt: 'Update the migration notes.', matches: [[11, 20]], state: 'quarantined', trust: 'outside' },
]

describe('memory search', () => {
  it('groups quarantined results under Untrusted with state and trust', async () => {
    const client = fakeApi({ assistantMemorySearch: vi.fn(async () => ({ hits })) })
    const onOpenEntry = vi.fn()
    render(<SearchResults client={client} query="migration" onOpenEntry={onOpenEntry} onOpenQuestion={vi.fn()} />)
    expect((await screen.findByRole('status')).textContent).toBe('3 results')
    const region = screen.getByRole('region', { name: 'Search results' })
    expect(region.textContent).toContain('Active · from you')
    expect(region.textContent).toContain('Earlier conversation')
    const untrusted = screen.getByRole('heading', { name: 'Untrusted · 1' })
    const list = untrusted.nextElementSibling as HTMLElement
    expect(list.textContent).toContain('context/payment-api-upgrade.md')
    expect(list.textContent).toContain('Quarantined · from outside your team')
    expect(within(region).getAllByText('migration').every((match) => match.className.includes('font-medium'))).toBe(true)
    fireEvent.click(screen.getByRole('button', { name: /procedures\/migration-numbering\.md/ }))
    expect(onOpenEntry).toHaveBeenCalledWith(hits[0])
    expect(screen.queryByRole('button', { name: /Earlier conversation/ })).toBeNull()
    expect(client.assistantMemorySearch).toHaveBeenCalledWith({ query: 'migration', limit: 20 })
  })

  it('says when nothing matches', async () => {
    render(<SearchResults client={fakeApi({ assistantMemorySearch: vi.fn(async () => ({ hits: [] })) })} query="cents" onOpenEntry={vi.fn()} onOpenQuestion={vi.fn()} />)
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
