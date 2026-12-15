import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import type { MemoryForgetPreview } from '@/lib/memory-types'
import { ForgetDialog } from '@/routes/settings/memory-forget'

function open(over: Partial<MemoryForgetPreview>, verb: 'Forget' | 'Drop' = 'Forget') {
  const preview: MemoryForgetPreview = { entries: 1, versions: 1, search_rows: 1, ...over }
  const confirm = vi.fn(async () => undefined)
  const onClose = vi.fn()
  const onCancel = vi.fn()
  render(<ForgetDialog target={{ path: 'procedures/release-checklist.md', verb, preview: async () => ({ preview }), confirm }} onClose={onClose} onCancel={onCancel} />)
  return { confirm, onClose, onCancel }
}

describe('ForgetDialog', () => {
  it('names every version and the kept restriction before forgetting', async () => {
    const { confirm, onClose } = open({ versions: 3, keeps_restriction: true, earlier_wordings: 2, shareable: true })
    const dialog = await screen.findByRole('alertdialog', { name: 'Forget procedures/release-checklist.md?' })
    await within(dialog).findByText(/^The entry and its 3 versions\./)
    const goes = within(dialog).getByText(/^The entry and its 3 versions\./).closest('ul')!
    expect(within(goes).getAllByRole('listitem').map((li) => li.textContent)).toEqual([
      'The entry and its 3 versions.',
      'Its search rows.',
      'Its lines in your log.',
      'The server keeps only its id and the time it was forgotten.',
      'Its earlier wordings (2), from before each Edit.',
      "Teammates' Assistants can no longer read it.",
    ])
    expect(dialog.textContent).toContain('Its earlier wordings (2), from before each Edit.')
    expect(dialog.textContent).toContain("Teammates' Assistants can no longer read it.")
    expect(dialog.textContent).toContain('The restriction: it shows on Rules as "Restriction kept" until you lift it.')
    expect(document.activeElement?.textContent).toBe('Cancel')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Forget for good' }))
    await waitFor(() => expect(onClose).toHaveBeenCalled())
    expect(confirm).toHaveBeenCalledTimes(1)
  })

  it('lists What goes, then What stays starting with the conversation', async () => {
    open({ versions: 1 })
    const dialog = await screen.findByRole('alertdialog')
    await within(dialog).findByText(/^The entry and its 1 version\./)
    const headings = within(dialog).getAllByRole('heading', { level: 4 }).map((h) => h.textContent)
    expect(headings).toEqual(['What goes', 'What stays'])
    const stays = headings && within(dialog).getByText(/^Your current conversation keeps it until New conversation\./)
    expect(within(stays.closest('ul')!).getAllByRole('listitem').map((li) => li.textContent)).toEqual([
      'Your current conversation keeps it until New conversation.',
      'The conversation where it was said keeps it until you delete that history.',
      'Sessions already started keep the text they were given.',
      'Copies a connected app or agent made.',
      'Server backups taken earlier; restoring one forgets it again.',
    ])
    expect(dialog.textContent).not.toContain('Restriction kept')
  })

  it('says under the title that a forget cannot be undone', async () => {
    open({})
    const dialog = await screen.findByRole('alertdialog', { name: 'Forget procedures/release-checklist.md?' })
    const line = within(dialog).getByText('This cannot be undone. Forgotten entries are gone for good.')
    expect(line.compareDocumentPosition(within(dialog).getByRole('heading', { name: 'What goes' })) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('stacks Cancel above Forget for good on a phone', async () => {
    open({})
    const dialog = await screen.findByRole('alertdialog')
    const cancel = within(dialog).getByRole('button', { name: 'Cancel' })
    const forget = within(dialog).getByRole('button', { name: 'Forget for good' })
    const footer = cancel.parentElement!
    expect(forget.parentElement).toBe(footer)
    expect(footer.className.split(' ')).toContain('max-sm:flex-col')
    expect(cancel.compareDocumentPosition(forget) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('drops a quarantined entry with Drop for good', async () => {
    open({ versions: 1 }, 'Drop')
    const dialog = await screen.findByRole('alertdialog', { name: 'Drop procedures/release-checklist.md?' })
    expect(within(dialog).getByRole('button', { name: 'Drop for good' })).toBeDefined()
    expect(dialog.textContent).not.toContain('Forgotten entries are gone for good.')
  })
})
