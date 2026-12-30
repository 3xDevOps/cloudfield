'use strict'

const { randomUUID } = require('node:crypto')
const { setTimeout: delay } = require('node:timers/promises')

class PreviewError extends Error {
  constructor(code, message) { super(message); this.code = code }
}

function check(ok, message = 'Invalid preview request', code = 'invalid_request') {
  if (!ok) throw new PreviewError(code, message)
}

function integer(value, fallback, min, max) {
  if (value === undefined || value === 0) return fallback
  check(Number.isSafeInteger(value) && value >= min && value <= max)
  return value
}

const string = (text, max) => typeof text === 'string' && text.length <= max
const bits = new Map([['Alt', 1], ['Control', 2], ['Meta', 4], ['Shift', 8], ['ControlOrMeta', process.platform === 'darwin' ? 4 : 2]])
const buttons = new Map([['left', 1], ['right', 2], ['middle', 4]])
const keyCodes = new Map(Object.entries({
  Backspace: 8, Tab: 9, Enter: 13, Shift: 16, Control: 17, Alt: 18, Escape: 27, ' ': 32, PageUp: 33,
  PageDown: 34, End: 35, Home: 36, ArrowLeft: 37, ArrowUp: 38, ArrowRight: 39, ArrowDown: 40, Delete: 46, Meta: 91,
}))

// Executes in a dedicated isolated world. Node IDs refer to element objects,
// not selectors that could silently retarget after a framework re-render.
function dom({ operation, maxNodes, maxChars, prefix, nodeID, text, values }) {
  const visible = (el) => el.getClientRects().length && getComputedStyle(el).visibility !== 'hidden'
  if (operation === 'snapshot') {
    const nodes = []
    const refs = globalThis.previewNodes = new Map()
    let remaining = maxChars
    let truncated = false
    let visited = 0
    const clip = (value) => {
      const result = (value || '').slice(0, Math.min(remaining, 1024))
      remaining -= result.length
      if (value?.length > result.length) truncated = true
      return result
    }
    const scan = (root) => {
      const walker = document.createTreeWalker(root, NodeFilter.SHOW_ELEMENT)
      for (let el = walker.nextNode(); el; el = walker.nextNode()) {
        if (++visited > 10000 || nodes.length >= maxNodes || !remaining) { truncated = true; return }
        if (visible(el)) {
          const tag = el.localName
          const own = []
          for (let child = el.firstChild, count = 0; child && count < 64; child = child.nextSibling, count++) {
            if (child.nodeType === Node.TEXT_NODE) own.push(child.nodeValue.slice(0, 1024))
          }
          const text = own.join(' ').trim()
          const role = { a: 'link', button: 'button', textarea: 'textbox', select: 'combobox', img: 'img',
            input: ['radio', 'checkbox', 'button'].includes(el.type) ? el.type : 'textbox' }
          const node_id = `${prefix}:${nodes.length}`
          refs.set(node_id, el)
          nodes.push({ node_id, tag: tag.slice(0, 64), role: (el.getAttribute('role') || role[tag] || '').slice(0, 64),
            name: clip(el.getAttribute('aria-label') || el.labels?.[0]?.textContent || el.getAttribute('alt') ||
              el.getAttribute('title') || (['button', 'a', 'option'].includes(tag) ? el.textContent : text)),
            text: clip(text), disabled: !!el.disabled, expanded: el.getAttribute('aria-expanded')?.slice(0, 16),
            frame_url: el.ownerDocument.URL.slice(0, 512),
            ...(typeof el.checked === 'boolean' ? { checked: el.checked } : {}),
            ...(typeof el.value === 'string' && !['file', 'password'].includes(el.type) ? { value: clip(el.value) } : {}),
          })
        }
        if (el.shadowRoot) scan(el.shadowRoot)
        if (el.localName === 'iframe' && el.contentDocument) scan(el.contentDocument)
      }
    }
    scan(document)
    return { nodes, truncated }
  }
  if (operation === 'text') return document.body?.innerText.slice(0, 1000000).includes(text) || false
  if (operation === 'load') return document.readyState === 'complete'
  const el = globalThis.previewNodes?.get(nodeID)
  if (!el?.isConnected) return null
  if (operation === 'visible' || operation === 'hidden') return Boolean(visible(el)) === (operation === 'visible')
  if (el.disabled || el.type === 'file') return false
  if (operation === 'click') {
    el.scrollIntoView({ block: 'center', inline: 'center', behavior: 'instant' })
    const r = el.getBoundingClientRect()
    const frame = el.ownerDocument.defaultView
    let x = (Math.max(0, r.left) + Math.min(frame.innerWidth, r.right)) / 2
    let y = (Math.max(0, r.top) + Math.min(frame.innerHeight, r.bottom)) / 2
    for (let node = el; node; node = node.ownerDocument.defaultView.frameElement) {
      if (node !== el) {
        const bounds = node.getBoundingClientRect()
        x += bounds.left + node.clientLeft
        y += bounds.top + node.clientTop
      }
      if (!node.contains(node.getRootNode().elementFromPoint(x, y))) return false
    }
    return { x, y }
  }
  if (operation === 'key') { el.focus(); return el.getRootNode().activeElement === el }
  if (operation === 'fill') {
    if (el.readOnly) return false
    el.focus()
    if (el.isContentEditable) el.textContent = text
    else if (['input', 'textarea'].includes(el.localName)) el.value = text
    else return false
  } else if (operation === 'select_option') {
    if (el.localName !== 'select' || (!el.multiple && values.length > 1)) return false
    const options = Array.from(el.options)
    if (values.some((value) => !options.some((option) => option.value === value && !option.disabled))) return false
    el.selectedIndex = -1
    for (const option of options) if (values.includes(option.value)) option.selected = true
  } else return false
  el.dispatchEvent(new Event('input', { bubbles: true }))
  el.dispatchEvent(new Event('change', { bubbles: true }))
  return true
}

