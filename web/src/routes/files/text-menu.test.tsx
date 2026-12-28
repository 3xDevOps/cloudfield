import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { EditorView } from '@codemirror/view'
import { toast } from 'sonner'
import { preloadChunks } from '@/components/lazy-chunk'
import type { FileRead } from '@/lib/types'
import { FilesRoute } from '@/routes/files'
import { useStore } from '@/store'
import { filesKey } from '@/store/files'
import { fakeApi, run, serverInfo, workspace } from '@/test/fixtures'

const platform = vi.hoisted(() => ({ mac: false }))
vi.mock('@/lib/keybindings', async (original) => ({
  ...(await original<typeof import('@/lib/keybindings')>()),
  get mac() {
    return platform.mac
  },
}))

const text = 'package main\n\nfunc main() {\n\treturn\n}\n'
const read = (writable = true): FileRead => ({ content: text, truncated: false, binary: false, size: text.length, revision: 'r1', writable })
const content = () => document.querySelector<HTMLElement>('.cm-content')!
const view = () => EditorView.findFromDOM(content())!
const menuItems = () => [...document.querySelectorAll<HTMLElement>('[role^="menuitem"]')]
const items = () => menuItems().map((item) => `${item.textContent}${item.hasAttribute('data-disabled') ? ' (off)' : ''}`)
const choose = (name: RegExp) => userEvent.click(menuItems().find((item) => name.test(item.textContent ?? ''))!)
const clipboard = { writeText: vi.fn(async (_: string) => {}), readText: vi.fn(async () => 'pasted') }

beforeAll(() => preloadChunks())

beforeEach(() => {
  useStore.getState().resetFiles()
  useStore.setState({ capabilities: { gateway: 'server', methods: ['files.tree'], ws: [] }, workspaces: {}, runs: {}, identityKey: null, filesScope: 'run:run_1', activeWorkspace: workspace.id, editorWrap: false })
  useStore.getState().setWorkspaces([workspace])
  useStore.getState().setRuns([run()])
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: clipboard })
})

afterEach(() => {
  Reflect.deleteProperty(navigator, 'clipboard')
  platform.mac = false
  vi.restoreAllMocks()
})

async function open(writable = true) {
  const client = fakeApi({
    filesTree: vi.fn(async () => ({ entries: [{ name: 'main.go', kind: 'file' as const, size: 1 }] })),
    filesRead: vi.fn(async () => read(writable)),
  })
  render(<FilesRoute params={{}} client={client} />)
  fireEvent.click(await screen.findByRole('treeitem', { name: 'main.go' }))
  await waitFor(() => expect(useStore.getState().documents[filesKey(workspace.id, 'run_1', 'main.go')]?.loading).toBe(false))
  await waitFor(() => expect(content()).not.toBeNull())
}

/** A right click at document position `at`: CodeMirror cannot measure text in jsdom. */
async function rightClick(at: number, init: MouseEventInit = {}) {
  vi.spyOn(EditorView.prototype, 'posAtCoords').mockReturnValue(at)
  fireEvent.mouseDown(content(), { button: 2, ...init })
  return fireEvent.contextMenu(content(), { button: 2, ...init })
}

const select = (anchor: number, head: number) => act(() => view().dispatch({ selection: { anchor, head } }))

