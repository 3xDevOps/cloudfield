import { act, createEvent, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { unzipSync, strFromU8 } from 'fflate'
import { preloadChunks } from '@/components/lazy-chunk'
import { Toaster } from '@/components/ui/toast'
import { ApiError } from '@/lib/api'
import type { FileRead, FileTreeEntry } from '@/lib/types'
import { heldWork } from '@/lib/unsent'
import { FilesRoute } from '@/routes/files'
import { baseName, parentPath } from '@/routes/files/sources'
import { useStore } from '@/store'
import { homeKey } from '@/store/files'
import { optimisticDeadlineMs } from '@/store/optimistic'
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
    // Like memberhome: home.mkdir makes one folder in one that exists, and home.rename makes none.
    homeMkdir: vi.fn(async (path: string) => {
      if (listings[path]) throw new ApiError(409, `home.mkdir: ${path} already exists`)
      if (!listings[parentPath(path)]) throw new ApiError(404, `home.mkdir: ${parentPath(path)} was not found`)
      listings[path] = []
      listings[parentPath(path)]!.push(dir(baseName(path)))
      return {}
    }),
    homeRename: vi.fn(async (_from: string, to: string) => {
      if (!listings[parentPath(to)]) throw new ApiError(404, `home.rename: ${parentPath(to)} was not found`)
      return {}
    }),
    ...overrides,
  })
}

/** Moves the entry in `listings` as the server would. */
async function renameListed(from: string, to: string) {
  const entry = listings[parentPath(from)]!.find((item) => item.name === baseName(from))!
  listings[parentPath(from)] = listings[parentPath(from)]!.filter((item) => item !== entry)
  listings[parentPath(to)] = [...(listings[parentPath(to)] ?? []), { ...entry, name: baseName(to) }]
  return {}
}

async function removeListed(path: string) {
  listings[parentPath(path)] = listings[parentPath(path)]!.filter((item) => item.name !== baseName(path))
  return {}
}

