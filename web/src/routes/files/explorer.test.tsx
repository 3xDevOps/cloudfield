import { act, createEvent, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { unzipSync, strFromU8 } from 'fflate'
import { preloadChunks } from '@/components/lazy-chunk'
import { Toaster } from '@/components/ui/toast'
import { ApiError } from '@/lib/api'
import type { FileRead, FileTreeEntry } from '@/lib/types'
import { FilesRoute } from '@/routes/files'
import { useStore } from '@/store'
import { homeKey } from '@/store/files'
import { fakeApi } from '@/test/fixtures'
import { atViewport } from '@/test/viewport'

const dir = (name: string): FileTreeEntry => ({ name, kind: 'dir', size: 0 })
const file = (name: string, locked = false): FileTreeEntry => ({ name, kind: 'file', size: 1, locked })

const home = (): Record<string, FileTreeEntry[]> => ({
  '': [dir('notes'), file('.netrc', true), { name: 'shortcut', kind: 'link', size: 9 }, file('todo.md')],
  notes: [file('plan.md')],
})
let listings = home()

function homeApi(overrides: Parameters<typeof fakeApi>[0] = {}) {
  return fakeApi({
    homeTree: vi.fn(async (path: string) => ({ entries: listings[path] ?? [] })),
    homeRead: vi.fn(async () => ({ content: 'text\n', truncated: false, binary: false, size: 5, revision: 'r1', writable: true })),
    ...overrides,
  })
}

const tree = () => within(screen.getByRole('tree'))
const row = (name: string | RegExp) => tree().getByRole('treeitem', { name })
const toolbar = () => within(screen.getByRole('toolbar', { name: 'File actions' }))

async function openHome(client: ReturnType<typeof homeApi>) {
  render(<FilesRoute params={{}} client={client} />)
  await tree().findByRole('treeitem', { name: 'todo.md' })
}

async function menu(name: string): Promise<string[]> {
  await userEvent.click(tree().getByRole('button', { name: `Actions for ${name}` }))
  return (await screen.findAllByRole('menuitem')).map((item) => item.textContent ?? '')
}

const choose = (item: string | RegExp) => userEvent.click(screen.getByRole('menuitem', { name: item }))

function saves() {
  const saved: Array<{ name: string; blob: Blob }> = []
  let blob = new Blob()
  Object.assign(URL, { createObjectURL: (made: Blob) => ((blob = made), 'blob:files'), revokeObjectURL: () => {} })
  const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
    saved.push({ name: this.download, blob })
  })
  onTestFinished(() => click.mockRestore())
  return saved
}

beforeAll(() => preloadChunks())

beforeEach(() => {
  listings = home()
  useStore.getState().resetFiles()
  useStore.setState({ capabilities: { gateway: 'server', methods: ['home.tree'], ws: [] }, workspaces: {}, runs: {}, identityKey: null, filesScope: null })
})

afterEach(() => vi.restoreAllMocks())

