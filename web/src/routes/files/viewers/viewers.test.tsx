import { fireEvent, render, screen } from '@testing-library/react'
import { ApiError, type Api } from '@/lib/api'
import { FileEditor } from '@/routes/files/editor'
import type { Selection } from '@/routes/files/sources'
import { useStore } from '@/store'
import { bob, fakeApi, run, serverInfo, workspace } from '@/test/fixtures'

const png = [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a]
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

function open(path: string, client: Api) {
  const selection = at(path)
  render(<FileEditor selection={selection} tabs={[selection]} mode="file" onMode={() => {}} onSelect={() => {}} onClose={() => {}} client={client} epoch={0} />)
}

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
})
