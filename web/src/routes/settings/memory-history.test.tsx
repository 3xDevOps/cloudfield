import { render, screen, within } from '@testing-library/react'
import { EntryHistory } from '@/routes/settings/memory-history'
import { fakeApi } from '@/test/fixtures'
import { memoryServer, sampleEntries } from '@/test/memory-fake'

const entry = sampleEntries().find((e) => e.id === 'mem-rel')!

function show(version?: number) {
  const server = memoryServer()
  const client = fakeApi(server.api)
  render(<EntryHistory client={client} entry={entry} version={version} phone={false} onVersion={vi.fn()} onBack={vi.fn()} />)
  return server
}

describe('EntryHistory', () => {
  it('shows versions newest first and the change from the one before', async () => {
    const server = show(3)
    const list = await screen.findByRole('list', { name: 'History, 3 versions' })
    expect(within(list).getAllByRole('listitem').map((li) => li.textContent)).toEqual([
      'Version 3 · 14 Dec · you',
      'Version 2 · 14 Dec · you',
      'Version 1 · 14 Dec · your Assistant',
    ].map((line) => expect.stringMatching(new RegExp(`^${line.replace('14 Dec', '(14 Dec|today \\d\\d:\\d\\d)')}$`))))
    expect(await screen.findByText(/two green runs in a row/)).toBeDefined()
    expect(server.api.assistantMemoryHistory).toHaveBeenCalledWith({ id: 'mem-rel', from: 2, to: 3 })
    expect(screen.getByText('Versions are kept for a year.')).toBeDefined()
  })

  it('History is titled with both versions and breaks lines between words', async () => {
    show(3)
    expect(screen.getByRole('heading', { name: 'Version 2 → 3' })).toBeDefined()
    const added = await screen.findByText(/two green runs in a row/)
    const code = added.closest('code')!
    expect(code.className).toContain('whitespace-pre-wrap')
    expect(code.className).toContain('[overflow-wrap:anywhere]')
    expect(code.className).not.toContain('break-all')
  })
})
