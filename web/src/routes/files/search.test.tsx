import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { EditorView } from '@codemirror/view'
import { preloadChunks } from '@/components/lazy-chunk'
import type { FilesSearchMatch, FilesSearchResult } from '@/lib/types'
import { FilesRoute } from '@/routes/files'
import { byteRange, matchTarget } from '@/routes/files/search'
import { useStore } from '@/store'
import { fakeApi, run, serverInfo, workspace } from '@/test/fixtures'

const bytes = (text: string) => new TextEncoder().encode(text).length

/** A match as the server sends it: UTF-8 byte offsets of `word` in `text`. */
function found(path: string, line: number, text: string, word: string): FilesSearchMatch {
  const start = bytes(text.slice(0, text.indexOf(word)))
  return { path, line, text, match_start: start, match_end: start + bytes(word) }
}

describe('byteRange', () => {
  it('turns UTF-8 byte offsets into string indices', () => {
    const text = 'naïve café 🎉 TODO: ship'
    const match = found('a.txt', 1, text, 'TODO')
    expect(match.match_start).toBe(text.indexOf('TODO') + 4)
    expect(byteRange(text, match.match_start, match.match_end)).toEqual([text.indexOf('TODO'), text.indexOf('TODO') + 4])
    expect(byteRange('日本語のテキスト', 9, 12)).toEqual([3, 4])
    expect(matchTarget(found('b.md', 3, '— 𝔘nicode —', '𝔘nicode'))).toEqual({ path: 'b.md', line: 3, match: { text: '— 𝔘nicode —', start: 2, end: 10 } })
  })
})

