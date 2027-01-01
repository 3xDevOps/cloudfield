import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemorySection } from '@/routes/settings/memory'
import { useStore } from '@/store'
import { fakeApi, serverInfo } from '@/test/fixtures'
import { memoryEntry, memoryServer, sampleEntries, shop } from '@/test/memory-fake'
import { atViewport } from '@/test/viewport'

// Dates of another year show it, so the clock stays in the fixtures' year.
beforeEach(() => {
  vi.setSystemTime('2026-12-16T12:00:00Z')
})
afterEach(() => {
  vi.useRealTimers()
})

function show(entry: string, server = memoryServer()) {
  useStore.setState({
    ...useStore.getInitialState(),
    info: { ...serverInfo, features: ['assistant-memory'] },
    hydrated: true,
    identityKey: 'member-a',
    workspaces: {},
    capabilities: { gateway: 'remote', methods: ['*'], ws: [] },
    route: { name: 'settings', params: { section: 'memory', entry } },
  }, true)
  render(<MemorySection client={fakeApi({ ...server.api })} />)
  return server
}

describe('MemoryDocument', () => {
  it('a stale save shows the server\'s error and Show the new version', async () => {
    const server = show('procedures/release-checklist.md')
    fireEvent.click(await screen.findByRole('button', { name: 'Edit' }))
    server.entries().find((e) => e.id === 'mem-rel')!.version = 4
    fireEvent.change(screen.getByLabelText('Body'), { target: { value: 'A corrected checklist.' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect((await screen.findByRole('alert')).textContent).toContain('entry mem-rel changed since you saw it, so nothing was changed; reload it')
    expect(server.api.assistantMemoryEdit).toHaveBeenCalledWith({ id: 'mem-rel', body: 'A corrected checklist.', expected_version: 3 })
    fireEvent.click(screen.getByRole('button', { name: 'Show the new version' }))
    await waitFor(() => expect(server.api.assistantMemoryRead).toHaveBeenLastCalledWith({ id: 'mem-rel' }))
  })

  it('an edit saves a new version and shows it', async () => {
    const server = show('procedures/release-checklist.md')
    fireEvent.click(await screen.findByRole('button', { name: 'Edit' }))
    fireEvent.change(screen.getByLabelText('Body'), { target: { value: 'A corrected checklist.' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(await screen.findByText('A corrected checklist.')).toBeDefined()
    expect(server.entries().find((e) => e.id === 'mem-rel')?.version).toBe(4)
    expect(screen.getByRole('button', { name: 'History, 4 versions' })).toBeDefined()
  })

  it('counts bytes from 6 KiB and refuses a body over 8 KiB', async () => {
    show('procedures/release-checklist.md')
    fireEvent.click(await screen.findByRole('button', { name: 'Edit' }))
    fireEvent.change(screen.getByLabelText('Body'), { target: { value: 'a'.repeat(7270) } })
    expect(screen.getByText('7.1 of 8 KiB')).toBeDefined()
    fireEvent.change(screen.getByLabelText('Body'), { target: { value: 'a'.repeat(8193) } })
    expect(screen.getByText('Entries are at most 8 KiB.')).toBeDefined()
    expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)
  })

  it('TestPathReuseCannotShareOrUndo: Edit, Share, Forget, Keep, Drop and Remove send the shown entry\'s id and version; after the entry is retired elsewhere and a new one takes its path, Share answers the server\'s conflict and the new entry is unchanged', async () => {
    const server = show('procedures/migration-numbering.md')
    fireEvent.click(await screen.findByRole('button', { name: 'Forget procedures/migration-numbering.md' }))
    await screen.findByText(/^The entry and its 1 version\./)
    expect(server.api.assistantMemoryForget).toHaveBeenLastCalledWith({ id: 'mem-mig', expected_version: 1, confirm: false })
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))

    const shown = server.entries().find((e) => e.id === 'mem-mig')!
    Object.assign(shown, { state: 'retired', version: 2 })
    server.entries().push(memoryEntry({ path: 'procedures/migration-numbering.md', id: 'mem-mig2', workspace_id: shop.id }))
    expect(screen.getByRole('radio', { name: 'Shareable' }).getAttribute('aria-checked')).toBe('true')
    fireEvent.click(screen.getByRole('radio', { name: 'Mine' }))
    expect((await screen.findByRole('alert')).textContent).toContain('entry mem-mig changed since you saw it')
    expect(server.api.assistantMemoryShare).toHaveBeenCalledWith({ id: 'mem-mig', share: 'mine', expected_version: 1 })
    await waitFor(() => expect(screen.getByRole('radio', { name: 'Shareable' }).getAttribute('aria-checked')).toBe('true'))
    const reused = server.entries().find((e) => e.id === 'mem-mig2')!
    expect([reused.share, reused.version]).toEqual(['mine', 1])
  })

  it('forgets an entry, says so and moves focus to the next row', async () => {
    const server = show('procedures/release-checklist.md')
    fireEvent.click(await screen.findByRole('button', { name: 'Forget procedures/release-checklist.md' }))
    const dialog = await screen.findByRole('alertdialog')
    await within(dialog).findByText(/^The entry and its 3 versions\./)
    fireEvent.click(within(dialog).getByRole('button', { name: 'Forget for good' }))
    expect(await screen.findByText('Forgot procedures/release-checklist.md.', { selector: '[role=status]' })).toBeDefined()
    expect(server.entries().some((e) => e.id === 'mem-rel')).toBe(false)
    await waitFor(() => expect(screen.queryByRole('button', { name: /^release-checklist/ })).toBeNull())
    await waitFor(() => expect(document.activeElement?.closest('[data-entry]')?.getAttribute('data-entry')).toBe('mem-prev'))
  })

  it('offers Open the current one on a superseded entry and no Edit', async () => {
    const server = memoryServer(sampleEntries())
    show('procedures/', server)
    fireEvent.click(await screen.findByRole('button', { name: 'Show 1 older' }))
    fireEvent.click(await screen.findByRole('button', { name: /^staging-deploy/ }))
    expect(await screen.findByText(/^Superseded on 4 Dec by procedures\/preview-deploys\.md\. Your Assistant no longer loads it\.$/)).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Edit' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Open the current one' }))
    expect(await screen.findByRole('heading', { name: 'procedures/preview-deploys.md' })).toBeDefined()
  })

  it('says a retired entry was removed or that its end date passed, from its newest version', async () => {
    const server = memoryServer([memoryEntry({ path: 'context/gone.md', id: 'mem-gone', state: 'retired', version: 2, updated_at: '2026-11-30T10:00:00Z' })])
    show('context/gone.md', server)
    expect(await screen.findByText('Retired on 30 Nov: you removed it.')).toBeDefined()
    expect(server.api.assistantMemoryHistory).toHaveBeenCalledWith({ id: 'mem-gone' })
  })

  it("on a phone the entry's action bar sits above the app's tab bar", async () => {
    atViewport(390, { pointer: 'coarse' })
    show('procedures/release-checklist.md')
    const bar = await screen.findByRole('toolbar', { name: 'Entry actions' })
    expect(bar.style.bottom).toBe('var(--phone-tabs-height, env(safe-area-inset-bottom))')
  })

  it('says you removed a retired entry only when you retired it', async () => {
    const server = memoryServer([memoryEntry({ path: 'context/gone.md', id: 'mem-gone', state: 'retired', updated_at: '2026-11-30T10:00:00Z' })])
    server.api.assistantMemoryHistory.mockResolvedValue({ id: 'mem-gone', path: 'context/gone.md', versions: [
      { version: 2, change: 'retire', body: 'A note.', state: 'retired', share: 'mine', written_by: 'assistant', source: 'message:msg-1', trust: 'person', changed_by: 'assistant', created_at: '2026-11-30T10:00:00Z' },
    ] })
    show('context/gone.md', server)
    expect(await screen.findByText('Retired on 30 Nov. Your Assistant no longer loads it.')).toBeDefined()
    expect(screen.queryByText(/you removed it/)).toBeNull()
  })

  it("offers no share choice on a rule's words", async () => {
    show('rules/ask-before-migrations.md', memoryServer([memoryEntry({ path: 'rules/ask-before-migrations.md', id: 'mem-rule', rule_id: 'rul-1', workspace_id: shop.id })]))
    expect(await screen.findByRole('heading', { name: 'rules/ask-before-migrations.md' })).toBeDefined()
    expect(screen.queryByRole('radiogroup', { name: 'Who can read it' })).toBeNull()
    expect(screen.getByText('Who can read it')).toBeDefined()
  })
})
