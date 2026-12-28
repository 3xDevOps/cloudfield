import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { StrictMode } from 'react'
import { toast } from 'sonner'
import { Toaster } from '@/components/ui/toast'
import { api, ApiError, type Api } from '@/lib/api'
import type { MemoryAddResult, MemoryItem, MemorySearchParams } from '@/lib/types'
import { MemoryRoute } from '@/routes/memory'
import { undoMs } from '@/routes/memory/use-removal'
import { useStore } from '@/store'
import { alice, bob, fakeApi, memoryItem, workspace } from '@/test/fixtures'
import {
  agentNote, composer, filterBy, liveNotes, myPin, notePanel, outcome, replaced, rowOf, search, seedMemory as seed, titles, typeNote, workspacePin,
} from '@/test/memory'
import { atWindowWidth } from '@/test/viewport'

const title = (dock: ReturnType<typeof composer>) => dock.getByRole('textbox', { name: 'Title' }) as HTMLInputElement

function addNote() {
  const add = screen.getByRole('button', { name: 'Add note' })
  add.focus()
  fireEvent.click(add)
  return composer()
}

async function open(note: MemoryItem) {
  fireEvent.click(await screen.findByRole('button', { name: note.title }))
  const panel = await notePanel()
  await within(panel).findByRole('heading', { name: note.title })
  return within(panel)
}

