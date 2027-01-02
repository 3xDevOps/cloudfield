import { previewStreamURL } from '@/lib/api'
import { message } from '@/lib/format'
import type { DevBrowserElement, DevBrowserPage, DevStreamResponse } from '@/lib/types'

interface PreviewPage extends DevBrowserPage {
  scroll_x?: number
  scroll_y?: number
  /** The first host outside the session's forwards this document asked for and was refused. */
  blocked_host?: string
}

interface Guest extends HTMLElement {
  getWebContentsId(): number
  sendInputEvent(event: { type: 'mouseWheel'; x: number; y: number; deltaX: number; deltaY: number; canScroll: boolean }): Promise<void>
}

interface Command {
  operation: string
  session_id: string
  page_id?: string
  page_revision?: number
  viewport_id?: string
  width?: number
  height?: number
  x?: number
  y?: number
}

interface Response {
  result?: { element?: DevBrowserElement; page?: PreviewPage; pages?: PreviewPage[]; selected_page_id?: string; session_id?: string }
  error?: { code: string; message: string }
  image?: string
}

export interface PreviewBridge {
  onWindowBlur: (callback: () => void) => () => void
  /** Absent in older shells. */
  onWindowFocus?: (callback: () => void) => () => void
  command: (guestID: number, runID: string, request: Command) => Promise<Response>
}

interface Tab {
  guest: Guest
  page: PreviewPage
}

function failure(text: string, code = 'stale_target'): Response {
  return { error: { code, message: text } }
}

/** Commands that only read the page; every other one is somebody driving it. */
const reads = new Set(['pages', 'snapshot', 'inspect', 'wait', 'console', 'network', 'capture', 'frame', 'release-input'])

// Only this renderer creates and owns guest elements. The wire names opaque
// page IDs, never webContents, IPC channels, scripts or WebView attributes.
export class PreviewHost {
  private readonly tabs = new Map<string, Tab>()
  private pending?: Guest
  private selected = ''
  private readonly socket: WebSocket
  private closed = false
  private ready: (session: string) => void
  private failed: (error: Error) => void
  readonly connected: Promise<string>
  session = ''

  constructor(
    private container: HTMLElement,
    private bridge: PreviewBridge,
    private runID: string,
    /**
     * Someone else may be about to drive: `command` when one of theirs arrived, else the server lifts held input. False
     * when it is this person's own command or lease change.
     */
    private revoke: (command: boolean) => boolean,
    private disconnected: (reason: string) => void,
    /** The page moved, was renamed or finished loading. */
    private changed: (page: PreviewPage) => void,
  ) {
    const { promise, resolve, reject } = Promise.withResolvers<string>()
    this.connected = promise
    this.ready = resolve
    this.failed = reject
    const socket = this.socket = new WebSocket(previewStreamURL())
    const timer = setTimeout(() => this.close('The desktop preview did not connect.'), 15000)
    socket.onopen = () => socket.send(JSON.stringify({ run_id: runID }))
    socket.onmessage = (event) => {
      if (this.closed) return
      clearTimeout(timer)
      try {
        const packet = JSON.parse(event.data)
        if (!this.session) {
          const ack: DevStreamResponse & { session_id?: string } = packet
          if (!ack.ok || !ack.session_id || !validSession(ack.session_id)) {
            this.close(ack.error || 'This server cannot use a desktop preview.')
            return
          }
          this.session = ack.session_id
          this.ready(this.session)
          return
        }
        void this.dispatch(packet.request, packet.next_session_id)
          .catch((cause: unknown) => failure(message(cause), 'unavailable'))
          .then((reply) => {
            if (!this.closed && socket.readyState === WebSocket.OPEN) socket.send(JSON.stringify({ ...reply, id: packet.id }))
          })
      } catch (cause) { this.close(message(cause)) }
    }
    socket.onclose = (event) => {
      clearTimeout(timer)
      this.close(event.reason || 'The desktop preview disconnected.')
    }
  }

  close(reason = '') {
    if (this.closed) return
    this.closed = true
    this.socket.close()
    this.clear()
    if (!this.session) this.failed(new Error(reason || 'The preview was closed.'))
    else if (reason) this.disconnected(reason)
  }

  /** Takes the keyboard and pointer off every page before anyone else's input reaches one. */
  private yield(command: boolean) {
    if (this.revoke(command)) for (const tab of this.tabs.values()) disableGuest(tab.guest)
  }

  private clear() {
    this.pending?.remove()
    this.pending = undefined
    for (const { guest } of this.tabs.values()) guest.remove()
    this.tabs.clear()
    this.selected = ''
  }

  private discard(tab: Tab) {
    const id = tab.page.page_id
    this.tabs.delete(id)
    tab.guest.remove()
    if (this.selected === id) this.selected = this.tabs.keys().next().value ?? ''
  }

  selectedTab(page: DevBrowserPage | null) {
    return page && page.session_id === this.session && page.page_id === this.selected ? this.tabs.get(this.selected) : undefined
  }

  private async call(tab: Tab, request: Command) {
    const response = await this.bridge.command(tab.guest.getWebContentsId(), this.runID, request)
    if (response.result?.page) tab.page = response.result.page
    return response
  }

  /** Reads where the page is now, without the round trip through the server. */
  private async read(tab: Tab) {
    await this.call(tab, { operation: 'pages', session_id: this.session, page_id: tab.page.page_id })
    if (this.tabs.get(tab.page.page_id) === tab) this.changed(tab.page)
  }

