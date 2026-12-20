import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { EditorView } from '@codemirror/view'
import { preloadChunks } from '@/components/lazy-chunk'
import { ApiError } from '@/lib/api'
import type { FileRead } from '@/lib/types'
import { FilesRoute } from '@/routes/files'
import { useStore } from '@/store'
import { filesKey, homeKey } from '@/store/files'
import { fakeApi, run, serverInfo, workspace } from '@/test/fixtures'

const key = filesKey(workspace.id, 'run_1', 'main.go')
const revision = (content: string, rev: string): FileRead => ({ content, truncated: false, binary: false, size: content.length, revision: rev, writable: true })
const banner = 'This file changed on disk since you started editing.'
const shownText = () => EditorView.findFromDOM(document.querySelector<HTMLElement>('.cm-editor')!)?.state.doc.toString()

beforeAll(() => preloadChunks())

beforeEach(() => {
  useStore.getState().resetFiles()
  useStore.setState({ capabilities: { gateway: 'server', methods: ['files.tree'], ws: [] }, workspaces: {}, runs: {}, identityKey: null, filesScope: 'run:run_1', activeWorkspace: workspace.id })
  useStore.getState().setWorkspaces([workspace])
  useStore.getState().setRuns([run()])
})

function api(entries = ['main.go', 'logo.png', 'guide.md']) {
  return fakeApi({
    filesTree: vi.fn(async () => ({ entries: entries.map((name) => ({ name, kind: 'file' as const, size: 1 })) })),
    filesRead: vi.fn(async ({ path }) => revision(path === 'guide.md' ? '# Guide\n' : 'package main\n', 'r1')),
    filesWrite: vi.fn(async ({ content }) => revision(content, 'r3')),
  })
}

async function open(client: ReturnType<typeof api>, name = 'main.go') {
  fireEvent.click(await screen.findByRole('treeitem', { name }))
  await waitFor(() => expect(useStore.getState().documents[filesKey(workspace.id, 'run_1', name)]?.loading).toBe(false))
  return client
}

async function edited() {
  const client = api()
  render(<FilesRoute params={{}} client={client} />)
  await open(client)
  act(() => useStore.getState().updateDraft(key, 'package main\nmine\n'))
  return client
}

function changeOnDisk(client: ReturnType<typeof api>) {
  vi.mocked(client.filesRead).mockResolvedValue(revision('package main\ntheirs\n', 'r2'))
  act(() => useStore.getState().invalidateRun('run_1'))
}

