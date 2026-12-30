'use strict'

const { PreviewPage, PreviewError, check } = require('./preview-page')

const localHosts = new Set(['127.0.0.1', 'localhost', '0.0.0.0', '[::1]'])
const port = (url) => Number(url.port || (['https:', 'wss:'].includes(url.protocol) ? 443 : 80))
const validPort = (n) => Number.isInteger(n) && n > 0 && n <= 65535

async function forwards(gateway) {
  const url = new URL(gateway)
  const response = await fetch(new URL('/local/v1/forward.status', url), {
    method: 'POST', redirect: 'error', body: '{}', signal: AbortSignal.timeout(3000),
    headers: { 'content-type': 'application/json', authorization: `Bearer ${url.searchParams.get('token')}` },
  })
  check(response.ok, 'Cannot read forwarded sites', 'unavailable')
  return (await response.json()).forwards
}

// Run in both main and the guest. Only main authorizes a request. The guest
// rewrites before Chromium constructs a WebSocket or sends a CORS preflight:
// these cannot follow the ordinary HTTP redirect used for links and assets.
function route(sites, address, history) {
  if (!URL.canParse(address)) return
  const url = new URL(address)
  if (!['127.0.0.1', 'localhost'].includes(url.hostname) || url.username || url.password) return
  const scheme = url.protocol.replace(/^ws/, 'http').slice(0, -1)
  const number = Number(url.port || (scheme === 'https' ? 443 : 80))
  const direct = url.hostname === '127.0.0.1' && sites.find((s) => s.scheme === scheme && s.local_port === number)
  const remote = sites.find((s) => s.scheme === scheme && s.port === number)
  if (direct && remote && direct !== remote) return
  if (direct) return url.href
  // Never reinterpret a dead listener as a different site's virtual port.
  if (!remote || (url.hostname === '127.0.0.1' && history?.has(number))) return
  url.hostname = '127.0.0.1'
  url.port = String(remote.local_port)
  return url.href
}

function remap(sites, route) {
  const map = (value) => typeof value === 'string' || value instanceof URL ? route(sites, value) || value : value
  window.WebSocket = new Proxy(WebSocket, {
    construct(target, args, ctor) {
      args[0] = map(args[0])
      return Reflect.construct(target, args, ctor)
    },
  })
  window.fetch = new Proxy(fetch, {
    apply(target, receiver, args) {
      if (args[0] instanceof Request) {
        const mapped = map(args[0].url)
        if (mapped !== args[0].url) args[0] = new Request(mapped, args[0])
      } else args[0] = map(args[0])
      return Reflect.apply(target, receiver, args)
    },
  })
  XMLHttpRequest.prototype.open = new Proxy(XMLHttpRequest.prototype.open, {
    apply(target, receiver, args) {
      args[1] = map(args[1])
      return Reflect.apply(target, receiver, args)
    },
  })
}

const header = (headers, key) => Object.keys(headers).find((name) => name.toLowerCase() === key)