describe('Word wrap', () => {
  it('wraps from the header, Alt+Z and the menu without rebuilding the editor, and is remembered', async () => {
    await open()
    const editor = view()
    const button = within(screen.getByRole('article').querySelector('header')!).getByRole('button', { name: 'Word wrap' })
    expect(button.getAttribute('aria-pressed')).toBe('false')
    select(3, 3)

    fireEvent.click(button)
    expect(content().classList.contains('cm-lineWrapping')).toBe(true)
    expect(button.getAttribute('aria-pressed')).toBe('true')
    expect(JSON.parse(localStorage.getItem('cloudfield.ui')!).state.editorWrap).toBe(true)

    // Later rows of the indented line start under its text, never past half the row.
    expect(content().querySelectorAll<HTMLElement>('.cm-line')[3]!.style.textIndent).toBe('min(4ch, 50%) hanging')

    // The key's code, as macOS sends it: there Alt+Z types Ω.
    fireEvent.keyDown(content(), { key: 'Ω', code: 'KeyZ', altKey: true })
    expect(content().classList.contains('cm-lineWrapping')).toBe(false)
    expect(content().querySelectorAll<HTMLElement>('.cm-line')[3]!.style.textIndent).toBe('')

    await rightClick(3)
    expect(screen.getByRole('menuitemcheckbox', { name: /Word wrap/ }).getAttribute('aria-checked')).toBe('false')
    await choose(/Word wrap/)
    expect(content().classList.contains('cm-lineWrapping')).toBe(true)
    expect(useStore.getState().editorWrap).toBe(true)
    expect(view()).toBe(editor)
    expect(editor.state.selection.main.head).toBe(3)
  })

  it('keeps the tab stops of a wrapped line with a tab after its text where they are unwrapped', async () => {
    useStore.setState({ editorWrap: true })
    await open()
    act(() => view().dispatch({ changes: { from: 0, insert: '  int a;\t// c\n' } }))
    const [indented, plain] = content().querySelectorAll<HTMLElement>('.cm-line')
    expect(indented!.style.textIndent).toBe('min(2ch, 50%) hanging')
    // Tab stops are measured from the padding edge.
    expect(getComputedStyle(indented!).paddingLeft).toBe(getComputedStyle(plain!).paddingLeft)
  })

  const hiding = () => within(screen.getByRole('article').querySelector('header')!).getByRole('button', { name: 'Word wrap' }).className.split(' ').filter((token) => token.endsWith(':hidden'))

  it('keeps the header toggle at every width on a touch screen, which has neither the key nor the menu', async () => {
    await open()
    act(() => view().dispatch({ changes: { from: 0, insert: 'x' } }))
    expect(hiding()).toEqual(['pointer-fine:@max-[22.5rem]:hidden'])
  })

  it('gives the header toggle up on a narrow touch screen only to Save beside Preview | Source', async () => {
    const client = fakeApi({
      filesTree: vi.fn(async () => ({ entries: [{ name: 'README.md', kind: 'file' as const, size: 1 }] })),
      filesRead: vi.fn(async () => read()),
    })
    render(<FilesRoute params={{}} client={client} />)
    fireEvent.click(await screen.findByRole('treeitem', { name: 'README.md' }))
    fireEvent.mouseDown(await screen.findByRole('tab', { name: 'Source' }))
    await waitFor(() => expect(content()).not.toBeNull())
    expect(hiding()).toEqual(['pointer-fine:@max-[22.5rem]:hidden'])
    act(() => view().dispatch({ changes: { from: 0, insert: 'x' } }))
    expect(hiding()).toEqual(['@max-[22.5rem]:hidden'])
  })

  it('leaves Alt+Z to every field outside the editor text, where macOS types a character with it', async () => {
    await open()
    fireEvent.click(within(screen.getByRole('article').querySelector('header')!).getByRole('button', { name: 'Find and replace' }))
    const composer = document.body.appendChild(document.createElement('textarea'))
    for (const field of [screen.getByRole('textbox', { name: 'Find' }), composer]) {
      expect(fireEvent.keyDown(field, { key: 'ż', code: 'KeyZ', altKey: true })).toBe(true)
    }
    expect(useStore.getState().editorWrap).toBe(false)
    composer.remove()
  })
})