describe('A file that changed on disk', () => {
  it('reloads without asking when there are no unsaved edits', async () => {
    const client = api()
    render(<FilesRoute params={{}} client={client} />)
    await open(client)
    changeOnDisk(client)
    await waitFor(() => expect(shownText()).toBe('package main\ntheirs\n'))
    expect(screen.queryByText(banner)).toBeNull()
  })

  it('asks before anything overwrites unsaved edits, and Save mine saves them over the newer revision', async () => {
    const client = await edited()
    changeOnDisk(client)
    expect(await screen.findByText(banner)).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Save' })).toBeNull()
    fireEvent.keyDown(document.querySelector('.cm-content')!, { key: 's', ctrlKey: true })
    expect(client.filesWrite).not.toHaveBeenCalled()
    expect(shownText()).toBe('package main\nmine\n')

    fireEvent.click(screen.getByRole('button', { name: 'Save mine' }))
    await waitFor(() => expect(client.filesWrite).toHaveBeenCalledWith(expect.objectContaining({ content: 'package main\nmine\n', revision: 'r2' })))
    await waitFor(() => expect(screen.queryByText(banner)).toBeNull())
    expect(useStore.getState().drafts[key]).toBeUndefined()
  })

  it('shows the refusal of a save that lost a race, and discards the edits only after a confirm', async () => {
    const client = await edited()
    vi.mocked(client.filesWrite).mockRejectedValueOnce(new ApiError(409, 'files.write: revision r1 is stale; the file is now r2'))
    vi.mocked(client.filesRead).mockResolvedValue(revision('package main\ntheirs\n', 'r2'))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(await screen.findByText('files.write: revision r1 is stale; the file is now r2')).toBeDefined()
    expect(screen.getByText(banner)).toBeDefined()
    expect(screen.queryByRole('alert')).toBeNull()
    await waitFor(() => expect(client.filesRead).toHaveBeenCalledTimes(2))

    fireEvent.click(await screen.findByRole('button', { name: 'Discard mine' }))
    fireEvent.click(within(await screen.findByRole('alertdialog', { name: 'Discard your edits?' })).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(useStore.getState().drafts[key]?.content).toBe('package main\nmine\n')

    fireEvent.click(screen.getByRole('button', { name: 'Discard mine' }))
    fireEvent.click(within(await screen.findByRole('alertdialog', { name: 'Discard your edits?' })).getByRole('button', { name: 'Discard edits' }))
    await waitFor(() => expect(shownText()).toBe('package main\ntheirs\n'))
    expect(useStore.getState().drafts[key]).toBeUndefined()
    expect(screen.queryByText(banner)).toBeNull()
  })

  it('compares side by side on a wide pane and in one column on a narrow one, editing the draft', async () => {
    const width = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 900, 600))
    const client = await edited()
    changeOnDisk(client)
    fireEvent.click(await screen.findByRole('button', { name: 'Compare' }))
    const mine = await screen.findByRole('textbox', { name: 'Your edits' })
    expect(screen.getByRole('textbox', { name: 'On disk' }).getAttribute('contenteditable')).toBe('false')
    expect(document.querySelector('.cm-mergeView')).not.toBeNull()
    act(() => EditorView.findFromDOM(mine.closest<HTMLElement>('.cm-editor')!)!.dispatch({ changes: { from: 0, insert: 'x' } }))
    expect(useStore.getState().drafts[key]?.content).toBe('xpackage main\nmine\n')

    fireEvent.click(screen.getByRole('button', { name: 'Close compare' }))
    width.mockReturnValue(new DOMRect(0, 0, 400, 600))
    fireEvent.click(screen.getByRole('button', { name: 'Compare' }))
    await screen.findByRole('textbox', { name: 'Your edits' })
    expect(document.querySelector('.cm-mergeView')).toBeNull()
    expect(document.querySelector('.cm-deletedChunk')?.textContent).toContain('theirs')
    width.mockRestore()
  })
})

