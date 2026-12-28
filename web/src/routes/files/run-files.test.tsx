import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Markdown } from '@/components/ui/markdown'
import { OutputTail } from '@/components/ui/session-blocks'
import { preloadChunks } from '@/components/lazy-chunk'
import { Toaster } from '@/components/ui/toast'
import { api, ApiError } from '@/lib/api'
import type { FileTreeEntry } from '@/lib/types'
import { openInFiles } from '@/routes/files/open'
import { RunFileLinks } from '@/routes/files/path-link'
import { RunFiles } from '@/routes/files/run-files'
import { useStore } from '@/store'
import { filesKey } from '@/store/files'
import { fakeApi, run, serverInfo, workspace } from '@/test/fixtures'
import { RouteParams } from '@/test/route-params'
import { atViewport } from '@/test/viewport'

const file = (name: string): FileTreeEntry => ({ name, kind: 'file', size: 1 })
const dir = (name: string): FileTreeEntry => ({ name, kind: 'dir', size: 0 })

const listings: Record<string, FileTreeEntry[]> = {
  '': [dir('src'), file('README.txt')],
  src: [file('app.ts')],
}
const filesTree = async ({ path }: { path: string }) => ({ entries: listings[path] ?? [] })
const source = 'one\ntwo\nthree\nfour\n'

function checkout(writable = true) {
  return fakeApi({
    filesTree: vi.fn(filesTree),
    filesRead: vi.fn(async () => ({ content: source, truncated: false, binary: false, size: source.length, revision: 'r1', writable })),
  })
}

beforeAll(() => preloadChunks())

