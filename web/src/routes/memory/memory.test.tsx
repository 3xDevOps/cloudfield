import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { describeEvent } from '@/components/event-words'
import { ApiError } from '@/lib/api'
import { surfaces } from '@/lib/surfaces'
import type { Event, MemoryItem, MemorySearchParams } from '@/lib/types'
import { MemoryRoute } from '@/routes/memory'
import { dayTitle } from '@/routes/memory/model'
import { useStore } from '@/store'
import { capability } from '@/lib/capability'
import { applyEvent } from '@/store/sync'
import { alice, bob, fakeApi, memoryItem, otherWorkspace, vera, workspace } from '@/test/fixtures'
import {
  agentNote, answer, filterBy, folds, listEnd, liveNotes, myPin, notePanel, outcome, replaced, rowOf, search, seedMemory as seed, showFilter, titles, workspacePin,
} from '@/test/memory'

function pins(count: number): MemoryItem[] {
  return Array.from({ length: count }, (_, i) => memoryItem({
    id: `note-pin${String(i).padStart(7, '0')}`, title: `Pinned note ${i}`, body: `Pinned note ${i}`,
    pinned_by: bob.id, pinned_by_name: 'Bob', pinned_at: '2026-10-18T10:00:00Z',
  }))
}

function openSearch(words: string) {
  fireEvent.change(screen.getByRole('searchbox', { name: 'Search notes' }), { target: { value: words } })
}

