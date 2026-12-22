import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { PictureMessage } from '@/components/ui/chat-image'
import { Markdown } from '@/components/ui/markdown'
import { api } from '@/lib/api'
import { RunFileLinks } from '@/routes/files/path-link'
import { useStore } from '@/store'
import { run, runRecords } from '@/test/fixtures'
import { loadPictures } from '@/test/pictures'

const preview = (text: string, id = 'run_1', message?: string) => (
  <RunFileLinks run={run({ id })}><PictureMessage value={message}><Markdown text={text} /></PictureMessage></RunFileLinks>
)
/** A download that ends only when it is cut short. */
const endless = (signal?: AbortSignal) => new Promise<never>((_, reject) => signal!.addEventListener('abort', () => reject(signal!.reason)))
const handle = (path: string) => 'tmp:' + Buffer.from(path).toString('base64url')

beforeEach(() => {
  // Another member signing in drops the pictures the last test kept.
  useStore.setState({ capabilities: { gateway: 'server', methods: ['*'], ws: [] }, identityKey: crypto.randomUUID(), runs: {} })
  loadPictures()
  Object.assign(URL, { createObjectURL: vi.fn(() => 'blob:picture'), revokeObjectURL: vi.fn() })
  vi.spyOn(api, 'devArtifactDownload').mockResolvedValue(new Blob(['picture'], { type: 'image/png' }))
  vi.spyOn(api, 'filesDownload').mockResolvedValue({ content_base64: 'eA==', size: 1 })
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

test('sandbox pictures are scoped to the run, zoomable, and released when another member signs in', async () => {
  const path = '/tmp/draft-proof-bkVP55/01-desktop.png'
  const text = `![Desktop](sandbox:${path})`
  const view = render(preview(text))
  fireEvent.click(await screen.findByRole('button', { name: 'Open Desktop full size' }))
  expect(screen.getByRole('dialog', { name: 'Desktop' })).toBeDefined()
  const artifact_id = handle(path)
  expect(api.devArtifactDownload).toHaveBeenCalledWith({ run_id: 'run_1', artifact_id }, expect.any(AbortSignal))
  view.rerender(preview(text, 'run_2'))
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(screen.queryByAltText('Desktop')).toBeNull()
  expect((await screen.findByAltText('Desktop')).getAttribute('src')).toBe('blob:picture')
  expect(api.devArtifactDownload).toHaveBeenLastCalledWith({ run_id: 'run_2', artifact_id }, expect.any(AbortSignal))
  expect(URL.revokeObjectURL).not.toHaveBeenCalled()
  act(() => useStore.setState({ identityKey: 'someone else' }))
  expect(URL.revokeObjectURL).toHaveBeenCalledTimes(2)
  expect(screen.queryByAltText('Desktop')).toBeNull()
  await screen.findByAltText('Desktop')
  expect(api.devArtifactDownload).toHaveBeenCalledTimes(3)
})

test('a picture whose row scrolled away comes back at once, at its size, without another download', async () => {
  const text = '![Desktop](sandbox:/tmp/a.png)'
  const row = render(preview(text, 'run_1', 'm1'))
  await screen.findByAltText('Desktop')
  row.unmount()
  render(preview(text, 'run_1', 'm1'))
  const { style } = screen.getByAltText('Desktop')
  expect(style.width).toBe('min(1280px, 96dvh)')
  expect(style.aspectRatio).toBe('1280 / 800')
  expect(api.devArtifactDownload).toHaveBeenCalledTimes(1)
})

test('an open picture stays when a session is deleted, and goes when access changes', async () => {
  render(preview('![Desktop](sandbox:/tmp/a.png)'))
  fireEvent.click(await screen.findByRole('button', { name: 'Open Desktop full size' }))
  act(() => useStore.getState().noteReachChange())
  expect(screen.getByRole('dialog', { name: 'Desktop' })).toBeDefined()
  expect(URL.revokeObjectURL).not.toHaveBeenCalled()
  act(() => useStore.getState().noteAccessChange())
  expect(URL.revokeObjectURL).toHaveBeenCalledTimes(1)
  await screen.findByAltText('Desktop')
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(api.devArtifactDownload).toHaveBeenCalledTimes(2)
})

test('the pictures shown longest ago go once those kept weigh too much', async () => {
  const large = new Blob(['picture'], { type: 'image/png' })
  Object.defineProperty(large, 'size', { value: 8 * 1024 * 1024 })
  vi.mocked(api.devArtifactDownload).mockResolvedValue(large)
  vi.mocked(URL.createObjectURL).mockImplementation(() => `blob:${vi.mocked(URL.createObjectURL).mock.calls.length}`)
  for (let shot = 1; shot <= 33; shot++) {
    const row = render(preview(`![Shot](/tmp/${shot}.png)`, 'run_1', 'm1'))
    await screen.findByAltText('Shot')
    row.unmount()
  }
  expect(vi.mocked(URL.revokeObjectURL).mock.calls).toEqual([['blob:1']])
})

test('a later message shows what its path holds by then, and the earlier one keeps its picture', async () => {
  let made = 0
  vi.mocked(URL.createObjectURL).mockImplementation(() => `blob:${++made}`)
  const text = '![Shot](sandbox:/tmp/shot.png)'
  render(preview(text, 'run_1', 'm1'))
  expect((await screen.findByAltText('Shot')).getAttribute('src')).toBe('blob:1')
  render(preview(text, 'run_1', 'm2'))
  await vi.waitFor(() => expect(screen.getAllByAltText('Shot').map((image) => image.getAttribute('src'))).toEqual(['blob:1', 'blob:2']))
})

test('a reply full of pictures measures each once to start the first', async () => {
  vi.mocked(api.devArtifactDownload).mockImplementation((_, signal) => endless(signal))
  const measured = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect')
  render(preview(Array.from({ length: 50 }, (_, shot) => `![${shot}](/tmp/${shot}.png)`).join('\n\n')))
  await vi.waitFor(() => expect(api.devArtifactDownload).toHaveBeenCalledTimes(4))
  expect(measured).toHaveBeenCalledTimes(50)
})

test('a picture of a session without a checkout says so without a request', () => {
  render(<RunFileLinks run={run({ status: 'merged' })}><Markdown text="![Chart](/tmp/a.png)" /></RunFileLinks>)
  expect(screen.getByText('Chart / The session no longer has a live checkout.')).toBeDefined()
  expect(api.devArtifactDownload).not.toHaveBeenCalled()
})

test.each(['/tmp', '/workspace'])('%s pictures nearest the screen load first, in the place of those scrolled past', async (root) => {
  const signals = new Map<string, AbortSignal>()
  const read = (path: string, signal?: AbortSignal) => {
    signals.set(/\d+/.exec(path)![0], signal!)
    return endless(signal)
  }
  vi.mocked(api.devArtifactDownload).mockImplementation(({ artifact_id }, signal) => read(atob(artifact_id.slice(4)), signal))
  vi.mocked(api.filesDownload).mockImplementation(({ path }, signal) => read(path, signal))
  let tops = Array.from({ length: 6 }, (_, shot) => -500 * (6 - shot))
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
    const top = tops[[...document.querySelectorAll('p')].indexOf(this.closest('p')!)]!
    return { top, bottom: top } as DOMRect
  })
  const shots = (from: number, to: number) => Array.from({ length: to - from }, (_, i) => `![${from + i}](${root}/${from + i}.png)`).join('\n\n')
  const passed = render(preview(shots(0, 6)))
  await vi.waitFor(() => expect([...signals.keys()]).toEqual(['5', '4', '3', '2']))
  passed.unmount()
  expect([...signals.values()].some((signal) => signal.aborted)).toBe(false)
  tops = [3000, 400]
  render(preview(shots(6, 8)))
  await vi.waitFor(() => expect([...signals.keys()].slice(4)).toEqual(['7', '6']))
  expect([...signals.values()].filter((signal) => signal.aborted)).toHaveLength(2)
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

test('a temporary image already read stays when the session falls asleep', async () => {
  useStore.setState({ runs: runRecords(run()) })
  render(preview('![Preview](sandbox:/tmp/preview.png)', 'run_1', 'm1'))
  await screen.findByAltText('Preview')
  act(() => useStore.setState({ runs: runRecords(run({ asleep_since: '2026-08-14T10:05:00Z' })) }))
  expect(screen.getByAltText('Preview').getAttribute('src')).toBe('blob:picture')
  expect(api.devArtifactDownload).toHaveBeenCalledTimes(1)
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