describe('My files', () => {
  it('lists the whole home under the toolbar and gives each kind of row its own actions', async () => {
    const client = homeApi()
    await openHome(client)

    expect(client.homeTree).toHaveBeenCalledWith('')
    expect(screen.getByRole('tree', { name: 'My files' })).toBeDefined()
    expect(toolbar().getAllByRole('button').map((button) => button.getAttribute('aria-label'))).toEqual(['New file', 'New folder', 'Upload', 'Download', 'Refresh', 'Collapse all'])
    expect(toolbar().getByRole('button', { name: 'Download' }).getAttribute('aria-disabled')).toBe('true')
    expect(row(/^\.netrc ?Credential file$/)).toBeDefined()
    expect(row(/^Symlink ?shortcut$/)).toBeDefined()

    expect(await menu('notes')).toEqual(['New file', 'New folder', 'Upload files…', 'Upload folder…', 'Download as zip', 'RenameF2', 'Move to…', 'Copy path', 'DeleteDel'])
    await userEvent.keyboard('{Escape}')
    expect(await menu('todo.md')).toEqual(['Open', 'Download', 'RenameF2', 'Move to…', 'Copy path', 'DeleteDel'])
    await userEvent.keyboard('{Escape}')
    expect(await menu('.netrc')).toEqual(['Copy path', 'DeleteDel'])
    await userEvent.keyboard('{Escape}')
    expect(await menu('shortcut')).toEqual(['RenameF2', 'Move to…', 'Copy path', 'DeleteDel'])
    await userEvent.keyboard('{Escape}')

    fireEvent.contextMenu(row('todo.md'))
    expect(await screen.findByRole('menuitem', { name: 'Download' })).toBeDefined()
    await userEvent.keyboard('{Escape}')

    fireEvent.click(row(/^Symlink ?shortcut$/))
    expect(client.homeRead).not.toHaveBeenCalled()
    expect(screen.queryByRole('article')).toBeNull()
  })

  it('rereads every open folder on Refresh', async () => {
    const client = homeApi()
    await openHome(client)
    fireEvent.click(row('notes'))
    await tree().findByRole('treeitem', { name: 'plan.md' })
    vi.mocked(client.homeTree).mockClear()

    fireEvent.click(toolbar().getByRole('button', { name: 'Refresh' }))
    await waitFor(() => expect(vi.mocked(client.homeTree).mock.calls.map(([path]) => path).sort()).toEqual(['', 'notes']))
  })

  it('downloads a file through the browser, saying so while it is fetched', async () => {
    const fetched = Promise.withResolvers<{ content_base64: string; size: number }>()
    const client = homeApi({ homeDownload: vi.fn(() => fetched.promise) })
    const saved = saves()
    await openHome(client)

    await menu('todo.md')
    await choose('Download')
    expect(within(await screen.findByRole('status')).getByText('Downloading todo.md')).toBeDefined()
    fetched.resolve({ content_base64: btoa('hi\n'), size: 3 })
    await waitFor(() => expect(saved.map(({ name, blob }) => [name, blob.size])).toEqual([['todo.md', 3]]))
    expect(client.homeDownload).toHaveBeenCalledWith('todo.md')
    await waitFor(() => expect(screen.queryByRole('status')).toBeNull())
  })

  it('zips a selected folder and file from the toolbar, leaving the credential file out', async () => {
    listings.notes = [file('plan.md'), file('.env', true)]
    const client = homeApi({ homeDownload: vi.fn(async (path: string) => ({ content_base64: btoa(`<${path}>`), size: 1 })) })
    const saved = saves()
    await openHome(client)

    fireEvent.click(row('notes'))
    fireEvent.click(row('todo.md'), { ctrlKey: true })
    fireEvent.click(toolbar().getByRole('button', { name: 'Download' }))
    await waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0]!.name).toBe('files.zip')
    const zip = unzipSync(new Uint8Array(await saved[0]!.blob.arrayBuffer()))
    expect(Object.fromEntries(Object.entries(zip).map(([name, bytes]) => [name, strFromU8(bytes)]))).toEqual({ 'notes/plan.md': '<notes/plan.md>', 'todo.md': '<todo.md>' })
    expect(client.homeDownload).not.toHaveBeenCalledWith('notes/.env')
  })

  it('refuses a zip over the stated limit before downloading anything', async () => {
    listings.notes = [{ name: 'disk.img', kind: 'file', size: 300 * 2 ** 20 }]
    const client = homeApi()
    render(<Toaster />)
    await openHome(client)

    await menu('notes')
    await choose('Download as zip')
    expect(await screen.findByText('These files are over the 256 MiB a zip download holds. Download fewer at a time.')).toBeDefined()
    expect(client.homeDownload).not.toHaveBeenCalled()
  })

  it('shows the server refusal when a credential file is opened', async () => {
    const refusal = 'home.read: .netrc is a credential file; read it in the Environment terminal'
    const client = homeApi({ homeRead: vi.fn(async () => Promise.reject(new ApiError(403, refusal))) })
    await openHome(client)

    fireEvent.click(row(/^\.netrc ?Credential file$/))
    expect((await screen.findByRole('alert')).textContent).toBe(refusal)
  })
})

describe('Selection and keyboard', () => {
  it('moves through visible rows with the arrows, folds with Left and Right, and keeps one tab stop', async () => {
    await openHome(homeApi())
    const notes = row('notes')
    expect(tree().getAllByRole('treeitem').filter((item) => item.tabIndex === 0)).toEqual([notes])

    notes.focus()
    await userEvent.keyboard('{ArrowRight}')
    await tree().findByRole('treeitem', { name: 'plan.md' })
    expect(notes.getAttribute('aria-expanded')).toBe('true')
    await userEvent.keyboard('{ArrowRight}')
    expect(document.activeElement).toBe(row('plan.md'))
    expect(row('plan.md').getAttribute('aria-selected')).toBe('true')
    await userEvent.keyboard('{ArrowLeft}')
    expect(document.activeElement).toBe(notes)
    await userEvent.keyboard('{Shift>}{ArrowDown}{ArrowDown}{/Shift}')
    expect(tree().getAllByRole('treeitem').filter((item) => item.getAttribute('aria-selected') === 'true').map((item) => item.dataset.path)).toEqual(['notes', 'notes/plan.md', '.netrc'])
    expect(toolbar().getByRole('button', { name: 'Download' }).getAttribute('aria-disabled')).toBeNull()

    await userEvent.keyboard('{Escape}')
    expect(tree().queryAllByRole('treeitem', { selected: true })).toEqual([])
    await userEvent.keyboard('{End}')
    expect(document.activeElement).toBe(row('todo.md'))
    expect(tree().getAllByRole('treeitem').filter((item) => item.tabIndex === 0)).toEqual([row('todo.md')])
  })
})