// One ephemeral Chromium session per lease, shared only by that lease's pages.
// Validate every request, including redirects and WebSockets: a listener can
// disappear and its loopback address can be reused by a different program.
class Partition {
  constructor(id, ses, gateway, status) {
    this.id = id
    this.gateway = gateway()
    const gatewayPort = port(new URL(this.gateway))
    this.pages = new Map()
    this.sites = []
    // Kept for the address bar and reload only, never for authorization. A
    // tab may outlive its development server and its assigned loopback port.
    this.history = new Map()
    const refresh = async () => {
      check(this.gateway === gateway(), 'Preview gateway changed', 'unavailable')
      const entries = await status(this.gateway)
      check(this.gateway === gateway() && this.pages.size, 'Preview closed', 'unavailable')
      this.sites = []
      for (const entry of entries) {
        const { scheme, port, local_port } = entry
        if (entry.target !== `run:${this.run}` || !['http', 'https'].includes(scheme) || !validPort(port) ||
            !validPort(local_port) || local_port === gatewayPort) continue
        const prior = this.history.get(local_port)
        if (prior && (prior.port !== port || prior.scheme !== scheme)) continue
        const site = { scheme, port, local_port }
        this.history.set(local_port, site)
        this.sites.push(site)
      }
    }
    this.refresh = () => this.pending ??= refresh().finally(() => { this.pending = null })
    ses.setPermissionCheckHandler(() => false)
    ses.setPermissionRequestHandler((_contents, _permission, reply) => reply(false))
    ses.setDevicePermissionHandler(() => false)
    ses.on('will-download', (event) => event.preventDefault())
    ses.webRequest.onBeforeRequest((details, reply) => {
      const page = this.pages.get(details.webContentsId)
      if (details.url === 'about:blank') return reply({ cancel: false })
      if (!page?.id || !/^(?:wss?|https?):\/\/(?:127\.0\.0\.1|localhost)(?::|\/)/.test(details.url)) {
        page?.block(details.url)
        return reply({ cancel: true })
      }
      this.refresh().then(() => {
        const target = this.site(details.url)
        if (!target || !this.pages.has(details.webContentsId)) return reply({ cancel: true })
        if (target === details.url) return reply({ cancel: false })
        if (details.url.startsWith('ws')) return reply({ cancel: true })
        reply({ redirectURL: target })
      }, () => reply({ cancel: true }))
    })
    // The HTTP forward handles same-site Origin itself. For a second site in
    // this run, translate the source and only its exact CORS echo as a pair.
    const origins = new Map()
    ses.webRequest.onBeforeSendHeaders(({ id, url, requestHeaders }, reply) => {
      const target = this.bound(url)
      if (!target) return reply({ cancel: true })
      const key = header(requestHeaders, 'origin')
      if (!key) return reply({})
      const origin = requestHeaders[key]
      const source = this.bound(origin)
      if (!source || source === target || new URL(origin).origin !== origin) return reply({})
      const remote = new URL(this.remote(origin)).origin
      requestHeaders[key] = remote
      const ref = header(requestHeaders, 'referer')
      if (ref && requestHeaders[ref].startsWith(origin + '/')) requestHeaders[ref] = remote + requestHeaders[ref].slice(origin.length)
      origins.set(id, { origin, remote })
      reply({ requestHeaders })
    })
    ses.webRequest.onHeadersReceived(({ id, responseHeaders, resourceType }, reply) => {
      const headers = responseHeaders || {}
      const pair = origins.get(id)
      origins.delete(id)
      const allow = header(headers, 'access-control-allow-origin')
      if (pair && allow && headers[allow].length === 1 && headers[allow][0] === pair.remote) headers[allow] = [pair.origin]
      for (const name of Object.keys(headers)) {
        if (/^(alt-svc|nel|report-to|reporting-endpoints|x-dns-prefetch-control)$/i.test(name)) delete headers[name]
      }
      if (resourceType === 'mainFrame' || resourceType === 'subFrame') {
        const key = header(headers, 'content-security-policy') || 'Content-Security-Policy'
        const sites = this.sites.flatMap(({ scheme, port, local_port }) =>
          [`localhost:${port}`, `127.0.0.1:${port}`, `127.0.0.1:${local_port}`].map((host) =>
            `${scheme}://${host} ${scheme === 'http' ? 'ws' : 'wss'}://${host}`))
        headers[key] = [...(headers[key] || []), `sandbox allow-forms allow-scripts allow-same-origin; object-src 'none'; worker-src 'none'; frame-src 'self'; connect-src 'self' ${sites.join(' ')}`]
        headers['X-DNS-Prefetch-Control'] = ['off']
      }
      reply({ responseHeaders: headers })
    })
    const log = (details) => {
      origins.delete(details.id)
      // Electron reports a successful WebSocket handoff as a network error.
      if (details.statusCode === 101 && details.error === 'net::ERR_WS_UPGRADE') return
      const failure = details.error === 'net::OK' ? undefined : details.error
      if (failure || details.statusCode >= 400) this.pages.get(details.webContentsId)?.log('network', {
        url: this.remote(details.url), method: details.method, status: details.statusCode, text: failure,
      })
    }
    ses.webRequest.onCompleted(log)
    ses.webRequest.onErrorOccurred(log)
  }

  site(address) { return route(this.sites, address, this.history) }

  script() { return `(${remap})(${JSON.stringify(this.sites)}, ${route})` }

  bound(address) {
    if (!address || !URL.canParse(address)) return
    const url = new URL(address)
    if (url.hostname !== '127.0.0.1' || url.username || url.password) return
    return this.sites.find((s) => s.local_port === port(url) && s.scheme + ':' === url.protocol.replace(/^ws/, 'http'))
  }