describe('Unsaved edits to a file the agent deleted', () => {
  const gone = 'files.read: main.go: checkout was removed'
  const mine = 'package main\nmine\n'

  async function refused(client: ReturnType<typeof api>, save: string) {
    vi.mocked(client.filesWrite).mockRejectedValueOnce(new ApiError(409, 'files.write: revision r1 is stale'))
    vi.mocked(client.filesRead).mockRejectedValue(new ApiError(404, gone))
    fireEvent.click(screen.getByRole('button', { name: save }))
    if (save === 'Commit…') fireEvent.click(within(await screen.findByRole('dialog', { name: 'Commit to main' })).getByRole('button', { name: 'Commit' }))
    expect(await screen.findByText(gone)).toBeDefined()
    if (save === 'Commit…') fireEvent.click(within(screen.getByRole('dialog', { name: 'Commit to main' })).getByRole('button', { name: 'Cancel' }))
  }

  it('keeps the draft in the editor, shows why, and Save mine writes it as a new file', async () => {
    const client = await edited()
    await refused(client, 'Save')
    expect(screen.getByText(banner)).toBeDefined()
    expect(shownText()).toBe(mine)
    expect(screen.getByRole('button', { name: 'Compare' }).getAttribute('aria-disabled')).toBe('true')

    fireEvent.click(screen.getByRole('button', { name: 'Save mine' }))
    await waitFor(() => expect(client.filesWrite).toHaveBeenLastCalledWith(expect.objectContaining({ run_id: 'run_1', path: 'main.go', content: mine, revision: '' })))
    await waitFor(() => expect(useStore.getState().drafts[key]).toBeUndefined())
    expect(screen.queryByText(banner)).toBeNull()
    expect(shownText()).toBe(mine)
  })

  it('discards the draft and then shows the read’s error', async () => {
    const client = await edited()
    await refused(client, 'Save')
    fireEvent.click(screen.getByRole('button', { name: 'Discard mine' }))
    fireEvent.click(within(await screen.findByRole('alertdialog', { name: 'Discard your edits?' })).getByRole('button', { name: 'Discard edits' }))
    await waitFor(() => expect(useStore.getState().drafts[key]).toBeUndefined())
    expect((await screen.findByRole('alert')).textContent).toBe(gone)
    expect(document.querySelector('.cm-editor')).toBeNull()
  })

  it('keeps the draft over a reread that is no longer text, and will not save over it', async () => {
    const client = await edited()
    vi.mocked(client.filesRead).mockResolvedValue({ content: '', truncated: false, binary: true, size: 9, revision: '', writable: false })
    act(() => useStore.getState().invalidateRun('run_1'))
    expect(await screen.findByText('The file on disk is not text.')).toBeDefined()
    expect(shownText()).toBe(mine)
    expect(screen.getByRole('button', { name: 'Save mine' }).getAttribute('aria-disabled')).toBe('true')
    fireEvent.click(screen.getByRole('button', { name: 'Save mine' }))
    expect(client.filesWrite).not.toHaveBeenCalled()
  })

  it('commits it as a new file on the base branch', async () => {
    useStore.setState({ filesScope: `base:${workspace.id}` })
    const client = api()
    render(<FilesRoute params={{}} client={client} />)
    fireEvent.click(await screen.findByRole('treeitem', { name: 'main.go' }))
    const baseKey = filesKey(workspace.id, '', 'main.go')
    await waitFor(() => expect(useStore.getState().documents[baseKey]?.loading).toBe(false))
    act(() => useStore.getState().updateDraft(baseKey, mine))
    await refused(client, 'Commit…')
    expect(shownText()).toBe(mine)

    fireEvent.click(screen.getByRole('button', { name: 'Commit mine…' }))
    fireEvent.click(within(await screen.findByRole('dialog', { name: 'Commit to main' })).getByRole('button', { name: 'Commit' }))
    await waitFor(() => expect(client.filesWrite).toHaveBeenLastCalledWith({ workspace_id: workspace.id, path: 'main.go', content: mine, revision: '' }))
    await waitFor(() => expect(useStore.getState().drafts[baseKey]).toBeUndefined())
  })

  it('saves it as a new file in My files', async () => {
    useStore.setState({ capabilities: { gateway: 'server', methods: ['home.tree'], ws: [] }, filesScope: 'home' })
    const client = fakeApi({
      homeTree: vi.fn(async () => ({ entries: [{ name: 'notes.txt', kind: 'file' as const, size: 1 }] })),
      homeRead: vi.fn(async () => revision('notes\n', 'r1')),
      homeWrite: vi.fn(async ({ content }) => revision(content, 'r3')),
    })
    render(<FilesRoute params={{}} client={client} />)
    fireEvent.click(await screen.findByRole('treeitem', { name: 'notes.txt' }))
    await waitFor(() => expect(useStore.getState().documents[homeKey('notes.txt')]?.loading).toBe(false))
    act(() => useStore.getState().updateDraft(homeKey('notes.txt'), 'notes\nmine\n'))
    vi.mocked(client.homeWrite).mockRejectedValueOnce(new ApiError(409, 'home.write: notes.txt changed since it was read'))
    vi.mocked(client.homeRead).mockRejectedValue(new ApiError(404, 'home.read: notes.txt does not exist'))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(await screen.findByText('home.read: notes.txt does not exist')).toBeDefined()
    expect(shownText()).toBe('notes\nmine\n')

    fireEvent.click(screen.getByRole('button', { name: 'Save mine' }))
    await waitFor(() => expect(client.homeWrite).toHaveBeenLastCalledWith({ path: 'notes.txt', content: 'notes\nmine\n', revision: '' }))
    await waitFor(() => expect(useStore.getState().drafts[homeKey('notes.txt')]).toBeUndefined())
  })
})