  /** Sends one bounded command straight to the shown page. */
  private async direct(page: DevBrowserPage, request: Pick<Command, 'operation'> & Partial<Command>) {
    const tab = this.selectedTab(page)
    if (!tab) throw new Error('The page changed.')
    const { session_id, page_id, page_revision, viewport_id } = tab.page
    const reply = await this.call(tab, { session_id, page_id, page_revision, viewport_id, ...request })
    if (reply.error) throw new Error(reply.error.message)
    return { page: tab.page, element: reply.result?.element }
  }

  sync(page: DevBrowserPage) { return this.direct(page, { operation: 'pages' }) }
  resize(page: DevBrowserPage, { width, height }: { width: number; height: number }) {
    return this.direct(page, { operation: 'viewport', width, height })
  }
  /** Hands the page a wheel as Chromium would, so it glides like any other. Electron counts a wheel up as positive. */
  wheel(page: DevBrowserPage, at: { x: number; y: number }, by: { x: number; y: number }) {
    return this.selectedTab(page)?.guest.sendInputEvent({ type: 'mouseWheel', x: Math.round(at.x), y: Math.round(at.y), deltaX: -by.x, deltaY: -by.y, canScroll: true })
  }
  inspect(page: DevBrowserPage, at: { x: number; y: number }) { return this.direct(page, { operation: 'inspect', ...at }) }

  private async open(request: Command): Promise<Response> {
    if (this.tabs.size >= 16) return failure('Close a page before opening another.', 'resource_limit')
    const guest = document.createElement('webview') as Guest
    guest.setAttribute('partition', this.session)
    guest.setAttribute('src', 'about:blank')
    guest.setAttribute('aria-label', 'Shared browser page')
    guest.tabIndex = -1
    guest.inert = true
    guest.style.cssText = 'position:absolute;visibility:hidden;pointer-events:none;background:#fff'
    const width = request.width || 1280
    const height = request.height || 800
    guest.style.width = `${width}px`
    guest.style.height = `${height}px`
    const page: PreviewPage = { session_id: this.session, page_id: crypto.randomUUID(), page_revision: 1, viewport_id: crypto.randomUUID(), width, height, url: 'about:blank', title: '' }
    const tab = { guest, page }
    try {
      const { promise, resolve, reject } = Promise.withResolvers<void>()
      const timer = setTimeout(() => reject(new Error('The desktop browser did not start.')), 8000)
      guest.addEventListener('dom-ready', () => { clearTimeout(timer); resolve() }, { once: true })
      this.pending = guest
      guest.addEventListener('destroyed', () => this.discard(tab), { once: true })
      this.container.append(guest)
      await promise
      if (this.closed || guest.parentNode !== this.container) return failure('The preview was closed.')
      const response = await this.call(tab, { ...request, page_id: page.page_id, page_revision: 1, viewport_id: page.viewport_id, width, height })
      if (this.closed || guest.parentNode !== this.container) return failure('The preview was closed.')
      if (response.error || !response.result?.page) return response
      this.tabs.set(page.page_id, tab)
      this.selected = page.page_id
      for (const event of ['did-navigate', 'did-navigate-in-page', 'page-title-updated', 'did-stop-loading']) {
        // A page that closes meanwhile has nothing left to report.
        guest.addEventListener(event, () => void this.read(tab).catch(() => {}))
      }
      return response
    } finally {
      this.pending = undefined
      if (!this.tabs.has(page.page_id)) guest.remove()
    }
  }

  private async dispatch(request: Command, next?: string): Promise<Response> {
    if (request.session_id !== this.session) return failure('Desktop preview changed; list pages again.')
    const operation = request.operation
    if (!reads.has(operation)) this.yield(true)
    if (operation === 'open') return this.open(request)
    if (operation === 'reset') {
      if (!next || !validSession(next) || this.session === next) return failure('Invalid preview reset.')
      this.clear()
      this.session = next
      return { result: { session_id: next } }
    }
    if (operation === 'pages' || operation === 'release-input') {
      if (operation === 'release-input') {
        this.yield(false)
      }
      const tabs = [...this.tabs.values()]
      const replies = await Promise.all(tabs.map((tab) => this.call(tab, { ...request, page_id: tab.page.page_id })))
      return replies.find((reply, i) => reply.error && this.tabs.has(tabs[i].page.page_id)) ?? {
        result: { session_id: this.session, pages: [...this.tabs.values()].map((tab) => tab.page), selected_page_id: this.selected },
      }
    }
    const tab = request.page_id ? this.tabs.get(request.page_id) : undefined
    if (!tab) return failure('The page is closed. List pages again.')
    if (operation === 'select' || operation === 'close') {
      const info = await this.call(tab, { ...request, operation: 'pages' })
      if (info.error) return info
      if (tab.page.page_revision !== request.page_revision) return failure('The page changed. List pages again.')
      if (operation === 'select') this.selected = tab.page.page_id
      else this.discard(tab)
      return { result: { page: tab.page, selected_page_id: this.selected } }
    }
    return this.call(tab, request)
  }

  async snapshot(page: DevBrowserPage): Promise<HTMLCanvasElement | null> {
    const tab = this.selectedTab(page)
    if (!tab) return null
    const reply = await this.call(tab, { operation: 'capture', session_id: page.session_id, page_id: page.page_id, page_revision: page.page_revision })
    if (!reply.image) return null
    const image = new Image()
    image.src = `data:image/png;base64,${reply.image}`
    await image.decode()
    const copy = document.createElement('canvas')
    copy.width = image.naturalWidth
    copy.height = image.naturalHeight
    copy.getContext('2d')?.drawImage(image, 0, 0)
    return copy
  }
}

function validSession(session: string) {
  return /^preview-[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/.test(session)
}

export function disableGuest(guest: HTMLElement) {
  guest.inert = true
  guest.style.pointerEvents = 'none'
  guest.blur()
}