  remote(address, limit = 2048) {
    if (address === 'about:blank') return address
    if (!URL.canParse(address)) return ''
    const url = new URL(address)
    const site = this.history.get(port(url))
    if (url.hostname !== '127.0.0.1' || url.username || url.password || !site || site.scheme + ':' !== url.protocol.replace(/^ws/, 'http')) return ''
    url.hostname = 'localhost'
    url.port = String(site.port)
    return url.href.slice(0, limit)
  }

  async local(address) {
    if (address === 'about:blank') return address
    check(typeof address === 'string' && address.length <= 8192 && URL.canParse(address), 'Invalid preview address')
    const url = new URL(address)
    check(localHosts.has(url.hostname) && ['http:', 'https:'].includes(url.protocol) && !url.username && !url.password,
      'Preview requires a forwarded HTTP(S) site in this session')
    await this.refresh()
    const site = this.sites.find((entry) => entry.port === port(url) && entry.scheme + ':' === url.protocol)
    check(site, 'Site is not forwarded for this session', 'unavailable')
    url.hostname = '127.0.0.1'
    url.port = String(site.local_port)
    return url.href
  }
}

function previews(session, gateway, inspector, status = forwards) {
  const guests = new Map()
  const partitions = new WeakMap()

  function install(host) {
    host.on('will-attach-webview', (event, prefs, params) => {
      const id = params.partition
      if (!gateway() || !host.getURL().startsWith(new URL(gateway()).origin + '/') ||
          params.src !== 'about:blank' || typeof id !== 'string' || !/^preview-[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/.test(id) ||
          params.preload || params.webpreferences || params.httpreferrer || params.useragent || params.allowpopups || params.nodeintegration || params.disablewebsecurity) {
        return event.preventDefault()
      }
      // Build preferences from scratch, never merge webview attributes.
      for (const key of Object.keys(prefs)) delete prefs[key]
      Object.assign(prefs, {
        partition: id, sandbox: true, contextIsolation: true, webSecurity: true, nodeIntegration: false,
        nodeIntegrationInSubFrames: false, webviewTag: false, disablePopups: true, disableDialogs: true,
        devTools: false, plugins: false, navigateOnDragDrop: false, spellcheck: false, zoomFactor: 1,
      })
      const ses = session.fromPartition(id, { cache: false })
      if (!partitions.has(ses)) partitions.set(ses, new Partition(id, ses, gateway, status))
    })
    host.on('did-attach-webview', (_event, guest) => {
      const group = partitions.get(guest.session)
      if (!group || guest.hostWebContents !== host || group.pages.size >= 16) return guest.close()
      const id = guest.id
      const page = new PreviewPage(guest, group, inspector)
      guests.set(id, page)
      group.pages.set(id, page)
      const ses = guest.session
      guest.once('destroyed', () => {
        guests.delete(id)
        group.pages.delete(id)
        if (!group.pages.size) void ses.clearStorageData().catch((err) => console.error('Cannot clear preview storage:', err))
      })
    })
  }

  async function command(host, guestID, runID, request) {
    try {
      const page = guests.get(guestID)
      check(page && page.guest.hostWebContents === host && page.group.gateway === gateway() &&
        typeof runID === 'string' && runID.length && runID.length <= 256 && request?.session_id === page.group.id &&
        (!page.group.run || page.group.run === runID), 'Preview session changed', 'stale_target')
      if (!page.id) {
        check(request.operation === 'open' && request.page_revision === 1 && typeof request.page_id === 'string' &&
          request.page_id.length && request.page_id.length <= 256 && ![...page.group.pages.values()].some((p) => p.id === request.page_id),
          'Expected a new preview page')
        page.group.run = runID
        page.id = request.page_id
      } else {
        check(request.operation !== 'open' && request.page_id === page.id, 'Preview page changed', 'stale_target')
      }
      return await page.command(request)
    } catch (error) {
      return { error: error instanceof PreviewError ? { code: error.code, message: error.message } :
        { code: 'unavailable', message: 'Preview operation failed. Check the site and its port forward.' } }
    }
  }
  return { install, command }
}

module.exports = { previews }