describe('Naming', () => {
  it('creates a file where it will sit and opens it', async () => {
    const client = homeApi()
    await openHome(client)

    await menu('notes')
    await choose('New file')
    const field = await tree().findByRole('textbox', { name: 'New file name' })
    await waitFor(() => expect(document.activeElement).toBe(field))
    expect(row('notes').getAttribute('aria-expanded')).toBe('true')

    await userEvent.type(field, 'a/b{Enter}')
    expect((await tree().findByRole('alert')).textContent).toBe('A name cannot contain /.')
    expect(client.homeWrite).not.toHaveBeenCalled()

    await userEvent.clear(field)
    await userEvent.type(field, 'ideas.md{Enter}')
    await waitFor(() => expect(client.homeWrite).toHaveBeenCalledWith({ path: 'notes/ideas.md', content: '', revision: '' }))
    expect(within(await screen.findByRole('article')).getByText('~/notes/ideas.md', { selector: 'p' })).toBeDefined()
    expect(tree().queryByRole('textbox')).toBeNull()
  })

  it('names in the selected folder from the toolbar, keeps the server refusal, and Escape gives the folder the keyboard back', async () => {
    const client = homeApi({ homeMkdir: vi.fn(async () => Promise.reject(new ApiError(409, 'home.mkdir: plans already exists'))) })
    await openHome(client)

    fireEvent.click(row('notes'))
    fireEvent.click(toolbar().getByRole('button', { name: 'New folder' }))
    const field = await tree().findByRole('textbox', { name: 'New folder name' })
    await userEvent.type(field, 'plans{Enter}')
    expect((await tree().findByRole('alert')).textContent).toBe('plans already exists')
    expect(client.homeMkdir).toHaveBeenCalledWith('notes/plans')
    expect(tree().getByRole('textbox', { name: 'New folder name' })).toBeDefined()

    await userEvent.keyboard('{Escape}')
    expect(tree().queryByRole('textbox')).toBeNull()
    await waitFor(() => expect(document.activeElement).toBe(row('notes')))
  })

  it('renames with F2, the stem selected, and the open tab follows with its draft', async () => {
    const client = homeApi()
    await openHome(client)
    fireEvent.click(row('todo.md'))
    await waitFor(() => expect(useStore.getState().documents[homeKey('todo.md')]?.loading).toBe(false))
    act(() => useStore.getState().updateDraft(homeKey('todo.md'), 'edited\n'))

    row('todo.md').focus()
    await userEvent.keyboard('{F2}')
    const field = (await tree().findByRole('textbox', { name: 'New name for todo.md' })) as HTMLInputElement
    expect([field.value, field.selectionStart, field.selectionEnd]).toEqual(['todo.md', 0, 4])

    listings[''] = [dir('notes'), file('done.md')]
    await userEvent.keyboard('done{Enter}')
    await waitFor(() => expect(client.homeRename).toHaveBeenCalledWith('todo.md', 'done.md'))
    await waitFor(() => expect(document.activeElement).toBe(row('done.md')))

    const state = useStore.getState()
    expect(state.fileTabs.map((tab) => tab.path)).toEqual(['done.md'])
    expect(state.activeFileKey).toBe(homeKey('done.md'))
    expect(state.drafts[homeKey('done.md')]?.content).toBe('edited\n')
    expect(state.documents[homeKey('todo.md')]).toBeUndefined()
    expect(client.homeRead).toHaveBeenCalledTimes(1)
  })

  it('settles a save on the file it was renamed to while the save was in flight', async () => {
    const written = Promise.withResolvers<FileRead>()
    const client = homeApi({ homeWrite: vi.fn(() => written.promise) })
    await openHome(client)
    fireEvent.click(row('todo.md'))
    await waitFor(() => expect(useStore.getState().documents[homeKey('todo.md')]?.loading).toBe(false))
    act(() => useStore.getState().updateDraft(homeKey('todo.md'), 'edited\n'))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(client.homeWrite).toHaveBeenCalledWith({ path: 'todo.md', content: 'edited\n', revision: 'r1' }))

    act(() => useStore.getState().movePath(homeKey('todo.md'), homeKey('done.md')))
    expect(useStore.getState().drafts[homeKey('done.md')]?.saving).toBe(true)
    written.resolve({ content: 'edited\n', truncated: false, binary: false, size: 7, revision: 'r2', writable: true })

    await waitFor(() => expect(useStore.getState().drafts).toEqual({}))
    const state = useStore.getState()
    expect(state.documents[homeKey('done.md')]).toMatchObject({ content: 'edited\n', revision: 'r2' })
    expect(state.documents[homeKey('todo.md')]).toBeUndefined()
  })
})

