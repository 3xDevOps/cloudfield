import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { preloadChunks } from '@/components/lazy-chunk'
import { FilesRoute } from '@/routes/files'
import { rankPaths } from '@/routes/files/quick-open'
import { useStore } from '@/store'
import { CoveredRoute } from '@/store/hooks'
import { filesKey } from '@/store/files'
import { fakeApi, run, serverInfo, workspace } from '@/test/fixtures'

const paths = ['docs/index.md', 'src/index/indexer.ts', 'src/main.go', 'src/domain/main_test.go', 'web/src/routes/files/quick-open.tsx', 'README.md']

describe('rankPaths', () => {
  it('weighs the file name over its folders and marks what matched', () => {
    expect(rankPaths(paths, 'main').map((hit) => hit.path)).toEqual(['src/main.go', 'src/domain/main_test.go'])
    expect(rankPaths(paths, 'qo')[0]).toEqual({ path: 'web/src/routes/files/quick-open.tsx', positions: [21, 27] })
    expect(rankPaths(paths, 'srcmain')[0]!.path).toBe('src/main.go')
    expect(rankPaths(paths, 'RDME')[0]!.path).toBe('README.md')
    expect(rankPaths(paths, 'zzz')).toEqual([])
  })

  it('lists the first paths for an empty query and keeps to the limit', () => {
    expect(rankPaths(paths, '', 2).map((hit) => hit.path)).toEqual(['docs/index.md', 'src/index/indexer.ts'])
    expect(rankPaths(paths, 's', 3)).toHaveLength(3)
  })

  it('ranks 50,000 paths fast enough to follow typing', () => {
    const many = Array.from({ length: 50_000 }, (_, index) => `packages/pkg-${index % 97}/src/module-${index}/file-${index}.ts`)
    const lower = many.map((path) => path.toLowerCase())
    const started = performance.now()
    for (const query of ['f', 'fi', 'file', 'file-4', 'file-49999']) rankPaths(many, query, 50, lower)
    const each = (performance.now() - started) / 5
    expect(rankPaths(many, 'file-49999', 50, lower)[0]!.path).toBe('packages/pkg-44/src/module-49999/file-49999.ts')
    expect(each).toBeLessThan(400)
  })
})

