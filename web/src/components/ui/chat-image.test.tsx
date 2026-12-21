import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { Markdown } from '@/components/ui/markdown'
import { api } from '@/lib/api'
import { RunFileLinks } from '@/routes/files/path-link'
import { useStore } from '@/store'
import { run, runRecords } from '@/test/fixtures'

const preview = (text: string, id = 'run_1') => <RunFileLinks run={run({ id })}><Markdown text={text} /></RunFileLinks>

beforeEach(() => {
  useStore.setState({ capabilities: { gateway: 'server', methods: ['*'], ws: [] } })
  vi.stubGlobal('IntersectionObserver', class {
    constructor(readonly callback: IntersectionObserverCallback) {}
    observe() { this.callback([{ isIntersecting: true } as IntersectionObserverEntry], this as unknown as IntersectionObserver) }
    disconnect() {}
  })
  Object.assign(URL, { createObjectURL: vi.fn(() => 'blob:picture'), revokeObjectURL: vi.fn() })
  vi.spyOn(api, 'devArtifactDownload').mockResolvedValue(new Blob(['picture'], { type: 'image/png' }))
  vi.spyOn(api, 'filesDownload').mockResolvedValue({ content_base64: 'eA==', size: 1 })
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

test('sandbox pictures are scoped to the run, zoomable, and released on session changes', async () => {
  const path = '/tmp/draft-proof-bkVP55/01-desktop.png'
  const text = `![Desktop](sandbox:${path})`
  const view = render(preview(text))
  fireEvent.click(await screen.findByRole('button', { name: 'Open Desktop full size' }))
  expect(screen.getByRole('dialog', { name: 'Desktop' })).toBeDefined()
  const artifact_id = 'tmp:' + Buffer.from(path).toString('base64url')
  expect(api.devArtifactDownload).toHaveBeenCalledWith({ run_id: 'run_1', artifact_id }, expect.any(AbortSignal))
  view.rerender(preview(text, 'run_2'))
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(URL.revokeObjectURL).toHaveBeenCalledWith('blob:picture')
  expect((await screen.findByAltText('Desktop')).getAttribute('src')).toBe('blob:picture')
  expect(api.devArtifactDownload).toHaveBeenLastCalledWith({ run_id: 'run_2', artifact_id }, expect.any(AbortSignal))
})

test('relative, file and workspace images use Files, not the gateway origin, and linked images keep their links', async () => {
  render(preview('[![icon](./icon.png)](https://example.org)\n\n![plot](file:///workspace/charts/a%20b.svg)\n\n![demo](/workspace/demo.gif)'))
  const icon = await screen.findByAltText('icon')
  expect(icon.closest('button')).toBeNull()
  expect(icon.closest('a')?.href).toBe('https://example.org/')
  expect((await screen.findByAltText('plot')).getAttribute('src')).toBe('data:image/svg+xml;base64,eA==')
  expect((await screen.findByAltText('demo')).getAttribute('src')).toBe('data:image/gif;base64,eA==')
  expect(vi.mocked(api.filesDownload).mock.calls.map(([p]) => p.path)).toEqual(['icon.png', 'charts/a b.svg', 'demo.gif'])
})

test('no browser navigation to sandbox files, parent paths, scripts or arbitrary data', async () => {
  const text = '[file](sandbox:/tmp/a.png)\n\n![private](sandbox:/tmp/%2e%2e/home/key.png) ![bad](javascript:alert) ![code](data:text/html,example)'
  const { container } = render(preview(text))
  await screen.findByText(/Invalid image path/)
  expect(container.querySelector('a')?.getAttribute('href')).toBe('')
  expect(container.querySelector('img')).toBeNull()
  expect(api.filesDownload).not.toHaveBeenCalled()
  expect(api.devArtifactDownload).not.toHaveBeenCalled()
})

test('sleeping chat waits for Resume, then loads temporary images without a manual retry', async () => {
  useStore.setState({ runs: runRecords(run({ asleep_since: '2026-08-14T10:05:00Z' })) })
  render(preview('![Preview](sandbox:/tmp/preview.png)'))
  expect(screen.getByText(/Resume the session/)).toBeDefined()
  expect(api.devArtifactDownload).not.toHaveBeenCalled()
  act(() => useStore.setState({ runs: runRecords(run()) }))
  expect((await screen.findByAltText('Preview')).getAttribute('src')).toBe('blob:picture')
})

test('a protocol-relative web image never goes through Files', () => {
  render(preview('![Logo](//cdn.example.org/logo.png)'))
  const logo = screen.getByAltText('Logo')
  expect(logo.getAttribute('src')).toBe('//cdn.example.org/logo.png')
  expect(logo.getAttribute('referrerpolicy')).toBe('no-referrer')
  expect(api.filesDownload).not.toHaveBeenCalled()
})

test('an unavailable image names the failure and retries without showing a broken image', async () => {
  vi.mocked(api.devArtifactDownload).mockRejectedValueOnce(new Error('file not found'))
  render(preview('![Chart](/tmp/a.png)'))
  await screen.findByText(/Chart \/ file not found/)
  expect(screen.queryByRole('img')).toBeNull()
  fireEvent.click(screen.getByText('Retry'))
  fireEvent.error(await screen.findByAltText('Chart'))
  expect(screen.getByText(/could not be decoded/)).toBeDefined()
})