describe('memory page writes', () => {
  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it("shows the server's refusal word for word and keeps the note to fix", async () => {
    seed()
    const refusal = 'memory.add: rejected, gitleaks rule github-pat at 0:22; remove the secret and retry'
    const answers: Record<string, unknown> = { 'memory.search': { items: liveNotes }, 'memory.brief': { text: '' }, 'agent.list': { agents: [] } }
    vi.stubGlobal('fetch', vi.fn(async (input: string) => {
      const method = input.split('/api/v1/')[1]
      if (method === 'memory.add') return { ok: false, status: 403, statusText: 'Forbidden', json: async () => ({ error: { code: -32001, message: refusal } }) }
      return { ok: true, status: 200, json: async () => answers[method] ?? {} }
    }))
    try {
      render(<MemoryRoute params={{}} client={api} />)
      await screen.findByRole('button', { name: 'Add note' })
      const dock = addNote()
      typeNote(dock, 'token ghp_example')
      fireEvent.click(dock.getByRole('button', { name: 'Add note' }))

      expect((await dock.findByRole('alert')).textContent).toBe(refusal)
      expect(title(dock).value).toBe('token ghp_example')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('adds a pinned note for the member only, and reports a refused pin as the server words it', async () => {
    seed()
    const budget = 'memory.add: note-new0000001 is stored but not pinned: memory.pin: your pinned member notes use 480 of 512 bytes; this note needs 92; unpin one first'
    const memoryAdd = vi.fn<Api['memoryAdd']>(async () => { throw new ApiError(409, budget, -32003) })
    const memorySearch = vi.fn(async () => ({ items: liveNotes }))
    const memoryBrief = vi.fn(async () => ({ text: '' }))
    render(<MemoryRoute params={{}} client={fakeApi({ memoryAdd, memorySearch, memoryBrief })} />)
    await screen.findByRole('button', { name: 'Add note' })
    const dock = addNote()
    expect(dock.getByRole('radio', { name: 'Decision' }).getAttribute('aria-checked')).toBe('true')
    fireEvent.click(within(dock.getByRole('radiogroup', { name: 'Kind' })).getByRole('radio', { name: 'Gotcha' }))
    typeNote(dock, 'Run make lint before pushing.\nThe hook catches what CI would.')
    fireEvent.click(dock.getByRole('checkbox', { name: "Only for my sessions' briefs" }))
    fireEvent.click(dock.getByRole('checkbox', { name: 'Pin' }))
    expect(dock.getByText('Your new sessions get its title in the brief. Everyone in the workspace can still read it.')).toBeDefined()
    const reads = memorySearch.mock.calls.length
    fireEvent.click(dock.getByRole('button', { name: 'Add note' }))

    expect((await dock.findByRole('alert')).textContent).toBe(budget)
    expect(memoryAdd).toHaveBeenCalledWith({
      workspace_id: workspace.id, kind: 'gotcha', text: 'Run make lint before pushing.\nThe hook catches what CI would.', scope: 'member', pin: true,
    })
    await waitFor(() => expect(memorySearch.mock.calls.length).toBe(reads + 2))
    expect(memoryBrief).toHaveBeenCalledTimes(2)
  })

  it('adds with the keyboard, says so in a toast and hands focus back to Add note', async () => {
    seed()
    const success = vi.spyOn(toast, 'success')
    const note = memoryItem({ id: 'note-new0000002', title: 'Ship on Fridays', body: 'Ship on Fridays' })
    let notes = [agentNote]
    const memoryAdd = vi.fn<Api['memoryAdd']>(async () => {
      notes = [note, agentNote]
      return { item: note }
    })
    render(<MemoryRoute params={{}} client={fakeApi({ memoryAdd, memorySearch: vi.fn(async () => ({ items: notes })) })} />)
    await screen.findByRole('list', { name: 'Notes' })
    const dock = addNote()
    expect(document.activeElement).toBe(title(dock))
    typeNote(dock, 'Ship on Fridays')
    expect(dock.getByText(`15 of ${(1024).toLocaleString()} bytes`)).toBeDefined()
    fireEvent.keyDown(title(dock), { key: 'Enter', ctrlKey: true })

    await waitFor(() => expect(success).toHaveBeenCalledWith('Note added', { description: note.title }))
    expect(screen.queryByRole('dialog', { name: 'New note' })).toBeNull()
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Add note' })))
    await waitFor(() => expect(titles()).toEqual([note.title, agentNote.title]))
  })

  it('finishes an add under StrictMode, as the development build mounts the composer', async () => {
    seed()
    const success = vi.spyOn(toast, 'success')
    const note = memoryItem({ id: 'note-new0000003', title: 'Ship on Fridays', body: 'Ship on Fridays' })
    const memoryAdd = vi.fn<Api['memoryAdd']>(async () => ({ item: note }))
    render(<StrictMode><MemoryRoute params={{}} client={fakeApi({ memoryAdd, memorySearch: vi.fn(async () => ({ items: [agentNote] })) })} /></StrictMode>)
    await screen.findByRole('list', { name: 'Notes' })
    const dock = addNote()
    typeNote(dock, note.body)
    fireEvent.click(dock.getByRole('button', { name: 'Add note' }))

    await waitFor(() => expect(success).toHaveBeenCalledWith('Note added', { description: note.title }))
    expect(screen.queryByRole('dialog', { name: 'New note' })).toBeNull()
  })

  it('shows what a stored add could not do as a warning toast', async () => {
    seed()
    const note = memoryItem({ id: 'note-new0000004', title: 'Ship on Fridays', body: 'Ship on Fridays' })
    const said = `Activity may not show that ${note.id} was added: bus down`
    const warning = vi.spyOn(toast, 'warning')
    const memoryAdd = vi.fn<Api['memoryAdd']>(async () => ({ item: note, warnings: [said, 'similar notes could not be listed: index busy'] }))
    render(<MemoryRoute params={{}} client={fakeApi({ memoryAdd, memorySearch: vi.fn(async () => ({ items: [agentNote] })) })} />)
    await screen.findByRole('list', { name: 'Notes' })
    const dock = addNote()
    typeNote(dock, note.body)
    fireEvent.click(dock.getByRole('button', { name: 'Add note' }))

    await waitFor(() => expect(warning.mock.calls).toEqual([[said], [`${note.id}: similar notes could not be listed: index busy`]]))
  })

  it('shows an add warning as a toast when the composer closed before the add answered', async () => {
    seed()
    const note = memoryItem({ id: 'note-new0000005', title: 'Ship on Fridays', body: 'Ship on Fridays' })
    const said = `Activity may not show that ${note.id} was added: bus down`
    const warning = vi.spyOn(toast, 'warning')
    const adding = Promise.withResolvers<MemoryAddResult>()
    const memoryAdd = vi.fn<Api['memoryAdd']>(() => adding.promise)
    render(<MemoryRoute params={{}} client={fakeApi({ memoryAdd, memorySearch: vi.fn(async () => ({ items: [agentNote] })) })} />)
    await screen.findByRole('list', { name: 'Notes' })
    const dock = addNote()
    typeNote(dock, note.body)
    fireEvent.click(dock.getByRole('button', { name: 'Add note' }))
    await waitFor(() => expect(memoryAdd).toHaveBeenCalled())
    fireEvent.click(dock.getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('dialog', { name: 'New note' })).toBeNull()

    await act(async () => adding.resolve({ item: note, warnings: [said] }))
    await waitFor(() => expect(warning).toHaveBeenCalledWith(said))
  })

  it('says a duplicate is already kept and opens it, and Escape cancels the composer', async () => {
    seed()
    const success = vi.spyOn(toast, 'success')
    const memoryAdd = vi.fn<Api['memoryAdd']>(async () => ({ item: agentNote, duplicate: true }))
    render(<MemoryRoute params={{}} client={fakeApi({ memoryAdd, memorySearch: vi.fn(async () => ({ items: [agentNote] })), memoryShow: vi.fn(async () => ({ item: agentNote })) })} />)
    await screen.findByRole('list', { name: 'Notes' })
    const dock = addNote()
    typeNote(dock, agentNote.body)
    fireEvent.click(dock.getByRole('button', { name: 'Add note' }))
    await waitFor(() => expect(success).toHaveBeenCalledWith('Already kept', { description: agentNote.title }))
    expect(await within(await notePanel()).findByRole('heading', { name: agentNote.title })).toBeDefined()

    const again = addNote()
    fireEvent.keyDown(title(again), { key: 'Escape' })
    expect(screen.queryByRole('dialog', { name: 'New note' })).toBeNull()
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Add note' })))
  })

  it('opens a note with its facts, where it came from and its history', async () => {
    seed()
    // Written in the same second as the note it replaces: only the server's order tells them apart.
    const replacement = memoryItem({ id: 'note-newer00001', title: 'Use bun in web/ and docs/.', created_at: agentNote.created_at })
    const shown = { ...agentNote, superseded_by: replacement.id, invalid_at: agentNote.created_at }
    const older = { ...replaced, superseded_by: shown.id }
    const memoryShow = vi.fn<Api['memoryShow']>(async (_, id) => (id === shown.id
      ? { item: shown, chain: [older, replacement] }
      : { item: replacement, chain: [older, shown] }))
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [agentNote] })), memoryShow })} />)
    const panel = await open(agentNote)
    const facts = within(document.querySelector<HTMLElement>('dl[aria-label="Facts"]')!)
    expect(facts.getByText('You')).toBeDefined()
    expect(facts.getByText('1a2b3c4d5e6f')).toBeDefined()
    expect(facts.getByText('internal/scheduler/lease.go')).toBeDefined()
    expect(facts.getByRole('link', { name: 'PR #312 (merged)' })).toBeDefined()
    expect(facts.getByText(agentNote.id)).toBeDefined()

    fireEvent.click(panel.getByRole('button', { name: /Fix the reattach race/ }))
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_1' } })
    useStore.setState({ route: { name: 'memory', params: {} } })

    const chain = within(panel.getByRole('list', { name: 'Supersede chain' }))
    expect(chain.getAllByRole('listitem').map((li) => li.querySelector('button, [aria-current]')?.textContent)).toEqual([older.title, agentNote.title, replacement.title])
    fireEvent.click(chain.getByRole('button', { name: replacement.title }))
    expect(await within(await notePanel()).findByRole('heading', { name: replacement.title })).toBeDefined()
    expect(memoryShow).toHaveBeenLastCalledWith(workspace.id, replacement.id)
  })

  it('pins and unpins a note from its detail', async () => {
    seed()
    const pinned = { ...agentNote, pinned_by: alice.id, pinned_by_name: 'Alice', pinned_at: '2026-10-18T14:00:00Z' }
    const memoryPin = vi.fn<Api['memoryPin']>(async () => ({ item: pinned }))
    const memoryUnpin = vi.fn<Api['memoryUnpin']>(async () => ({ item: agentNote }))
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [agentNote] })), memoryShow: vi.fn(async () => ({ item: agentNote })), memoryPin, memoryUnpin })} />)
    const panel = await open(agentNote)

    fireEvent.click(panel.getByRole('button', { name: 'Pin' }))
    expect(await panel.findByText('Pinned by you')).toBeDefined()
    expect(memoryPin).toHaveBeenCalledWith(workspace.id, agentNote.id, undefined)
    fireEvent.click(panel.getByRole('button', { name: 'Unpin' }))
    fireEvent.keyDown(await panel.findByRole('button', { name: 'More ways to pin' }), { key: 'Enter' })
    expect(screen.getByRole('menuitem', { name: 'Pin for me only' })).toBeDefined()
    expect(memoryUnpin).toHaveBeenCalledWith(workspace.id, agentNote.id)
  })

  it('pins a row in its own scope and keeps it in its fold', async () => {
    seed()
    const mine = { ...myPin, pinned_by: undefined, pinned_by_name: undefined, pinned_at: undefined }
    const pinned = { ...agentNote, pinned_by: alice.id, pinned_by_name: 'Alice', pinned_at: '2026-10-18T14:00:00Z' }
    let notes = [workspacePin, mine, agentNote]
    const memoryPin = vi.fn<Api['memoryPin']>(async () => {
      notes = [workspacePin, pinned, mine]
      return { item: pinned }
    })
    const memorySearch = vi.fn(async () => ({ items: notes }))
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch, memoryPin })} />)
    await screen.findByRole('list', { name: 'Notes' })
    expect(within(rowOf(mine.title)).getByRole('button', { name: 'Pin for your new sessions' })).toBeDefined()
    expect(within(rowOf(workspacePin.title)).getByRole('button', { name: 'Unpin' })).toBeDefined()

    fireEvent.click(within(rowOf(agentNote.title)).getByRole('button', { name: 'Pin for every new session' }))
    await waitFor(() => expect(within(rowOf(agentNote.title)).getByRole('button', { name: 'Unpin' })).toBeDefined())
    expect(memoryPin).toHaveBeenCalledWith(workspace.id, agentNote.id)
    expect(titles()).toEqual([workspacePin.title, agentNote.title, mine.title])
  })

  it('re-reads the filter on screen when a row pin lands after the viewer moved on', async () => {
    seed()
    let finish: (result: { item: MemoryItem }) => void = () => {}
    const memoryPin = vi.fn<Api['memoryPin']>(() => new Promise((resolve) => { finish = resolve }))
    const memorySearch = vi.fn(async (params: MemorySearchParams) => search(params))
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch, memoryPin })} />)
    await screen.findByRole('list', { name: 'Notes' })
    fireEvent.click(within(rowOf(agentNote.title)).getByRole('button', { name: 'Pin for every new session' }))
    filterBy('Outcome')
    await waitFor(() => expect(titles()).toEqual([outcome.title]))

    const reads = memorySearch.mock.calls.length
    await act(async () => finish({ item: { ...agentNote, pinned_by: alice.id, pinned_at: '2026-10-18T14:00:00Z' } }))
    await waitFor(() => expect(memorySearch.mock.calls.length).toBe(reads + 4))
    expect(memorySearch.mock.calls[reads][0]).toMatchObject({ kind: 'outcome' })
    await waitFor(() => expect(screen.getByRole('list', { name: 'Notes' }).closest('[aria-busy]')?.getAttribute('aria-busy')).toBe('false'))
    expect(titles()).toEqual([outcome.title])
  })

  it('moves focus to the next note, across folds, when its detail removes it', async () => {
    seed()
    const memoryRm = vi.fn<Api['memoryRm']>(async (_, id) => ({ ids: [id] }))
    const memorySearch = vi.fn(async () => ({ items: [workspacePin, agentNote, outcome] }))
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch, memoryShow: vi.fn(async (_, id) => ({ item: [workspacePin, agentNote, outcome].find((n) => n.id === id)! })), memoryRm })} />)
    const panel = await open(agentNote)
    fireEvent.click(panel.getByRole('button', { name: 'Remove' }))
    expect(document.activeElement).toBe(screen.getByRole('button', { name: outcome.title }))

    const last = await open(outcome)
    fireEvent.click(last.getByRole('button', { name: 'Remove' }))
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: workspacePin.title })))
  })

  it('shows a refused row pin in full as a toast', async () => {
    seed()
    const refusal = 'memory.pin: pinned workspace notes use 980 of 1024 bytes; this note needs 120; unpin one first'
    const error = vi.spyOn(toast, 'error')
    const memoryPin = vi.fn<Api['memoryPin']>(async () => { throw new ApiError(409, refusal, -32003) })
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [agentNote] })), memoryPin })} />)
    await screen.findByRole('list', { name: 'Notes' })
    fireEvent.click(within(rowOf(agentNote.title)).getByRole('button', { name: 'Pin for every new session' }))
    await waitFor(() => expect(error).toHaveBeenCalledWith(refusal))
  })

  it('shows what a stored row pin or unpin could not do as a warning toast', async () => {
    seed()
    const warning = vi.spyOn(toast, 'warning')
    const memoryPin = vi.fn<Api['memoryPin']>(async () => ({ item: { ...agentNote, pinned_at: '2026-10-19T02:00:00Z' }, warnings: [`Activity may not show that ${agentNote.id} was pinned: bus down`] }))
    const memoryUnpin = vi.fn<Api['memoryUnpin']>(async () => ({ item: workspacePin, warnings: [`Activity may not show that ${workspacePin.id} was unpinned: bus down`] }))
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [workspacePin, agentNote] })), memoryPin, memoryUnpin })} />)
    await screen.findByRole('list', { name: 'Notes' })
    fireEvent.click(within(rowOf(agentNote.title)).getByRole('button', { name: 'Pin for every new session' }))
    await waitFor(() => expect(warning).toHaveBeenCalledWith(`Activity may not show that ${agentNote.id} was pinned: bus down`))
    fireEvent.click(within(rowOf(workspacePin.title)).getByRole('button', { name: /^Unpin/ }))
    await waitFor(() => expect(warning).toHaveBeenCalledWith(`Activity may not show that ${workspacePin.id} was unpinned: bus down`))
  })

  it('shows what a stored pin from the detail could not do beside its buttons', async () => {
    seed()
    const said = `Activity may not show that ${agentNote.id} was pinned: bus down`
    const memoryPin = vi.fn<Api['memoryPin']>(async () => ({ item: { ...agentNote, pinned_at: '2026-10-19T02:00:00Z', pinned_by: alice.id, pinned_by_name: alice.display_name }, warnings: [said] }))
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [agentNote] })), memoryShow: vi.fn(async () => ({ item: agentNote })), memoryPin })} />)
    const panel = await open(agentNote)
    fireEvent.click(panel.getByRole('button', { name: 'Pin' }))
    const status = await panel.findByRole('status')
    expect(status.textContent).toBe(`Pinned ${said}`)
    expect(panel.getByRole('button', { name: 'Unpin' })).toBeDefined()
  })

  it('drops a pin warning when another note of the chain is opened in the detail', async () => {
    seed()
    const older = { ...replaced, superseded_by: agentNote.id }
    const memoryShow = vi.fn<Api['memoryShow']>(async (_, id) => ({ item: id === older.id ? older : agentNote, chain: [older, agentNote] }))
    const memoryPin = vi.fn<Api['memoryPin']>(async () => ({ item: { ...agentNote, pinned_at: '2026-10-19T02:00:00Z', pinned_by: alice.id, pinned_by_name: alice.display_name },
      warnings: [`Activity may not show that ${agentNote.id} was pinned: bus down`] }))
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [agentNote] })), memoryShow, memoryPin })} />)
    const panel = await open(agentNote)
    fireEvent.click(panel.getByRole('button', { name: 'Pin' }))
    await panel.findByRole('status')
    fireEvent.click(within(panel.getByRole('list', { name: 'Supersede chain' })).getByRole('button', { name: older.title }))
    const opened = within(await notePanel())
    await opened.findByRole('heading', { name: older.title })
    expect(opened.queryByRole('status')).toBeNull()
  })

  it('shows a pin warning as a toast when the detail closed before the pin answered', async () => {
    seed()
    const said = `Activity may not show that ${agentNote.id} was pinned: bus down`
    const warning = vi.spyOn(toast, 'warning')
    const pinning = Promise.withResolvers<Awaited<ReturnType<Api['memoryPin']>>>()
    const memoryPin = vi.fn<Api['memoryPin']>(() => pinning.promise)
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [agentNote] })), memoryShow: vi.fn(async () => ({ item: agentNote })), memoryPin })} />)
    const panel = await open(agentNote)
    fireEvent.click(panel.getByRole('button', { name: 'Pin' }))
    fireEvent.click(screen.getByRole('button', { name: 'Close note' }))
    await waitFor(() => expect(screen.queryByRole('complementary', { name: 'Note' })).toBeNull())
    await act(async () => pinning.resolve({ item: { ...agentNote, pinned_at: '2026-10-19T02:00:00Z' }, warnings: [said] }))
    await waitFor(() => expect(warning).toHaveBeenCalledWith(said))
  })

  it('pins a member-scope note for the pinning member only, as cloudfield memory pin does', async () => {
    seed()
    const mine = { ...myPin, pinned_by: undefined, pinned_by_name: undefined, pinned_at: undefined }
    const memoryPin = vi.fn<Api['memoryPin']>(async () => ({ item: myPin }))
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [mine] })), memoryShow: vi.fn(async () => ({ item: mine })), memoryPin })} />)
    const panel = await open(mine)
    const only = panel.getByRole('button', { name: 'Pin for me only' })
    expect(panel.queryByRole('button', { name: 'Pin' })).toBeNull()
    fireEvent.click(only)
    expect(await panel.findAllByText('Pinned for you')).toHaveLength(2)
    expect(memoryPin).toHaveBeenCalledWith(workspace.id, mine.id, 'member')
  })

  it("shows a refused pin in the detail as the server's text", async () => {
    seed()
    const refusal = 'memory.pin: pinned workspace notes use 980 of 1024 bytes; this note needs 120; unpin one first'
    const memoryPin = vi.fn<Api['memoryPin']>(async () => { throw new ApiError(409, refusal, -32003) })
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [agentNote] })), memoryShow: vi.fn(async () => ({ item: agentNote })), memoryPin })} />)
    const panel = await open(agentNote)
    fireEvent.click(panel.getByRole('button', { name: 'Pin' }))
    expect((await panel.findByRole('alert')).textContent).toBe(refusal)
  })

  it('removes a note only once the undo window closes, and Undo keeps it', async () => {
    seed()
    const memoryRm = vi.fn<Api['memoryRm']>(async () => ({ ids: [agentNote.id] }))
    const memorySearch = vi.fn(async () => ({ items: [workspacePin, agentNote] }))
    render(<><MemoryRoute params={{}} client={fakeApi({ memorySearch, memoryShow: vi.fn(async () => ({ item: agentNote })), memoryRm })} /><Toaster /></>)
    let panel = await open(agentNote)

    vi.useFakeTimers({ shouldAdvanceTime: true })
    fireEvent.click(panel.getByRole('button', { name: 'Remove' }))
    expect(titles()).toEqual([workspacePin.title])
    expect(await screen.findByText('Note removed')).toBeDefined()
    act(() => vi.advanceTimersByTime(undoMs - 100))
    expect(memoryRm).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Undo' }))
    await waitFor(() => expect(titles()).toEqual([workspacePin.title, agentNote.title]))
    act(() => vi.advanceTimersByTime(undoMs))
    expect(memoryRm).not.toHaveBeenCalled()

    panel = await open(agentNote)
    fireEvent.click(panel.getByRole('button', { name: 'Remove' }))
    expect(screen.queryByRole('complementary', { name: 'Note' })).toBeNull()
    const reads = memorySearch.mock.calls.length
    await act(async () => vi.advanceTimersByTime(undoMs))
    expect(memoryRm).toHaveBeenCalledWith(workspace.id, agentNote.id)
    await waitFor(() => expect(memorySearch.mock.calls.length).toBeGreaterThan(reads))
    expect(titles()).toEqual([workspacePin.title])
  })

  it('keeps a note whose text is added again while its removal waits', async () => {
    seed()
    const memoryRm = vi.fn<Api['memoryRm']>(async (_, id) => ({ ids: [id] }))
    const memoryAdd = vi.fn<Api['memoryAdd']>(async () => ({ item: agentNote, duplicate: true }))
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [workspacePin, agentNote] })), memoryShow: vi.fn(async () => ({ item: agentNote })), memoryAdd, memoryRm })} />)
    const panel = await open(agentNote)

    vi.useFakeTimers({ shouldAdvanceTime: true })
    fireEvent.click(panel.getByRole('button', { name: 'Remove' }))
    const dock = addNote()
    typeNote(dock, agentNote.body)
    await act(async () => fireEvent.click(dock.getByRole('button', { name: 'Add note' })))

    await waitFor(() => expect(titles()).toEqual([workspacePin.title, agentNote.title]))
    await act(async () => vi.advanceTimersByTime(undoMs))
    expect(memoryRm).not.toHaveBeenCalled()
  })

  it('sends a waiting removal at once on a second removal or on leaving the page', async () => {
    seed()
    const memoryRm = vi.fn<Api['memoryRm']>(async (_, id) => ({ ids: [id] }))
    const notes = [workspacePin, agentNote, outcome]
    const { unmount } = render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: notes })), memoryShow: vi.fn(async (_, id) => ({ item: notes.find((n) => n.id === id)! })), memoryRm })} />)
    fireEvent.click((await open(agentNote)).getByRole('button', { name: 'Remove' }))
    fireEvent.click((await open(outcome)).getByRole('button', { name: 'Remove' }))
    expect(memoryRm).toHaveBeenCalledTimes(1)
    expect(memoryRm).toHaveBeenLastCalledWith(workspace.id, agentNote.id)
    unmount()
    expect(memoryRm).toHaveBeenCalledTimes(2)
    expect(memoryRm).toHaveBeenLastCalledWith(workspace.id, outcome.id)
  })

  it('keeps a removed note gone and shows what its removal could not do as a warning toast', async () => {
    seed()
    const said = `Activity may not show that ${agentNote.id} was removed: bus down`
    const warning = vi.spyOn(toast, 'warning')
    const error = vi.spyOn(toast, 'error')
    const memoryRm = vi.fn<Api['memoryRm']>(async () => ({ ids: [agentNote.id], warnings: [said] }))
    const notes = [workspacePin, agentNote, outcome]
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: notes })), memoryShow: vi.fn(async (_, id) => ({ item: notes.find((n) => n.id === id)! })), memoryRm })} />)
    fireEvent.click((await open(agentNote)).getByRole('button', { name: 'Remove' }))
    fireEvent.click((await open(outcome)).getByRole('button', { name: 'Remove' }))
    await waitFor(() => expect(warning).toHaveBeenCalledWith(said))
    expect(error).not.toHaveBeenCalled()
    expect(memoryRm).toHaveBeenCalledOnce()
    expect(titles()).toEqual([workspacePin.title])
  })

  it('brings back a note whose removal the server refused, with its words', async () => {
    seed()
    const refusal = 'memory.rm: note-agent00001 is not yours to remove'
    const error = vi.spyOn(toast, 'error')
    const memoryRm = vi.fn<Api['memoryRm']>(async () => { throw new ApiError(403, refusal, -32001) })
    const notes = [workspacePin, agentNote, outcome]
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: notes })), memoryShow: vi.fn(async (_, id) => ({ item: notes.find((n) => n.id === id)! })), memoryRm })} />)
    fireEvent.click((await open(agentNote)).getByRole('button', { name: 'Remove' }))
    fireEvent.click((await open(outcome)).getByRole('button', { name: 'Remove' }))
    await waitFor(() => expect(error).toHaveBeenCalledWith(refusal))
    expect(titles()).toEqual([workspacePin.title, agentNote.title])
  })

  it('replaces a note from its detail with one pre-filled from it, then opens the replacement', async () => {
    seed()
    const success = vi.spyOn(toast, 'success')
    const note = { ...agentNote, scope: 'member' as const }
    const text = 'Reattach races the lease sweeper\nTake the lease, then read the container state, then sweep.'
    const replacement = memoryItem({ id: 'note-replace001', kind: 'gotcha', scope: 'member', title: 'Reattach races the lease sweeper', body: text })
    const memoryAdd = vi.fn<Api['memoryAdd']>(async () => ({ item: replacement }))
    const memoryShow = vi.fn<Api['memoryShow']>(async (_, id) => (id === note.id ? { item: note } : { item: replacement, chain: [{ ...note, superseded_by: replacement.id }] }))
    const memorySearch = vi.fn(async () => ({ items: [note] }))
    const memoryBrief = vi.fn(async () => ({ text: '' }))
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch, memoryShow, memoryAdd, memoryBrief })} />)
    fireEvent.click((await open(note)).getByRole('button', { name: 'Replace…' }))

    const dock = composer('Replace note')
    expect(dock.getByRole('radio', { name: 'Gotcha' }).getAttribute('aria-checked')).toBe('true')
    expect(title(dock).value).toBe('Reattach races the lease sweeper')
    expect((dock.getByRole('textbox', { name: 'Details' }) as HTMLTextAreaElement).value).toBe('Take the lease before reading the container state.')
    expect((dock.getByLabelText('Files') as HTMLTextAreaElement).value).toBe('internal/scheduler/reattach.go\ninternal/scheduler/lease.go')
    expect(dock.getByRole('checkbox', { name: "Only for my sessions' briefs" }).getAttribute('aria-checked')).toBe('true')

    typeNote(dock, text)
    fireEvent.change(dock.getByLabelText('Files'), { target: { value: ' internal/scheduler/reattach.go \n\n internal/scheduler/sweep.go\n' } })
    const reads = memorySearch.mock.calls.length
    fireEvent.keyDown(dock.getByLabelText('Files'), { key: 'Enter', metaKey: true })

    await waitFor(() => expect(memoryShow).toHaveBeenLastCalledWith(workspace.id, replacement.id))
    expect(memoryAdd).toHaveBeenCalledWith({
      workspace_id: workspace.id, kind: 'gotcha', text, files: ['internal/scheduler/reattach.go', 'internal/scheduler/sweep.go'], supersedes: note.id, scope: 'member',
    })
    expect(screen.queryByRole('dialog', { name: 'Replace note' })).toBeNull()
    expect(success).toHaveBeenCalledWith('Note replaced', { description: replacement.title })
    await waitFor(() => expect(memorySearch.mock.calls.length).toBeGreaterThan(reads))
    expect(memoryBrief).toHaveBeenCalledTimes(2)
  })

  it('only re-reads when a cancelled replacement finishes saving', async () => {
    seed()
    const replacement = memoryItem({ id: 'note-replace002', title: 'Replaced text', body: 'Replaced text' })
    let finish: (result: MemoryAddResult) => void = () => {}
    const memoryAdd = vi.fn<Api['memoryAdd']>(() => new Promise((resolve) => { finish = resolve }))
    const memorySearch = vi.fn(async () => ({ items: [workspacePin, agentNote] }))
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch, memoryShow: vi.fn(async (_, id) => ({ item: id === agentNote.id ? agentNote : workspacePin })), memoryAdd })} />)
    fireEvent.click((await open(agentNote)).getByRole('button', { name: 'Replace…' }))
    fireEvent.click(composer('Replace note').getByRole('button', { name: 'Replace note' }))
    await waitFor(() => expect(memoryAdd).toHaveBeenCalled())
    fireEvent.click(composer('Replace note').getByRole('button', { name: 'Cancel' }))
    await open(workspacePin)

    const reads = memorySearch.mock.calls.length
    await act(async () => finish({ item: replacement }))
    expect(within(await notePanel()).getByRole('heading', { name: workspacePin.title })).toBeDefined()
    await waitFor(() => expect(memorySearch.mock.calls.length).toBeGreaterThan(reads))
  })

  it("replaces an outcome note as a decision, keeps a pinned note's pin and scope, and shows a refusal word for word", async () => {
    seed()
    const pinned = { ...outcome, scope: 'member' as const, pinned_by: alice.id, pinned_by_name: 'Alice', pinned_at: '2026-10-18T12:00:00Z' }
    const refusal = 'memory.add: file 1 is 600 bytes; a cited path holds at most 512'
    const memoryAdd = vi.fn<Api['memoryAdd']>(async () => { throw new ApiError(400, refusal, -32602) })
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [pinned] })), memoryShow: vi.fn(async () => ({ item: pinned })), memoryAdd })} />)
    fireEvent.click((await open(pinned)).getByRole('button', { name: 'Replace…' }))

    const dock = composer('Replace note')
    expect(dock.getByRole('radio', { name: 'Decision' }).getAttribute('aria-checked')).toBe('true')
    expect(dock.queryByRole('checkbox', { name: 'Pin' })).toBeNull()
    const onlyMe = dock.getByRole('checkbox', { name: "Only for my sessions' briefs" }) as HTMLButtonElement
    expect(onlyMe.getAttribute('aria-checked')).toBe('true')
    expect(onlyMe.disabled).toBe(true)
    expect(dock.getByText("The pin moves to the replacement, at the note's scope.")).toBeDefined()
    fireEvent.click(dock.getByRole('button', { name: 'Files' }))
    const long = `web/${'x'.repeat(596)}`
    fireEvent.change(dock.getByLabelText('Files'), { target: { value: long } })
    fireEvent.click(dock.getByRole('button', { name: 'Replace note' }))

    expect((await dock.findByRole('alert')).textContent).toBe(refusal)
    expect(memoryAdd).toHaveBeenCalledWith({ workspace_id: workspace.id, kind: 'decision', text: pinned.body, files: [long], supersedes: pinned.id, scope: 'member' })
    expect((dock.getByLabelText('Files') as HTMLTextAreaElement).value).toBe(long)
  })

  it("offers a collaborator no action on another member's member note, and every action on a workspace note", async () => {
    seed(bob)
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [myPin, workspacePin] })), memoryShow: vi.fn(async (_, id) => ({ item: id === myPin.id ? myPin : workspacePin })) })} />)
    await screen.findByRole('list', { name: 'Notes' })
    expect(within(rowOf(myPin.title)).queryByRole('button', { name: /^(Pin|Unpin)/ })).toBeNull()
    expect(within(rowOf(workspacePin.title)).getByRole('button', { name: 'Unpin' })).toBeDefined()
    const theirs = await open(myPin)
    expect(theirs.queryByRole('button', { name: /^(Pin|Unpin|Replace|Remove)/ })).toBeNull()
    const shared = await open(workspacePin)
    for (const name of ['Unpin', 'Replace…', 'Remove']) expect(shared.getByRole('button', { name })).toBeDefined()
  })

  it('offers a collaborator every action on a member note written by the account merged into theirs', async () => {
    seed(bob)
    useStore.setState({ mergedInto: { mem_bob_old: bob.id } })
    const merged = memoryItem({ id: 'note-merged0001', scope: 'member', author_id: 'mem_bob_old', author_name: 'Bob (laptop)' })
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [merged] })), memoryShow: vi.fn(async () => ({ item: merged })) })} />)
    await screen.findByRole('list', { name: 'Notes' })
    expect(within(rowOf(merged.title)).getByRole('button', { name: 'Pin for your new sessions' })).toBeDefined()
    const panel = await open(merged)
    for (const name of ['Pin for me only', 'Replace…', 'Remove']) expect(panel.getByRole('button', { name })).toBeDefined()
  })

  it("names the pinner when an admin replaces another member's pinned member note", async () => {
    seed()
    const bobs = { ...myPin, pinned_by: bob.id, pinned_by_name: 'Bob', author_id: bob.id, author_name: 'Bob' }
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [bobs] })), memoryShow: vi.fn(async () => ({ item: bobs })) })} />)
    fireEvent.click((await open(bobs)).getByRole('button', { name: 'Replace…' }))
    expect(composer('Replace note').getByRole('checkbox', { name: "Only for Bob's sessions' briefs" }).getAttribute('aria-checked')).toBe('true')
  })

  it("offers a collaborator Pin but not Pin for me only on a teammate's workspace note", async () => {
    seed(bob)
    const theirs = memoryItem({ id: 'note-shared0001', author_id: alice.id, author_name: 'Alice' })
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [theirs] })), memoryShow: vi.fn(async () => ({ item: theirs })) })} />)
    const panel = await open(theirs)
    expect(panel.getByRole('button', { name: 'Pin' })).toBeDefined()
    expect(panel.queryByRole('button', { name: 'More ways to pin' })).toBeNull()
    expect(panel.queryByRole('button', { name: 'Pin for me only' })).toBeNull()
  })

  it('offers neither pin nor replace on a superseded note', async () => {
    seed()
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [replaced] })), memoryShow: vi.fn(async () => ({ item: replaced })) })} />)
    await screen.findByRole('list', { name: 'Notes' })
    expect(within(rowOf(replaced.title)).queryByRole('button', { name: /^Pin/ })).toBeNull()
    const panel = await open(replaced)
    expect(panel.getByRole('button', { name: 'Remove' })).toBeDefined()
    expect(panel.queryByRole('button', { name: 'Replace…' })).toBeNull()
    expect(panel.queryByRole('button', { name: /^Pin/ })).toBeNull()
  })

  it("names the member another member's personal pin is for", async () => {
    seed()
    const bobs = memoryItem({ id: 'note-bobpin0001', scope: 'member', author_id: bob.id, author_name: 'Bob', pinned_by: bob.id, pinned_by_name: 'Bob', pinned_at: '2026-10-18T10:00:00Z' })
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [bobs] })), memoryShow: vi.fn(async () => ({ item: bobs })) })} />)
    const panel = await open(bobs)
    expect(panel.getAllByText('Pinned for Bob')).toHaveLength(2)
    expect(panel.queryByText('Pinned for me')).toBeNull()
  })

  it('opens a pin from Next session in the side panel, showing the panel the viewer hid, and Escape hands focus back to the pin', async () => {
    seed()
    useStore.setState({ route: { name: 'memory', params: { tab: 'brief' } }, sidePanelOpen: false })
    const text = `<team-memory workspace="main-repo">\nPinned:\n- ${workspacePin.id} convention (Bob): ${workspacePin.title}\n</team-memory>`
    const memoryBrief = vi.fn(async () => ({ text, context: { pins: [{ id: workspacePin.id, title: workspacePin.title, scope: 'workspace' as const }] } }))
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [workspacePin] })), memoryShow: vi.fn(async () => ({ item: workspacePin })), memoryBrief })} />)
    const pin = await within(await screen.findByRole('region', { name: 'Brief' })).findByRole('button', { name: workspacePin.title })
    pin.focus()
    fireEvent.click(pin)
    const heading = await within(await notePanel()).findByRole('heading', { name: workspacePin.title })
    expect(useStore.getState().sidePanelOpen).toBe(true)
    await waitFor(() => expect(document.activeElement).toBe(heading))
    fireEvent.keyDown(heading, { key: 'Escape' })
    expect(document.activeElement).toBe(pin)
  })

  it('takes focus into the open note, and Escape closes it and hands focus back to its row', async () => {
    seed()
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [agentNote, outcome] })), memoryShow: vi.fn(async () => ({ item: agentNote })) })} />)
    const row = await screen.findByRole('button', { name: agentNote.title })
    row.focus()
    fireEvent.click(row)
    const heading = await within(await notePanel()).findByRole('heading', { name: agentNote.title })
    await waitFor(() => expect(document.activeElement).toBe(heading))
    fireEvent.keyDown(heading, { key: 'Escape' })
    expect(screen.queryByRole('complementary', { name: 'Note' })).toBeNull()
    expect(document.activeElement).toBe(screen.getByRole('button', { name: agentNote.title }))
  })

  it('moves focus past every copy of a removed note grouped by file', async () => {
    seed()
    const both = memoryItem({ id: 'note-both000001', title: 'Cites two files', files: ['a/one.go', 'b/two.go'] })
    const last = memoryItem({ id: 'note-last000001', title: 'Cites the second file', files: ['b/two.go'], created_at: '2026-10-17T09:00:00Z' })
    const notes = [both, last]
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: notes })), memoryShow: vi.fn(async (_, id) => ({ item: notes.find((n) => n.id === id)! })), memoryRm: vi.fn(async (_, id) => ({ ids: [id] })) })} />)
    fireEvent.keyDown(await screen.findByRole('button', { name: 'Group by Kind' }), { key: 'Enter' })
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'File' }))
    await waitFor(() => expect(screen.getAllByRole('button', { name: both.title })).toHaveLength(2))
    fireEvent.click(screen.getAllByRole('button', { name: both.title })[0])
    const panel = within(await notePanel())
    fireEvent.click(await panel.findByRole('button', { name: 'Remove' }))
    expect(document.activeElement).toBe(screen.getByRole('button', { name: last.title }))
  })

  it('takes the Undo toast away with the page, since leaving sends the removal', async () => {
    seed()
    const memoryRm = vi.fn<Api['memoryRm']>(async (_, id) => ({ ids: [id] }))
    const { rerender } = render(<><Toaster /><MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [workspacePin, agentNote] })), memoryShow: vi.fn(async () => ({ item: agentNote })), memoryRm })} /></>)
    fireEvent.click((await open(agentNote)).getByRole('button', { name: 'Remove' }))
    expect(await screen.findByText('Note removed')).toBeDefined()
    const dismiss = vi.spyOn(toast, 'dismiss')
    rerender(<><Toaster /></>)
    expect(memoryRm).toHaveBeenCalledWith(workspace.id, agentNote.id)
    expect(dismiss).toHaveBeenCalled()
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Undo' })).toBeNull())
  })

  it('keeps the draft when a click lands outside the composer', async () => {
    seed()
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [agentNote] })) })} />)
    await screen.findByRole('list', { name: 'Notes' })
    typeNote(addNote(), 'Half a thought')
    await act(async () => new Promise((resolve) => setTimeout(resolve, 0)))
    fireEvent.pointerDown(document.body)
    fireEvent.click(document.body)
    expect(title(composer())).toHaveProperty('value', 'Half a thought')
  })

  it('opens a note as a dialog where the window leaves the notes no room for the side panel', async () => {
    seed()
    atWindowWidth(900)
    render(<MemoryRoute params={{}} client={fakeApi({ memorySearch: vi.fn(async () => ({ items: [agentNote] })), memoryShow: vi.fn(async () => ({ item: agentNote })) })} />)
    fireEvent.click(await screen.findByRole('button', { name: agentNote.title }))
    expect(await within(await screen.findByRole('dialog', { name: 'Note' })).findByRole('heading', { name: agentNote.title })).toBeDefined()
    expect(screen.queryByRole('complementary')).toBeNull()
    expect(screen.queryByRole('button', { name: /side panel/ })).toBeNull()
  })
})
