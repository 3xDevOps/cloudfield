import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { EditorView } from '@codemirror/view'
import { preloadChunks } from '@/components/lazy-chunk'
import { ApiError } from '@/lib/api'
import type { FileRead } from '@/lib/types'
import { FilesRoute } from '@/routes/files'
import { useStore } from '@/store'
import { filesKey } from '@/store/files'
import { fakeApi, run, workspace } from '@/test/fixtures'

const key = filesKey(workspace.id, 'run_1', 'main.go')
const revision = (content: string, rev: string): FileRead => ({ content, truncated: false, binary: false, size: content.length, revision: rev, writable: true })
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
    expect(screen.queryByText('This file changed on disk.')).toBeNull()
  })

  it('asks before anything overwrites unsaved edits, and Keep mine saves them over the newer revision', async () => {
    const client = await edited()
    changeOnDisk(client)
    expect(await screen.findByText('This file changed on disk.')).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Save' })).toBeNull()
    fireEvent.keyDown(document.querySelector('.cm-content')!, { key: 's', ctrlKey: true })
    expect(client.filesWrite).not.toHaveBeenCalled()
    expect(shownText()).toBe('package main\nmine\n')

    fireEvent.click(screen.getByRole('button', { name: 'Keep mine' }))
    await waitFor(() => expect(client.filesWrite).toHaveBeenCalledWith(expect.objectContaining({ content: 'package main\nmine\n', revision: 'r2' })))
    await waitFor(() => expect(screen.queryByText('This file changed on disk.')).toBeNull())
    expect(useStore.getState().drafts[key]).toBeUndefined()
  })

  it('shows the refusal of a save that lost a race, and loads the file on disk only after a confirm', async () => {
    const client = await edited()
    vi.mocked(client.filesWrite).mockRejectedValueOnce(new ApiError(409, 'files.write: revision r1 is stale; the file is now r2'))
    vi.mocked(client.filesRead).mockResolvedValue(revision('package main\ntheirs\n', 'r2'))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(await screen.findByText('files.write: revision r1 is stale; the file is now r2')).toBeDefined()
    expect(screen.getByText('This file changed on disk.')).toBeDefined()
    expect(screen.queryByRole('alert')).toBeNull()
    await waitFor(() => expect(client.filesRead).toHaveBeenCalledTimes(2))

    fireEvent.click(await screen.findByRole('button', { name: 'Load theirs' }))
    fireEvent.click(within(await screen.findByRole('alertdialog', { name: 'Load the file on disk?' })).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(useStore.getState().drafts[key]?.content).toBe('package main\nmine\n')

    fireEvent.click(screen.getByRole('button', { name: 'Load theirs' }))
    fireEvent.click(within(await screen.findByRole('alertdialog', { name: 'Load the file on disk?' })).getByRole('button', { name: 'Load theirs' }))
    await waitFor(() => expect(shownText()).toBe('package main\ntheirs\n'))
    expect(useStore.getState().drafts[key]).toBeUndefined()
    expect(screen.queryByText('This file changed on disk.')).toBeNull()
  })

  it('compares side by side on a wide pane and in one column on a narrow one, editing the draft', async () => {
    const width = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({ width: 900, height: 600 } as DOMRect)
    const client = await edited()
    changeOnDisk(client)
    fireEvent.click(await screen.findByRole('button', { name: 'Compare' }))
    const mine = await screen.findByRole('textbox', { name: 'Your edits' })
    expect(screen.getByRole('textbox', { name: 'On disk' }).getAttribute('contenteditable')).toBe('false')
    expect(document.querySelector('.cm-mergeView')).not.toBeNull()
    act(() => EditorView.findFromDOM(mine.closest<HTMLElement>('.cm-editor')!)!.dispatch({ changes: { from: 0, insert: 'x' } }))
    expect(useStore.getState().drafts[key]?.content).toBe('xpackage main\nmine\n')

    fireEvent.click(screen.getByRole('button', { name: 'Compare' }))
    width.mockReturnValue({ width: 400, height: 600 } as DOMRect)
    fireEvent.click(screen.getByRole('button', { name: 'Compare' }))
    await screen.findByRole('textbox', { name: 'Your edits' })
    expect(document.querySelector('.cm-mergeView')).toBeNull()
    expect(document.querySelector('.cm-deletedChunk')?.textContent).toContain('theirs')
    width.mockRestore()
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
