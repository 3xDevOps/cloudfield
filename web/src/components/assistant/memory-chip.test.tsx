import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryChip, type MemoryChipFacts } from '@/components/assistant/memory-chip'
import { api, ApiError } from '@/lib/api'
import { useStore } from '@/store'
import { serverInfo } from '@/test/fixtures'
import { memoryEntry } from '@/test/memory-fake'

vi.mock('@/lib/api', async () => {
  const { fakeApi } = await import('@/test/fixtures')
  class ApiError extends Error {
    constructor(readonly status: number, message: string) {
      super(message)
    }
  }
  return { api: fakeApi(), API_BASE: '/api/v1', ApiError }
})

const chip = (over: Partial<MemoryChipFacts> = {}): MemoryChipFacts => ({ entry_id: 'mem-k3x9a2', path: 'lessons/merge-habits.md', version: 1, state: 'active', ...over })

beforeEach(() => {
  localStorage.clear()
  vi.mocked(api.assistantMemoryUndo).mockReset()
  useStore.setState({ info: serverInfo })
})

describe('the memory chip', () => {
  it('renders Saved, Updated, Retired, Kept apart', () => {
    const { rerender, container } = render(<MemoryChip memory={chip()} />)
    expect(container.textContent).toContain('Saved to memory: lessons/merge-habits.md')
    rerender(<MemoryChip memory={chip({ version: 4 })} />)
    expect(container.textContent).toContain('Updated in memory: lessons/merge-habits.md, version 4')
    rerender(<MemoryChip memory={chip({ state: 'retired', version: 5 })} />)
    expect(container.textContent).toContain('Retired from memory: lessons/merge-habits.md')
    rerender(<MemoryChip memory={chip({ state: 'quarantined' })} />)
    expect(container.textContent).toContain(
      'Kept apart for your review: lessons/merge-habits.md. It was written after reading text from teammates or from outside your team, so it is not used until you keep it.',
    )
    expect(screen.getByRole('button', { name: 'Review' })).toBeDefined()
    expect(screen.getByRole('button', { name: 'Undo' })).toBeDefined()
  })

  it('Undo sends the item’s entry id and version', async () => {
    vi.mocked(api.assistantMemoryUndo).mockResolvedValue({ entry: memoryEntry({ path: 'procedures/release-checklist.md', id: 'mem-k3x9a2', version: 5 }) })
    render(<MemoryChip memory={chip({ version: 4 })} />)
    fireEvent.click(screen.getByRole('button', { name: 'Undo' }))
    await waitFor(() => expect(screen.getByRole('status').textContent).toBe('Undone'))
    expect(api.assistantMemoryUndo).toHaveBeenCalledWith({ id: 'mem-k3x9a2', version: 4 })
  })

  it('shows the server’s refusal as it came', async () => {
    const refusal = 'lessons/merge-habits.md changed after this, or the change is more than 24 hours old; open it in Settings → Memory to change it'
    vi.mocked(api.assistantMemoryUndo).mockRejectedValue(new ApiError(409, refusal))
    render(<MemoryChip memory={chip()} />)
    fireEvent.click(screen.getByRole('button', { name: 'Undo' }))
    await waitFor(() => expect(screen.getByRole('alert').textContent).toBe(refusal))
  })

  it('offers no Undo on a rule’s words', () => {
    render(<MemoryChip memory={chip({ path: 'rules/ask-before-migrations.md' })} />)
    expect(screen.queryByRole('button', { name: 'Undo' })).toBeNull()
  })

  it('Review opens the entries waiting in Settings → Memory', () => {
    render(<MemoryChip memory={chip({ state: 'quarantined' })} />)
    fireEvent.click(screen.getByRole('button', { name: 'Review' }))
    expect(useStore.getState().route).toMatchObject({ name: 'settings', params: { section: 'memory', entry: ':quarantined' } })
  })
})
