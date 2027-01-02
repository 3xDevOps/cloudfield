import { waitFor } from '@testing-library/react'
import { StubSocket } from '@/test/stub-socket'
import { PreviewHost, type PreviewBridge } from './preview-host'
import { viewportPresets } from './viewport'

const session = 'preview-29d9b18d-f7e0-4096-92ef-99a28bd28616'
const replacement = 'preview-b3fcece0-a37c-42ec-a7ee-542bc5342787'

beforeEach(() => {
  StubSocket.install()
  Object.assign(StubSocket, { OPEN: 1 })
})
afterEach(() => { vi.unstubAllGlobals() })

it('isolates two tabs, revokes native input before takeover and destroys the partition on reset', async () => {
  const container = document.createElement('div')
  const command = vi.fn<PreviewBridge['command']>(async (id, _run, req) => ({ result: { page: {
    page_id: req.page_id!, session_id: req.session_id, page_revision: 1, viewport_id: `viewport-${id}`,
    url: `http://localhost:3000/${id}`, title: `Tab ${id}`, width: 800, height: 600,
  } } }))
  const ended = vi.fn()
  // Refuses only this person's own commands and lease changes.
  let own = true
  const revoke = vi.fn(() => !own)
  const changed = vi.fn()
  const host = new PreviewHost(container, { command, onWindowBlur: vi.fn() }, 'run_1', revoke, ended, changed)
  const socket = StubSocket.last()
  Object.assign(socket, { readyState: 1 })
  const send = (value: object) => socket.onmessage!({ data: JSON.stringify(value) })
  send({ ok: true, session_id: session })
  await host.connected
  let id = 0
  async function request(operation: string, args = {}) {
    const index = ++id
    send({ id: index, request: { session_id: session, operation, ...args }, next_session_id: replacement })
    if (operation === 'open') {
      const guest = container.lastElementChild!
      Object.assign(guest, { getWebContentsId: () => index })
      guest.dispatchEvent(new Event('dom-ready'))
    }
    await waitFor(() => expect(socket.sent).toHaveLength(index))
    return JSON.parse(socket.sent[index - 1])
  }
  const first = (await request('open')).result.page
  await host.resize(first, viewportPresets.phone!)
  const resize = command.mock.calls.at(-1)![2]
  expect(structuredClone(resize)).toMatchObject({ operation: 'viewport', width: 390, height: 844 })
  const second = (await request('open')).result.page
  expect(first.page_id).not.toBe(second.page_id)
  expect(host.selectedTab(first)).toBeUndefined()
  const crashed = (await request('open')).result.page
  host.selectedTab(crashed)!.guest.dispatchEvent(new Event('destroyed'))
  await request('select', second)
  expect((await request('pages')).result.pages.map((p: {page_id: string}) => p.page_id)).toEqual([first.page_id, second.page_id])
  const guest = host.selectedTab(second)!.guest
  guest.inert = false
  guest.style.pointerEvents = 'auto'
  await request('release-input')
  expect(guest.inert).toBe(false)
  own = false
  await request('pages')
  expect(guest.inert).toBe(false)
  // Another driver's first command takes the page before it runs, also when no input was held to lift.
  await request('click', second)
  expect(revoke).toHaveBeenLastCalledWith(true)
  expect(guest.inert).toBe(true)
  guest.inert = false
  guest.style.pointerEvents = 'auto'
  await request('release-input')
  expect(revoke).toHaveBeenLastCalledWith(false)
  expect(guest.inert).toBe(true)
  guest.dispatchEvent(new Event('did-navigate-in-page'))
  await waitFor(() => expect(changed).toHaveBeenCalledWith(expect.objectContaining({ page_id: second.page_id })))
  expect(guest.style.pointerEvents).toBe('none')
  await request('select', first)
  expect(host.selectedTab(first)?.guest).not.toBe(guest)
  await request('close', first)
  expect(host.selectedTab(second)?.guest).toBe(guest)
  expect((await request('fill', first)).error.code).toBe('stale_target')
  await request('reset')
  expect(container.children).toHaveLength(0)
  expect((await request('fill', second)).error.code).toBe('stale_target')
  expect(command.mock.calls.some(([, , req]) => req.operation === 'fill')).toBe(false)
  send({ id: ++id, request: { session_id: replacement, operation: 'open' } })
  const opening = container.lastElementChild!
  const before = command.mock.calls.length
  socket.onclose!({ code: 1006 })
  expect(container.children).toHaveLength(0)
  opening.dispatchEvent(new Event('dom-ready'))
  await Promise.resolve()
  expect(command.mock.calls).toHaveLength(before)
  expect(ended).toHaveBeenCalledWith('The desktop preview disconnected.')
})