describe('Discard mine', () => {
  it('ignores Go to file while it asks, and closes when another file is shown', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['file-search'] }, capabilities: { gateway: 'server', methods: ['files.tree', 'files.search'], ws: [] } })
    const client = await edited()
    await open(client, 'guide.md')
    fireEvent.mouseDown(screen.getByRole('tab', { name: /main\.go/ }))
    changeOnDisk(client)
    fireEvent.click(await screen.findByRole('button', { name: 'Discard mine' }))
    const ask = await screen.findByRole('alertdialog', { name: 'Discard your edits?' })
    fireEvent.keyDown(within(ask).getByRole('button', { name: 'Cancel' }), { key: 'p', ctrlKey: true })
    expect(screen.queryByRole('dialog', { name: 'Go to file' })).toBeNull()

    act(() => useStore.getState().setActiveFileKey(filesKey(workspace.id, 'run_1', 'guide.md')))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(useStore.getState().drafts[key]?.content).toBe('package main\nmine\n')
  })
})

describe('The editor header', () => {
  it('shows Save only with unsaved edits, Find only for text, and Ctrl+S saves', async () => {
    const client = api()
    render(<FilesRoute params={{}} client={client} />)
    await open(client)
    const header = within(screen.getByRole('article').querySelector('header')!)
    expect(header.queryByRole('button', { name: 'Save' })).toBeNull()
    expect(header.getByRole('button', { name: 'Find and replace' })).toBeDefined()
    act(() => useStore.getState().updateDraft(key, 'package main\nedited\n'))
    expect(header.getByRole('button', { name: 'Save' })).toBeDefined()
    expect(screen.getByRole('tab', { name: /main\.go/ }).querySelector('[aria-label="Unsaved changes"]')).not.toBeNull()
    fireEvent.keyDown(document.querySelector('.cm-content')!, { key: 's', ctrlKey: true })
    await waitFor(() => expect(client.filesWrite).toHaveBeenCalledWith(expect.objectContaining({ content: 'package main\nedited\n', revision: 'r1' })))
    await waitFor(() => expect(header.queryByRole('button', { name: 'Save' })).toBeNull())

    fireEvent.click(screen.getByRole('treeitem', { name: 'logo.png' }))
    await waitFor(() => expect(header.queryByRole('button', { name: 'Find and replace' })).toBeNull())
  })

  it('puts the viewer controls in the header row beside the path', async () => {
    const client = api()
    render(<FilesRoute params={{}} client={client} />)
    await open(client, 'guide.md')
    const header = within(screen.getByRole('article').querySelector('header')!)
    expect(await header.findByRole('tab', { name: 'Source' })).toBeDefined()
    expect(header.getByTitle('guide.md').textContent).toBe('guide.md')
  })

  it('opens a single-clicked file as a preview the next one replaces, and keeps it on double click', async () => {
    // Chromium's scrollIntoView returns a promise.
    vi.mocked(Element.prototype.scrollIntoView).mockReturnValue(Promise.resolve() as never)
    const client = api()
    render(<FilesRoute params={{}} client={client} />)
    await open(client)
    expect(screen.getByRole('tab', { name: /main\.go/ }).className).toContain('italic')
    await open(client, 'guide.md')
    expect(screen.queryByRole('tab', { name: /main\.go/ })).toBeNull()

    fireEvent.doubleClick(screen.getByRole('tab', { name: /guide\.md/ }))
    expect(screen.getByRole('tab', { name: /guide\.md/ }).className).not.toContain('italic')
    fireEvent.doubleClick(screen.getByRole('treeitem', { name: 'main.go' }))
    await screen.findByRole('tab', { name: /main\.go/ })
    expect(screen.getAllByRole('tab', { name: /\.(md|go)/ })).toHaveLength(2)

    fireEvent(screen.getByRole('tab', { name: /main\.go/ }), new MouseEvent('auxclick', { bubbles: true, button: 1 }))
    await waitFor(() => expect(screen.queryByRole('tab', { name: /main\.go/ })).toBeNull())
  })
})