describe('Find in files', () => {
  beforeAll(() => preloadChunks())
  beforeEach(() => {
    useStore.getState().resetFiles()
    useStore.setState({
      info: { ...serverInfo, features: ['file-search'] },
      capabilities: { gateway: 'server', methods: ['*', 'files.search', 'files.tree'], ws: [] },
      workspaces: {},
      runs: {},
      filesScope: null,
      activeWorkspace: workspace.id,
    })
    useStore.getState().setWorkspaces([workspace])
    useStore.getState().setRuns([run()])
  })

  const files: Record<string, string> = {
    'src/app.ts': 'const a = 1\n    const café = "🎉 todo: later"\n',
    'docs/guide.md': '# Guide\n\nSee the TODO list.\n',
  }
  const searchApi = (filesSearch: (params: { query: string }, signal?: AbortSignal) => Promise<FilesSearchResult>) => fakeApi({
    filesTree: vi.fn(async () => ({ entries: [{ name: 'README.md', kind: 'file' as const, size: 1 }] })),
    filesRead: vi.fn(async ({ path }) => ({ content: files[path] ?? '', truncated: false, binary: false, size: 10, revision: 'r1', writable: true })),
    filesSearch: vi.fn(filesSearch),
  })
  const field = () => screen.getByRole('searchbox', { name: 'Search in files' })

  it('runs on Enter, groups lines by file, and opens a match selected in the editor', async () => {
    const client = searchApi(async () => ({
      matches: [found('docs/guide.md', 3, 'See the TODO list.', 'TODO'), found('src/app.ts', 2, '    const café = "🎉 todo: later"', 'todo')],
      truncated: true,
    }))
    render(<FilesRoute params={{}} client={client} />)
    fireEvent.keyDown(await screen.findByRole('treeitem', { name: 'README.md' }), { key: 'F', ctrlKey: true, shiftKey: true })
    await waitFor(() => expect(document.activeElement).toBe(field()))

    await userEvent.type(field(), 'todo{Enter}')
    expect(client.filesSearch).toHaveBeenCalledWith({ workspace_id: workspace.id, query: 'todo' }, expect.any(AbortSignal))
    const app = within(await screen.findByRole('group', { name: 'src/app.ts' }))
    expect(app.getByText('1').className).toContain('tabular-nums')
    expect(app.getByText('todo', { selector: 'mark' })).toBeDefined()
    expect(screen.getByRole('status').textContent).toBe('2 results in 2 files')
    expect(screen.getByText('Showing the first 2 matches. Narrow the search to see the rest.')).toBeDefined()

    fireEvent.keyDown(field(), { key: 'ArrowDown' })
    expect(document.activeElement?.getAttribute('title')).toBe('docs/guide.md:3')
    fireEvent.keyDown(document.activeElement!, { key: 'ArrowDown' })
    expect(document.activeElement?.getAttribute('title')).toBe('src/app.ts:2')
    fireEvent.click(document.activeElement!)

    expect(await screen.findByRole('tab', { name: /app\.ts/ })).toBeDefined()
    const editor = await waitFor(() => EditorView.findFromDOM(document.querySelector<HTMLElement>('.cm-editor')!)!)
    await waitFor(() => {
      const { from, to } = editor.state.selection.main
      expect(editor.state.sliceDoc(from, to)).toBe('todo')
    })
    expect(editor.state.doc.lineAt(editor.state.selection.main.from).number).toBe(2)
  })

  it('opens a Markdown match in Source, even before the file was read', async () => {
    const client = searchApi(async () => ({ matches: [found('docs/guide.md', 3, 'See the TODO list.', 'TODO')], truncated: false }))
    render(<FilesRoute params={{}} client={client} />)
    fireEvent.mouseDown(await screen.findByRole('tab', { name: 'Search' }))
    await userEvent.type(field(), 'TODO{Enter}')
    fireEvent.click(await screen.findByTitle('docs/guide.md:3'))

    expect((await screen.findByRole('tab', { name: 'Source' })).getAttribute('aria-selected')).toBe('true')
    const editor = await waitFor(() => EditorView.findFromDOM(document.querySelector<HTMLElement>('.cm-editor')!)!)
    await waitFor(() => expect(editor.state.sliceDoc(editor.state.selection.main.from, editor.state.selection.main.to)).toBe('TODO'))
  })

  it('answers with the newest search only, after a pause in typing', async () => {
    const first = Promise.withResolvers<FilesSearchResult>()
    const signals: AbortSignal[] = []
    const client = searchApi(async ({ query }, signal) => {
      signals.push(signal!)
      return query === 'old' ? first.promise : { matches: [found('src/app.ts', 1, 'const a = 1', 'a')], truncated: false }
    })
    render(<FilesRoute params={{}} client={client} />)
    fireEvent.mouseDown(await screen.findByRole('tab', { name: 'Search' }))
    await userEvent.type(field(), 'old{Enter}')
    await userEvent.clear(field())
    await userEvent.type(field(), 'new')
    expect(client.filesSearch).toHaveBeenCalledTimes(1)
    await waitFor(() => expect(client.filesSearch).toHaveBeenCalledTimes(2))
    expect(signals[0]!.aborted).toBe(true)
    await screen.findByRole('group', { name: 'src/app.ts' })

    await act(async () => first.resolve({ matches: [found('docs/guide.md', 1, '# Guide', 'Guide')], truncated: false }))
    expect(screen.queryByRole('group', { name: 'docs/guide.md' })).toBeNull()
    expect(screen.getByRole('status').textContent).toBe('1 result in 1 file')
  })

  it('drops the last location’s results when the location changes', async () => {
    const client = searchApi(async ({ run_id }: { query: string; run_id?: string }) =>
      run_id ? new Promise<FilesSearchResult>(() => {}) : { matches: [found('docs/guide.md', 3, 'See the TODO list.', 'TODO')], truncated: false })
    render(<FilesRoute params={{}} client={client} />)
    fireEvent.mouseDown(await screen.findByRole('tab', { name: 'Search' }))
    await waitFor(() => expect(document.activeElement).toBe(field()))
    await userEvent.type(field(), 'TODO{Enter}')
    await screen.findByRole('group', { name: 'docs/guide.md' })

    act(() => useStore.getState().setFilesScope('run:run_1'))
    await waitFor(() => expect(client.filesSearch).toHaveBeenLastCalledWith(expect.objectContaining({ run_id: 'run_1', query: 'TODO' }), expect.any(AbortSignal)))
    expect(screen.getByRole('status').textContent).toBe('Searching…')
    expect(screen.queryByRole('group', { name: 'docs/guide.md' })).toBeNull()
  })

  it('sends Match case and Regex, and shows the server’s refusal and an empty answer as they are', async () => {
    const client = searchApi(async ({ query }) => {
      if (query === '\\1') throw new Error('invalid search query: error parsing regexp: invalid escape sequence: `\\1`')
      return { matches: [], truncated: false }
    })
    render(<FilesRoute params={{}} client={client} />)
    fireEvent.mouseDown(await screen.findByRole('tab', { name: 'Search' }))
    fireEvent.click(screen.getByRole('button', { name: 'Match case' }))
    fireEvent.click(screen.getByRole('button', { name: 'Regex' }))
    expect(screen.getByRole('button', { name: 'Regex' }).getAttribute('aria-pressed')).toBe('true')
    fireEvent.change(field(), { target: { value: '\\1' } })
    fireEvent.keyDown(field(), { key: 'Enter' })
    expect(client.filesSearch).toHaveBeenLastCalledWith({ workspace_id: workspace.id, query: '\\1', regex: true, case_sensitive: true }, expect.any(AbortSignal))
    expect((await screen.findByRole('alert')).textContent).toBe('invalid search query: error parsing regexp: invalid escape sequence: `\\1`')

    fireEvent.change(field(), { target: { value: 'nothing' } })
    fireEvent.keyDown(field(), { key: 'Enter' })
    await waitFor(() => expect(screen.getByRole('status').textContent).toBe('No results.'))
  })
})