describe('The right-click menu', () => {
  it('offers what a text editor does, with Cut and Copy off without a selection and Undo off with no history', async () => {
    await open()
    await rightClick(0)
    expect(items()).toEqual(['CutCtrl+X (off)', 'CopyCtrl+C (off)', 'PasteCtrl+V', 'Select allCtrl+A', 'UndoCtrl+Z (off)', 'RedoCtrl+Y (off)', 'Find and replaceCtrl+F', 'Word wrapAlt+Z'])
    fireEvent.keyDown(screen.getByRole('menu', { name: 'Text actions' }), { key: 'Escape' })
    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())

    select(0, 7)
    act(() => view().dispatch({ changes: { from: text.length, insert: '// x\n' } }))
    await rightClick(3)
    expect(items().filter((item) => item.endsWith('(off)'))).toEqual(['RedoCtrl+Y (off)'])
  })

  it('shows the selection it acts on without the caret line tint painted over it', async () => {
    await open()
    select(3, 3)
    expect(content().querySelectorAll('.cm-activeLine')).toHaveLength(1)
    select(0, 7)
    await rightClick(3)
    expect(screen.getByRole('menu', { name: 'Text actions' })).not.toBeNull()
    expect(content().querySelector('.cm-activeLine')).toBeNull()
  })

  it('moves the caret to a right click outside the selection and keeps a selection clicked inside', async () => {
    await open()
    select(0, 7)
    await rightClick(3)
    expect(view().state.selection.main).toMatchObject({ from: 0, to: 7 })
    fireEvent.keyDown(screen.getByRole('menu'), { key: 'Escape' })
    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())

    await rightClick(20)
    expect(view().state.selection.main).toMatchObject({ from: 20, to: 20 })
    expect(screen.getByRole('menuitem', { name: /^Copy/ }).hasAttribute('data-disabled')).toBe(true)
  })

  it('takes a Control and click on macOS as a right click, keeping the selection clicked inside', async () => {
    platform.mac = true
    await open()
    select(0, 7)
    vi.spyOn(EditorView.prototype, 'posAtCoords').mockReturnValue(3)
    fireEvent.mouseDown(content(), { button: 0, ctrlKey: true, detail: 1 })
    fireEvent.contextMenu(content(), { button: 0, ctrlKey: true })
    fireEvent.mouseUp(content(), { button: 0, ctrlKey: true })
    expect(view().state.selection.main).toMatchObject({ from: 0, to: 7 })
    await choose(/^Copy/)
    expect(clipboard.writeText).toHaveBeenCalledWith('package')
  })

  it('cuts, copies and pastes through the clipboard, then gives focus back with the selection', async () => {
    await open()
    select(0, 7)
    await rightClick(3)
    await choose(/^Copy/)
    expect(clipboard.writeText).toHaveBeenCalledWith('package')
    await waitFor(() => expect(document.activeElement).toBe(content()))
    expect(view().state.selection.main).toMatchObject({ from: 0, to: 7 })

    await rightClick(3)
    await choose(/^Cut/)
    await waitFor(() => expect(view().state.doc.toString()).toBe(text.slice(7)))
    expect(clipboard.writeText).toHaveBeenLastCalledWith('package')

    await rightClick(0)
    await choose(/^Paste/)
    await waitFor(() => expect(view().state.doc.toString()).toBe(`pasted${text.slice(7)}`))
    expect(view().state.selection.main.head).toBe(6)

    await rightClick(0)
    await choose(/^Undo/)
    expect(view().state.doc.toString()).toBe(text.slice(7))
    await rightClick(0)
    await choose(/^Redo/)
    expect(view().state.doc.toString()).toBe(`pasted${text.slice(7)}`)
  })

  it('says why a refused paste failed and which key pastes instead', async () => {
    const error = vi.spyOn(toast, 'error')
    clipboard.readText.mockRejectedValueOnce(Object.assign(new Error('Read permission denied.'), { name: 'NotAllowedError' }))
    await open()
    await rightClick(0)
    await choose(/^Paste/)
    await waitFor(() => expect(error).toHaveBeenCalledWith('Could not paste: Read permission denied.', { description: 'Press Ctrl+V to paste instead.' }))
    expect(view().state.doc.toString()).toBe(text)

    Reflect.deleteProperty(navigator, 'clipboard')
    await rightClick(0)
    await choose(/^Paste/)
    await waitFor(() => expect(error).toHaveBeenLastCalledWith('Could not paste: the browser gives this page no clipboard access', { description: 'Press Ctrl+V to paste instead.' }))

    select(0, 7)
    await rightClick(3)
    await choose(/^Copy/)
    await waitFor(() => expect(error).toHaveBeenLastCalledWith('Could not copy: the browser gives this page no clipboard access', { description: 'Press Ctrl+C to copy instead.' }))
    await rightClick(3)
    await choose(/^Cut/)
    await waitFor(() => expect(error).toHaveBeenLastCalledWith('Could not cut: the browser gives this page no clipboard access', { description: 'Press Ctrl+X to cut instead.' }))
    expect(view().state.doc.toString()).toBe(text)
  })

  it('selects all, opens Find, and Go to file keeps the focus it moved', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['file-search'] }, capabilities: { gateway: 'server', methods: ['files.tree', 'files.search'], ws: [] } })
    await open()
    await rightClick(0)
    await choose(/^Select all/)
    expect(view().state.selection.main).toMatchObject({ from: 0, to: text.length })
    await rightClick(3)
    await choose(/^Find and replace/)
    expect(document.querySelector('.cm-search')).not.toBeNull()
    await rightClick(3)
    await choose(/^Go to file/)
    const dialog = await screen.findByRole('dialog', { name: 'Go to file' })
    await waitFor(() => expect(dialog.contains(document.activeElement)).toBe(true))
    fireEvent.keyDown(document.activeElement!, { key: 'Escape' })
    await waitFor(() => expect(document.activeElement).toBe(content()))
  })

  it('leaves out what would change a read-only file, whose text still takes focus and keys', async () => {
    await open(false)
    await rightClick(0)
    expect(items()).toEqual(['CopyCtrl+C (off)', 'Select allCtrl+A', 'Find and replaceCtrl+F', 'Word wrapAlt+Z'])
    await choose(/^Select all/)
    await waitFor(() => expect(document.activeElement).toBe(content()))
    expect(view().state.selection.main).toMatchObject({ from: 0, to: text.length })
    // jsdom focuses any contenteditable element; a browser focuses contenteditable="false" only with a tabindex.
    expect(content().getAttribute('tabindex')).toBe('0')
  })

  it('leaves Shift and a right click to the browser', async () => {
    await open()
    expect(await rightClick(0, { shiftKey: true })).toBe(true)
    expect(screen.queryByRole('menu')).toBeNull()
  })
})