describe('My files on a phone', () => {
  it('swaps the tree and the editor in place, and names a row without leaving the tree', async () => {
    atViewport(412, { pointer: 'coarse' })
    await openHome(homeApi())
    expect(toolbar().getAllByRole('button').map((button) => button.getAttribute('aria-label'))).toEqual(['New file', 'New folder', 'Upload files', 'Refresh'])
    fireEvent.click(row('todo.md'))
    const viewer = await screen.findByRole('article')
    expect(screen.queryByRole('complementary', { name: 'Files' })).toBeNull()

    fireEvent.click(within(viewer).getByRole('button', { name: 'Browse' }))
    const files = within(screen.getByRole('complementary', { name: 'Files' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    await userEvent.click(files.getByRole('button', { name: 'Actions for notes' }))
    await choose(/^Rename/)
    const field = await files.findByRole('textbox', { name: 'New name for notes' })
    await waitFor(() => expect(document.activeElement).toBe(field))
    await userEvent.keyboard('{Escape}')
    expect(files.queryByRole('textbox')).toBeNull()

    fireEvent.click(files.getByRole('button', { name: 'Back to todo.md' }))
    expect(screen.queryByRole('complementary', { name: 'Files' })).toBeNull()
    expect(screen.getByRole('article')).toBe(viewer)
  })
})

describe('Delete', () => {
  it('asks first, says what is lost, then closes the tabs under the folder', async () => {
    const client = homeApi()
    vi.mocked(client.homeRemove).mockRejectedValueOnce(new ApiError(503, 'home.remove: permission denied'))
    await openHome(client)
    fireEvent.click(row('notes'))
    fireEvent.click(await tree().findByRole('treeitem', { name: 'plan.md' }))
    await waitFor(() => expect(useStore.getState().documents[homeKey('notes/plan.md')]?.loading).toBe(false))
    act(() => useStore.getState().updateDraft(homeKey('notes/plan.md'), 'edited\n'))

    row('notes').focus()
    await userEvent.keyboard('{Delete}')
    const dialog = within(await screen.findByRole('alertdialog', { name: 'Delete notes?' }))
    expect(dialog.getByText('~/notes')).toBeDefined()
    expect(dialog.getByText(/and everything in it will be deleted\./)).toBeDefined()
    expect(dialog.getByText('An open file in it has unsaved edits, which will be discarded.')).toBeDefined()
    expect(client.homeRemove).not.toHaveBeenCalled()

    fireEvent.click(dialog.getByRole('button', { name: 'Delete' }))
    expect((await dialog.findByRole('alert')).textContent).toBe('home.remove: permission denied')
    expect(useStore.getState().fileTabs).toHaveLength(1)

    fireEvent.click(dialog.getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(client.homeRemove).toHaveBeenLastCalledWith('notes')
    const state = useStore.getState()
    expect(state.fileTabs).toEqual([])
    expect(state.drafts[homeKey('notes/plan.md')]).toBeUndefined()
  })

  it('deletes every selected row after listing each path', async () => {
    const client = homeApi()
    await openHome(client)
    fireEvent.click(row('notes'))
    fireEvent.click(row('todo.md'), { ctrlKey: true })

    await menu('todo.md')
    await choose(/^Delete 2 items/)
    const dialog = within(await screen.findByRole('alertdialog', { name: 'Delete 2 items?' }))
    expect(dialog.getAllByRole('listitem').map((item) => item.textContent)).toEqual(['~/notes', '~/todo.md'])
    fireEvent.click(dialog.getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(vi.mocked(client.homeRemove).mock.calls).toEqual([['notes'], ['todo.md']]))
  })
})

describe('Upload', () => {
  const named = (name: string) => new File(['x'], name)

  it('sends picked files one at a time into the selected folder and asks once about the ones that exist', async () => {
    const first = Promise.withResolvers<unknown>()
    const big = named('big.bin')
    Object.defineProperty(big, 'size', { value: 64 * 2 ** 20 + 1 })
    const homeUpload = vi.fn(async (path: string, _content: string, overwrite: boolean) => {
      if (path === 'notes/a.txt') return first.promise
      if (path === 'notes/b.txt' && !overwrite) throw new ApiError(409, 'home.upload: notes/b.txt already exists')
      if (path === 'notes/c.txt') throw new ApiError(503, 'home.upload: no space left on device')
      return {}
    })
    const client = homeApi({ homeUpload })
    await openHome(client)

    fireEvent.click(row('notes'))
    await userEvent.click(toolbar().getByRole('button', { name: 'Upload' }))
    await choose('Files…')
    fireEvent.change(screen.getByLabelText('Files to upload'), { target: { files: [named('a.txt'), named('b.txt'), named('c.txt'), big] } })
    await waitFor(() => expect(within(screen.getByRole('status')).getByText(/^Uploading 1 of 4 · a\.txt · 0 B of /)).toBeDefined())
    await waitFor(() => expect(homeUpload).toHaveBeenCalledTimes(1))
    first.resolve({})

    const dialog = within(await screen.findByRole('alertdialog', { name: '1 file already exists' }))
    expect(dialog.getByText('b.txt')).toBeDefined()
    expect(homeUpload.mock.calls.map(([path]) => path)).toEqual(['notes/a.txt', 'notes/b.txt', 'notes/c.txt'])

    fireEvent.click(dialog.getByRole('button', { name: 'Replace' }))
    await waitFor(() => expect(homeUpload).toHaveBeenLastCalledWith('notes/b.txt', 'eA==', true, expect.any(AbortSignal)))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())

    const failures = within(screen.getByRole('alert'))
    expect(failures.getByText('2 files were not uploaded')).toBeDefined()
    expect(failures.getByText('notes/c.txt: no space left on device')).toBeDefined()
    expect(failures.getByText('notes/big.bin is over the 64 MiB limit')).toBeDefined()
    fireEvent.click(failures.getByRole('button', { name: 'Dismiss' }))
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('keeps both by uploading under the first free copy name', async () => {
    const taken = new Set(['todo.md', 'todo (1).md'])
    const homeUpload = vi.fn(async (path: string) => {
      if (taken.has(path)) throw new ApiError(409, `home.upload: ${path} already exists`)
      return {}
    })
    await openHome(homeApi({ homeUpload }))

    await userEvent.click(toolbar().getByRole('button', { name: 'Upload' }))
    await choose('Files…')
    fireEvent.change(screen.getByLabelText('Files to upload'), { target: { files: [named('todo.md')] } })
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Keep both' }))
    await waitFor(() => expect(homeUpload).toHaveBeenLastCalledWith('todo (2).md', 'eA==', false, expect.any(AbortSignal)))
  })

  it('stops after the file in flight on Cancel and says it may have landed', async () => {
    const homeUpload = vi.fn((_path: string, _content: string, _overwrite: boolean, signal?: AbortSignal) =>
      new Promise((_, reject) => signal?.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')))))
    await openHome(homeApi({ homeUpload }))

    await userEvent.click(toolbar().getByRole('button', { name: 'Upload' }))
    await choose('Files…')
    fireEvent.change(screen.getByLabelText('Files to upload'), { target: { files: [named('a.txt'), named('b.txt')] } })
    await waitFor(() => expect(homeUpload).toHaveBeenCalledTimes(1))
    fireEvent.click(within(screen.getByRole('status')).getByRole('button', { name: 'Cancel' }))

    expect(await screen.findByText('Upload cancelled. a.txt may still have landed; the files after it were not sent.')).toBeDefined()
    expect(homeUpload).toHaveBeenCalledTimes(1)
  })

  it('marks the folder a desktop drop would land in and keeps a dropped folder whole', async () => {
    const homeUpload = vi.fn(async () => ({}))
    await openHome(homeApi({ homeUpload }))
    fireEvent.click(row('notes'))
    const planned = await tree().findByRole('treeitem', { name: 'plan.md' })

    const leaf = (name: string) => ({ isFile: true, isDirectory: false, name, file: (done: (file: File) => void) => done(named(name)) })
    const folder = (name: string, children: unknown[]) => ({
      isFile: false,
      isDirectory: true,
      name,
      createReader: () => {
        const batches = [children, []]
        return { readEntries: (done: (entries: unknown[]) => void) => done(batches.shift() ?? []) }
      },
    })
    const dataTransfer = {
      types: ['Files'],
      dropEffect: 'none',
      items: [
        ...[folder('pics', [leaf('a.png'), folder('raw', [leaf('b.png')])]), leaf('c.txt')].map((entry) => ({ kind: 'file', webkitGetAsEntry: () => entry })),
        { kind: 'file', webkitGetAsEntry: () => null, getAsFile: () => named('d.txt') },
        { kind: 'string', webkitGetAsEntry: () => null, getAsFile: () => null },
      ],
    }

    const over = createEvent.dragOver(planned, { dataTransfer })
    fireEvent(planned, over)
    expect(over.defaultPrevented).toBe(true)
    expect(planned.closest('[data-dir]')?.className).toContain('bg-accent-soft')

    fireEvent.drop(planned, { dataTransfer })
    await waitFor(() =>
      expect(homeUpload.mock.calls.map(([path]: unknown[]) => path)).toEqual(['notes/pics/a.png', 'notes/pics/raw/b.png', 'notes/c.txt', 'notes/d.txt']),
    )
    expect(planned.closest('[data-dir]')?.className).not.toContain('bg-accent-soft')
  })

  it('unfolds a folder the drag rests on', async () => {
    await openHome(homeApi())
    fireEvent.dragOver(row('notes'), { dataTransfer: { types: ['Files'], dropEffect: 'none' } })
    expect(row('notes').getAttribute('aria-expanded')).toBe('false')
    expect(await tree().findByRole('treeitem', { name: 'plan.md' }, { timeout: 2000 })).toBeDefined()
  })

  it('keeps a file dropped outside the tree from replacing the dashboard', async () => {
    await openHome(homeApi())
    const dataTransfer = { types: ['Files'], dropEffect: 'copy' }
    for (const event of [createEvent.dragOver(document.body, { dataTransfer }), createEvent.drop(document.body, { dataTransfer })]) {
      fireEvent(document.body, event)
      expect(event.defaultPrevented).toBe(true)
    }
    expect(dataTransfer.dropEffect).toBe('none')
  })
})

describe('Move', () => {
  function drag() {
    const data: Record<string, string> = {}
    return {
      get types() {
        return Object.keys(data)
      },
      setData: (type: string, value: string) => {
        data[type] = value
      },
      effectAllowed: 'none',
      dropEffect: 'none',
    }
  }

  it('moves a dragged row into a folder at once, refuses its own folder, and offers Undo', async () => {
    const client = homeApi()
    render(<Toaster />)
    await openHome(client)
    const dataTransfer = drag()
    const todo = row('todo.md')
    fireEvent.dragStart(todo, { dataTransfer })

    const root = createEvent.dragOver(screen.getByRole('tree'), { dataTransfer })
    fireEvent(screen.getByRole('tree'), root)
    expect(root.defaultPrevented).toBe(false)

    fireEvent.dragOver(row('notes'), { dataTransfer })
    fireEvent.drop(row('notes'), { dataTransfer })
    fireEvent.dragEnd(todo, { dataTransfer })
    await waitFor(() => expect(client.homeRename).toHaveBeenCalledWith('todo.md', 'notes/todo.md'))
    expect(screen.queryByRole('alertdialog')).toBeNull()

    const moved = (await screen.findByText('Moved todo.md to ~/notes/')).closest<HTMLElement>('[data-sonner-toast]')!
    fireEvent.click(within(moved).getByRole('button', { name: 'Undo' }))
    await waitFor(() => expect(client.homeRename).toHaveBeenLastCalledWith('notes/todo.md', 'todo.md'))
  })

  it('moves to a typed folder, made when it does not exist', async () => {
    const client = homeApi()
    await openHome(client)

    await menu('todo.md')
    await choose('Move to…')
    const dialog = within(await screen.findByRole('dialog', { name: 'Move todo.md' }))
    const field = dialog.getByRole('textbox', { name: 'To folder' })
    expect((field as HTMLInputElement).value).toBe('~')
    await userEvent.clear(field)
    await userEvent.type(field, '~/archive/old/{Enter}')
    await waitFor(() => expect(client.homeRename).toHaveBeenCalledWith('todo.md', 'archive/old/todo.md'))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })
})