const tree = () => within(screen.getByRole('tree'))
const row = (name: string | RegExp) => tree().getByRole('treeitem', { name })
const toolbar = () => within(screen.getByRole('toolbar', { name: 'File actions' }))
const actions = () => toolbar().getAllByRole('button').map((button) => button.getAttribute('aria-label') ?? button.textContent)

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
    expect(actions()).toEqual(['Upload', 'New file', 'New folder', 'Download', 'Refresh', 'Collapse all'])
    expect(toolbar().getByRole('button', { name: 'Download' }).getAttribute('aria-disabled')).toBe('true')
    expect(row(/^\.netrc ?Credential file$/)).toBeDefined()
    // The lock stays in sight beside the row's … button, so its tooltip can be reached.
    expect(screen.getByRole('img', { name: 'Credential file' }).className).not.toMatch(/sr-only/)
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

  it('says a zip would hold no files instead of saving an empty one', async () => {
    const saved = saves()
    render(<Toaster />)
    await openHome(homeApi())

    fireEvent.click(row(/^Symlink ?shortcut$/))
    fireEvent.click(toolbar().getByRole('button', { name: 'Download' }))
    expect(await screen.findByText('No files to zip. Empty folders, symlinks and credential files are left out.')).toBeDefined()
    expect(saved).toEqual([])
  })

  it('hides a cancelled zip at once and drops what arrives after it', async () => {
    const fetched = Promise.withResolvers<{ content_base64: string; size: number }>()
    const client = homeApi({ homeDownload: vi.fn(() => fetched.promise) })
    const saved = saves()
    await openHome(client)

    await menu('notes')
    await choose('Download as zip')
    await waitFor(() => expect(client.homeDownload).toHaveBeenCalledWith('notes/plan.md'))
    fireEvent.click(within(screen.getByRole('status')).getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('status')).toBeNull()

    await act(async () => fetched.resolve({ content_base64: btoa('x'), size: 1 }))
    expect(saved).toEqual([])
    expect(screen.queryByRole('status')).toBeNull()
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

  it('keeps the open file marked while other rows are selected', async () => {
    await openHome(homeApi())
    fireEvent.click(row('todo.md'))
    await screen.findByRole('article')
    fireEvent.click(row('notes'))
    const box = (name: string) => row(name).closest('[data-slot=list-row]')!
    expect(row('todo.md').getAttribute('aria-current')).toBe('true')
    expect(box('todo.md').className).toContain('font-medium')
    expect(box('todo.md').hasAttribute('data-selected')).toBe(false)
    expect(box('notes').hasAttribute('data-selected')).toBe(true)

    row('notes').focus()
    await userEvent.keyboard('{Escape}')
    expect(box('notes').hasAttribute('data-selected')).toBe(false)
    expect(box('todo.md').hasAttribute('data-selected')).toBe(true)
  })

  it('counts a selection of several rows in the toolbar and clears it', async () => {
    await openHome(homeApi())
    fireEvent.click(row('notes'))
    expect(toolbar().queryByText(/selected/)).toBeNull()
    fireEvent.click(row('todo.md'), { ctrlKey: true })
    expect(toolbar().getByText('2 selected')).toBeDefined()
    fireEvent.click(toolbar().getByRole('button', { name: 'Clear' }))
    expect(tree().queryAllByRole('treeitem', { selected: true })).toEqual([])
  })

  it('gives the keyboard back to the row when its menu closes', async () => {
    await openHome(homeApi())
    await menu('todo.md')
    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(document.activeElement).toBe(row('todo.md')))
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
    expect(within(await screen.findByRole('article')).getByTitle('~/notes/ideas.md').textContent).toBe('~/notes/ideas.md')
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

  it('gives the keyboard to the tree’s tab stop when a new entry at the root is cancelled', async () => {
    await openHome(homeApi())
    fireEvent.click(toolbar().getByRole('button', { name: 'New file' }))
    const field = await tree().findByRole('textbox', { name: 'New file name' })
    await waitFor(() => expect(document.activeElement).toBe(field))

    await userEvent.keyboard('{Escape}')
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
    expect(actions()).toEqual(['Upload', 'New file', 'New folder', 'Refresh'])
    fireEvent.click(row('todo.md'))
    const viewer = await screen.findByRole('article')
    expect(screen.queryByRole('complementary', { name: 'Files' })).toBeNull()

    fireEvent.click(within(viewer).getByRole('button', { name: 'Files' }))
    const files = within(screen.getByRole('complementary', { name: 'Files' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    await userEvent.click(files.getByRole('button', { name: 'Actions for notes' }))
    await choose(/^Rename/)
    const field = await files.findByRole('textbox', { name: 'New name for notes' })
    await waitFor(() => expect(document.activeElement).toBe(field))
    await userEvent.keyboard('{Escape}')
    expect(files.queryByRole('textbox')).toBeNull()

    const back = files.getByRole('button', { name: 'Back to todo.md' })
    expect(back.textContent).toBe('todo.md')
    fireEvent.click(back)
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

  it('gives the keyboard to the row above a deleted one', async () => {
    await openHome(homeApi({ homeRemove: vi.fn(removeListed) }))
    row('todo.md').focus()
    await userEvent.keyboard('{Delete}')
    fireEvent.click(within(await screen.findByRole('alertdialog', { name: 'Delete todo.md?' })).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(document.querySelector('[data-path="todo.md"]')).toBeNull())
    await waitFor(() => expect(document.activeElement).toBe(row(/^Symlink ?shortcut$/)))
  })

  it('lists only what is left after a delete fails part-way, and confirming again goes on with it', async () => {
    const homeRemove = vi.fn(async (path: string) => {
      if (path === 'todo.md') throw new ApiError(403, 'home.remove: todo.md is refused')
      return removeListed(path)
    })
    await openHome(homeApi({ homeRemove }))
    fireEvent.click(row(/^Symlink ?shortcut$/))
    fireEvent.click(row('todo.md'), { ctrlKey: true })
    row('todo.md').focus()
    await userEvent.keyboard('{Delete}')
    fireEvent.click(within(await screen.findByRole('alertdialog', { name: 'Delete 2 items?' })).getByRole('button', { name: 'Delete' }))

    const left = within(await screen.findByRole('alertdialog', { name: 'Delete todo.md?' }))
    expect((await left.findByRole('alert')).textContent).toBe('home.remove: todo.md is refused')
    await waitFor(() => expect(document.querySelector('[data-path="shortcut"]')).toBeNull())
    fireEvent.click(left.getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(homeRemove.mock.calls).toEqual([['shortcut'], ['todo.md'], ['todo.md']]))
  })

  it('does not reopen a delete dialog closed while waiting when part of it then fails', async () => {
    const slow = Promise.withResolvers<unknown>()
    const homeRemove = vi.fn(async (path: string) => {
      if (path === 'notes') return slow.promise
      throw new ApiError(403, 'home.remove: todo.md is refused')
    })
    render(<Toaster />)
    await openHome(homeApi({ homeRemove }))
    fireEvent.click(row('notes'))
    fireEvent.click(row('todo.md'), { ctrlKey: true })
    row('todo.md').focus()
    await userEvent.keyboard('{Delete}')
    vi.useFakeTimers({ shouldAdvanceTime: true })
    onTestFinished(() => {
      vi.useRealTimers()
    })
    fireEvent.click(within(await screen.findByRole('alertdialog', { name: 'Delete 2 items?' })).getByRole('button', { name: 'Delete' }))
    await act(async () => vi.advanceTimersByTime(optimisticDeadlineMs + 100))
    fireEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())

    await act(async () => slow.resolve({}))
    await screen.findByText(/Delete failed/)
    expect(screen.queryByRole('alertdialog')).toBeNull()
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
    const column = within(screen.getByRole('complementary', { name: 'Files' }))
    await waitFor(() => expect(within(column.getByRole('status')).getByText(/^Uploading 1 of 4 to ~\/notes: a\.txt, 0 B of /)).toBeDefined())
    await waitFor(() => expect(homeUpload).toHaveBeenCalledTimes(1))
    expect(heldWork(), 'an automatic restart waits for the upload').toBe(true)
    first.resolve({})

    const dialog = within(await screen.findByRole('alertdialog', { name: 'Replace 1 file in ~/notes?' }))
    expect(dialog.getByText('b.txt')).toBeDefined()
    expect(dialog.getByText('Keep both saves the upload as b (1).txt, or with the next free number.')).toBeDefined()
    expect(document.activeElement).toBe(dialog.getByRole('button', { name: 'Keep both' }))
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

  it('says nothing was sent when a drop is cancelled while its folders are read, and reads no further', async () => {
    const homeUpload = vi.fn(async () => ({}))
    await openHome(homeApi({ homeUpload }))
    const first = Promise.withResolvers<unknown[]>()
    const batches = [first.promise, Promise.resolve([])]
    const read = vi.fn((done: (file: File) => void) => done(named('a.png')))
    const folder = {
      isFile: false,
      isDirectory: true,
      name: 'pics',
      createReader: () => ({ readEntries: (done: (entries: unknown[]) => void) => void batches.shift()!.then(done) }),
    }
    fireEvent.drop(screen.getByRole('tree'), { dataTransfer: { types: ['Files'], items: [{ kind: 'file', webkitGetAsEntry: () => folder }] } })
    const status = within(await screen.findByRole('status'))
    expect(status.getByText('Reading dropped files…')).toBeDefined()

    fireEvent.click(status.getByRole('button', { name: 'Cancel' }))
    first.resolve([{ isFile: true, isDirectory: false, name: 'a.png', file: read }])
    expect(await screen.findByText('Upload cancelled. Nothing was sent.')).toBeDefined()
    expect(read).not.toHaveBeenCalled()
    expect(homeUpload).not.toHaveBeenCalled()
  })

  it('uploads files dropped on the toolbar into the root', async () => {
    const homeUpload = vi.fn(async () => ({}))
    await openHome(homeApi({ homeUpload }))
    fireEvent.click(row('notes'))
    fireEvent.drop(screen.getByRole('toolbar', { name: 'File actions' }), {
      dataTransfer: { types: ['Files'], items: [{ kind: 'file', webkitGetAsEntry: () => null, getAsFile: () => named('d.txt') }] },
    })
    await waitFor(() => expect(homeUpload).toHaveBeenCalledWith('d.txt', 'eA==', false, expect.any(AbortSignal)))
  })

  it('takes files dropped on the empty editor pane into the folder the toolbar acts in', async () => {
    const homeUpload = vi.fn(async () => ({}))
    await openHome(homeApi({ homeUpload }))
    expect(screen.getByText('Drop files here to upload to My files')).toBeDefined()
    fireEvent.click(row('notes'))
    fireEvent.drop(screen.getByText('Drop files here to upload to ~/notes/'), {
      dataTransfer: { types: ['Files'], items: [{ kind: 'file', webkitGetAsEntry: () => null, getAsFile: () => named('d.txt') }] },
    })
    await waitFor(() => expect(homeUpload).toHaveBeenCalledWith('notes/d.txt', 'eA==', false, expect.any(AbortSignal)))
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

  it('drops a moved-back row from the selection on Undo, so Download waits for a new one and Tab still reaches the tree', async () => {
    const saved = saves()
    const client = homeApi({ homeRename: vi.fn(renameListed) })
    render(<Toaster />)
    await openHome(client)
    fireEvent.click(row('notes'))
    await tree().findByRole('treeitem', { name: 'plan.md' })
    const dataTransfer = drag()
    const shortcut = row(/^Symlink ?shortcut$/)
    fireEvent.dragStart(shortcut, { dataTransfer })
    fireEvent.dragOver(row('notes'), { dataTransfer })
    fireEvent.drop(row('notes'), { dataTransfer })
    fireEvent.dragEnd(shortcut, { dataTransfer })

    const moved = (await screen.findByText('Moved shortcut to ~/notes/')).closest<HTMLElement>('[data-sonner-toast]')!
    fireEvent.click(within(moved).getByRole('button', { name: 'Undo' }))
    await waitFor(() => expect(client.homeRename).toHaveBeenLastCalledWith('notes/shortcut', 'shortcut'))
    await waitFor(() => expect(document.querySelector('[data-path="notes/shortcut"]')).toBeNull())

    const download = toolbar().getByRole('button', { name: 'Download' })
    expect(download.getAttribute('aria-disabled')).toBe('true')
    fireEvent.click(download)
    expect(saved).toEqual([])
    expect(tree().getAllByRole('treeitem').filter((item) => item.tabIndex === 0)).toEqual([row('notes')])
  })

  it('moves to a typed folder, made when it does not exist, and gives the keyboard to where it went', async () => {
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
    expect(vi.mocked(client.homeMkdir).mock.calls).toEqual([['archive'], ['archive/old']])
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitFor(() => expect(document.activeElement).toBe(row('archive')))
  })

  it('takes a moved row out of its folder before the folder is reread', async () => {
    const client = homeApi()
    await openHome(client)
    vi.mocked(client.homeTree).mockReturnValue(new Promise(() => {}))

    await menu('todo.md')
    await choose('Move to…')
    await userEvent.type(within(await screen.findByRole('dialog', { name: 'Move todo.md' })).getByRole('textbox', { name: 'To folder' }), '/notes{Enter}')
    await waitFor(() => expect(client.homeRename).toHaveBeenCalledWith('todo.md', 'notes/todo.md'))
    await waitFor(() => expect(tree().queryByRole('treeitem', { name: 'todo.md' })).toBeNull())
  })

  it('renames in a folder that exists without making any folder', async () => {
    const client = homeApi()
    await openHome(client)
    fireEvent.click(row('notes'))
    ;(await tree().findByRole('treeitem', { name: 'plan.md' })).focus()
    await userEvent.keyboard('{F2}')
    await userEvent.keyboard('done{Enter}')
    await waitFor(() => expect(client.homeRename).toHaveBeenCalledWith('notes/plan.md', 'notes/done.md'))
    expect(client.homeMkdir).not.toHaveBeenCalled()
  })

  it('gives the keyboard back to the row when Move to… is cancelled', async () => {
    await openHome(homeApi())
    await menu('todo.md')
    await choose('Move to…')
    fireEvent.click(within(await screen.findByRole('dialog', { name: 'Move todo.md' })).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(document.activeElement).toBe(row('todo.md')))
  })

  it('keeps Move to… open when a folder would go into itself', async () => {
    const client = homeApi()
    await openHome(client)
    await menu('notes')
    await choose('Move to…')
    const dialog = within(await screen.findByRole('dialog', { name: 'Move notes' }))
    await userEvent.type(dialog.getByRole('textbox', { name: 'To folder' }), '/notes/drafts{Enter}')
    expect(await dialog.findByText('notes cannot be moved into itself')).toBeDefined()
    expect(client.homeRename).not.toHaveBeenCalled()
  })
})