// Only this read needs the page's own world: React's component properties
// are invisible in isolated worlds. Same-origin frames can be entered here.
function inspect(point, pick, describe) {
  let root = document
  let left = 0
  let top = 0
  for (let depth = 0; ; depth++) {
    const el = pick({ x: point.x - left, y: point.y - top }, root)
    if (!el) return null
    const found = describe(el)
    if (depth === 3 || found.transformed || !['iframe', 'frame'].includes(found.tag) || !el.contentDocument) {
      return { found, left, top, frame: depth ? root.URL : '', scrollX, scrollY }
    }
    root = el.contentDocument
    left += found.inset.x
    top += found.inset.y
  }
}

// Install before any app code. These APIs can act on the computer rather
// than on the guest even when Chromium permissions have been denied.
function restrict() {
  for (const name of ['RTCPeerConnection', 'webkitRTCPeerConnection', 'showOpenFilePicker', 'showDirectoryPicker',
    'showSaveFilePicker', 'print', 'EyeDropper', 'WebTransport']) {
    Object.defineProperty(window, name, { value: undefined, writable: false, configurable: false })
  }
  for (const type of ['copy', 'cut', 'paste', 'drop', 'dragover']) {
    window.addEventListener(type, (event) => { event.preventDefault(); event.stopImmediatePropagation() }, true)
  }
}

