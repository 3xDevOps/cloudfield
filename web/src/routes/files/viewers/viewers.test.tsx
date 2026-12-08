import { readFileSync } from 'node:fs'
import { act, fireEvent, render, renderHook, screen, waitFor } from '@testing-library/react'
import { api, ApiError, type Api } from '@/lib/api'
import type { FileTreeEntry } from '@/lib/types'
import { FileEditor } from '@/routes/files/editor'
import { type SelectFile, type Selection, sourceKey } from '@/routes/files/sources'
import { linkedPath } from '@/routes/files/viewers/markdown'
import { NotebookView } from '@/routes/files/viewers/notebook'
import { useFileSuggestions } from '@/routes/run/composer-menus'
import { useStore } from '@/store'
import { bob, fakeApi, run, serverInfo, workspace } from '@/test/fixtures'

vi.mock('@/routes/files/viewers/csv', async (original) => {
  const actual = await original<typeof import('@/routes/files/viewers/csv')>()
  return {
    parseDelimited: (text: string, delimiter: string, limit: number) => {
      if (text === 'boom') throw new Error('the viewer broke')
      return actual.parseDelimited(text, delimiter, limit)
    },
  }
})

const png = [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a]
const pngBase64 = btoa(String.fromCharCode(...png))
const download = (content_base64 = pngBase64) => vi.fn(async () => ({ content_base64, size: atob(content_base64).length }))
const at = (path: string): Selection => ({ kind: 'workspace', workspaceID: workspace.id, runID: 'run_1', path, label: 'run' })
const text = (content: string, more: { binary?: boolean; size?: number } = {}) =>
  vi.fn(async () => ({ content, truncated: false, binary: false, size: content.length, revision: 'r1', writable: true, ...more }))

function server(fileOps = true) {
  useStore.getState().resetFiles()
  useStore.setState({
    info: { ...serverInfo, member: bob, features: fileOps ? ['file-ops'] : [] },
    capabilities: { gateway: 'server', methods: fileOps ? ['*', 'files.ops'] : ['*'], ws: [] },
    workspaces: { [workspace.id]: workspace },
    runs: {},
  })
  useStore.getState().setRuns([run({ member_id: bob.id })])
}

function open(path: string, client: Api, onSelect: SelectFile = () => {}) {
  const editor = (file: string) => <FileEditor selection={at(file)} tabs={[at(file)]} mode="file" onMode={() => {}} onSelect={onSelect} onClose={() => {}} client={client} epoch={0} />
  const view = render(editor(path))
  return { reopen: (file: string) => view.rerender(editor(file)) }
}

const blobs = () => vi.mocked(URL.createObjectURL).mock.calls.map(([blob]) => blob as Blob)

beforeEach(() => {
  server()
  Object.assign(URL, { createObjectURL: vi.fn(() => 'blob:viewer'), revokeObjectURL: () => {} })
})
afterEach(() => vi.restoreAllMocks())