describe('Go to file', () => {
  beforeAll(() => preloadChunks())
  beforeEach(() => {
    useStore.getState().resetFiles()
    useStore.setState({
      info: { ...serverInfo, features: ['file-search'] },
      capabilities: { gateway: 'server', methods: ['*', 'files.search', 'files.tree', 'home.tree'], ws: [] },
      workspaces: {},
      runs: {},
      filesScope: null,
      activeWorkspace: workspace.id,
    })
    useStore.getState().setWorkspaces([workspace])
    useStore.getState().setRuns([run()])
  })

  it('opens a file from one files.find, kept until the checkout changes', async () => {
    const client = fakeApi({
      filesTree: vi.fn(async () => ({ entries: [{ name: 'README.md', kind: 'file' as const, size: 1 }] })),
      filesFind: vi.fn(async () => ({ paths, truncated: true })),
      filesRead: vi.fn(async () => ({ content: 'package main\n', truncated: false, binary: false, size: 13, revision: 'r1', writable: true })),
    })
    render(<FilesRoute params={{}} client={client} />)
    await screen.findByRole('treeitem', { name: 'README.md' })

    fireEvent.keyDown(screen.getByRole('treeitem', { name: 'README.md' }), { key: 'p', ctrlKey: true })
    const dialog = within(await screen.findByRole('dialog', { name: 'Go to file' }))
    expect(await dialog.findByText('Partial list: the server sent only the first 6 files.')).toBeDefined()
    await userEvent.type(dialog.getByRole('combobox'), 'main')
    await waitFor(() => expect(dialog.getAllByRole('option').map((option) => option.textContent)).toEqual(['main.gosrc', 'main_test.gosrc/domain']))
    await userEvent.keyboard('{Enter}')

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(await screen.findByRole('tab', { name: /main\.go/ })).toBeDefined()
    expect(screen.getByRole('tab', { name: /main\.go/ }).className).not.toContain('italic')
    expect(client.filesRead).toHaveBeenCalledWith({ workspace_id: workspace.id, path: 'src/main.go' })

    fireEvent.click(screen.getByRole('button', { name: /Go to file/ }))
    await screen.findByRole('dialog', { name: 'Go to file' })
    expect(client.filesFind).toHaveBeenCalledTimes(1)
    await userEvent.keyboard('{Escape}')

    act(() => useStore.getState().refreshTrees(filesKey(workspace.id, '', '')))
    fireEvent.click(screen.getByRole('button', { name: /Go to file/ }))
    await waitFor(() => expect(client.filesFind).toHaveBeenCalledTimes(2))
  })

  it('answers anywhere on the page, gives focus back on Escape, and keeps it in Files after opening a file', async () => {
    const client = fakeApi({
      filesTree: vi.fn(async ({ path }) => ({ entries: path === 'docs' ? [{ name: 'guide.md', kind: 'file' as const, size: 1 }] : [{ name: 'docs', kind: 'dir' as const, size: 0 }, { name: 'README.md', kind: 'file' as const, size: 1 }] })),
      filesFind: vi.fn(async () => ({ paths: ['docs/guide.md', 'README.md'], truncated: false })),
      filesRead: vi.fn(async () => ({ content: '# Guide\n', truncated: false, binary: false, size: 8, revision: 'r1', writable: true })),
    })
    render(<FilesRoute params={{}} client={client} />)
    const row = await screen.findByRole('treeitem', { name: 'README.md' })
    fireEvent.keyDown(document.body, { key: 'p', ctrlKey: true })
    await screen.findByRole('dialog', { name: 'Go to file' })
    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    act(() => row.focus())
    fireEvent.keyDown(row, { key: 'p', ctrlKey: true })
    await screen.findByRole('dialog', { name: 'Go to file' })
    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(document.activeElement).toBe(row))

    fireEvent.keyDown(row, { key: 'p', ctrlKey: true })
    await userEvent.type(within(await screen.findByRole('dialog', { name: 'Go to file' })).getByRole('combobox'), 'guide')
    await userEvent.keyboard('{Enter}')
    await waitFor(() => expect(screen.getByRole('article').parentElement!.contains(document.activeElement)).toBe(true))
    expect((await screen.findByRole('treeitem', { name: 'guide.md' })).getAttribute('aria-selected')).toBe('true')
    expect(row.getAttribute('aria-selected')).toBe('false')
  })

  it('answers nothing while New session covers the Files page', async () => {
    const client = fakeApi({
      filesTree: vi.fn(async () => ({ entries: [{ name: 'README.md', kind: 'file' as const, size: 1 }] })),
      filesFind: vi.fn(async () => ({ paths, truncated: false })),
    })
    const page = (covered: boolean) => (
      <CoveredRoute.Provider value={covered ? { name: 'files', params: {} } : null}>
        <FilesRoute params={{}} client={client} />
      </CoveredRoute.Provider>
    )
    const { rerender } = render(page(true))
    await screen.findByRole('treeitem', { name: 'README.md' })

    fireEvent.keyDown(document.body, { key: 'p', ctrlKey: true })
    expect(screen.queryByRole('dialog')).toBeNull()

    rerender(page(false))
    fireEvent.keyDown(document.body, { key: 'p', ctrlKey: true })
    expect(await screen.findByRole('dialog', { name: 'Go to file' })).toBeDefined()
  })

  it('shows the server’s error, and is not offered in My files', async () => {
    const client = fakeApi({
      filesTree: vi.fn(async () => ({ entries: [] })),
      filesFind: vi.fn(async () => Promise.reject(new Error('files.find: workspace has no repository yet'))),
    })
    render(<FilesRoute params={{}} client={client} />)
    fireEvent.click(await screen.findByRole('button', { name: /Go to file/ }))
    expect((await screen.findByRole('alert')).textContent).toBe('files.find: workspace has no repository yet')
    await userEvent.keyboard('{Escape}')

    act(() => useStore.getState().setFilesScope('home'))
    await waitFor(() => expect(screen.queryByRole('button', { name: /Go to file/ })).toBeNull())
    expect(screen.queryByRole('tab', { name: 'Search' })).toBeNull()
  })

  it('is not offered by a server without file search', async () => {
    useStore.setState({ info: { ...serverInfo, features: [] } })
    render(<FilesRoute params={{}} client={fakeApi({ filesTree: vi.fn(async () => ({ entries: [] })) })} />)
    await screen.findByRole('tree')
    expect(screen.queryByRole('button', { name: /Go to file/ })).toBeNull()
  })
})