describe('memory page', () => {
  it('points to Assistant memory in Settings only where the server keeps it', async () => {
    seed()
    const client = fakeApi({ memorySearch: vi.fn(async (params: MemorySearchParams) => search(params)) })
    render(<MemoryRoute params={{}} client={client} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Assistant memory' }))
    expect(useStore.getState().route).toEqual({ name: 'settings', params: { section: 'memory' } })
    cleanup()

    useStore.setState({ capabilities: { gateway: 'remote', methods: ['memory.search'], ws: [] }, route: { name: 'memory', params: {} } })
    render(<MemoryRoute params={{}} client={client} />)
    await screen.findByRole('list', { name: 'Notes' })
    expect(screen.queryByRole('button', { name: 'Assistant memory' })).toBeNull()
  })

  it('opens again with the notes it read last time while it reads them again', async () => {
    seed()
    const first = render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async (params: MemorySearchParams) => search(params)) })} />)
    await screen.findByRole('list', { name: 'Notes' })
    first.unmount()
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(() => new Promise<never>(() => {})) })} />)
    expect(titles()).toEqual([answer.title, workspacePin.title, agentNote.title, myPin.title, outcome.title])
  })

  it('folds notes by kind, pinned first, each with where it came from, its PR and age', async () => {
    seed()
    const client = fakeApi({ memorySearch: vi.fn(async (params: MemorySearchParams) => search(params)) })
    render(<MemoryRoute params={{}} client={client} />)

    await screen.findByRole('list', { name: 'Notes' })
    expect(folds()).toEqual(['Decisions', 'Conventions', 'Gotchas', 'Preferences', 'Outcomes'])
    expect(titles()).toEqual([answer.title, workspacePin.title, agentNote.title, myPin.title, outcome.title])
    expect(client.memorySearch).toHaveBeenCalledTimes(2)
    expect(client.memorySearch).toHaveBeenCalledWith({ workspace_id: workspace.id, limit: 100, pinned: true })
    expect(client.memorySearch).toHaveBeenCalledWith({ workspace_id: workspace.id, limit: 100 })

    expect(within(rowOf(workspacePin.title)).getByRole('button', { name: 'Unpin' })).toBeDefined()
    expect(within(rowOf(myPin.title)).getByRole('button', { name: 'Unpin' })).toBeDefined()
    const card = within(rowOf(agentNote.title))
    expect(await card.findByText('Claude Code note')).toBeDefined()
    expect(card.getByText('PR #312 merged')).toBeDefined()
    expect(within(rowOf(answer.title)).getByText('Your answer')).toBeDefined()
    expect(within(rowOf(outcome.title)).getByText('Session report')).toBeDefined()
    expect(rowOf(agentNote.title).querySelector('time')?.getAttribute('datetime')).toBe(agentNote.created_at)
  })

  it('groups by cited file, with a note under every path it cites, or day by day', async () => {
    seed()
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async (params: MemorySearchParams) => search(params)) })} />)
    await screen.findByRole('list', { name: 'Notes' })
    fireEvent.keyDown(screen.getByRole('button', { name: 'Group by Kind' }), { key: 'Enter' })
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'File' }))
    expect(folds()).toEqual(['internal/scheduler/lease.go', 'internal/scheduler/reattach.go', 'No cited files'])
    expect(titles().filter((title) => title === agentNote.title)).toHaveLength(2)

    fireEvent.keyDown(screen.getByRole('button', { name: 'Group by File' }), { key: 'Enter' })
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'Newest first' }))
    await waitFor(() => expect(titles()).toEqual([agentNote.title, outcome.title, workspacePin.title, answer.title, myPin.title]))
  })

  it('counts All and Pinned from the unfiltered read, each kind and source in the Filter menu, and leaves Superseded uncounted', async () => {
    seed()
    const memorySearch = vi.fn(async (params: MemorySearchParams) => search(params))
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch })} />)
    await screen.findByRole('list', { name: 'Notes' })
    const show = within(screen.getByRole('radiogroup', { name: 'Show' }))
    expect(show.getAllByRole('radio').map((radio) => radio.textContent)).toEqual(['All 5', 'Pinned 2', 'Superseded'])
    expect(screen.getByRole('radio', { name: 'Notes' }).textContent).toBe('Notes5')

    fireEvent.keyDown(screen.getByRole('button', { name: 'Filter' }), { key: 'Enter' })
    expect(screen.getByRole('menuitemradio', { name: 'Outcome 1' })).toBeDefined()
    expect(screen.getByRole('menuitemradio', { name: 'Agent notes 1' })).toBeDefined()
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'Outcome 1' }))
    await waitFor(() => expect(titles()).toEqual([outcome.title]))
    expect(show.getByRole('radio', { name: 'All 5' })).toBeDefined()
    expect(screen.getByText('1 of 5')).toBeDefined()
    expect(memorySearch).toHaveBeenCalledTimes(4)

    fireEvent.click(screen.getByRole('button', { name: 'Remove Outcome filter' }))
    await waitFor(() => expect(titles()).toHaveLength(5))
  })

  it('keeps the counts from the first read when the filter changes before it lands', async () => {
    seed()
    let release = () => {}
    const held = new Promise<void>((resolve) => { release = resolve })
    const memorySearch = vi.fn(async (params: MemorySearchParams) => {
      await held
      return search(params)
    })
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch })} />)
    showFilter('Pinned')
    release()
    await waitFor(() => expect(titles()).toEqual([workspacePin.title, myPin.title]))
    await waitFor(() => expect(within(screen.getByRole('radiogroup', { name: 'Show' })).getByRole('radio', { name: 'All 5' })).toBeDefined())
  })

  it('reads every pin apart from the newest 100, so an old pin still leads its fold', async () => {
    seed()
    const newest = Array.from({ length: 100 }, (_, i) => memoryItem({ id: `note-new${String(i).padStart(7, '0')}`, title: `Newer note ${i}`, body: `Newer note ${i}` }))
    const old = { ...workspacePin, created_at: '2026-01-01T00:00:00Z' }
    const memorySearch = vi.fn(async (params: MemorySearchParams) => ({ items: params.pinned ? [old] : newest }))
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch })} />)
    await screen.findByRole('list', { name: 'Notes' })
    expect(titles()).toHaveLength(101)
    expect(titles()[0]).toBe(old.title)
    expect(listEnd()).toBe('Every pinned note, then the 100 newest notes. Search to find older ones.')
    const show = within(screen.getByRole('radiogroup', { name: 'Show' }))
    expect(show.getByRole('radio', { name: 'All 100+' })).toBeDefined()
    expect(show.getByRole('radio', { name: 'Pinned 1' })).toBeDefined()
    fireEvent.keyDown(screen.getByRole('button', { name: 'Filter' }), { key: 'Enter' })
    expect(screen.getByRole('menuitemradio', { name: 'Agent notes' })).toBeDefined()
  })

  it('says when the pinned read stops at 100, since older pins are left out', async () => {
    seed()
    const memorySearch = vi.fn(async () => ({ items: pins(100) }))
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch })} />)
    await waitFor(() => expect(listEnd()).toBe('The 100 newest pinned notes, then the 100 newest notes. Search to find older ones.'))

    showFilter('Pinned')
    await waitFor(() => expect(listEnd()).toBe('The 100 newest pinned notes. Search to find older ones.'))
    expect(titles()).toHaveLength(100)
  })

  it('words a cut-off search as best matches, with no hint to search for older ones', async () => {
    seed()
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: pins(100) })) })} />)
    await screen.findByRole('list', { name: 'Notes' })
    openSearch('lease')
    // A hundred rows re-render for each answer; a loaded runner takes longer than the default second.
    await waitFor(() => expect(listEnd()).toBe('The 100 best pinned matches, then the 100 best matches.'), { timeout: 5000 })
  })

  it('words a cut-off pinned search as the best pinned matches', async () => {
    seed()
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async (params: MemorySearchParams) => ({ items: params.pinned ? pins(100) : [] })) })} />)
    await screen.findByRole('list', { name: 'Notes' })
    showFilter('Pinned')
    openSearch('lease')
    await waitFor(() => expect(listEnd()).toBe('The 100 best pinned matches.'), { timeout: 5000 })
  })

  it('clears search on Escape and keeps the field ready for the next query', async () => {
    seed()
    const memorySearch = vi.fn(async (params: MemorySearchParams) => search(params))
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch })} />)
    await screen.findByRole('list', { name: 'Notes' })
    openSearch('lease')
    await waitFor(() => expect(memorySearch).toHaveBeenLastCalledWith({ workspace_id: workspace.id, limit: 100, words: 'lease' }))
    await waitFor(() => expect(folds()).toEqual(['Best matches']))
    expect(screen.getByText('5 of 5')).toBeDefined()

    const field = screen.getByRole<HTMLInputElement>('searchbox', { name: 'Search notes' })
    fireEvent.keyDown(field, { key: 'Escape' })
    expect(field.value).toBe('')
    expect(document.activeElement).toBe(field)
    await waitFor(() => expect(memorySearch).toHaveBeenLastCalledWith({ workspace_id: workspace.id, limit: 100 }))
  })

  it('keeps the query when switching filters and recovers from an empty search in one step', async () => {
    seed()
    const memorySearch = vi.fn(async (params: MemorySearchParams) => params.words && params.source === 'agent' ? { items: [] } : search(params))
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch })} />)
    await screen.findByRole('list', { name: 'Notes' })
    openSearch('lease')
    await waitFor(() => expect(folds()).toEqual(['Best matches']))
    filterBy('Agent notes')
    fireEvent.click(await screen.findByRole('button', { name: 'Clear filters' }))
    expect(memorySearch).toHaveBeenCalledWith({ workspace_id: workspace.id, limit: 100, words: 'lease', source: 'agent' })
    expect(document.activeElement).toBe(screen.getByRole('searchbox'))
    await waitFor(() => expect(folds()).toEqual(['Decisions', 'Conventions', 'Gotchas', 'Preferences', 'Outcomes']))
  })

  it('lists fewer than 100 pins with counts instead of a notice', async () => {
    seed()
    const memorySearch = vi.fn(async (params: MemorySearchParams) => ({ items: params.pinned ? pins(99) : [agentNote] }))
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch })} />)
    await waitFor(() => expect(titles()).toHaveLength(100))
    expect(listEnd()).toBe('')
    expect(within(screen.getByRole('radiogroup', { name: 'Show' })).getByRole('radio', { name: 'Pinned 99' })).toBeDefined()

    showFilter('Pinned')
    await waitFor(() => expect(titles()).toHaveLength(99))
    expect(listEnd()).toBe('')
  })

  it('filters to pinned notes, a source, a kind and superseded notes, and searches within the filter', async () => {
    seed()
    const memorySearch = vi.fn(async (params: MemorySearchParams) => search(params))
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch })} />)
    await screen.findByRole('list', { name: 'Notes' })
    const show = screen.getByRole('radiogroup', { name: 'Show' })

    showFilter('Pinned')
    expect(within(show).getByRole('radio', { name: /^Pinned/ }).getAttribute('aria-checked')).toBe('true')
    await waitFor(() => expect(titles()).toEqual([workspacePin.title, myPin.title]))
    const controls = within(screen.getByRole('toolbar', { name: 'Notes controls' }))
    expect(controls.getByText('2 of 5')).toBeDefined()

    showFilter('All')
    filterBy('Agent notes')
    await waitFor(() => expect(titles()).toEqual([agentNote.title]))
    expect(memorySearch).toHaveBeenLastCalledWith({ workspace_id: workspace.id, limit: 100, source: 'agent' })

    filterBy('Answers')
    await waitFor(() => expect(titles()).toEqual([answer.title]))
    expect(memorySearch).toHaveBeenLastCalledWith({ workspace_id: workspace.id, limit: 100, source: 'answer' })

    filterBy('Anywhere')
    filterBy('Outcome')
    await waitFor(() => expect(titles()).toEqual([outcome.title]))
    expect(memorySearch).toHaveBeenLastCalledWith({ workspace_id: workspace.id, limit: 100, kind: 'outcome' })

    filterBy('Any kind')
    showFilter('Superseded')
    await waitFor(() => expect(titles()).toEqual([replaced.title]))
    expect(memorySearch).toHaveBeenLastCalledWith({ workspace_id: workspace.id, limit: 100, replaced: true })
    expect(controls.queryByText(/ of \d/)).toBeNull()
    expect(within(rowOf(replaced.title)).getByText('Superseded')).toBeDefined()

    memorySearch.mockResolvedValue({ items: [] })
    openSearch('  lease  ')
    await waitFor(() => expect(memorySearch).toHaveBeenLastCalledWith({ workspace_id: workspace.id, limit: 100, words: 'lease', replaced: true }))
    expect(await screen.findByText('No notes match')).toBeDefined()
  })

  it('moves Show with arrow keys, Home and End', async () => {
    seed()
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async (params: MemorySearchParams) => search(params)) })} />)
    await screen.findByRole('list', { name: 'Notes' })
    const radio = (name: string) => within(screen.getByRole('radiogroup', { name: 'Show' })).getByRole('radio', { name: new RegExp(`^${name}`) })
    fireEvent.keyDown(radio('All'), { key: 'End' })
    expect(radio('Superseded').getAttribute('aria-checked')).toBe('true')
    fireEvent.keyDown(radio('Superseded'), { key: 'Home' })
    expect(radio('All').getAttribute('aria-checked')).toBe('true')
  })

  it('lists agent notes, answers and superseded notes older than the newest 100 notes', async () => {
    seed()
    const outcomes = Array.from({ length: 100 }, (_, i) => memoryItem({ id: `note-out${String(i).padStart(7, '0')}`, kind: 'outcome', source: 'report', title: `success: session ${i}` }))
    const memorySearch = vi.fn(async (params: MemorySearchParams) => ({ items: params.pinned ? [] : params.source || params.replaced ? search(params).items : outcomes }))
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch })} />)
    await screen.findByRole('list', { name: 'Notes' })
    filterBy('Agent notes')
    await waitFor(() => expect(titles()).toEqual([agentNote.title]))
    filterBy('Answers')
    await waitFor(() => expect(titles()).toEqual([answer.title]))
    filterBy('Anywhere')
    showFilter('Superseded')
    await waitFor(() => expect(titles()).toEqual([replaced.title]))
  })

  it('says in the open note what a pin does for new sessions, and what pinning would cost', async () => {
    seed()
    const memoryShow = vi.fn(async (_: string, id: string) => ({ item: liveNotes.find((note) => note.id === id)! }))
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async (params: MemorySearchParams) => search(params)), memoryShow })} />)
    await screen.findByRole('list', { name: 'Notes' })
    const facts = async (title: string) => {
      fireEvent.click(screen.getByRole('button', { name: title }))
      const panel = await notePanel()
      await within(panel).findByRole('heading', { name: title })
      return panel.querySelector('dl')!.textContent
    }
    expect(await facts(workspacePin.title)).toContain("In briefsEvery new session's briefPinned by Bob")
    expect(await facts(myPin.title)).toContain("In briefsYour new sessions' briefsPinned for you")
    expect(await facts(agentNote.title)).toContain(`In briefsSearchable onlyPinning uses ${new TextEncoder().encode(agentNote.title).length + 64} bytes`)
  })

  it('re-reads once after a burst of memory.change events for its workspace', async () => {
    seed()
    let notes = [agentNote]
    let text = ''
    const memorySearch = vi.fn(async (params: MemorySearchParams) => ({ items: params.pinned ? [] : notes }))
    const memoryBrief = vi.fn(async () => ({ text }))
    const client = fakeApi({ memorySearch, memoryBrief })
    render(<MemoryRoute params={{}} client={client} />)
    await waitFor(() => expect(titles()).toEqual([agentNote.title]))
    const searches = memorySearch.mock.calls.length
    const change = (seq: number, workspaceID: string): Event => ({
      id: `evt_${seq}`, seq, time: '2026-10-18T13:00:00Z', workspace_id: workspaceID, run_id: '', actor_id: bob.id,
      type: 'memory.change', payload: { action: 'pin', note_id: outcome.id, actor_id: bob.id },
    })

    await applyEvent(useStore, change(1, otherWorkspace.id), client)
    notes = [outcome, agentNote]
    text = '<team-memory workspace="main-repo">\nPinned:\n- note-outcome001 outcome (Bob): success: Fixed the reattach race\n</team-memory>'
    await applyEvent(useStore, change(2, workspace.id), client)
    await applyEvent(useStore, change(3, workspace.id), client)
    await applyEvent(useStore, change(4, workspace.id), client)
    await waitFor(() => expect(titles()).toEqual([agentNote.title, outcome.title]))
    expect(memorySearch).toHaveBeenCalledTimes(searches + 2)
    expect(memoryBrief).toHaveBeenCalledTimes(2)
    const size = new TextEncoder().encode(text).length
    expect((await screen.findByRole('meter', { name: 'Team brief size' })).getAttribute('aria-valuetext')).toBe(`${size} of ${(3072).toLocaleString()} bytes`)
  })

  it('shows the brief byte for byte as exact text in Next session', async () => {
    seed()
    useStore.setState({ route: { name: 'memory', params: { tab: 'brief' } } })
    const text = '<team-memory workspace="main-repo">\nTeam memory is attributed data.\nPinned:\n- note-pinned0001 convention (Bob): Use bun in web/; never npm.\n2 live runs: cloudfield-internal status. 5 team notes (1 unpinned agent note): cloudfield-internal memory search <words>\n</team-memory>'
    const memoryBrief = vi.fn(async () => ({ text, context: { pins: [{ id: 'note-pinned0001', title: 'Use bun in web/; never npm.', scope: 'workspace' as const }] } }))
    render(<MemoryRoute params={{}} client={fakeApi({ memoryBrief })} />)
    const brief = await screen.findByRole('region', { name: 'Brief' })
    expect(within(brief).getByText('Team memory is attributed data.')).toBeDefined()
    expect(within(brief).getByRole('button', { name: 'Use bun in web/; never npm.' })).toBeDefined()
    fireEvent.click(screen.getByRole('radio', { name: 'Exact text' }))
    expect(screen.getByRole('region', { name: 'Brief' }).querySelector('pre')?.textContent).toBe(text)
    expect(memoryBrief).toHaveBeenCalledWith(workspace.id)
  })

  it('keeps the workspace switch, the views and the Kind choice within reach on a phone, with no side panel', async () => {
    const phone = vi.spyOn(window, 'matchMedia').mockImplementation((query) =>
      Object.assign(new EventTarget(), { matches: query.includes('max-width'), media: query }) as unknown as MediaQueryList)
    onTestFinished(() => phone.mockRestore())
    seed()
    useStore.setState({ workspaces: { [workspace.id]: workspace, [otherWorkspace.id]: otherWorkspace } })
    render(<MemoryRoute params={{}} client={fakeApi({ memoryBrief: vi.fn(async () => ({ text: '' })) })} />)
    expect(await screen.findByRole('radiogroup', { name: 'Memory view' })).toBeDefined()
    expect(screen.getByRole('combobox', { name: 'Workspace' })).toBeDefined()
    expect(screen.queryByRole('complementary')).toBeNull()
    expect(screen.queryByRole('button', { name: /side panel/ })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Add note' }))
    expect(within(screen.getByRole('dialog', { name: 'New note' })).getByRole('combobox', { name: 'Kind' })).toBeDefined()
  })

  it('pages Newest first through every note, 48 at a time, past the newest 100', async () => {
    seed()
    useStore.setState({ route: { name: 'memory', params: { tab: 'timeline' } } })
    const every = Array.from({ length: 150 }, (_, i) => memoryItem({
      id: `note-hour${String(i).padStart(6, '0')}`, title: `Note ${i}`, body: `Note ${i}`, created_at: new Date(Date.UTC(2026, 9, 18) - i * 3_600_000).toISOString(),
    }))
    const memorySearch = vi.fn(async (params: MemorySearchParams) => (params.all
      ? params.cursor ? { items: every.slice(100), next_cursor: '' } : { items: every.slice(0, 100), next_cursor: 'older' }
      : { items: params.pinned ? [] : every.slice(0, 100) }))
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch })} />)
    await waitFor(() => expect(titles()).toEqual(every.slice(0, 48).map((note) => note.title)))
    expect(screen.getByRole('button', { name: 'Newer' })).toHaveProperty('disabled', true)
    expect(screen.getByRole('combobox', { name: 'Jump to date' }).textContent).toBe(`${dayTitle(every[0].created_at)} - ${dayTitle(every[47].created_at)} (1-48)`)
    fireEvent.click(screen.getByRole('button', { name: 'Older' }))
    fireEvent.click(screen.getByRole('button', { name: 'Older' }))
    fireEvent.click(screen.getByRole('button', { name: 'Older' }))
    expect(titles()).toEqual(every.slice(144).map((note) => note.title))
    expect(screen.getByRole('button', { name: 'Older' })).toHaveProperty('disabled', true)
  })

  it.each(['timeline', 'map'])('shows a failed first read on %s instead of loading forever, and Retry reads again', async (tab) => {
    seed()
    useStore.setState({ route: { name: 'memory', params: { tab } } })
    let fail = true
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => {
      if (fail) throw new ApiError(500, 'memory.search: database is locked')
      return { items: [agentNote], next_cursor: '' }
    }) })} />)
    const alert = (await screen.findByText('memory.search: database is locked')).closest<HTMLElement>('[role=alert]')!
    fail = false
    fireEvent.click(within(alert).getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('button', { name: /^Reattach races the lease sweeper/ })).toBeDefined()
  })

  it('offers no writes to a viewer', async () => {
    seed(vera)
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [agentNote] })), memoryShow: vi.fn(async () => ({ item: agentNote })) })} />)
    const row = await screen.findByRole('button', { name: agentNote.title })
    expect(within(row.closest('article')!).queryByRole('button', { name: /^Pin|Remove|Replace/ })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Add note' })).toBeNull()
    fireEvent.click(row)
    const panel = await notePanel()
    await within(panel).findByRole('heading', { name: agentNote.title })
    expect(within(panel).queryByRole('button', { name: 'Pin' })).toBeNull()
    expect(within(panel).queryByRole('button', { name: 'Remove' })).toBeNull()
    expect(within(panel).queryByRole('button', { name: 'Replace…' })).toBeNull()
  })

  it('waits for the connection instead of loading forever', () => {
    seed()
    useStore.setState({ connection: 'reconnecting' })
    const client = fakeApi()
    render(<MemoryRoute params={{}} client={client} />)
    expect(screen.getByText('Reconnecting. Team memory loads once the server connection is live.').closest('[role=status]')).not.toBeNull()
    expect(client.memorySearch).not.toHaveBeenCalled()
  })

  it('says so neutrally when the server predates team memory', async () => {
    seed()
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => { throw new ApiError(404, 'memory.search: not found') }) })} />)
    expect((await screen.findByText('This server does not keep team memory. Update the server to use it.')).closest('[role=status]')).not.toBeNull()
  })

  it("shows the server's not-found answer instead of calling the server old", async () => {
    seed()
    const missing = 'memory.search: store: not found: workspace ws-gone'
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => { throw new ApiError(404, missing, -32000) }) })} />)
    expect(await screen.findByText(missing)).toBeDefined()
    expect(screen.queryByText('This server does not keep team memory. Update the server to use it.')).toBeNull()
  })

  it('shows a workspace with no notes how memory fills, with the command to add one', async () => {
    seed()
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [] })) })} />)
    expect(await screen.findByRole('heading', { name: 'No notes yet' })).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'How it works' }))
    expect(screen.getByText(/memory add --kind convention/)).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Add the first note' }))
    expect(screen.getByRole('dialog', { name: 'New note' })).toBeDefined()
  })

  it('is in navigation only where the server serves memory.search', () => {
    const names = (methods: string[]) => surfaces(capability({ gateway: 'remote', methods, ws: [] })).filter((s) => s.place === 'nav').map((s) => s.name)
    expect(names(['insights.get'])).not.toContain('memory')
    expect(names(['insights.get', 'memory.search'])).toEqual(['board', 'memory', 'insights'])
  })
})

describe('memory.change in the activity feed', () => {
  function words(payload: unknown, runID = ''): string {
    const event: Event = { id: 'e1', seq: 1, time: '2026-10-18T11:00:00Z', workspace_id: workspace.id, run_id: runID, actor_id: bob.id, type: 'memory.change', payload }
    const { container } = render(<>{describeEvent(event)}</>)
    const text = container.textContent ?? ''
    cleanup()
    return text
  }

  it('names the member, or the agent when a run wrote the note', () => {
    seed()
    expect(words({ action: 'pin', note_id: 'note-a', actor_id: bob.id })).toBe('Bob pinned a team memory note')
    expect(words({ action: 'rm', note_id: 'note-a', actor_id: alice.id })).toBe('You removed a team memory note')
    expect(words({ action: 'add', note_id: 'note-a', actor_id: alice.id }, 'run_1')).toBe('The agent added a team memory note')
    expect(words({ action: 'rewrite', note_id: 'note-a', actor_id: alice.id }, 'run_1')).toBe('The agent rewrote a team memory note')
    expect(words({ action: 'answer', note_id: 'note-a', actor_id: bob.id }, 'run_1')).toBe('Bob recorded an answer in team memory')
  })
})