describe('file viewers', () => {
  it('shows a session image from its downloaded bytes, without reading it as text', async () => {
    const client = fakeApi({ filesDownload: vi.fn(async () => ({ content_base64: btoa(String.fromCharCode(...png)), size: png.length })) })
    open('assets/logo.png', client)

    expect((await screen.findByRole('img', { name: 'logo.png' })).getAttribute('src')).toBe('blob:viewer')
    expect(client.filesDownload).toHaveBeenCalledWith({ workspace_id: workspace.id, run_id: 'run_1', path: 'assets/logo.png' })
    expect(client.filesRead).not.toHaveBeenCalled()
    const blob = vi.mocked(URL.createObjectURL).mock.calls[0][0] as Blob
    expect([...new Uint8Array(await blob.arrayBuffer())]).toEqual(png)
    expect(screen.queryByRole('button', { name: 'Save' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Download' })).toBeDefined()
  })

  it('says a server without file downloads is too old, with its error', async () => {
    server(false)
    const client = fakeApi({ filesDownload: vi.fn(async () => Promise.reject(new ApiError(200, 'method not found: files.download'))) })
    open('logo.png', client)

    expect((await screen.findByRole('status')).textContent).toBe('This server is too old to send this file: method not found: files.download')
  })

  it('shows a file that is not text as a card with Download and Open as text', async () => {
    const client = fakeApi({ filesRead: text('\u0000�', { binary: true, size: 2048 }) })
    open('build/app.bin', client)

    expect(await screen.findByText('2.0 KB')).toBeDefined()
    expect(screen.getByRole('heading', { name: 'app.bin' })).toBeDefined()
    expect(screen.getByRole('button', { name: 'Download' })).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Open as text' }))
    expect((await screen.findByRole('textbox', { name: 'Edit build/app.bin' })).getAttribute('aria-readonly')).toBe('true')
  })

  it('opens Markdown rendered, with its source one click away', async () => {
    const client = fakeApi({ filesRead: text('# Notes\n\nSome **bold** text.\n') })
    open('notes.md', client)

    expect(await screen.findByRole('heading', { name: 'Notes' })).toBeDefined()
    fireEvent.mouseDown(screen.getByRole('tab', { name: 'Source' }))
    expect(await screen.findByRole('textbox', { name: 'Edit notes.md' })).toBeDefined()
  })

  it('shows a CSV file as a table', async () => {
    const client = fakeApi({ filesRead: text('name,size\n"logo, small.png",12\n') })
    open('files.csv', client)

    expect((await screen.findAllByRole('columnheader')).map((cell) => cell.textContent)).toEqual(['name', 'size'])
    expect(screen.getAllByRole('cell').map((cell) => cell.textContent)).toEqual(['logo, small.png', '12'])
  })

  it('types every blob it makes from the extension, and decodes with the browser when it can', async () => {
    const fromBase64 = vi.fn((b64: string) => Uint8Array.from(atob(b64), (char) => char.charCodeAt(0)))
    Object.assign(Uint8Array, { fromBase64 })
    try {
      open('assets/logo.png', fakeApi({ filesDownload: download() }))
      await screen.findByRole('img', { name: 'logo.png' })
    } finally {
      delete (Uint8Array as { fromBase64?: unknown }).fromBase64
    }
    expect(fromBase64).toHaveBeenCalledWith(pngBase64)
    expect(blobs().map((blob) => blob.type)).toEqual(['image/png'])
  })

  it('draws an SVG from a data URL, which has no origin when opened as a page', async () => {
    open('icon.svg', fakeApi({ filesRead: text('<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>') }))

    expect((await screen.findByRole('img', { name: 'icon.svg' })).getAttribute('src')).toMatch(/^data:image\/svg\+xml[;,]/)
    expect(URL.createObjectURL).not.toHaveBeenCalled()
  })

  it('shows a picture the browser cannot draw as a card with Download and Open as text', async () => {
    const pointer = 'version https://git-lfs.github.com/spec/v1\n'
    open('logo.png', fakeApi({ filesDownload: download(btoa(pointer)) }))
    fireEvent.error(await screen.findByRole('img', { name: 'logo.png' }))

    expect(screen.getByRole('status').textContent).toBe('This picture cannot be shown.')
    expect(screen.getByRole('button', { name: 'Download' })).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Open as text' }))
    expect((await screen.findByRole('textbox', { name: 'Edit logo.png' })).textContent).toBe(pointer.trim())
  })

  it('reloads with the tree’s refresh icon, and turns off Fit and 100% for a picture that fits', async () => {
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({ width: 800, height: 600 } as DOMRect)
    open('logo.png', fakeApi({ filesDownload: download() }))
    const img = await screen.findByRole('img', { name: 'logo.png' })
    expect(screen.getByRole('button', { name: 'Reload' }).querySelector('.lucide-refresh-cw')).not.toBeNull()
    expect(img.style.background).toContain('color-mix(in srgb, var(--text) 18%, var(--canvas))')
    expect(screen.getByRole('tab', { name: 'Fit' }).hasAttribute('disabled')).toBe(false)

    Object.defineProperties(img, { naturalWidth: { value: 3 }, naturalHeight: { value: 2 } })
    fireEvent.load(img)
    expect(screen.getByRole('tab', { name: 'Fit' }).hasAttribute('disabled')).toBe(true)
    expect(screen.getByRole('tab', { name: '100%' }).hasAttribute('disabled')).toBe(true)
  })

  it('shows a PDF in the browser’s viewer without its toolbar, with the file size in the bar', async () => {
    Object.defineProperty(navigator, 'pdfViewerEnabled', { value: true, configurable: true })
    open('spec.pdf', fakeApi({ filesDownload: download(btoa('%PDF-1.7\n')) }))

    expect(await screen.findByText('9 B')).toBeDefined()
    expect(document.querySelector('iframe')?.getAttribute('src')).toBe('blob:viewer#toolbar=0&navpanes=0')
    expect(blobs().map((blob) => blob.type)).toEqual(['application/pdf'])
  })

  it('waits for the folder listing before reading a file of unknown size, then holds a large one', async () => {
    const listing = sourceKey(at('media/clip.mp4'), 'media')
    useStore.getState().setTree(listing, { entries: [], loading: true })
    const client = fakeApi({ filesDownload: download() })
    open('media/clip.mp4', client)

    expect(await screen.findByText('Loading file…')).toBeDefined()
    act(() => useStore.getState().setTree(listing, { entries: [{ name: 'clip.mp4', kind: 'file', size: 20 << 20 } as FileTreeEntry], loading: false }))
    expect(await screen.findByText('Opening a file this large can slow this tab down.')).toBeDefined()
    expect(client.filesDownload).not.toHaveBeenCalled()
  })

  it('asks for the folder listing of a file opened from a link before reading it, and holds a large one unread', async () => {
    let answer!: (listing: { entries: FileTreeEntry[] }) => void
    const filesTree = vi.fn(() => new Promise<{ entries: FileTreeEntry[] }>((resolve) => { answer = resolve }))
    const client = fakeApi({ filesTree, filesDownload: download() })
    open('media/clip.mp4', client)

    expect(await screen.findByText('Loading file…')).toBeDefined()
    await waitFor(() => expect(filesTree).toHaveBeenCalledWith({ workspace_id: workspace.id, run_id: 'run_1', path: 'media' }))
    expect(client.filesDownload).not.toHaveBeenCalled()
    act(() => answer({ entries: [{ name: 'clip.mp4', kind: 'file', size: 20 << 20 }] }))
    expect(await screen.findByText('Opening a file this large can slow this tab down.')).toBeDefined()
    expect(client.filesDownload).not.toHaveBeenCalled()
  })

  it.each([
    ['fails', async () => Promise.reject(new Error('no such folder'))],
    ['lacks the file', async () => ({ entries: [] })],
  ])('reads a file whose folder listing %s', async (_, filesTree) => {
    open('media/logo.png', fakeApi({ filesTree: vi.fn(filesTree) as Api['filesTree'], filesDownload: download() }))
    expect(await screen.findByRole('img', { name: 'logo.png' })).toBeDefined()
  })

  it('reads a file in a folder the composer’s @ suggestions listed', async () => {
    vi.spyOn(api, 'filesTree').mockResolvedValue({ entries: [{ name: 'README.txt', kind: 'file', size: 1 }] })
    const suggestions = renderHook(() => useFileSuggestions(workspace.id, 'run_1', ''))
    await waitFor(() => expect(suggestions.result.current).toHaveLength(1))
    expect(useStore.getState().trees[sourceKey(at(''), '')]?.loading).toBe(false)

    const client = fakeApi({ filesRead: text('notes') })
    open('notes.txt', client)
    await waitFor(() => expect(client.filesRead).toHaveBeenCalled())
  })

  it.each([
    ['entries', { entries: [{ name: 'README.txt', kind: 'file', size: 1 } as FileTreeEntry] }],
    ['an error', { entries: [], error: 'files.tree: no such folder' }],
  ])('does not wait on a listing still marked loading that has %s', async (_, listing) => {
    useStore.getState().setTree(sourceKey(at(''), ''), { ...listing, loading: true })
    const client = fakeApi({ filesRead: text('notes') })
    open('notes.txt', client)
    await waitFor(() => expect(client.filesRead).toHaveBeenCalled())
  })

  it('keeps an image it read when its folder listing is read again', async () => {
    const listing = sourceKey(at('media/logo.png'), 'media')
    const client = fakeApi({ filesDownload: download() })
    open('media/logo.png', client)
    await screen.findByRole('img', { name: 'logo.png' })

    act(() => useStore.getState().setTree(listing, { entries: [], loading: true }))
    expect(screen.getByRole('img', { name: 'logo.png' })).toBeDefined()
    expect(client.filesDownload).toHaveBeenCalledOnce()
  })

  it('offers Find only while the editor is shown', async () => {
    const { reopen } = open('logo.png', fakeApi({ filesDownload: download(), filesRead: text('# Notes\n') }))
    await screen.findByRole('img', { name: 'logo.png' })
    expect(screen.queryByRole('button', { name: 'Find and replace' })).toBeNull()

    reopen('notes.md')
    await screen.findByRole('heading', { name: 'Notes' })
    expect(screen.queryByRole('button', { name: 'Find and replace' })).toBeNull()
    fireEvent.mouseDown(screen.getByRole('tab', { name: 'Source' }))
    await screen.findByRole('textbox', { name: 'Edit notes.md' })
    expect(screen.getByRole('button', { name: 'Find and replace' })).toBeDefined()
  })

  it('opens Markdown over 32 KiB in Source', async () => {
    open('big.md', fakeApi({ filesRead: text('# Big\n', { size: (32 << 10) + 1 }) }))

    expect(await screen.findByRole('textbox', { name: 'Edit big.md' })).toBeDefined()
    expect(screen.queryByRole('heading', { name: 'Big' })).toBeNull()
  })

  it('keeps raw HTML as text, strips script links, and sends no referrer for remote images', async () => {
    const markdown = '![remote](https://example.com/a.png)\n\n<script>alert(1)</script>\n\n[js](javascript:alert(1)) [data](data:text/html,hi)\n'
    open('notes.md', fakeApi({ filesRead: text(markdown) }))

    expect((await screen.findByRole('img', { name: 'remote' })).getAttribute('referrerpolicy')).toBe('no-referrer')
    expect(document.querySelector('script')).toBeNull()
    expect(screen.getByText('<script>alert(1)</script>')).toBeDefined()
    for (const name of ['js', 'data']) expect(screen.getByText(name).closest('a')?.getAttribute('href') ?? '').not.toMatch(/javascript|data/)
  })

  it('reads relative images with the source’s download and opens relative links in Files', async () => {
    const onSelect = vi.fn()
    const filesDownload = vi.fn(async ({ path }: { path: string }) => {
      if (path === 'docs/missing.png') throw new Error('no such file')
      return { content_base64: path.endsWith('.svg') ? btoa('<svg/>') : pngBase64, size: 6 }
    })
    const markdown = '# Steps\n\n![logo](img/logo.png) ![icon](../icon.svg) ![gone](missing.png)\n\n[setup](setup.md) [top](#steps) [site](https://example.com/)\n'
    open('docs/guide.md', fakeApi({ filesRead: text(markdown), filesDownload: filesDownload as Api['filesDownload'] }), onSelect)

    expect((await screen.findByRole('img', { name: 'logo' })).getAttribute('src')).toBe('blob:viewer')
    expect(blobs().map((blob) => blob.type)).toEqual(['image/png'])
    expect(screen.getByRole('img', { name: 'icon' }).getAttribute('src')).toBe(`data:image/svg+xml;base64,${btoa('<svg/>')}`)
    expect(await screen.findByText('gone')).toBeDefined()
    expect(filesDownload.mock.calls.map(([params]) => params.path).sort()).toEqual(['docs/img/logo.png', 'docs/missing.png', 'icon.svg'])

    fireEvent.click(screen.getByRole('link', { name: 'setup' }))
    expect(onSelect).toHaveBeenCalledWith(expect.objectContaining({ runID: 'run_1' }), 'docs/setup.md')
    fireEvent.click(screen.getByRole('link', { name: 'top' }))
    expect(vi.mocked(Element.prototype.scrollIntoView).mock.contexts.at(-1)).toBe(screen.getByRole('heading', { name: 'Steps' }))
    expect(screen.getByRole('link', { name: 'site' }).getAttribute('target')).toBe('_blank')
  })

  it('reads each picture a preview names once, only pictures, and stops at 16 MiB', async () => {
    const mib = 1 << 20
    useStore.getState().setTree(sourceKey(at('huge.png'), ''), { entries: [{ name: 'huge.png', kind: 'file', size: 20 * mib }] })
    const filesDownload = vi.fn(async ({ path }: { path: string }) => ({ content_base64: pngBase64, size: path === 'shot.png' ? 1 : 10 * mib }))
    const repeated = Array.from({ length: 400 }, (_, index) => `![shot ${index}](shot.png?${index})`).join(' ')
    const markdown = `${repeated}\n\n![huge](huge.png)\n\n![notes](notes.txt)\n\n![one](one.png)\n\n![two](two.png)\n\n![three](three.png)\n`
    open('guide.md', fakeApi({ filesRead: text(markdown), filesDownload: filesDownload as Api['filesDownload'] }))

    expect(await screen.findByText('three')).toBeDefined()
    expect(screen.getByText('huge')).toBeDefined()
    expect(screen.getByText('notes')).toBeDefined()
    expect(await screen.findAllByRole('img', { name: /^shot / })).toHaveLength(400)
    expect(screen.getByRole('img', { name: 'two' })).toBeDefined()
    expect(filesDownload.mock.calls.map(([params]) => params.path)).toEqual(['shot.png', 'one.png', 'two.png'])
  })

  it('styles the Markdown file preview apart from chat', async () => {
    open('notes.md', fakeApi({ filesRead: text('# Notes\n\n- [x] done\n') }))
    expect((await screen.findByRole('heading', { name: 'Notes' })).closest('.file-markdown')).not.toBeNull()
    const css = readFileSync('src/index.css', 'utf8')
    const rule = (selector: string) => css.match(new RegExp(`${selector.replace(/[.*+[\]]/g, '\\$&')} \\{([^}]*)\\}`))?.[1] ?? ''
    expect(rule('.file-markdown .markdown h1')).toContain('font-size: 1.5rem')
    expect(rule('.file-markdown .markdown h1')).toContain('border-bottom: 1px solid var(--seam)')
    expect(rule('.file-markdown .markdown h2')).toContain('font-size: 1.25rem')
    expect(rule('.file-markdown .markdown h3')).toContain('font-size: 1.0625rem')
    expect(rule('.file-markdown .markdown > * + *')).toContain('margin-top: 0.75rem')
    expect(rule('.file-markdown .markdown > *')).toContain('line-height: 1.6')
    expect(rule('.file-markdown .markdown th')).toContain('background: var(--chrome)')
    expect(rule('.file-markdown .markdown .contains-task-list')).toContain('list-style: none')
    expect(rule(".file-markdown [data-slot='code']")).toContain('background-color: var(--hover)')
  })

  it('reads a CSV with a byte order mark, right-aligns number columns and counts rows in the bar', async () => {
    open('files.csv', fakeApi({ filesRead: text('﻿"id","name","size"\n1,a,12\n2,b,\n') }))

    const headers = await screen.findAllByRole('columnheader')
    expect(headers.map((cell) => cell.textContent)).toEqual(['id', 'name', 'size'])
    expect(headers.map((cell) => cell.className.includes('text-right'))).toEqual([true, false, true])
    expect(headers[0].className).toContain('text-muted')
    expect(headers[0].className).toContain('border-b-2')
    expect(screen.getAllByRole('cell')[0].className).toContain('tabular-nums')
    expect(screen.getByText('2 rows · 3 columns')).toBeDefined()
  })

  it('shows at most 200 columns and 20,000 cells of a table', async () => {
    const row = (index: number) => Array.from({ length: 250 }, (_, column) => `${index}.${column}`).join(',')
    open('wide.csv', fakeApi({ filesRead: text(Array.from({ length: 151 }, (_, index) => row(index)).join('\n')) }))

    expect(await screen.findByText('Showing the first 100 rows and 200 columns. Source has the whole file.')).toBeDefined()
    expect(document.querySelectorAll('th')).toHaveLength(200)
    expect(document.querySelectorAll('td')).toHaveLength(20_000)
    expect(screen.getByText('150 rows · 250 columns')).toBeDefined()
  })

  it('keeps the editor working after a viewer throws', async () => {
    const { reopen } = open('bad.csv', fakeApi({ filesRead: vi.fn(async ({ path }: { path: string }) => ({ content: path === 'bad.csv' ? 'boom' : 'a\n1\n', truncated: false, binary: false, size: 4, revision: 'r1', writable: true })) as Api['filesRead'] }))

    expect((await screen.findByRole('alert')).textContent).toContain('the viewer broke')
    reopen('good.csv')
    expect((await screen.findAllByRole('columnheader')).map((cell) => cell.textContent)).toEqual(['a'])
  })

  it.each([
    'null',
    '{"cells":{}}',
    '{"cells":[null]}',
    '{"cells":[{"cell_type":"code","source":5}]}',
    '{"cells":[{"cell_type":"code","source":"x","outputs":{}}]}',
    '{"cells":[{"cell_type":"code","source":"x","outputs":[{"output_type":"display_data","data":{"image/png":{}}}]}]}',
  ])('says %s is not a notebook it reads', (notebook) => {
    render(<NotebookView text={notebook} />)
    expect(screen.getByRole('alert').textContent).toBe('This is not a notebook this viewer reads. Source has its text.')
  })

  it('shows a notebook Markdown cell over 32 KiB as plain text', () => {
    const big = `# Big\n${'a'.repeat(32 << 10)}`
    render(<NotebookView text={JSON.stringify({ cells: [{ cell_type: 'markdown', source: big }] })} />)

    expect(screen.queryByRole('heading', { name: 'Big' })).toBeNull()
    expect(document.querySelector('pre')?.textContent).toBe(big)
  })

  it('sends no referrer for a remote image in a notebook Markdown cell', () => {
    render(<NotebookView text={JSON.stringify({ cells: [{ cell_type: 'markdown', source: '![remote](https://example.com/a.png)' }] })} />)
    expect(screen.getByRole('img', { name: 'remote' }).getAttribute('referrerpolicy')).toBe('no-referrer')
  })

  it('shows the first 500 cells of a notebook', () => {
    render(<NotebookView text={JSON.stringify({ cells: Array.from({ length: 501 }, (_, index) => ({ cell_type: 'raw', source: `cell ${index}` })) })} />)

    expect(document.querySelectorAll('code')).toHaveLength(500)
    expect(screen.getByText('Showing the first 500 of 501 cells. Source has the whole file.')).toBeDefined()
  })

  it('names the format of an nbformat 3 notebook', () => {
    render(<NotebookView text={'{"nbformat":3,"worksheets":[{"cells":[{"cell_type":"code","input":"1"}]}]}'} />)
    expect(screen.getByRole('alert').textContent).toBe('This notebook is in nbformat 3, which this viewer does not read. Source has its text.')
  })
})

describe('linkedPath', () => {
  it('reads a link the way GitHub does, from the file’s folder', () => {
    expect(linkedPath('img/a%20b.png', 'docs/guide.md')).toBe('docs/img/a b.png')
    expect(linkedPath('../README.md', 'docs/guide.md')).toBe('README.md')
    expect(linkedPath('/LICENSE', 'docs/guide.md')).toBe('LICENSE')
    expect(linkedPath('setup.md#install', 'README.md')).toBe('setup.md')
  })

  it('leaves other sites alone', () => {
    for (const href of ['https://example.com/a.md', '//cdn.example.com/a.png', 'mailto:someone@example.com']) expect(linkedPath(href, 'docs/guide.md')).toBeNull()
  })
})
