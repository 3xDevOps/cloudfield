import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { ApiError } from '@/lib/api'
import { ShareControl, unavailable } from '@/routes/settings/memory-share'
import { memoryEntry, shop } from '@/test/memory-fake'

describe('ShareControl', () => {
  it('shows who can read under each option and Unavailable with its reason', () => {
    render(<ShareControl entry={memoryEntry({ path: 'procedures/a.md', workspace_id: shop.id })} workspace="shop" lookups={false} readOnly={false} onShare={vi.fn()} />)
    expect(screen.getByRole('radiogroup', { name: 'Who can read it' })).toBeDefined()
    expect(screen.getByText('Unavailable: only notes in Private are private. Write a new entry there.')).toBeDefined()
    expect(screen.getByText('You and your Assistant.')).toBeDefined()
    expect(screen.getByText("Also a teammate's Assistant, when it asks about your work in shop. No teammate's Assistant asks yet.")).toBeDefined()
    expect((screen.getByRole('radio', { name: 'Private' }) as HTMLButtonElement).disabled).toBe(true)
    expect(screen.getByRole('radio', { name: 'Mine' }).getAttribute('aria-checked')).toBe('true')
  })

  it('dims only the radio of an unavailable option and keeps its explanation as legible as the others', () => {
    render(<ShareControl entry={memoryEntry({ path: 'procedures/a.md', workspace_id: shop.id })} workspace="shop" lookups={false} readOnly={false} onShare={vi.fn()} />)
    const unavailableLine = screen.getByText('Unavailable: only notes in Private are private. Write a new entry there.')
    const availableLine = screen.getByText('You and your Assistant.')
    expect(unavailableLine.className).toBe(availableLine.className)
    for (let node: HTMLElement | null = unavailableLine; node; node = node.parentElement) expect(node.className).not.toMatch(/opacity/)
    expect(screen.getByRole('radio', { name: 'Private' }).className).toContain('disabled:opacity-muted')
  })

  it('names why an entry cannot be shared', () => {
    const at = (over: Parameters<typeof memoryEntry>[0]) => unavailable(memoryEntry({ workspace_id: shop.id, ...over }), 'shareable')
    expect(at({ path: 'procedures/a.md', workspace_id: undefined })).toBe('applies to all your workspaces, so it cannot be shared.')
    expect(at({ path: 'procedures/a.md', touched_private: true })).toBe('written after reading a private note, so it cannot be shared.')
    expect(at({ path: 'context/a.md', state: 'quarantined', trust: 'outside' })).toBe('quarantined entries cannot be shared.')
    expect(at({ path: 'decisions/a.md', person_only: true })).toBe('comes from a question only you may answer, so it cannot be shared.')
    expect(at({ path: 'private/a.md' })).toBe('notes in Private stay private. Write it as a new entry to share it.')
    expect(unavailable(memoryEntry({ path: 'private/a.md' }), 'private')).toBeUndefined()
  })

  it('puts the old choice back with the server text when a save fails', async () => {
    const onShare = vi.fn(async () => {
      throw new ApiError(409, 'entry mem-a changed since you saw it, so nothing was changed; reload it')
    })
    render(<ShareControl entry={memoryEntry({ path: 'procedures/a.md', workspace_id: shop.id })} workspace="shop" lookups readOnly={false} onShare={onShare} />)
    fireEvent.click(screen.getByRole('radio', { name: 'Shareable' }))
    expect((await screen.findByRole('alert')).textContent).toBe('entry mem-a changed since you saw it, so nothing was changed; reload it')
    await waitFor(() => expect(screen.getByRole('radio', { name: 'Mine' }).getAttribute('aria-checked')).toBe('true'))
    expect(onShare).toHaveBeenCalledWith('shareable')
  })
})
