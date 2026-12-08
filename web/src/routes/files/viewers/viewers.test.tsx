import { act, fireEvent, render, screen } from '@testing-library/react'
import { ApiError, type Api } from '@/lib/api'
import type { FileTreeEntry } from '@/lib/types'
import { FileEditor } from '@/routes/files/editor'
import { type SelectFile, type Selection, sourceKey } from '@/routes/files/sources'
import { linkedPath } from '@/routes/files/viewers/markdown'
import { NotebookView } from '@/routes/files/viewers/notebook'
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

  it('opens Markdown over 256 KiB in Source', async () => {
    open('big.md', fakeApi({ filesRead: text('# Big\n', { size: (256 << 10) + 1 }) }))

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
