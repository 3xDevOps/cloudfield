import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { EntryHistory } from '@/routes/settings/memory-history'
import { fakeApi } from '@/test/fixtures'
import { memoryServer, sampleEntries } from '@/test/memory-fake'

// Dates of another year show it, so the clock stays in the fixtures' year.
beforeEach(() => {
  vi.setSystemTime('2026-12-16T12:00:00Z')
})
afterEach(() => {
  vi.useRealTimers()
})

const entry = sampleEntries().find((e) => e.id === 'mem-rel')!

function show(version?: number, phone = false, onVersion = vi.fn()) {
  const server = memoryServer()
  const client = fakeApi(server.api)
  render(<EntryHistory client={client} entry={entry} version={version} phone={phone} onVersion={onVersion} onBack={vi.fn()} />)
  return server
}

describe('EntryHistory', () => {
  it('shows versions newest first and the change from the one before', async () => {
    const server = show(3)
    const list = await screen.findByRole('list', { name: 'History, 3 versions' })
    const rows = within(list).getAllByRole('listitem')
    expect(rows.map((li) => li.querySelector('span.text-ui')!.textContent)).toEqual(['Version 3', 'Version 2', 'Version 1'])
    expect(rows.map((li) => li.querySelector('span.text-ui-sm')!.textContent)).toEqual([
      '14 Dec by you',
      '14 Dec by you',
      '14 Dec by your Assistant',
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

  it('on a phone History lists the versions as rows that each open their change', async () => {
    const onVersion = vi.fn()
    show(undefined, true, onVersion)
    expect(screen.getByRole('heading', { name: 'History' })).toBeDefined()
    const list = await screen.findByRole('list', { name: 'History, 3 versions' })
    const rows = within(list).getAllByRole('button')
    expect(rows.map((b) => b.querySelector('span.text-ui')!.textContent)).toEqual(['Version 3', 'Version 2', 'Version 1'])
    expect(rows[1].className).toContain('min-h-11')
    expect(rows[1].querySelector('svg')).not.toBeNull()
    await userEvent.click(rows[1])
    expect(onVersion).toHaveBeenCalledWith(2)
  })
})