class PreviewPage {
  constructor(guest, group, inspector) {
    this.guest = guest
    this.group = group
    this.inspector = inspector
    this.revision = 1
    this.viewport = randomUUID()
    this.logs = { network: [], console: [] }
    this.discarded = { network: 0, console: 0 }
    this.sequence = this.frame = 0
    this.keys = new Set()
    this.touches = new Map()
    this.buttons = 0
    this.point = { x: 0, y: 0 }
    this.queue = Promise.resolve()
    guest.setWindowOpenHandler(() => ({ action: 'deny' }))
    guest.setWebRTCIPHandlingPolicy('disable_non_proxied_udp')
    guest.setIgnoreMenuShortcuts(true)
    guest.on('will-prevent-unload', (event) => event.preventDefault())
    guest.on('content-bounds-updated', (event) => event.preventDefault())
    guest.on('login', (event, _details, _auth, reply) => { event.preventDefault(); reply() })
    const navigation = (event) => {
      if (event.url !== 'about:blank' && (!/^https?:/.test(event.url) || !group.site(event.url))) event.preventDefault()
    }
    guest.on('will-frame-navigate', navigation)
    guest.on('will-redirect', navigation)
    const invalidate = () => {
      if (!this.id) return
      this.revision++
      this.viewport = randomUUID()
      this.snapshot = null
    }
    guest.on('did-frame-navigate', invalidate)
    guest.on('did-navigate', () => { this.blocked = undefined })
    guest.on('did-navigate-in-page', invalidate)
    guest.on('render-process-gone', invalidate)
    guest.on('console-message', (_event, level, message) => {
      // The policy this shell adds refuses a connection before any request is made; the site's own may too, anywhere.
      const refused = level === 3 && /^Refused to connect to '([^']{1,2048})' because it violates [^"]*"connect-src 'self' https?:\/\/localhost:\d+ wss?:/.exec(message)
      if (refused) this.block(refused[1])
      if (level >= 2) this.log('console', { level: level === 2 ? 'warning' : 'error', text: message.slice(0, 2048) })
    })
  }

  log(kind, entry) {
    const list = this.logs[kind]
    list.push({ ...entry, sequence: ++this.sequence, captured_at: new Date().toISOString() })
    if (list.length > 100) this.discarded[kind] = list.shift().sequence
  }

  // The first outside host this document asked for, so the dashboard can say why the page looks incomplete.
  block(address) {
    if (/^(?:https?|wss?):/.test(address) && URL.canParse(address)) this.blocked ??= new URL(address).host.slice(0, 255)
  }

  // No RPC method name, option bag or executable source comes from a caller.
  send(method, params) { return this.guest.debugger.sendCommand(method, params) }
  evaluate(code) { return this.guest.executeJavaScriptInIsolatedWorld(1001, [{ code }]) }
  dom(args) { return this.evaluate(`(${dom})(${JSON.stringify(args)})`) }

  command(request) {
    const next = this.queue.then(async () => {
      const timeout = integer(request.timeout_ms, 10000, 1, 30000)
      const navigation = ['open', 'navigate', 'back', 'forward', 'reload'].includes(request.operation) ? new AbortController() : null
      let timer
      try {
        return await Promise.race([this.execute(request, timeout, navigation?.signal), new Promise((_, reject) => {
          timer = setTimeout(() => {
            reject(new PreviewError('timeout', 'Preview page stopped responding'))
            // A navigation can be cancelled without destroying the tab. Fence
            // any pending lookup before stopping the browser's in-flight load.
            if (navigation) {
              navigation.abort()
              if (!this.guest.isDestroyed()) this.guest.stop()
              return
            }
            const read = ['inspect', 'wait', 'pages', 'snapshot', 'console', 'network', 'capture', 'frame'].includes(request.operation)
            if (!read && !this.guest.isDestroyed()) this.guest.close()
          }, timeout + 1000)
        })])
      } finally { clearTimeout(timer) }
    })
    this.queue = next.catch(() => {})
    return next
  }

  target(request) {
    check(this.revision === request.page_revision, 'Page changed; list pages again', 'stale_target')
  }

  async node(r) {
    check(this.snapshot && string(r.node_id, 256) && r.node_id.startsWith(this.snapshot + ':'), 'Take another snapshot', 'stale_target')
    const value = await this.dom({ operation: r.operation === 'wait' ? r.condition : r.operation, nodeID: r.node_id,
      text: r.operation === 'fill' ? r.text : undefined, values: r.operation === 'select_option' ? r.values : undefined })
    this.target(r)
    check(value !== null, 'Node detached; take another snapshot', 'stale_target')
    check(value || r.operation === 'wait', 'Cannot interact with this node')
    return value
  }

  modifiers(extra = []) {
    let mask = 0
    for (const key of this.keys) mask |= bits.get(key) || 0
    for (const key of extra) mask |= bits.get(key)
    return mask
  }

  async key(key, down, extra) {
    const modifiers = this.modifiers(extra) | (down ? bits.get(key) || 0 : 0)
    const code = keyCodes.get(key) || (/^[a-z0-9]$/i.test(key) ? key.toUpperCase().charCodeAt(0) : 0)
    check((code || [...key].length === 1) && !/[\x00-\x1f\x7f]/.test(key), 'Unsupported key')
    if (down) check(!((modifiers & 6) && /^[cvx]$/i.test(key)) && !((modifiers & 8) && key === 'Delete'), 'Clipboard shortcuts are disabled')
    const text = down && !(modifiers & 7) ? key === 'Enter' ? '\r' : [...key].length === 1 ? key : '' : ''
    if (down) this.keys.add(key)
    await this.send('Input.dispatchKeyEvent', { type: down ? text ? 'keyDown' : 'rawKeyDown' : 'keyUp', key,
      windowsVirtualKeyCode: code, modifiers, text })
    if (!down) this.keys.delete(key)
  }

  async mouse(action, button, count, modifiers) {
    const bit = buttons.get(button)
    const down = action === 'down'
    if (down) this.buttons |= bit
    else this.buttons &= ~bit
    await this.send('Input.dispatchMouseEvent', { type: down ? 'mousePressed' : 'mouseReleased', ...this.point,
      button, buttons: this.buttons, clickCount: count, modifiers })
  }

  async release() {
    for (const key of this.keys) await this.key(key, false)
    for (const [button, bit] of buttons) if (this.buttons & bit) await this.mouse('up', button, 1, 0)
    if (this.touches.size) {
      await this.send('Input.dispatchTouchEvent', { type: 'touchCancel', touchPoints: [] })
      this.touches.clear()
    }
    return { result: { session_id: this.group.id } }
  }

  // The page renders at the screen's density; a capture is one image pixel per CSS pixel.
  async cssSize(data, width, height, frame) {
    if (await this.evaluate('devicePixelRatio') === 1) return data
    const { nativeImage } = require('electron')
    const image = nativeImage.createFromBuffer(Buffer.from(data, 'base64')).resize({ width, height, quality: 'best' })
    return (frame ? image.toJPEG(70) : image.toPNG()).toString('base64')
  }

  async capture(r, page, metrics) {
    const frame = r.operation === 'frame'
    check(r.full_page === undefined || typeof r.full_page === 'boolean' && !(frame && r.full_page))
    const { width, height } = r.full_page ? metrics.cssContentSize : page
    check(width > 0 && height > 0 && width <= 8192 && height <= 8192 && width * height <= 32 * 1024 * 1024,
      'Page exceeds screenshot dimensions', 'resource_limit')
    const format = frame ? 'jpeg' : 'png'
    const shot = await this.send('Page.captureScreenshot', { format, ...(frame ? { quality: 70 } : {}),
      captureBeyondViewport: !!r.full_page, ...(r.full_page ? { clip: { x: 0, y: 0, width, height, scale: 1 } } : {}) })
    this.target(page)
    const data = await this.cssSize(shot.data, width, height, frame)
    check(data.length <= Math.floor((frame ? 2 : 8) * 1024 * 1024 / 3) * 4, 'Screenshot exceeds size limit', 'resource_limit')
    if (r.full_page) {
      const { cssContentSize } = await this.send('Page.getLayoutMetrics')
      this.target(r)
      check(cssContentSize.width === width && cssContentSize.height === height, 'Page geometry changed', 'stale_target')
    }
    return { image: data, metadata: { ...page, width, height, viewport_id: r.full_page ? '' : this.viewport,
      content_type: `image/${format}`, captured_at: new Date().toISOString(), ...(frame ? { sequence: ++this.frame } : {}) } }
  }

  async execute(r, timeout, signal) {
    const op = r.operation
    const guest = this.guest
    const result = {}
    if (op === 'release-input') return this.release()
    if (op !== 'pages' && op !== 'frame') this.target(r)
    const extra = r.modifiers === undefined ? [] : r.modifiers
    check(Array.isArray(extra) && extra.length <= 5 && extra.every((m) => bits.has(m)) && new Set(extra).size === extra.length &&
      (!extra.length || op === 'click' || op === 'key' && (!r.action || r.action === 'press')))
    const modifiers = this.modifiers(extra)
    if (['pointer', 'touch', 'scroll', 'inspect'].includes(op)) {
      check(r.viewport_id === this.viewport, 'Viewport changed', 'stale_viewport')
      check(Number.isFinite(r.x) && Number.isFinite(r.y) && r.x >= 0 && r.y >= 0 && r.x < this.width && r.y < this.height)
    }
    switch (op) {
      case 'open': case 'viewport': {
        const width = integer(r.width, 1280, 240, 2560)
        const height = integer(r.height, 800, 240, 1600)
        if (op === 'open') {
          guest.debugger.attach()
          guest.debugger.on('detach', () => { if (!guest.isDestroyed()) guest.close() })
          await this.send('Page.enable')
          await this.send('Page.setInterceptFileChooserDialog', { enabled: true })
          await this.send('Page.addScriptToEvaluateOnNewDocument', { source: `(${restrict})()` })
        }
        if (this.width !== width || this.height !== height) {
          await this.send('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: 0, mobile: false })
          this.width = width
          this.height = height
          this.viewport = randomUUID()
        }
        if (op !== 'open' || r.url === undefined || r.url === '' || r.url === 'about:blank') break
        // fall through
      }
      case 'navigate': case 'reload': {
        const address = op === 'reload' ? this.group.remote(guest.getURL(), Infinity) : r.url
        const url = await this.group.local(address)
        signal.throwIfAborted()
        const source = this.group.script()
        if (source !== this.remap?.source) {
          if (this.remap) await this.send('Page.removeScriptToEvaluateOnNewDocument', { identifier: this.remap.identifier })
          const { identifier } = await this.send('Page.addScriptToEvaluateOnNewDocument', { source })
          this.remap = { identifier, source }
        }
        signal.throwIfAborted()
        this.target(r)
        if (op === 'reload' && url === guest.getURL()) {
          guest.reload()
          while (guest.isLoading()) await delay(25, undefined, { signal })
        } else {
          // A slow subresource should not strand a usable document.
          let ready
          const loaded = new Promise((resolve) => { ready = resolve; guest.once('dom-ready', ready) })
          try { await Promise.race([guest.loadURL(url), loaded]) }
          finally { guest.removeListener('dom-ready', ready) }
        }
        break
      }
      case 'back': case 'forward': {
        const offset = op === 'back' ? -1 : 1
        if (!guest.navigationHistory.canGoToOffset(offset)) break
        guest.navigationHistory.goToOffset(offset)
        while (guest.isLoading()) await delay(25, undefined, { signal })
        break
      }
      case 'pages': case 'capture': case 'frame': break
      case 'snapshot': {
        const prefix = randomUUID()
        result.snapshot = await this.dom({ operation: op, prefix, maxNodes: integer(r.max_nodes, 128, 1, 128),
          maxChars: integer(r.max_chars, 8192, 1, 8192) })
        this.target(r)
        this.snapshot = prefix
        for (const node of result.snapshot.nodes) node.frame_url = this.group.remote(node.frame_url).slice(0, 512)
        break
      }
      case 'inspect': {
        const { pick, describe, description } = await this.inspector()
        const point = JSON.stringify({ x: r.x, y: r.y })
        const hit = await guest.executeJavaScript(`(${inspect})(${point}, ${pick}, ${describe})`)
        this.target(r)
        if (hit?.found && Number.isFinite(hit.left) && Number.isFinite(hit.top)) {
          result.element = description(hit.found, hit.scrollX, hit.scrollY, hit.left, hit.top,
            typeof hit.frame === 'string' ? this.group.remote(hit.frame) : '')
        }
        break
      }
      case 'fill': case 'select_option':
        if (op === 'fill') check(string(r.text, 32000))
        else check(Array.isArray(r.values) && r.values.length <= 100 && r.values.every((s) => string(s, 1024)))
        await this.node(r)
        break
      case 'text':
        check(string(r.text, 32000))
        await this.send('Input.insertText', { text: r.text })
        break
      case 'key': {
        check(string(r.key, 100) && r.key && [undefined, '', 'down', 'up', 'press'].includes(r.action))
        const key = r.key === 'Space' ? ' ' : r.key
        check(this.keys.size < 256 || this.keys.has(key), 'Too many held keys', 'resource_limit')
        if (r.node_id) await this.node(r)
        if (r.action !== 'up') await this.key(key, true, extra)
        if (r.action !== 'down') await this.key(key, false, extra)
        break
      }
      case 'pointer': case 'click': case 'scroll': {
        const action = op === 'pointer' ? r.action : op === 'click' ? 'click' : 'move'
        const button = r.button === undefined || r.button === '' ? 'left' : r.button
        check(buttons.has(button) && ['move', 'down', 'up', 'click'].includes(action))
        const count = integer(r.click_count, 1, 1, 3)
        const point = op === 'click' ? await this.node(r) : { x: r.x, y: r.y }
        if (op === 'scroll') {
          check([r.delta_x, r.delta_y].every((n) => Number.isFinite(n) && Math.abs(n) <= 10000))
          await this.send('Input.dispatchMouseEvent', { type: 'mouseWheel', ...point, modifiers, deltaX: r.delta_x, deltaY: r.delta_y })
          break
        }
        this.point = point
        await this.send('Input.dispatchMouseEvent', { type: 'mouseMoved', ...point, buttons: this.buttons, modifiers })
        this.target(r)
        if (action === 'down' || action === 'click') await this.mouse('down', button, count, modifiers)
        if (action === 'up' || action === 'click') await this.mouse('up', button, count, modifiers)
        break
      }
      case 'touch': {
        const id = integer(r.touch_id, 1, 1, 10)
        check(['start', 'move', 'end', 'cancel'].includes(r.action))
        if (r.action === 'cancel') this.touches.clear()
        else if (r.action === 'end') this.touches.delete(id)
        else this.touches.set(id, { id, x: r.x, y: r.y })
        await this.send('Input.dispatchTouchEvent', { type: { start: 'touchStart', move: 'touchMove', end: 'touchEnd', cancel: 'touchCancel' }[r.action],
          touchPoints: [...this.touches.values()], modifiers })
        break
      }
      case 'wait': {
        check(['load', 'text', 'url', 'hidden', 'visible'].includes(r.condition))
        if (r.condition === 'url' || r.condition === 'text') check(string(r.text, 2048) && r.text)
        const until = Date.now() + timeout
        do {
          this.target(r)
          result.matched = r.condition === 'url' ? this.group.remote(guest.getURL()).includes(r.text) :
            ['hidden', 'visible'].includes(r.condition) ? await this.node(r) :
              await this.dom({ operation: r.condition, text: r.condition === 'text' ? r.text : undefined })
          if (result.matched) break
          await delay(Math.min(100, Math.max(0, until - Date.now())))
        } while (Date.now() < until)
        result.timed_out = !result.matched
        break
      }
      case 'console': case 'network': {
        const after = integer(r.after, 0, 0, this.sequence)
        result.logs = this.logs[op].filter((entry) => entry.sequence > after)
        result.latest_sequence = this.sequence
        result.truncated = after < this.discarded[op]
        break
      }
      default: throw new PreviewError('invalid_request', 'Unknown preview operation')
    }
    const metrics = await this.send('Page.getLayoutMetrics')
    if (['inspect', 'snapshot', 'capture', 'wait'].includes(op)) this.target(r)
    const { pageX: scroll_x, pageY: scroll_y } = metrics.cssVisualViewport
    const page = { session_id: this.group.id, page_id: this.id, page_revision: this.revision, viewport_id: this.viewport,
      width: this.width, height: this.height, url: this.group.remote(guest.getURL()), title: guest.getTitle().slice(0, 2048), scroll_x, scroll_y,
      ...(this.blocked && { blocked_host: this.blocked }) }
    if (op === 'capture' || op === 'frame') return this.capture(r, page, metrics)
    return { result: { ...result, page } }
  }
}

module.exports = { PreviewPage, PreviewError, check }