beforeEach(() => {
  useStore.getState().resetFiles()
  useStore.setState({
    capabilities: { gateway: 'server', methods: ['files.tree'], ws: [] },
    info: null,
    workspaces: { [workspace.id]: workspace },
    runs: {},
    route: { name: 'run', params: { runId: 'run_1', view: 'files' } },
  })
  useStore.getState().setRuns([run()])
})
afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('a run’s Files view', () => {
  it('lists the run’s checkout under its branch and opens a file beside the tree', async () => {
    const client = checkout()
    render(<RunFiles run={run()} shown client={client} />, { wrapper: RouteParams })
    const tree = within(screen.getByRole('tree', { name: 'cloudfield/run-1-checkout' }))
    expect(screen.getByText('Select a file to view it')).toBeDefined()

    fireEvent.click(await tree.findByRole('treeitem', { name: 'README.txt' }))
    expect(await screen.findByRole('textbox', { name: 'Edit README.txt' })).toBeDefined()
    expect(client.filesRead).toHaveBeenCalledWith({ workspace_id: workspace.id, run_id: 'run_1', path: 'README.txt' })
    expect(useStore.getState().route.name).toBe('run')
  })

  it('reads the selected repo of a multi-repo run through the primary workspace', async () => {
    const client = checkout()
    const multi = run({
      working_branch: 'feat/web',
      repos: [
        { workspace_id: workspace.id, name: workspace.name, path: '/workspace', branch: 'cloudfield/run-1-checkout', primary: true },
        { workspace_id: 'wsp_api', name: 'api', path: '/repos/api', branch: 'cloudfield/run-1-api', working_branch: 'feat/api', primary: false },
      ],
    })
    act(() => useStore.getState().setRuns([multi]))
    render(<RunFiles run={multi} shown client={client} />, { wrapper: RouteParams })
    fireEvent.mouseDown(screen.getByRole('tab', { name: 'api' }))
    await waitFor(() => expect(client.filesTree).toHaveBeenCalledWith({ workspace_id: workspace.id, run_id: 'run_1', repo: 'wsp_api', path: '' }))
    expect(await screen.findByRole('tree', { name: 'feat/api' })).toBeDefined()
    fireEvent.click(await screen.findByRole('treeitem', { name: 'README.txt' }))
    await screen.findByRole('textbox', { name: 'Edit README.txt' })
    expect(client.filesRead).toHaveBeenCalledWith({ workspace_id: workspace.id, run_id: 'run_1', repo: 'wsp_api', path: 'README.txt' })
  })

  it('follows a file tab to the repo it belongs to', async () => {
    const client = checkout()
    const multi = run({
      repos: [
        { workspace_id: workspace.id, name: workspace.name, path: '/workspace', branch: 'cloudfield/run-1-checkout', primary: true },
        { workspace_id: 'wsp_api', name: 'api', path: '/repos/api', branch: 'cloudfield/run-1-api', primary: false },
      ],
    })
    act(() => useStore.getState().setRuns([multi]))
    render(<RunFiles run={multi} shown client={client} />, { wrapper: RouteParams })
    fireEvent.click(await screen.findByRole('treeitem', { name: 'README.txt' }))
    await screen.findByRole('textbox', { name: 'Edit README.txt' })
    fireEvent.mouseDown(screen.getByRole('tab', { name: 'api' }))
    fireEvent.click(await screen.findByRole('treeitem', { name: 'README.txt' }))
    await waitFor(() => expect(client.filesRead).toHaveBeenCalledWith({ workspace_id: workspace.id, run_id: 'run_1', repo: 'wsp_api', path: 'README.txt' }))
    expect(screen.getByRole('tab', { name: 'api' }).getAttribute('aria-selected')).toBe('true')

    const open = screen.getAllByRole('tab', { name: /README\.txt/ })
    expect(open).toHaveLength(2)
    fireEvent.mouseDown(open[0]!)
    fireEvent.click(open[0]!)
    await waitFor(() => expect(screen.getByRole('tab', { name: workspace.name }).getAttribute('aria-selected')).toBe('true'))
    expect(useStore.getState().activeFileKey).toBe(filesKey(workspace.id, 'run_1', 'README.txt'))
  })

  it('opens the file a link names, shows it in the tree and marks its line, again when the link is followed again', async () => {
    const client = checkout()
    act(() => openInFiles('run_1', { path: 'src/app.ts', line: 3 }))
    render(<RunFiles run={run()} shown client={client} />, { wrapper: RouteParams })
    await screen.findByRole('textbox', { name: 'Edit src/app.ts' })
    await waitFor(() => expect(document.querySelector('.cm-marked-line')?.textContent).toBe('three'))
    const row = await within(screen.getByRole('tree')).findByRole('treeitem', { name: 'app.ts' })
    expect(row.getAttribute('aria-current')).toBe('true')

    act(() => openInFiles('run_1', { path: 'src/app.ts', line: 99 }))
    await waitFor(() => expect(document.querySelector('.cm-marked-line')?.textContent).toBe(''))
    expect(document.querySelectorAll('.cm-marked-line')).toHaveLength(1)
  })

  it('opens a file named at column zero on the first line', async () => {
    act(() => openInFiles('run_1', { path: 'src/app.ts', line: 1, column: 0 }))
    render(<RunFiles run={run()} shown client={checkout()} />, { wrapper: RouteParams })
    await waitFor(() => expect(document.querySelector('.cm-marked-line')?.textContent).toBe('one'))
  })

  it('returns to the file a run had selected after another run opened one', async () => {
    const client = checkout()
    act(() => openInFiles('run_1', { path: 'README.txt' }))
    const { unmount } = render(<RunFiles run={run()} shown client={client} />, { wrapper: RouteParams })
    await screen.findByRole('textbox', { name: 'Edit README.txt' })
    act(() => openInFiles('run_1', { path: 'src/app.ts' }))
    await screen.findByRole('textbox', { name: 'Edit src/app.ts' })
    fireEvent.click(await within(screen.getByRole('tree')).findByRole('treeitem', { name: 'README.txt' }))
    await screen.findByRole('textbox', { name: 'Edit README.txt' })
    unmount()

    const other = run({ id: 'run_2' })
    act(() => useStore.getState().setRuns([run(), other]))
    act(() => openInFiles('run_2', { path: 'src/app.ts' }))
    render(<RunFiles run={other} shown client={client} />, { wrapper: RouteParams })
    await screen.findByRole('textbox', { name: 'Edit src/app.ts' })
    cleanup()
    act(() => useStore.getState().navigate('run', { runId: 'run_1', view: 'files' }))

    render(<RunFiles run={run()} shown client={client} />, { wrapper: RouteParams })
    expect(await screen.findByRole('textbox', { name: 'Edit README.txt' })).toBeDefined()
  })

  it('shows the file a link names when the view mounts with another file already open', async () => {
    const client = checkout()
    act(() => openInFiles('run_1', { path: 'README.txt' }))
    const first = render(<RunFiles run={run()} shown client={client} />, { wrapper: RouteParams })
    await screen.findByRole('textbox', { name: 'Edit README.txt' })
    first.unmount()

    act(() => openInFiles('run_1', { path: 'src/app.ts', line: 2 }))
    render(<RunFiles run={run()} shown client={client} />, { wrapper: RouteParams })
    await screen.findByRole('textbox', { name: 'Edit src/app.ts' })
    await waitFor(() => expect(document.querySelector('.cm-marked-line')?.textContent).toBe('two'))
  })

  it('says a file the member may not change is read-only', async () => {
    act(() => openInFiles('run_1', { path: 'README.txt' }))
    render(<RunFiles run={run()} shown client={checkout(false)} />, { wrapper: RouteParams })
    expect(await screen.findByText('Read-only')).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Save' })).toBeNull()
    expect(screen.getByRole('textbox', { name: 'Edit README.txt' }).getAttribute('aria-readonly')).toBe('true')
  })

  it('keeps the editor and the tree up while a change to the checkout rereads them', async () => {
    const client = checkout()
    act(() => openInFiles('run_1', { path: 'README.txt', line: 2 }))
    render(<RunFiles run={run()} shown client={client} />, { wrapper: RouteParams })
    const editor = await screen.findByRole('textbox', { name: 'Edit README.txt' })
    const tree = within(screen.getByRole('tree'))
    await tree.findByRole('treeitem', { name: 'README.txt' })

    vi.mocked(client.filesRead).mockResolvedValue({ content: `zero\n${source}`, truncated: false, binary: false, size: 24, revision: 'r2', writable: true })
    act(() => useStore.getState().invalidateRun('run_1'))
    expect(screen.queryByText('Loading file…')).toBeNull()
    expect(screen.queryByText('Loading files…')).toBeNull()
    expect(tree.getByRole('treeitem', { name: 'README.txt' })).toBeDefined()

    const key = filesKey(workspace.id, 'run_1', 'README.txt')
    await waitFor(() => expect(useStore.getState().documents[key]?.revision).toBe('r2'))
    expect(screen.getByRole('textbox', { name: 'Edit README.txt' })).toBe(editor)
    await waitFor(() => expect(editor.textContent).toContain('zero'))
    expect(document.querySelector('.cm-marked-line')?.textContent).toBe('two')

    fireEvent.keyDown(editor, { key: 'z', code: 'KeyZ', keyCode: 90, ctrlKey: true })
    expect(editor.textContent).toContain('zero')
    expect(useStore.getState().drafts[key]).toBeUndefined()
  })

  it('uploads files dropped on a live run’s tree into its checkout, and an older server offers only Keep both for a file it has', async () => {
    useStore.setState({ capabilities: { gateway: 'server', methods: ['files.tree', 'files.upload'], ws: [] } })
    const filesUpload = vi.fn(async ({ path }: { path: string }) => {
      if (path === 'README.txt') throw new ApiError(409, 'files.upload: README.txt already exists')
      return {}
    })
    render(<RunFiles run={run()} shown client={fakeApi({ filesTree: vi.fn(filesTree), filesUpload })} />, { wrapper: RouteParams })
    const toolbar = within(screen.getByRole('toolbar', { name: 'File actions' }))
    expect(toolbar.getByRole('button', { name: 'Upload' })).toBeDefined()
    expect(toolbar.queryByRole('button', { name: 'Download' })).toBeNull()

    const files = [new File(['x'], 'notes.txt'), new File(['x'], 'README.txt')]
    fireEvent.drop(await screen.findByRole('treeitem', { name: 'README.txt' }), {
      dataTransfer: { types: ['Files'], items: files.map((file) => ({ kind: 'file', webkitGetAsEntry: () => null, getAsFile: () => file })) },
    })
    const dialog = within(await screen.findByRole('alertdialog', { name: '1 file already exists in cloudfield/run-1-checkout' }))
    expect(dialog.queryByRole('button', { name: 'Replace' })).toBeNull()
    expect(filesUpload).toHaveBeenCalledWith({ workspace_id: workspace.id, run_id: 'run_1', path: 'notes.txt', content_base64: 'eA==' }, expect.any(AbortSignal))
    fireEvent.click(dialog.getByRole('button', { name: 'Keep both' }))
    await waitFor(() => expect(filesUpload).toHaveBeenLastCalledWith({ workspace_id: workspace.id, run_id: 'run_1', path: 'README (1).txt', content_base64: 'eA==' }, expect.any(AbortSignal)))

    act(() => useStore.setState({ info: { member: { id: 'mem_viewer', display_name: 'Viewer', role: 'viewer' } } as never }))
    expect(toolbar.queryByRole('button', { name: 'Upload' })).toBeNull()
  })

  it('keeps a new session folder in the tree until a file written into it saves it', async () => {
    useStore.setState({ capabilities: { gateway: 'server', methods: ['files.tree', 'files.write', 'files.upload'], ws: [] } })
    const client = checkout()
    render(<RunFiles run={run()} shown client={client} />, { wrapper: RouteParams })
    const tree = within(screen.getByRole('tree'))
    await tree.findByRole('treeitem', { name: 'README.txt' })

    fireEvent.click(within(screen.getByRole('toolbar', { name: 'File actions' })).getByRole('button', { name: 'New folder' }))
    await userEvent.type(await tree.findByRole('textbox', { name: 'New folder name' }), 'docs{Enter}')
    const docs = await tree.findByRole('treeitem', { name: 'docs' })
    expect(docs.getAttribute('title')).toBe('Empty folder: saved when a file is added')
    expect(client.filesWrite).not.toHaveBeenCalled()

    await userEvent.click(tree.getByRole('button', { name: 'Actions for docs' }))
    expect((await screen.findAllByRole('menuitem')).map((item) => item.textContent)).toEqual(['New file', 'Upload files…', 'RenameF2', 'Discard'])
    await userEvent.click(screen.getByRole('menuitem', { name: 'New file' }))
    await userEvent.type(await tree.findByRole('textbox', { name: 'New file name' }), 'guide.md{Enter}')
    await waitFor(() => expect(client.filesWrite).toHaveBeenCalledWith({ workspace_id: workspace.id, run_id: 'run_1', path: 'docs/guide.md', content: '', revision: '' }))
  })

  it('moves a dragged pending folder back in the explorer only on Undo', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['file-ops'] }, capabilities: { gateway: 'server', methods: ['*', 'files.ops'], ws: [] } })
    const client = checkout()
    render(<><Toaster /><RunFiles run={run()} shown client={client} /></>, { wrapper: RouteParams })
    const tree = within(screen.getByRole('tree'))
    await tree.findByRole('treeitem', { name: 'README.txt' })
    fireEvent.click(within(screen.getByRole('toolbar', { name: 'File actions' })).getByRole('button', { name: 'New folder' }))
    await userEvent.type(await tree.findByRole('textbox', { name: 'New folder name' }), 'docs{Enter}')
    const docs = await tree.findByRole('treeitem', { name: 'docs' })

    const data: Record<string, string> = {}
    const dataTransfer = {
      get types() {
        return Object.keys(data)
      },
      setData: (type: string, value: string) => {
        data[type] = value
      },
      dropEffect: 'none',
    }
    fireEvent.dragStart(docs, { dataTransfer })
    fireEvent.dragOver(tree.getByRole('treeitem', { name: 'src' }), { dataTransfer })
    fireEvent.drop(tree.getByRole('treeitem', { name: 'src' }), { dataTransfer })
    fireEvent.dragEnd(docs, { dataTransfer })
    const moved = (await screen.findByText('Moved docs to src/')).closest<HTMLElement>('[data-sonner-toast]')!
    fireEvent.click(within(moved).getByRole('button', { name: 'Undo' }))

    await waitFor(() => expect(document.querySelector('[data-path="docs"]')?.getAttribute('title')).toBe('Empty folder: saved when a file is added'))
    expect(client.filesRename).not.toHaveBeenCalled()
  })

  it('keeps a tab stop in the tree after the selected pending folder is discarded', async () => {
    useStore.setState({ capabilities: { gateway: 'server', methods: ['files.tree', 'files.write', 'files.upload'], ws: [] } })
    render(<RunFiles run={run()} shown client={checkout()} />, { wrapper: RouteParams })
    const tree = within(screen.getByRole('tree'))
    await tree.findByRole('treeitem', { name: 'README.txt' })
    fireEvent.click(within(screen.getByRole('toolbar', { name: 'File actions' })).getByRole('button', { name: 'New folder' }))
    await userEvent.type(await tree.findByRole('textbox', { name: 'New folder name' }), 'docs{Enter}')
    await userEvent.click(await tree.findByRole('button', { name: 'Actions for docs' }))
    await userEvent.click(screen.getByRole('menuitem', { name: 'Discard' }))

    await waitFor(() => expect(tree.queryByRole('treeitem', { name: 'docs' })).toBeNull())
    expect(tree.getAllByRole('treeitem').filter((item) => item.tabIndex === 0)).toEqual([tree.getByRole('treeitem', { name: 'src' })])
  })

  it('renames and deletes in a session on a server with file operations, and the open tab follows', async () => {
    useStore.setState({
      info: { ...serverInfo, features: ['file-ops'] },
      capabilities: { gateway: 'server', methods: ['*', 'files.ops'], ws: [] },
    })
    const client = checkout()
    act(() => openInFiles('run_1', { path: 'README.txt' }))
    render(<RunFiles run={run()} shown client={client} />, { wrapper: RouteParams })
    const tree = within(screen.getByRole('tree'))
    const readme = await tree.findByRole('treeitem', { name: 'README.txt' })
    await screen.findByRole('textbox', { name: 'Edit README.txt' })

    readme.focus()
    await userEvent.keyboard('{F2}')
    listings[''] = [dir('src'), file('GUIDE.txt')]
    onTestFinished(() => {
      listings[''] = [dir('src'), file('README.txt')]
    })
    await userEvent.keyboard('{Control>}a{/Control}GUIDE.txt{Enter}')
    await waitFor(() => expect(client.filesRename).toHaveBeenCalledWith({ workspace_id: workspace.id, run_id: 'run_1', from: 'README.txt', to: 'GUIDE.txt' }))
    expect(useStore.getState().fileTabs.map((tab) => tab.path)).toEqual(['GUIDE.txt'])
    expect(await screen.findByRole('textbox', { name: 'Edit GUIDE.txt' })).toBeDefined()

    const guide = await tree.findByRole('treeitem', { name: 'GUIDE.txt' })
    guide.focus()
    await userEvent.keyboard('{Delete}')
    fireEvent.click(within(await screen.findByRole('alertdialog', { name: 'Delete GUIDE.txt?' })).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(client.filesRemove).toHaveBeenCalledWith({ workspace_id: workspace.id, run_id: 'run_1', path: 'GUIDE.txt' }))
    expect(useStore.getState().fileTabs).toEqual([])
  })

  it.each([
    ['on a phone', () => atViewport(390, { pointer: 'coarse' })],
    ['in a pane too narrow for both', () => vi.stubGlobal('ResizeObserver', class {
      constructor(private readonly report: ResizeObserverCallback) {}
      observe(target: Element) {
        this.report([{ target, contentRect: { width: 420, height: 700 } } as unknown as ResizeObserverEntry], this as unknown as ResizeObserver)
      }
      disconnect() {}
    })],
  ])('swaps the tree and the editor in place %s', async (_, narrow) => {
    narrow()
    render(<RunFiles run={run()} shown client={checkout()} />, { wrapper: RouteParams })
    fireEvent.click(await within(screen.getByRole('tree')).findByRole('treeitem', { name: 'README.txt' }))
    const viewer = await screen.findByRole('article')
    expect(screen.queryByRole('complementary', { name: 'Files' })).toBeNull()
    fireEvent.click(within(viewer).getByRole('button', { name: 'Files' }))
    const files = within(screen.getByRole('complementary', { name: 'Files' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    fireEvent.click(files.getByRole('button', { name: 'Back to README.txt' }))
    expect(screen.queryByRole('complementary', { name: 'Files' })).toBeNull()
  })
})

describe('paths in a run’s Session', () => {
  function session(text: string) {
    return render(<RunFileLinks run={run()}><Markdown text={text} /></RunFileLinks>)
  }

  it('asks the server nothing until a path is pointed at, then links the one that is a file', async () => {
    const asked = vi.spyOn(api, 'filesTree').mockImplementation(filesTree)
    session('Fixed in `src/app.ts:3`; and/or see src/gone.ts.')
    expect(asked).not.toHaveBeenCalled()
    expect(screen.queryByRole('link')).toBeNull()

    fireEvent.pointerEnter(screen.getByText('src/app.ts:3'))
    const link = await screen.findByRole('link', { name: 'src/app.ts:3' })
    fireEvent.pointerEnter(screen.getByText('src/gone.ts'))
    fireEvent.pointerEnter(screen.getByText('and/or'))
    await waitFor(() => expect(asked).toHaveBeenCalledTimes(2))
    expect(asked).toHaveBeenCalledWith({ workspace_id: workspace.id, run_id: 'run_1', path: '' })
    expect(asked).toHaveBeenCalledWith({ workspace_id: workspace.id, run_id: 'run_1', path: 'src' })
    expect(screen.getAllByRole('link')).toEqual([link])
    // The agent's next edit drops the listing; the link the reader is on stays.
    act(() => useStore.getState().invalidateRun('run_1'))
    expect(screen.getAllByRole('link')).toEqual([link])

    fireEvent.click(link)
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_1', view: 'files', file: 'src/app.ts', line: '3', main: 'session' } })
  })

  it('opens a path that is tapped before any listing was read, and not one that is no file', async () => {
    vi.spyOn(api, 'filesTree').mockImplementation(filesTree)
    session('See src/gone.ts and /workspace/src/app.ts:2:4.')
    const before = useStore.getState().route

    fireEvent.click(screen.getByText('src/gone.ts'))
    fireEvent.click(screen.getByText('/workspace/src/app.ts:2:4'))
    await waitFor(() => expect(useStore.getState().route.params).toMatchObject({ file: 'src/app.ts', line: '2', column: '4' }))
    expect(useStore.getState().route).not.toBe(before)
    expect(screen.getAllByRole('link').map((link) => link.textContent)).toEqual(['/workspace/src/app.ts:2:4'])
  })

  it('opens a file the agent just wrote on the first tap, though a listing from before it is still on its way', async () => {
    let before!: (listing: { entries: FileTreeEntry[] }) => void
    const asked = vi.spyOn(api, 'filesTree').mockImplementation(async ({ path }) => {
      if (path !== 'src') return filesTree({ path })
      if (asked.mock.calls.filter(([request]) => request.path === 'src').length > 1) return { entries: [file('app.ts'), file('new.ts')] }
      return new Promise((resolve) => { before = resolve })
    })
    session('Wrote src/new.ts.')
    fireEvent.pointerEnter(screen.getByText('src/new.ts'))
    await waitFor(() => expect(before).toBeDefined())

    act(() => useStore.getState().invalidateRun('run_1'))
    fireEvent.click(screen.getByText('src/new.ts'))
    await waitFor(() => expect(useStore.getState().route.params).toMatchObject({ view: 'files', file: 'src/new.ts' }))
    before({ entries: [file('app.ts')] })
  })

  it('opens a Markdown link to a repository path in Files, and leaves a web link alone', () => {
    const asked = vi.spyOn(api, 'filesTree').mockImplementation(filesTree)
    session('[app](src/app.ts#L4) and [docs](https://example.com/docs)')
    expect(screen.getByRole('link', { name: 'docs' }).getAttribute('href')).toBe('https://example.com/docs')
    fireEvent.click(screen.getByRole('link', { name: 'app' }))
    expect(useStore.getState().route.params).toMatchObject({ view: 'files', file: 'src/app.ts', line: '4' })
    expect(asked).not.toHaveBeenCalled()
  })

  it('links paths in tool output from the listing the Files tree already read', () => {
    useStore.getState().setTree(filesKey(workspace.id, 'run_1', 'src'), { entries: listings.src! })
    render(<RunFileLinks run={run()}><OutputTail output={'src/app.ts:1:1: error\nsrc/other.ts:2: ok\n'} /></RunFileLinks>)
    expect(screen.getAllByRole('link').map((link) => link.textContent)).toEqual(['src/app.ts:1:1'])
  })

  it('is plain text for a run whose checkout is gone', () => {
    const asked = vi.spyOn(api, 'filesTree').mockImplementation(filesTree)
    render(<RunFileLinks run={run({ status: 'merged' })}><Markdown text="See `src/app.ts:3`." /></RunFileLinks>)
    fireEvent.pointerEnter(screen.getByText('src/app.ts:3'))
    fireEvent.click(screen.getByText('src/app.ts:3'))
    expect(asked).not.toHaveBeenCalled()
  })
})