describe('Compare', () => {
  async function compare(width: number) {
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, width, 600))
    const client = fakeApi({
      filesTree: vi.fn(async () => ({ entries: [{ name: 'main.go', kind: 'file' as const, size: 1 }] })),
      filesRead: vi.fn(async () => read()),
    })
    render(<FilesRoute params={{}} client={client} />)
    fireEvent.click(await screen.findByRole('treeitem', { name: 'main.go' }))
    await waitFor(() => expect(content()).not.toBeNull())
    act(() => useStore.getState().updateDraft(filesKey(workspace.id, 'run_1', 'main.go'), 'package mine\n'))
    vi.mocked(client.filesRead).mockResolvedValue({ ...read(), content: 'from disk only\n', revision: 'r2' })
    act(() => useStore.getState().invalidateRun('run_1'))
    fireEvent.click(await screen.findByRole('button', { name: 'Compare' }))
    return screen.findByRole('textbox', { name: 'Your edits' })
  }

  it('gives your edits the menu without Find, which Compare has no key or panel room for', async () => {
    const mine = await compare(900)
    vi.spyOn(EditorView.prototype, 'posAtCoords').mockReturnValue(0)
    fireEvent.mouseDown(mine, { button: 2 })
    fireEvent.contextMenu(mine, { button: 2 })
    expect(items()).toEqual(['CutCtrl+X (off)', 'CopyCtrl+C (off)', 'PasteCtrl+V', 'Select allCtrl+A', 'UndoCtrl+Z (off)', 'RedoCtrl+Y (off)', 'Word wrapAlt+Z'])
  })

  it('lets the read-only on-disk side take focus, so Alt+Z wraps there too', async () => {
    await compare(900)
    const disk = screen.getByRole('textbox', { name: 'On disk' })
    expect(disk.getAttribute('tabindex')).toBe('0')
    fireEvent.keyDown(disk, { key: 'z', code: 'KeyZ', altKey: true })
    expect(useStore.getState().editorWrap).toBe(true)
  })

  it('leaves a right click on the on-disk lines shown inline to the browser, whose Copy works there', async () => {
    await compare(400)
    const disk = document.querySelector<HTMLElement>('.cm-deletedChunk')!
    expect(disk.textContent).toContain('from disk only')
    expect(fireEvent.mouseDown(disk, { button: 2 })).toBe(true)
    expect(fireEvent.contextMenu(disk, { button: 2 })).toBe(true)
    expect(screen.queryByRole('menu')).toBeNull()
  })
})
